package informed

import (
	"errors"
	"math"
	"math/cmplx"
	"slices"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-dsp/dsp/resample"
)

// This file finds the drift between the clocks of the two files and brings the dry signal to the
// clock of the recording. A drift is a number here, 1e-4 for 100 ppm, and positive if the dry
// signal takes longer in the recording than in its file. The development set of bench chose the
// constants.

const (
	// maxDrift is the largest drift that is looked for and corrected.
	maxDrift = 300e-6

	// The rough search compares blocks of blockSeconds of the recording. A short recording is cut
	// into minBlocks shorter ones, unless they fall below minBlockSeconds, and of a long one
	// maxBlocks are taken, spread evenly.
	blockSeconds, minBlockSeconds = 0.5, 0.1
	minBlocks, maxBlocks          = 12, 256
	// aroundSeconds is how far around the place of the response, besides what a drift moves it, the
	// blocks are compared.
	aroundSeconds = 0.01
	// searchStep is the step of the rough search in samples from start to end of the recording, and
	// delayDensity the number of points per sample of the functions that it reads.
	searchStep, delayDensity = 0.25, 4
	// roughRounds is the largest number of passes of the rough search. It ends with a pass that
	// finds less than roughSamples from start to end.
	roughRounds, roughSamples = 4, 1.0
	// minCoherence is the least coherence of many blocks at which a drift is believed. For n blocks
	// it is higher by the factor 1+fewBlocks/n.
	minCoherence, fewBlocks = 0.07, 9.0
	// minProminence is how far the best drift has to stand out from the others to be believed
	// whatever the coherence is, as a multiple of their spread. Long notes in a reverberant room
	// have a coherence below minCoherence, but stand out by 11 and more, and a dry signal that does not
	// belong to the recording by 6 at most.
	minProminence = 8.0
	// driftingTrust is the share of either that does before a pass whose drift is still to be taken out.
	driftingTrust = 0.25

	// fineRounds is the largest number of steps of the fine search. It ends with a step of less
	// than fineSamples from start to end, or without a drift: with a dry signal that does not
	// belong to the recording the steps mostly go on.
	fineRounds, fineSamples = 8, 0.01
	// maxRatio is the largest ratio of two steps from which the place where they end is foretold.
	maxRatio = 0.9
	// segments is the number of parts of the recording that the standard error is taken from, and
	// minDeviations the least drift over its standard error that is corrected. The first step can
	// be much too short, and the search goes on from maybeDeviations on.
	segments, minDeviations, maybeDeviations = 32, 5.0, 2.5

	// unitDrift is the middle of the range of the denominators of stretch.
	unitDrift = 5000
	// draftTaps and finalTaps are the lengths in samples of the filters of stretch during the
	// search and for the result, and stretchBeta is the parameter of their Kaiser window. Long
	// filters matter for what the dry signal holds right below half the sample rate: on clicks the
	// long one gains 8 dB over one half as long.
	draftTaps, finalTaps, stretchBeta = 32, 256, 6
)

// draftShares are the constants of the Wiener filters that the fine search chooses from after a
// rough drift.
func draftShares() []float64 { return []float64{1e-1, 1e-3, 1e-5} }

// smear returns how many samples the largest drift moves the delay over a number of samples.
func smear(samples int) int { return int(math.Ceil(maxDrift * float64(samples))) }

