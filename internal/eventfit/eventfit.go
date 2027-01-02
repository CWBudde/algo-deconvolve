// Package eventfit reads the ratio of direct over reverberant energy from the events of a
// recording: in one frequency band, the energy between two onsets is fitted with a source that
// starts at once, is held for a time and stops, in a room of a given reverberation time. It is the
// event model of params.EstimateRoom (steps 1 and 2 of its "Method", after the energy relation of
// Habets, Gannot and Cohen 2009), shared with package joint, which asks the same question per
// third octave. No function returns an impulse response.
package eventfit

import (
	"math"
	"slices"
)

const (
	// ln10e6 is the natural logarithm of the energy ratio of 60 dB.
	ln10e6 = 6 * math.Ln10

	// eventFrameSeconds is the length of the frames whose energy the event
	// model follows, rounded to samples (FrameTime). A frame has to resolve the drop when a source stops
	// against the reverberation; at 10 ms the energy of an octave band of
	// 700 Hz still averages seven independent values.
	eventFrameSeconds = 0.01
	// eventMaxFrames is the largest number of frames of one event that is
	// read: after 0.8 s a decay of 3 s has fallen by 16 dB, and most events
	// end sooner at the next onset.
	eventMaxFrames = 80
	// eventMinFrames is the smallest number of frames of an event.
	eventMinFrames = 8

	// eventGapSeconds is the gap before the reverberation that the event
	// model assumes. The gap of the room is not known when the DRR is fitted
	// (see RoomEstimate.Gap); 4 ms lies in the middle of the 1.4 to 8 ms of
	// ordinary rooms, and at a T60 of 0.5 s an error of 4 ms is one of
	// 0.5 dB in the reverberant energy.
	eventGapSeconds = 0.004

	// eventModelError is the scatter of ln energy, beyond that of a noise in
	// a band, that the model is allowed: 0.25, about 1 dB.
	eventModelError = 0.25
	// eventClip and eventOnsetClip are the square roots of the largest cost
	// of one frame, so that a frame the model does not explain (a
	// reflection, a second source) does not decide an event. The first three
	// frames hold the direct sound of a click and are bounded less.
	eventClip      = 3.0
	eventOnsetClip = 8.0
	// eventOnsetFrames is the number of those first frames.
	eventOnsetFrames = 3

	// heldPenalty is the cost of a source that is held longer than one frame
	// and shapePenalty that of each further property (a decay while it is
	// held, a release), so that a click followed by reverberation is not
	// explained by a source that fades: about the cost ln N of a parameter
	// in the Bayesian information criterion, N up to 80 frames.
	heldPenalty  = 5.0
	shapePenalty = 1.0

	// eventRise is the factor by which an onset must raise the energy of a
	// band for the event to count there, and eventAboveFloor how far its peak
	// must lie above the noise floor.
	eventRise       = 1.3
	eventAboveFloor = 30.0
	// eventEndFloor ends an event where its energy comes within this factor
	// of the noise floor.
	eventEndFloor = 2.0

	// curveClip bounds the cost by which one event can speak against a
	// ratio.
	curveClip = 25.0
	// curveTemper scales the summed cost of the events before it is read as
	// a likelihood: the frames of an event and the events of one response
	// are not independent.
	curveTemper = 0.3

	// RatioLow, RatioStep and RatioCount are the grid of the ratio of direct over reverberant energy in dB.
	RatioLow   = -20.0
	RatioStep  = 2.0
	RatioCount = 23
)

// FrameSamples returns the length of a frame of the event model in samples.
func FrameSamples(fs float64) int { return max(1, int(math.Round(eventFrameSeconds*fs))) }

// FrameTime returns the length of that frame in seconds.
func FrameTime(fs float64) float64 { return float64(FrameSamples(fs)) / fs }

// Curve is a cost, minus twice a log likelihood up to a constant, over the
// grid of the ratio of direct over reverberant energy.
type Curve [RatioCount]float64

