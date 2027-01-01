package informed

import (
	"math"
	"slices"

	algofft "github.com/cwbudde/algo-fft"
)

// This file looks at a residual frame by frame: what is expected of it per frequency, and the
// limit of the robust loss.

const (
	// frameSeconds is the length of a frame, 2048 samples at 48 kHz, rounded to a power of two.
	frameSeconds = 2048.0 / 48000
	// smoothWidth and smoothShare are the half-width in bins, and its growth with the frequency,
	// of the mean over the frequency of a level.
	smoothWidth, smoothShare = 4, 1.0 / 12
	// playedWidth is the half-width in bins of the mean over the prediction of a frame.
	playedWidth = 2
	// loudShare is the largest share of the frames that count as loud at a frequency, and
	// loudEnergy the share of the energy there beyond which no more frames do: a dry signal can
	// be silent for most of a recording.
	loudShare, loudEnergy = 0.25, 0.99
	// minWhole is the least share of bins within the limit that is assumed for the variance.
	minWhole = 0.05
	// maxLevelFrames bounds the number of frames that the levels are taken from.
	maxLevelFrames = 1024
)

// frames is a short-time Fourier transform with a sine window and half a frame of overlap. The
// squares of the windows over every sample add up to 1, so that the frames of a signal hold its
// energy, and the same window brings them back to the signal.
type frames struct {
	plan   *algofft.PlanReal[float64, complex128]
	window []float64
	buf    []float64
	bins   []complex128
}

func newFrames(sampleRate int) (*frames, error) {
	n := 1 << int(math.Round(math.Log2(frameSeconds*float64(sampleRate))))

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return nil, err
	}

	f := &frames{plan: plan, window: make([]float64, n), buf: make([]float64, n), bins: make([]complex128, n/2+1)}
	for i := range f.window {
		f.window[i] = math.Sin(math.Pi * (float64(i) + 0.5) / float64(n))
	}

	return f, nil
}

// unit is |X|² of white noise with a power of 1 per sample.
func (f *frames) unit() float64 { return float64(len(f.window)) / 2 }

// forward transforms the frame of x that starts at sample at, which can lie before the first
// and end after the last one.
func (f *frames) forward(x []float64, at int) error {
	for i, w := range f.window {
		f.buf[i] = 0
		if j := at + i; j >= 0 && j < len(x) {
			f.buf[i] = x[j] * w
		}
	}

	return f.plan.Forward(f.bins, f.buf)
}

// addTo adds the frame in f.bins to out at sample at.
func (f *frames) addTo(out []float64, at int) error {
	err := f.plan.Inverse(f.buf, f.bins)
	if err != nil {
		return err
	}

	for i, w := range f.window {
		if j := at + i; j >= 0 && j < len(out) {
			out[j] += f.buf[i] * w
		}
	}

	return nil
}

// both goes through count frames that are spread evenly over two signals of equal length, or
// through all frames if count is 0. visit finds the spectrum of rest in f.bins, and gets the
// power per sample of played as a mean over neighbouring bins.
func (f *frames) both(rest, played []float64, count int, visit func(at int, power []float64) error) error {
	n := len(f.window)
	places := (len(rest)+n/2-1)/(n/2) + 1

	if count == 0 || count > places {
		count = places
	}

	smooth, sum := make([]float64, len(f.bins)), make([]float64, len(f.bins)+1)

	for i := range count {
		at := (i*places/count - 1) * (n / 2)

		err := f.forward(played, at)
		if err != nil {
			return err
		}

		for k, v := range f.bins {
			sum[k+1] = sum[k] + power(v)/f.unit()
		}

		for k := range smooth {
			lo, hi := max(0, k-playedWidth), min(len(smooth), k+playedWidth+1)
			smooth[k] = (sum[hi] - sum[lo]) / float64(hi-lo)
		}

		err = f.forward(rest, at)
		if err != nil {
			return err
		}

		err = visit(at, smooth)
		if err != nil {
			return err
		}
	}

	return nil
}

// levels is what is expected of a bin of the residual: the power per sample of a stationary noise,
// and a share of the power that the dry signal is predicted to have there and then. The share
// stands for the error of the response that the prediction is made with, and for what no linear
// response explains.
type levels struct{ noise, share curve }

