package informed

import (
	"math"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
	"github.com/cwbudde/algo-vecmath"
)

// This file turns a fit into the response that the package returns.

const (
	// directShare is the share of the largest sample that the direct path reaches. In a narrow
	// band a later sample can be larger than it; the ringing of the band before the pulse stays
	// below.
	directShare = 0.5
	// minCoverage is the share of an octave band that the dry signal has to excite for its
	// decay to be measured.
	minCoverage = 0.5
	// maxDecay is the longest T60 that is believed, over the length of the fitted response.
	maxDecay = 3.0
	// spliceMarginDB is the decay between the splice and the point at which the decay meets
	// the noise, and levelRangeDB the decay before the splice over which the levels of the two
	// parts are matched.
	spliceMarginDB, levelRangeDB = 5.0, 15.0
	// fadeShare is the length of the crossfade over the T60.
	fadeShare = 0.05
	// tailDRR is the ratio at which a tail is synthesised. Its bands get their levels later.
	tailDRR = 10.0
	// ringSeconds is the room for the ringing of the band filters.
	ringSeconds = 0.1
)

// response is one channel on its way to the result.
type response struct {
	sampleRate int
	// h is the fitted response in the excited band, and share the part of the true response
	// that it holds per frequency.
	h     []float64
	share curve
	// direct is the sample of the direct path and level its value, as if the dry signal excited
	// all frequencies.
	direct int
	level  float64
}

// newResponse limits a fit to the excited band and finds the direct path among its first search
// samples. t is the transform that the bins of mask belong to.
func newResponse(t *transform, f fit, mask []float64, search, sampleRate int) (*response, error) {
	r := &response{sampleRate: sampleRate, share: make(curve, len(mask))}
	bins := t.bins()

	err := t.spectrum(bins, f.h, 0)
	if err != nil {
		return nil, err
	}

	sum := 0.0

	f.known.over(len(mask), func(k int, known float64) {
		m := mask[k]
		bins[k] = times(bins[k], m)
		r.share[k] = m * known

		// A bin with a mirror counts twice.
		sum += 2 * r.share[k]
		if k == 0 || k == len(mask)-1 {
			sum -= r.share[k]
		}
	})

	x, err := t.signal(bins)
	if err != nil {
		return nil, err
	}

	r.h = append(r.h, x[:len(f.h)]...)

	r.direct = firstArrival(r.h[:min(search, len(r.h))])

	// A flat spectrum of the level 1 would have this sample.
	r.level = r.h[r.direct] / (sum / float64(t.Len()))

	return r, nil
}

// firstArrival returns the first peak of x that reaches directShare of its largest magnitude.
func firstArrival(x []float64) int {
	least, i := directShare*vecmath.MaxAbs(x), 0
	for math.Abs(x[i]) < least {
		i++
	}

	for i+1 < len(x) && math.Abs(x[i+1]) > math.Abs(x[i]) {
		i++
	}

	return i
}

// octaveWeights returns the weight of octave band b of the centres at every bin: together they
// are 1 at every frequency. The outer bands reach to 0 Hz and to half the sample rate.
func octaveWeights(centres []float64, b, bins, sampleRate int) []float64 {
	out := make([]float64, bins)
	step := float64(sampleRate) / 2 / float64(bins-1)

	// rise goes from 0 to 1 around the edge between the bands i−1 and i, over a third of an
	// octave.
	rise := func(f float64, i int) float64 {
		switch {
		case i == 0:
			return 1
		case i == len(centres):
			return 0
		}

		x := 3*math.Log2(f/math.Sqrt(centres[i-1]*centres[i])) + 0.5
		s := math.Sin(math.Pi / 2 * math.Min(1, math.Max(0, x)))

		return s * s
	}

	for k := range out {
		f := math.Max(float64(k)*step, step/2)
		out[k] = rise(f, b) - rise(f, b+1)
	}

	return out
}

