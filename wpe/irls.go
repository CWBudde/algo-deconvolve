package wpe

import (
	"math"
	"slices"
)

// This file estimates the filters of Subtract by iteratively reweighted least
// squares. It has four parts that do not know each other: the variance of the source in a
// frame, which is the power of the frame or comes from a model (lowRank in source.go), the
// weight of a frame (weigh), the equations (normal in predictor.go) and the filtering
// (filters.predict).

const (
	// weightFloor is the least power that a weight is worked out from, as a share
	// of the largest power of the bin over all frames. It is that of NARA-WPE.
	weightFloor = 1e-10
	// minPeak is the largest power of a bin, in a signal with a peak of 0.5 to 1,
	// below which its frames are not told apart.
	minPeak = 1e-250
	// batch is the number of frames that normal.addWeighted takes at a time.
	batch = 32
)

// frames hands the frames of a recording to visit, first to last. A frame holds the
// bins of one channel after those of the other and is valid until visit returns.
type frames func(visit func(frame []complex128) error) error

// band is the run of the bins from, …, to−1, whose filters have taps coefficients
// per channel.
type band struct{ from, to, taps int }

// model says how the prediction is made and how its filters are found.
type model struct {
	channels, bins int
	// delay is the prediction delay in frames, and bands cover all bins in order.
	delay int
	bands []band
	// shape is the p of the weights, iterations the number of times that they
	// are worked out, and loading that of normal.solve.
	shape      float64
	iterations int
	loading    float64
	// source is the model that the variance of a frame comes from. With no component it is
	// the power of that frame.
	source lowRank
}

// past returns the past that the filters of the model read from, with room for a batch
// of frames.
func (m model) past() *past {
	taps := 0
	for _, b := range m.bands {
		taps = max(taps, b.taps)
	}

	return newHistory(m.channels*m.bins, m.delay, taps, batch)
}

// filters holds the coefficients that predict every channel of every bin from the
// past of all channels.
type filters struct {
	model

	// values holds one slice per band: for each bin and each predicted channel
	// the coefficients of the channels that it is predicted from, one after the
	// other.
	values [][]complex128
}

// predict writes the prediction of the next frame to out, in the layout of a frame.
func (f *filters) predict(out []complex128, before *past) {
	for b, band := range f.bands {
		values := f.values[b]

		for k := band.from; k < band.to; k++ {
			for c := range f.channels {
				re, im := 0.0, 0.0

				for d := range f.channels {
					r, i := inner(values[:band.taps], before.before(d*f.bins + k)[:band.taps])
					re, im, values = re+r, im+i, values[band.taps:]
				}

				out[c*f.bins+k] = complex(re, im)
			}
		}
	}
}

// weigh turns the power of the frames of all bins into their weights,
// max(power, floor)^(shape/2 − 1) with the floor weightFloor·peak, relative to the
// weight of a frame with the power peak: a factor per bin does not change the
// solution. peak is the largest power of each bin over all frames. A bin without
// power has the weight 1.
func weigh(power, peak []float64, shape float64) {
	for k, p := range power {
		if peak[k] < minPeak {
			power[k] = 1

			continue
		}

		p = math.Max(p/peak[k], weightFloor)

		switch shape {
		case 0:
			power[k] = 1 / p
		case 1:
			power[k] = 1 / math.Sqrt(p)
		default:
			power[k] = math.Pow(p, shape/2-1)
		}
	}
}

// estimate returns the filters after the last iteration.
//
// The floor of a weight depends on the largest power of the bin over all frames, so
// it is known only after a pass over the recording. Every iteration therefore
// reads it twice, for the largest powers and for the equations, and holds one
// number per bin in between. The transforms and the predictions that are made
// twice cost little next to the equations, and nothing that is held grows with the
// length of the recording. Only a source model needs the power of all frames at once.
func (m model) estimate(read frames) (*filters, error) {
	var f *filters

	equations := make([]*normal, len(m.bands))
	for b, band := range m.bands {
		equations[b] = newNormals(band.to-band.from, m.channels*band.taps, m.channels)
	}

	for range m.iterations {
		weigh, err := m.weights(read, f)
		if err != nil {
			return nil, err
		}

		err = m.accumulate(equations, read, f, weigh)
		if err != nil {
			return nil, err
		}

		f, err = m.solve(equations)
		if err != nil {
			return nil, err
		}
	}

	return f, nil
}