// RatioAt returns grid value i in dB.
func RatioAt(i int) float64 { return RatioLow + RatioStep*float64(i) }

// At returns the cost at the ratio d in dB by linear interpolation, held
// outside the grid.
func (c *Curve) At(d float64) float64 {
	u := (d - RatioLow) / RatioStep

	switch {
	case u <= 0:
		return c[0]
	case u >= RatioCount-1:
		return c[RatioCount-1]
	}

	i := int(u)
	w := u - float64(i)

	return c[i]*(1-w) + c[i+1]*w
}

// sourceShapes returns the shapes of the source over n frames of dt that an event
// is fitted with, each with its cost: a click of one frame, and sounds that
// start at once, are held for a time (or to the end), fall at a rate from the
// start, and stop at once or with a release. The first frame can be partly
// filled.
func sourceShapes(n int, dt float64) (shapes [][]float64, costs []float64) {
	add := func(held int, decay, release, first, cost float64) {
		s := make([]float64, n)
		level := 1.0

		for i := range s {
			t := dt * float64(i)

			if i < held {
				s[i] = math.Exp(-decay * t)
				level = s[i]
			} else {
				s[i] = level * math.Exp(-release*dt*float64(i-held+1))
			}
		}

		s[0] *= first
		shapes = append(shapes, s)
		costs = append(costs, cost)
	}

	// Rates of the energy in 1/s: 8 and 25 are decays of 60 dB in 1.7 and
	// 0.55 s, 60 and 30 releases of 0.23 and 0.46 s, abrupt none at all.
	const abrupt = 1e9

	releases := []float64{abrupt, 60, 30}

	for r, release := range releases {
		add(1, 0, release, 1, shapePenalty*float64(min(r, 1)))
	}

	for _, held := range []int{2, 3, 5, 7, 9, 12, 15, 18, 21, 24, 28, 33, 40, 55, n} {
		if held > n {
			continue
		}

		for d, decay := range []float64{0, 8, 25} {
			if held == 2 && d > 0 {
				continue
			}

			for r, release := range releases {
				if held == n && r > 0 {
					continue
				}

				cost := heldPenalty + shapePenalty*float64(min(d, 1)+min(r, 1))
				for _, first := range []float64{1, 0.4} {
					add(held, decay, release, first, cost)
				}
			}
		}
	}

	return shapes, costs
}

// eventBins returns the limits of the bins in which n frames of an event are
// compared with the model: single frames at first, and from the seventh on
// bins that grow, since a decay needs no more detail and a longer mean
// scatters less.
func eventBins(n int) []int {
	const single, growth = 6, 1.1

	limits := []int{0}
	width := 1.0

	for at := 0; at < n; {
		if at >= single {
			width *= growth
		}

		at = min(n, at+int(width))
		limits = append(limits, at)
	}

	return limits
}

// Kernel describes the reverberation of a unit of source energy with the
// energy 1, exponential with the rate beta from the gap on, as it falls into
// frames of dt: the share same into the frame of the source (which arrives
// evenly over its frame), next into the one after it, and from there on
// the factor decay per frame.
type Kernel struct {
	dt                float64
	same, next, decay float64
}

func NewKernel(beta, dt float64) Kernel {
	const steps = 32

	k := Kernel{dt: dt, decay: math.Exp(-beta * dt)}
	step := dt / steps

	for i := range steps {
		if t := (float64(i) + 0.5) * step; t > eventGapSeconds {
			k.same += beta * math.Exp(-beta*(t-eventGapSeconds)) * step * (1 - t/dt)
		}
	}

	k.next = (1 - k.same) * (1 - k.decay)

	return k
}

// Apply writes the reverberation of the source s to out.
func (k Kernel) Apply(out, s []float64) {
	state := 0.0

	for i := range out {
		if i > 0 {
			state = state*k.decay + k.next*s[i-1]
		}

		out[i] = state + k.same*s[i]
	}
}