// readLevels returns the levels of a residual, and its power per sample in the loud frames of
// played. All three are medians over the frames, as those of a Gaussian noise, so that what sounds
// for less than about half of the time hardly changes them: the noise over all frames, the other
// two over those in which played is loud at the frequency (loudest).
func (f *frames) readLevels(rest, played []float64) (levels, curve, error) {
	bins := len(f.bins)
	residual, power2 := make([][]float64, bins), make([][]float64, bins)

	err := f.both(rest, played, maxLevelFrames, func(_ int, p []float64) error {
		for k, v := range f.bins {
			residual[k] = append(residual[k], power(v)/f.unit())
			power2[k] = append(power2[k], p[k])
		}

		return nil
	})
	if err != nil {
		return levels{}, nil, err
	}

	l, loud := levels{noise: make(curve, bins), share: make(curve, bins)}, make(curve, bins)

	for k := range bins {
		least := loudest(power2[k])

		var values, ratios []float64

		for i, p := range power2[k] {
			if p < least {
				continue
			}

			values = append(values, residual[k][i])

			if p > 0 {
				ratios = append(ratios, residual[k][i]/p)
			}
		}

		l.noise[k], l.share[k] = exponentialMean(residual[k]), exponentialMean(ratios)
		loud[k] = exponentialMean(values)
	}

	l.noise, l.share = l.noise.smooth(), l.share.smooth()

	return l, loud.smooth(), nil
}

// loudest returns the power from which on a frame counts as loud among those with the powers p:
// that of the last of the loudest frames that together hold loudEnergy, or are loudShare of all if
// that is fewer.
func loudest(p []float64) float64 {
	order, whole := slices.Clone(p), 0.0
	slices.Sort(order)

	for _, v := range order {
		whole += v
	}

	least := int(float64(len(order)) * (1 - loudShare))
	sum := 0.0

	for i := len(order) - 1; i > least; i-- {
		sum += order[i]
		if sum >= loudEnergy*whole {
			return order[i]
		}
	}

	return order[least]
}

// exponentialMean returns the mean of the exponential distribution with the median of v, which
// it sorts, and 0 without a value.
func exponentialMean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}

	slices.Sort(v)

	return v[len(v)/2] / math.Ln2
}

// smooth returns the mean over neighbouring points. The two outer bins are real, have another
// distribution and take the value next to them.
func (c curve) smooth() curve {
	c[0], c[len(c)-1] = c[1], c[len(c)-2]
	out := make(curve, len(c))

	for k := range out {
		width := smoothWidth + int(smoothShare*float64(k))
		lo, hi := max(0, k-width), min(len(out), k+width+1)

		for _, v := range c[lo:hi] {
			out[k] += v / float64(hi-lo)
		}
	}

	return out
}

// clip limits every bin of every frame of rest to limit times the magnitude that l expects, and
// returns what is left: the derivative ψ of the Huber loss of the frames with respect to rest.
// variance is about the power per sample of the stationary noise that would leave a response of the
// same error: E|ψ|²/E ψ', the variance of an M-estimator but for its second factor 1/E ψ', which the
// equations bring along, with the frames weighted by the power of played. E ψ' is taken as the
// share of the bins within the limit.
func (f *frames) clip(rest, played []float64, l levels, limit float64) (out []float64, variance curve, err error) {
	out, variance = make([]float64, len(rest)), make(curve, len(f.bins))
	whole, weight := make([]float64, len(f.bins)), make([]float64, len(f.bins))

	err = f.both(rest, played, 0, func(at int, p []float64) error {
		for k, v := range f.bins {
			most := limit * limit * (l.noise[k] + l.share[k]*p[k]) * f.unit()
			is := power(v)

			if is > most {
				f.bins[k] = times(v, math.Sqrt(most/is))
				is = most
			} else {
				whole[k] += p[k]
			}

			weight[k] += p[k]
			variance[k] += p[k] * is / f.unit()
		}

		return f.addTo(out, at)
	})

	for k, w := range weight {
		if w > 0 {
			variance[k] /= math.Max(whole[k], minWhole*w)
		}
	}

	return out, variance.smooth(), err
}