// synchronise looks for a drift and sets res.Drift. It returns the dry signal at the clock of the
// recording and its arrivals. If no drift is found they are those given, and starts then holds the
// constants that the robust solver starts from, if the search came to know them. loud is that of
// align.
func (res *Result) synchronise(y [][]float64, dry []float64, arrivals []arrival, loud [][]int, opts Options) ([]float64, []arrival, []curve, error) {
	rough := math.NaN()

	// At a wrong place the signals do not agree.
	for _, lags := range loud {
		var err error

		rough, err = res.roughDrift(y, dry, lags)
		if err != nil {
			return nil, nil, nil, err
		}

		if !math.IsNaN(rough) {
			break
		}
	}

	if math.IsNaN(rough) {
		return dry, arrivals, nil, nil
	}

	var (
		s, moved = dry, arrivals
		at       placement
		err      error
	)

	if rough == 0 {
		at, err = res.place(y, len(dry), arrivals, opts)
	} else {
		s, moved, at, err = res.convertAndPlace(y, dry, rough, draftTaps, opts)
	}

	var (
		drift  float64
		starts []curve
	)

	if err == nil {
		drift, starts, err = res.fineDrift(at.window(y), dry, s, rough, at, opts)
	}

	if err == nil && drift != 0 {
		// The fine search moves sample 0 of the dry signal too, and far from the recording by much.
		s, moved, _, err = res.convertAndPlace(y, dry, drift, finalTaps, opts)
	}

	switch {
	case errors.Is(err, ErrNoResponse):
		// Whether there is one without a drift is for the caller to find out.
		return dry, arrivals, nil, nil
	case err != nil:
		return nil, nil, nil, err
	case drift == 0:
		return dry, arrivals, starts, nil
	}

	res.Drift = 1e6 * drift

	return s, moved, nil, nil
}

// convertAndPlace returns the dry signal with a drift, its arrivals and its place.
func (res *Result) convertAndPlace(y [][]float64, dry []float64, drift float64, taps int, opts Options) ([]float64, []arrival, placement, error) {
	s, err := stretch(dry, drift, taps)
	if err != nil {
		return nil, nil, placement{}, err
	}

	arrivals, _, err := align(y, s, res.Band, res.SampleRate, opts.maxOffset(res.SampleRate))
	if err != nil {
		return nil, nil, placement{}, err
	}

	at, err := res.place(y, len(s), arrivals, opts)

	return s, arrivals, at, err
}

// stretch returns x as a clock that runs faster by drift records it: sample n is x at n/(1+drift),
// and it is as much longer. Two conversions, by (c+1)/c and d/(d+1) or the other way round with c
// and d of some thousand, come within 1e-9 of any ratio but those nearer to 1 than 3e-8, for which
// they come within 2e-8. One alone would need a filter of 1/drift phases, and for 1 ppm some
// gigabytes.
func stretch(x []float64, drift float64, taps int) ([]float64, error) {
	// A negative drift is undone by size.
	size := drift
	if drift < 0 {
		size = -drift / (1 + drift)
	}

	c, d, least := 0, 0, math.Inf(1)

	for i := unitDrift * 4 / 5; i <= unitDrift*6/5; i++ {
		// (1+1/c)/(1+1/i) is 1+size for 1/c = size + (1+size)/i.
		inverse := size + (1+size)/float64(i)
		whole := math.Round(1 / inverse)

		if off := math.Abs(1/whole - inverse); off < least {
			c, d, least = int(whole), i, off
		}
	}

	ratios := [2][2]int{{c + 1, c}, {d, d + 1}}
	if drift < 0 {
		ratios = [2][2]int{{c, c + 1}, {d + 1, d}}
	}

	for _, r := range ratios {
		var err error

		x, err = convert(x, r[0], r[1], taps)
		if err != nil {
			return nil, err
		}
	}

	return x, nil
}

// convert returns x at up/down times its sample rate, where the two differ by 1, with sample 0 at
// its place.
func convert(x []float64, up, down, taps int) ([]float64, error) {
	r, err := resample.NewRational(up, down,
		resample.WithTapsPerPhase(taps), resample.WithCutoffScale(1), resample.WithKaiserBeta(stretchBeta))
	if err != nil {
		return nil, err
	}

	// The delay of the filter is taps/2 samples of x, less 1/(2·up), and that is no whole number of
	// samples of the output. With so many zeros before it, sample 0 comes out as sample up.
	zeros := down - taps/2
	in := make([]float64, zeros+len(x)+taps)
	copy(in[zeros:], x)

	out := make([]float64, r.PredictOutputLen(len(in)))

	_, err = r.ProcessInto(out, in)
	if err != nil {
		return nil, err
	}

	return out[up:][:int(math.Round(float64(len(x))*float64(up)/float64(down)))], nil
}