// decays measures the decay in every octave band that is excited over enough of its width.
// noise is the power per sample that the decays end in.
func (r *response) decays(mask, centres []float64) (decays []Decay, noise []float64, err error) {
	decays, noise = make([]Decay, len(centres)), make([]float64, len(centres))

	m, err := metrics.Measure(r.h, r.direct, r.sampleRate, metrics.Options{})
	if err != nil {
		return nil, nil, err
	}

	// The bands of metrics.Measure and synth.Bands.
	fs, x := float64(r.sampleRate), r.h[r.direct:]
	octaves := bank.Octave(1, fs, bank.WithFrequencyRange(63, 8000))
	analyzer := mir.NewAnalyzer(fs)

	bands, err := analyzer.AnalyzeBands(x, octaves)
	if err != nil {
		return nil, nil, err
	}

	signals := octaves.ProcessBlock(x)
	last := math.NaN() // the T60 of the band below

	for b := range decays {
		d := Decay{CenterFreq: centres[b], Excited: coverage(mask, bands[b].LowCutoff, bands[b].HighCutoff, fs)}
		d.T60, d.Splice, d.Status = math.NaN(), math.NaN(), DecayNotMeasured

		t60, sure := m.Bands[b].T60, true
		if math.IsNaN(t60) && bands[b].DecayErr == nil {
			t60, sure = fittedT60(analyzer, signals[b]), false
		}

		switch {
		case d.Excited < minCoverage:
			d.Status = DecayNotExcited
		case bands[b].DecayErr != nil || math.IsNaN(t60) || t60 > maxDecay*float64(len(r.h))/fs:
		case t60 < metrics.FilterLimitFactor*m.Bands[b].FilterT60:
			d.Status = DecayTooShort
		case !sure && !(math.Abs(math.Log2(t60/last)) <= 1):
			// Without the range of a T20 a fit can go far off. The T60 of a room does not change
			// by more than a factor of 2 from one octave to the next.
		default:
			crossover := float64(bands[b].Decay.PeakIndex)/fs + bands[b].Lundeby.CrossoverTime
			d.T60, d.Status, last = t60, DecayMeasured, t60
			d.Splice = math.Max(crossover-spliceMarginDB/60*t60, synth.DefaultMixingTime)
			noise[b] = bands[b].Lundeby.NoisePower
		}

		decays[b] = d
	}

	return decays, noise, nil
}

// coverage returns the mean of mask, which goes from 0 Hz to half the sample rate fs, between two
// frequencies.
func coverage(mask []float64, lo, hi, fs float64) float64 {
	step := fs / 2 / float64(len(mask)-1)
	first, last := int(math.Ceil(lo/step)), min(int(hi/step), len(mask)-1)
	sum := 0.0

	for _, m := range mask[first : last+1] {
		sum += m
	}

	return sum / float64(last-first+1)
}

// fittedT60 returns the T60 of an exponential decay and a noise fitted to x, NaN if the data do
// not determine it. It gets by with less range than a T20.
func fittedT60(analyzer *mir.Analyzer, x []float64) float64 {
	fit, err := analyzer.FitDecay(x, 1)
	if err != nil || !fit.Terms[0].Resolved {
		return math.NaN()
	}

	return fit.Terms[0].T60
}

// spread fills the gaps in v, which are NaN, from the values around them: linear over the index,
// which is the logarithm of the frequency, and held beyond the outer ones. It reports whether
// there is any value.
func spread(v []float64) bool {
	last := -1

	for i, x := range v {
		if math.IsNaN(x) {
			continue
		}

		for j := last + 1; j < i; j++ {
			v[j] = x
			if last >= 0 {
				v[j] = v[last] + (x-v[last])*float64(j-last)/float64(i-last)
			}
		}

		last = i
	}

	for j := last + 1; last >= 0 && j < len(v); j++ {
		v[j] = v[last]
	}

	return last >= 0
}

// finish returns the response over the level of its direct path, with what the options ask for: the tail below the noise, and the frequencies that the dry signal
// does not excite, continued by a synthetic decay.
func (r *response) finish(mask []float64, opts Options, seed int64) ([]float64, []Decay, error) {
	vecmath.ScaleBlockInPlace(r.h, 1/r.level)

	centres := synth.Bands(r.sampleRate)

	decays, noise, err := r.decays(mask, centres)
	if err != nil {
		return nil, nil, err
	}

	tail, err := r.tail(decays, seed)
	if err != nil {
		return nil, nil, err
	}

	out, err := r.join(tail, decays, noise, centres, opts)

	return out, decays, err
}

// tail returns a synthetic decay from the measured ones, and from the nearest of them where there
// is none. Its direct path, at r.direct, is left out. It lasts beyond the last splice. It is nil
// if there is no decay to go by.
func (r *response) tail(decays []Decay, seed int64) ([]float64, error) {
	t60, last := make([]float64, len(decays)), 0.0

	for b, d := range decays {
		t60[b] = math.Log(d.T60)
		if d.Status == DecayMeasured {
			last = math.Max(last, d.Splice+d.T60*fadeShare)
		}
	}

	if !spread(t60) {
		return nil, nil
	}

	longest := 0.0

	for b, v := range t60 {
		t60[b] = math.Exp(v)
		longest = math.Max(longest, t60[b])
	}

	h, err := synth.Synthesize(
		synth.Params{SampleRate: r.sampleRate, T60: t60, DRR: tailDRR, PreDelay: r.direct},
		synth.Options{Seed: seed, DecayDB: synth.DefaultDecayDB * math.Max(1, last/longest)})
	if err != nil {
		return nil, err
	}

	out := h.Channels[0]
	out[r.direct] = 0

	return out, nil
}