// weights reads the recording once and returns the function that accumulate calls with the
// power of each frame that the prediction of f leaves. It turns that power into the weights of
// the frame. With a source model it puts the variance of the model in the place of the
// power, by the order of the frames, so it serves one pass.
func (m model) weights(read frames, f *filters) (func(power []float64), error) {
	peak := make([]float64, m.bins)
	largest := func(power []float64) {
		for k, p := range power {
			peak[k] = math.Max(peak[k], p)
		}
	}

	if m.source.components == 0 {
		err := m.pass(read, f, func(power []float64, _ *past) { largest(power) })

		return func(power []float64) { weigh(power, peak, m.shape) }, err
	}

	var variance [][]float64

	err := m.pass(read, f, func(power []float64, _ *past) { variance = append(variance, slices.Clone(power)) })
	if err != nil {
		return nil, err
	}

	err = m.source.fit(variance)
	if err != nil {
		return nil, err
	}

	for _, v := range variance {
		largest(v)
	}

	next := 0

	return func(power []float64) {
		copy(power, variance[next])
		weigh(power, peak, m.shape)

		next++
	}, nil
}

// accumulate sets the equations, one normal per band, to those of the recording. weigh
// turns the power per bin of what the prediction of f leaves of a frame into the
// weights of that frame; it is called once per frame, first to last.
func (m model) accumulate(equations []*normal, read frames, f *filters, weigh func(power []float64)) error {
	for _, e := range equations {
		e.reset()
	}

	weights, count := make([][]float64, batch), 0
	for i := range weights {
		weights[i] = make([]float64, m.bins)
	}

	add := func(history *past) {
		for b, band := range m.bands {
			equations[b].addWeighted(history, weights[:count], band.from)
		}

		count = 0
	}

	var last *past

	err := m.pass(read, f, func(power []float64, history *past) {
		weigh(power)
		copy(weights[count], power)

		last = history

		count++
		if count == batch {
			add(history)
		}
	})
	if err == nil && count > 0 {
		add(last)
	}

	return err
}

// solve returns the filters that solve the equations, one set per band, and uses up
// the equations.
func (m model) solve(equations []*normal) (*filters, error) {
	f := &filters{model: m, values: make([][]complex128, len(m.bands))}

	for b, e := range equations {
		g, err := e.solve(m.loading)
		if err != nil {
			return nil, err
		}

		// From one row per coefficient to one per predicted channel.
		values := make([]complex128, 0, len(g))
		size := e.taps * m.channels

		for ; len(g) > 0; g = g[size:] {
			for c := range m.channels {
				for i := range e.taps {
					values = append(values, g[i*m.channels+c])
				}
			}
		}

		f.values[b] = values
	}

	return f, nil
}

// pass reads the recording once. For every frame it calls visit with the power per bin
// of what the prediction of f leaves of it, as the mean over the channels, and with the
// frames up to and including this one. Without f that is the power of the frame
// itself. visit may write to power.
func (m model) pass(read frames, f *filters, visit func(power []float64, history *past)) error {
	history, late, power := m.past(), make([]complex128, m.channels*m.bins), make([]float64, m.bins)

	return read(func(frame []complex128) error {
		if f != nil {
			f.predict(late, history)
		}

		clear(power)

		for c := range m.channels {
			for k := range power {
				d := frame[c*m.bins+k] - late[c*m.bins+k]
				power[k] += (real(d)*real(d) + imag(d)*imag(d)) / float64(m.channels)
			}
		}

		history.push(frame)
		visit(power, history)

		return nil
	})
}