// roughDrift returns the drift to within about a sample from start to end of the recording, 0 if
// there is less than roughSamples of it, and NaN if the signals do not agree well enough to tell.
// lags holds about the delay of the response in every channel.
func (res *Result) roughDrift(y [][]float64, dry []float64, lags []int) (float64, error) {
	s, drift := dry, 0.0
	lags = slices.Clone(lags)

	for range roughRounds {
		b, err := newBlocks(y, s, lags, res.Band, res.SampleRate)
		if err != nil {
			return 0, err
		}

		if b == nil {
			break
		}

		step, trust, err := b.search()
		if err != nil {
			return 0, err
		}

		last := math.Abs(step)*float64(b.end-b.start) < roughSamples

		// A drift within the blocks costs them trust, so less will do until it is taken out.
		if !(trust >= 1 || !last && trust >= driftingTrust) {
			break
		}

		if last && drift == 0 {
			return 0, nil
		}

		drift = (1+drift)*(1+step) - 1
		if last {
			return drift, nil
		}

		// What was found is the delay in the middle of the recording. A conversion leaves sample 0
		// of the dry signal alone and moves the others.
		for c, lag := range lags {
			lags[c] -= int(math.Round(step * (float64(b.start+b.end)/2 - float64(lag))))
		}

		s, err = stretch(dry, drift, draftTaps)
		if err != nil {
			return 0, err
		}
	}

	return math.NaN(), nil
}

// blocks is the rough search for a drift, after the correlation maximisation of Wang and Doclo
// (2016): the cross-correlations of the two signals in blocks of the recording are brought together
// by a delay that grows with the time, and the drift is the growth at which they agree best.
type blocks struct {
	y          [][]float64
	s          []float64
	lags       []int
	sampleRate int
	// start and end bound the part of the recording that is compared, in count blocks of size
	// samples.
	start, end, count, size int
	// around is the largest distance from the lag in the cross-correlations.
	around int

	// long is the transform of a block and short that of its cross-correlation.
	long, short *transform
	mask        []float64
	dry, wet    []complex128
}

// newBlocks returns nil if the two signals have too little in common.
func newBlocks(y [][]float64, s []float64, lags []int, band metrics.Band, sampleRate int) (*blocks, error) {
	fs := float64(sampleRate)
	b := &blocks{y: y, s: s, lags: lags, sampleRate: sampleRate, start: len(y[0])}

	for _, lag := range lags {
		b.start = min(b.start, max(0, lag))
		b.end = max(b.end, min(len(y[0]), lag+len(s)+int(blockSeconds*fs)))
	}

	samples := b.end - b.start

	b.size = min(int(blockSeconds*fs), samples/minBlocks)
	if b.size < int(minBlockSeconds*fs) {
		return nil, nil //nolint:nilnil // nothing to compare is no error
	}

	b.count = min(maxBlocks, samples/b.size)

	// The place is known to within the smear of its peak, and the drift moves it by as much again.
	most := smear(samples)
	b.around = 2*most + int(aroundSeconds*fs)

	var err error

	b.long, err = newTransform(b.size + 2*b.around)
	if err != nil {
		return nil, err
	}

	// With this length a delay between two blocks is not taken for another one.
	b.short, err = newTransform(2*b.around + most + 2)
	if err != nil {
		return nil, err
	}

	b.dry, b.wet = b.long.bins(), b.long.bins()
	b.mask = excited(band, len(b.dry), sampleRate)

	return b, b.weigh()
}

// bounds returns the samples of the recording that block k holds.
func (b *blocks) bounds(k int) (from, to int) {
	from = b.start + int(float64(k)*b.hop())

	return from, min(b.end, from+b.size)
}

// hop is the distance between two blocks in samples.
func (b *blocks) hop() float64 { return float64(b.end-b.start) / float64(b.count) }

// readDry writes the spectrum of what sounds in block k with a delay within around samples of lag
// to b.dry.
func (b *blocks) readDry(k, lag int) error {
	from, to := b.bounds(k)
	first := from - lag - b.around
	lo := min(max(first, 0), len(b.s))
	hi := min(max(to-lag+b.around, lo), len(b.s))

	if lo == hi {
		clear(b.dry)

		return nil
	}

	return b.long.spectrum(b.dry, b.s[lo:hi], lo-first)
}