// Curves fits the event model to the frame energies p of one band with
// the noise power floor (NoiseFloor) and returns one cost curve per event that
// the band holds. onsets are the
// onsets in frames, t60 the reverberation time of the band in seconds, width
// its bandwidth in Hz and dt the length of a frame in seconds.
//
// Between two onsets the energy is modelled as
//
//	P[i] = N + E·a^i + A·(S[i] + (S*ρ)[i]/D)
//
// with the noise floor N, the energy E left from before the event, which
// falls by a per frame, the source S (sourceShapes), the reverberation ρ of a
// unit of source energy (Kernel) and the ratio D of direct over
// reverberant energy. For every D of the grid the curve holds the least cost
// over the shapes S and the level A. Each bin counts by its variance and by
// the energy it holds, relative to the loudest, because the ratio is one of
// energies.
func Curves(p []float64, floor float64, onsets []int, t60, width, dt float64) []Curve {
	beta := ln10e6 / t60
	kernel := NewKernel(beta, dt)

	// Events of one length share the binned shapes.
	sets := map[int]*shapeSet{}

	var out []Curve

	for e, onset := range onsets {
		end := len(p)
		if e+1 < len(onsets) {
			end = min(end, onsets[e+1]-1)
		}

		start, ok := Start(p, onset)
		if !ok {
			continue
		}

		n := min(end-start, eventMaxFrames)
		if n < eventMinFrames {
			continue
		}

		left := math.Max(0, p[start-1]-floor)

		peak := 0.0
		for _, v := range p[start : start+min(n, 10)] {
			peak = math.Max(peak, v)
		}

		if peak < eventRise*(left+floor) || peak < eventAboveFloor*floor {
			continue
		}

		for i := 5; i < n; i++ {
			if p[start+i] < eventEndFloor*floor {
				n = max(i, eventMinFrames)

				break
			}
		}

		if sets[n] == nil {
			sets[n] = newShapeSet(n, kernel)
		}

		f := newEventFit(p[start:start+n], left, floor, width, kernel)
		out = append(out, f.run(sets[n]))
	}

	return out
}

// Start returns the frame in which the event at the detected onset
// starts in this band: the largest rise over two frames within three frames
// of it.
func Start(p []float64, onset int) (int, bool) {
	best, at := 0.0, -1

	for m := max(2, onset-3); m <= onset+3 && m < len(p); m++ {
		if rise := p[m] - p[m-2]; rise > best {
			best, at = rise, m-1
		}
	}

	if at < 1 {
		return 0, false
	}

	if p[at]-p[at-1] < 0.2*best {
		at++
	}

	return at, true
}

// eventFit is the fit of one event.
type eventFit struct {
	base []float64
	// ratio is base over the observed energy and inv one over that energy,
	// per bin.
	ratio, inv    []float64
	weight, limit []float64
}

func newEventFit(y []float64, left, floor, width float64, kernel Kernel) *eventFit {
	f := &eventFit{}
	limits := eventBins(len(y))
	bins := len(limits) - 1
	observed := make([]float64, bins)
	f.base = make([]float64, bins)
	loudest := 0.0

	for j := range observed {
		for i := limits[j]; i < limits[j+1]; i++ {
			left *= kernel.decay
			// Digital silence has no logarithm; 200 dB below the peak of the
			// recording keeps it finite.
			observed[j] += y[i] + 1e-20
			f.base[j] += left + floor
		}

		loudest = math.Max(loudest, observed[j])
	}

	for j, v := range observed {
		length := float64(limits[j+1] - limits[j])
		// The floor is known to about 70 %: it reads low, and noise
		// fluctuates.
		noise := 0.7 * floor * length / v
		variance := eventModelError*eventModelError + 1/(width*kernel.dt*length) + noise*noise

		limit := eventClip * eventClip
		if j < eventOnsetFrames {
			limit = eventOnsetClip * eventOnsetClip
		}

		f.weight = append(f.weight, v/loudest/variance)
		f.limit = append(f.limit, limit)
		f.ratio = append(f.ratio, f.base[j]/v)
		f.inv = append(f.inv, 1/v)
	}

	return f
}