// join puts the response together, octave band by octave band: the fitted part up to the splice,
// the tail from there on, and at frequencies that the fit does not hold the direct path and the
// tail. A band whose level cannot be matched gets no splice, and its decay is marked.
func (r *response) join(tail []float64, decays []Decay, noise, centres []float64, opts Options) ([]float64, error) {
	fs := float64(r.sampleRate)
	out := make([]float64, max(len(r.h), len(tail)))

	// The band filters have no delay and ring on both sides.
	t, err := newTransform(len(out) + int(ringSeconds*fs))
	if err != nil {
		return nil, err
	}

	fitted, late, work, rest := t.bins(), t.bins(), t.bins(), t.bins()

	err = t.spectrum(fitted, r.h, 0)
	if err != nil {
		return nil, err
	}

	err = t.spectrum(late, tail, 0)
	if err != nil {
		return nil, err
	}

	share, whole := make([]float64, len(work)), make([]float64, len(work))
	r.share.over(len(work), func(k int, v float64) { share[k], whole[k] = v, 1 })

	levels := make([]float64, len(decays))

	for b := range decays {
		weights := octaveWeights(centres, b, len(work), r.sampleRate)

		band := func(x []complex128, gain []float64) ([]float64, error) {
			for k, w := range weights {
				work[k] = times(x[k], w*gain[k])
			}

			s, err := t.signal(work)

			return append([]float64(nil), s[:len(out)]...), err
		}

		h, err := band(fitted, whole)
		if err != nil {
			return nil, err
		}

		z, err := band(late, share)
		if err != nil {
			return nil, err
		}

		levels[b] = r.match(h, z, &decays[b], noise[b])

		if opts.NoTail || math.IsNaN(levels[b]) {
			vecmath.AddBlockInPlace(out, h)

			continue
		}

		level, width := math.Exp(levels[b]), math.Max(1, 2*fadeShare*decays[b].T60*fs)
		start := float64(r.direct) + decays[b].Splice*fs - width/2

		for i := range out {
			sin, cos := math.Sincos(math.Pi / 2 * math.Min(1, math.Max(0, (float64(i)-start)/width)))
			out[i] += cos*h[i] + sin*level*z[i]
		}
	}

	if opts.NoFill {
		return out, nil
	}

	if spread(levels) {
		for b, level := range levels {
			for k, w := range octaveWeights(centres, b, len(work), r.sampleRate) {
				rest[k] += times(late[k], w*math.Exp(level)*(1-share[k]))
			}
		}
	}

	for k := range rest {
		sin, cos := math.Sincos(-2 * math.Pi * float64(k) * float64(r.direct) / float64(t.Len()))
		rest[k] += complex((1-share[k])*cos, (1-share[k])*sin)
	}

	// Half the sample rate is real. The sine leaves a residue of rounding there, which algo-fft
	// takes for an error.
	top := len(rest) - 1
	rest[top] = complex(real(rest[top]), 0)

	s, err := t.signal(rest)
	if err != nil {
		return nil, err
	}

	vecmath.AddBlockInPlace(out, s[:len(out)])

	return out, nil
}

// match returns the logarithm of the factor that brings the tail z of a band to the level of the
// fitted part h before the splice, without its noise. It is NaN, and the decay marked, if the
// band has no decay or nothing above the noise there.
func (r *response) match(h, z []float64, d *Decay, noise float64) float64 {
	if d.Status != DecayMeasured {
		return math.NaN()
	}

	fs := float64(r.sampleRate)
	to := min(r.direct+int(d.Splice*fs), len(r.h))
	from := max(r.direct+int(synth.DefaultGap*fs), to-int(levelRangeDB/60*d.T60*fs))

	if from < to {
		level := math.Log((energy(h[from:to])-noise*float64(to-from))/energy(z[from:to])) / 2
		if !math.IsNaN(level) && !math.IsInf(level, 0) {
			return level
		}
	}

	d.T60, d.Splice, d.Status = math.NaN(), math.NaN(), DecayNotMeasured

	return math.NaN()
}