// weigh divides b.mask by the magnitude that the dry signal has around a frequency, as a mean over
// the blocks.
func (b *blocks) weigh() error {
	level := make([]complex128, len(b.dry))

	for k := range b.count {
		err := b.readDry(k, b.lags[0])
		if err != nil {
			return err
		}

		for i, v := range b.dry {
			level[i] += complex(power(v)/float64(b.count), 0)
		}
	}

	for i, v := range level {
		level[i] = complex(math.Sqrt(real(v)), 0)
	}

	for i, v := range neighbourhood(level, b.sampleRate) {
		if v > 0 {
			b.mask[i] /= math.Sqrt(v)
		} else {
			b.mask[i] = 0
		}
	}

	return nil
}

// spectra returns the spectrum of the cross-correlation between the signals in every block of
// channel c, and the largest sum that the products of all pairs of them can have. The recording
// counts by its phase, smoothed over the frequency, so that a loud sound of something else does not
// count for more than its block.
func (b *blocks) spectra(c int) ([][]complex128, float64, error) {
	out := make([][]complex128, b.count)
	sum, squares := 0.0, 0.0
	width := 2*b.around + 1

	for k := range out {
		err := b.readDry(k, b.lags[c])
		if err != nil {
			return nil, 0, err
		}

		from, to := b.bounds(k)

		err = b.long.spectrum(b.wet, b.y[c][from:to], b.around)
		if err != nil {
			return nil, 0, err
		}

		for i, v := range neighbourhood(b.wet, b.sampleRate) {
			if v > 0 {
				b.wet[i] = times(timesConj(b.wet[i], b.dry[i]), b.mask[i]/math.Sqrt(v))
			} else {
				b.wet[i] = 0
			}
		}

		x, err := b.long.signal(b.wet)
		if err != nil {
			return nil, 0, err
		}

		clear(b.short.buf)

		for i := range width {
			window := math.Sin(math.Pi * (float64(i) + 0.5) / float64(width))
			b.short.buf[i] = window * x[(i-b.around+len(x))%len(x)]
		}

		out[k] = b.short.bins()

		err = b.short.Forward(out[k], b.short.buf)
		if err != nil {
			return nil, 0, err
		}

		own := 0.0
		for _, v := range out[k] {
			own += power(v)
		}

		sum += math.Sqrt(own)
		squares += own
	}

	return out, (sum*sum - squares) / 2, nil
}

// search returns the drift at which the blocks agree best, and how far it can be trusted: from 1 on
// it is believed. That is the larger one of two measures, each over the least that is asked of it.
// The coherence is the sum of the products of all pairs of cross-correlations, moved together,
// over the largest one that is possible: 1 for a response without noise and about 0 for signals
// that have nothing to do with each other. The other one is the prominence of the drift.
func (b *blocks) search() (drift, trust float64, err error) {
	dense, err := newTransform(delayDensity * b.short.Len())
	if err != nil {
		return 0, 0, err
	}

	density := float64(dense.Len()) / float64(b.short.Len())
	unit := searchStep / float64(b.end-b.start)
	steps := int(math.Ceil(maxDrift / unit))
	score, pairs := make([]float64, 2*steps+1), dense.bins()
	largest := 0.0

	for c := range b.y {
		spectra, most, err := b.spectra(c)
		if err != nil {
			return 0, 0, err
		}

		largest += most

		for apart := 1; apart < b.count; apart++ {
			clear(pairs)

			for k, x := range spectra[apart:] {
				for i, v := range x {
					pairs[i] += timesConj(v, spectra[k][i])
				}
			}

			// Half the sample rate has no mirror in the longer transform.
			pairs[b.short.SpectrumLen()-1] = 0

			r, err := dense.signal(pairs)
			if err != nil {
				return 0, 0, err
			}

			for i := range score {
				at := float64(i-steps) * unit * float64(apart) * b.hop() * density
				whole := math.Floor(at)
				j := (int(whole) + len(r)) % len(r)
				score[i] += r[j] + (at-whole)*(r[(j+1)%len(r)]-r[j])
			}
		}
	}

	best := 0
	for i, v := range score {
		if v > score[best] {
			best = i
		}
	}

	if !(largest > 0) {
		return 0, 0, nil
	}

	place := float64(best - steps)

	if best > 0 && best < len(score)-1 {
		// The top of the parabola through three points.
		if bend := score[best-1] + score[best+1] - 2*score[best]; bend < 0 {
			place += (score[best-1] - score[best+1]) / (2 * bend)
		}
	}

	// A bin and its mirror are one term of largest and two of the sum that signal divides by its
	// length.
	coherence := score[best] * float64(dense.Len()) / (2 * largest)
	least := minCoherence * (1 + fewBlocks/float64(b.count))

	return place * unit, max(coherence/least, prominence(score)/minProminence), nil
}