// shapeSet holds the source shapes of events of one length, summed over the
// bins of the comparison: the direct energy, the reverberation of a unit
// ratio, and the cost of each shape.
type shapeSet struct {
	direct, reverberant [][]float64
	costs               []float64
}

func newShapeSet(frames int, kernel Kernel) *shapeSet {
	limits := eventBins(frames)
	tail := make([]float64, frames)
	shapes, costs := sourceShapes(frames, kernel.dt)
	set := &shapeSet{costs: costs}

	binned := func(s []float64) []float64 {
		out := make([]float64, len(limits)-1)
		for j := range out {
			for _, v := range s[limits[j]:limits[j+1]] {
				out[j] += v
			}
		}

		return out
	}

	for _, shape := range shapes {
		kernel.Apply(tail, shape)
		set.direct = append(set.direct, binned(shape))
		set.reverberant = append(set.reverberant, binned(tail))
	}

	return set
}

// logRatio returns ln x. Near 1 it uses the series of the inverse hyperbolic
// tangent, which is within 2e-5 there and takes a third of the time: the fit
// spends most of its time here.
func logRatio(x float64) float64 {
	if x < 0.5 || x > 2 {
		return math.Log(x)
	}

	t := (x - 1) / (x + 1)
	q := t * t

	return 2 * t * (1 + q*(1.0/3+q*(1.0/5+q*(1.0/7))))
}

// run returns the least cost over the source shapes for every ratio.
func (f *eventFit) run(set *shapeSet) Curve {
	// Larger than any cost the bounded deviations can reach.
	const none = 1e6

	var best Curve
	for g := range best {
		best[g] = none
	}

	var ratios [RatioCount]float64
	for g := range ratios {
		ratios[g] = math.Pow(10, -RatioAt(g)/10)
	}

	for s, start := range set.costs {
		direct, reverberant := set.direct[s], set.reverberant[s]

		for g, r := range ratios {
			// The level by weighted least squares of the energy relative
			// to the observed one.
			num, den := 0.0, 0.0

			for j, w := range f.weight {
				v := (direct[j] + r*reverberant[j]) * f.inv[j]
				num += w * v * (1 - f.ratio[j])
				den += w * v * v
			}

			if !(num > 0) {
				continue
			}

			level := num / den
			cost := start

			for j, w := range f.weight {
				z := logRatio((f.base[j] + level*(direct[j]+r*reverberant[j])) * f.inv[j])

				cost += math.Min(w*z*z, f.limit[j])
				if cost >= best[g] {
					break
				}
			}

			best[g] = math.Min(best[g], cost)
		}
	}

	return best
}

// Sum adds the curves of the events of one band, each relative to its
// least value and limited to curveClip, scales the sum by curveTemper and
// averages the likelihood over the candidates.
func Sum(candidates [][]Curve) Curve {
	sums := make([]Curve, len(candidates))

	for e := range candidates[0] {
		least := math.Inf(1)

		for _, events := range candidates {
			least = math.Min(least, slices.Min(events[e][:]))
		}

		for c, events := range candidates {
			for g, v := range events[e] {
				sums[c][g] += curveTemper * math.Min(v-least, curveClip)
			}
		}
	}

	least := math.Inf(1)
	for _, s := range sums {
		least = math.Min(least, slices.Min(s[:]))
	}

	var out Curve

	for g := range out {
		likelihood := 0.0
		for _, s := range sums {
			likelihood += math.Exp(-(s[g] - least) / 2)
		}

		out[g] = -2 * math.Log(likelihood/float64(len(sums))+1e-300)
	}

	return out
}