// prominence returns how far the largest score lies above the median of all, over half the
// distance between the scores that 16 and 84 % of them lie below: for a normal distribution in
// standard deviations. It is 0 if the scores do not differ.
func prominence(score []float64) float64 {
	sorted := slices.Sorted(slices.Values(score))
	at := func(share float64) float64 { return sorted[int(share*float64(len(sorted)-1))] }

	spread := (at(0.84) - at(0.16)) / 2
	if !(spread > 0) {
		return 0
	}

	return (at(1) - at(0.5)) / spread
}

// fineDrift improves a rough drift with which dry is s. Every round fits a response and takes a
// Gauss-Newton step for the drift. y is the window of the recording at the given place. It
// returns 0 for a drift that does not stand out of its uncertainty or lies outside of the range,
// and the constants of the first fit if that was made with dry itself.
func (res *Result) fineDrift(y [][]float64, dry, s []float64, drift float64, at placement, opts Options) (float64, []curve, error) {
	var (
		samples         = float64(len(y[0]))
		rough           = drift
		shares, starts  = startShares(), make([]curve, len(y))
		known           []curve // starts, if they are those of dry
		before, stepped float64 // the drift and the step of the round before
	)

	if rough != 0 {
		shares = draftShares()
	}

	for round := range fineRounds {
		p, err := newProblem(s, at.offset-at.from, at.lead, at.length, len(y[0]), res.SampleRate)
		if err != nil {
			return 0, nil, err
		}

		responses := make([][]float64, len(y))

		for c, x := range y {
			switch {
			case round > 0:
			case opts.Solver == SolverWiener:
				starts[c] = curve{opts.WienerShare, opts.WienerShare}
			default:
				starts[c], err = p.start(x, shares)
				if err != nil {
					return 0, nil, err
				}
			}

			f, err := p.wiener(x, starts[c])
			if err != nil {
				return 0, nil, err
			}

			responses[c] = f.h
		}

		step, deviation, err := p.driftStep(y, responses, res.Band, opts.Limit)
		if err != nil {
			return 0, nil, err
		}

		if rough == 0 {
			known = starts
		}

		if drift == 0 && !(math.Abs(step) > maybeDeviations*deviation) {
			return 0, known, nil
		}

		// The response has taken a part of the drift, so that a step is too short, and its error as
		// well. Two of them tell where they end.
		gain := 1.0
		if round > 0 && step/stepped < maxRatio {
			gain = (drift - before) / (stepped - step)
		}

		before, stepped = drift, step
		drift += gain * step

		// Steps that go on and on can go anywhere.
		if !(math.Abs(drift) <= 2*maxDrift) {
			return 0, known, nil
		}

		if math.Abs(gain*step)*samples < fineSamples {
			if !(math.Abs(drift) > minDeviations*math.Abs(gain)*deviation) || math.Abs(drift) > maxDrift {
				drift = 0
			}

			return drift, known, nil
		}

		s, err = stretch(dry, drift, draftTaps)
		if err != nil {
			return 0, nil, err
		}
	}

	return 0, known, nil
}

// moments are sums over the frames of a segment at a frequency, each frame by its weight: of the
// residual r, the prediction p, and the derivative d of the prediction by the drift.
type moments struct {
	rd, rp, dp complex128
	pp, dd     float64
}

// driftStep returns the change of the drift that lowers the loss of the residual of the responses
// the most, and its standard error.
//
// It is one Gauss-Newton step for the drift and, at every bin of the frames, a complex factor on
// the prediction: a change of the response can move the prediction as a whole, and only what
// changes along the recording tells a drift. Every bin of a frame counts by the level that is
// expected of its residual and by the limit, as in robust. The standard error is that of the sum
// over the segments, whatever the residual is made of.
func (p *problem) driftStep(y, responses [][]float64, band metrics.Band, limit float64) (step, deviation float64, err error) {
	// The sums of r·conj(d) and |d|² over the segments, without what the factors explain.
	var above, below [segments]float64

	mask := excited(band, len(p.frames.bins), p.sampleRate)

	for c, x := range y {
		sums, err := p.moments(x, responses[c], mask, limit)
		if err != nil {
			return 0, 0, err
		}

		for k := range mask {
			var all moments

			for _, part := range sums {
				all.rp += part[k].rp
				all.dp += part[k].dp
				all.pp += part[k].pp
			}

			if all.pp == 0 {
				continue
			}

			a, b := times(all.rp, 1/all.pp), times(all.dp, 1/all.pp)

			// (r − a·p)·conj(d − b·p) and |d − b·p|²
			for g, part := range sums {
				m := part[k]
				above[g] += real(m.rd - cmplx.Conj(b)*m.rp - a*cmplx.Conj(m.dp) + times(timesConj(a, b), m.pp))
				below[g] += m.dd - 2*real(cmplx.Conj(b)*m.dp) + power(b)*m.pp
			}
		}
	}

	num, den := 0.0, 0.0
	for g := range segments {
		num, den = num+above[g], den+below[g]
	}

	if !(den > 0) {
		return 0, math.Inf(1), nil
	}

	step = num / den

	for g := range segments {
		e := above[g] - step*below[g]
		deviation += e * e
	}

	return step, math.Sqrt(deviation) / den, nil
}

// moments returns the sums of a channel y of the recording per segment and bin.
func (p *problem) moments(y, h, mask []float64, limit float64) ([][]moments, error) {
	rest, played, err := p.residual(y, h, nil)
	if err != nil {
		return nil, err
	}

	slope, err := p.slope(h)
	if err != nil {
		return nil, err
	}

	f := p.frames

	l, _, err := f.readLevels(rest, played)
	if err != nil {
		return nil, err
	}

	least := minNoise * energy(y) / float64(len(y))
	slope = f.whole(slope)
	count, frame := len(slope)/f.Hop()+1, 0
	prediction, change := make([]complex128, len(f.bins)), make([]complex128, len(f.bins))
	sums := make([][]moments, segments)

	for g := range sums {
		sums[g] = make([]moments, len(f.bins))
	}

	played = f.whole(played)

	err = f.both(rest, played, 0, func(level []float64) error {
		part := sums[frame*segments/count]

		err := f.FrameInto(prediction, played, frame)
		if err != nil {
			return err
		}

		err = f.FrameInto(change, slope, frame)
		if err != nil {
			return err
		}

		frame++

		for k, r := range f.bins {
			if mask[k] == 0 {
				continue
			}

			expected := (l.noise[k] + least + l.share[k]*level[k]) * f.unit()
			weight := mask[k] / expected

			if is := power(r); is > limit*limit*expected {
				weight *= limit * math.Sqrt(expected/is)
			}

			d, q, m := change[k], prediction[k], &part[k]
			m.rd += times(timesConj(r, d), weight)
			m.rp += times(timesConj(r, q), weight)
			m.dp += times(timesConj(d, q), weight)
			m.pp += weight * power(q)
			m.dd += weight * power(d)
		}

		return nil
	})

	return sums, err
}

// slope returns the derivative by the drift of the dry signal through h, as the recording would
// hold it: −n times the derivative by the time at sample n. What is left out is a filter of the dry
// signal, and that is for a change of h to explain.
func (p *problem) slope(h []float64) ([]float64, error) {
	err := p.long.spectrum(p.work, h, 0)
	if err != nil {
		return nil, err
	}

	step := 2 * math.Pi / float64(p.long.Len())

	for k, s := range p.dry {
		v, w := p.work[k]*s, step*float64(k)
		p.work[k] = complex(-w*imag(v), w*real(v))
	}

	// Half the sample rate is real.
	p.work[len(p.work)-1] = 0

	x, err := p.filtered(nil)
	if err != nil {
		return nil, err
	}

	out := make([]float64, len(x))
	for n, v := range x {
		out[n] = -float64(n) * v
	}

	return out, nil
}
