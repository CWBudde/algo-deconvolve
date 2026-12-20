package metrics

import (
	"math"

	"github.com/cwbudde/algo-dsp/dsp/conv"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	"github.com/cwbudde/algo-dsp/dsp/spectrum"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
	algofft "github.com/cwbudde/algo-fft"
)

const (
	// The frequency range of the log-spectral distance in Hz: the outer
	// edges of the octave bands from 63 Hz to 8 kHz (IEC 61260, base 10),
	// 1000·10^(0.3·k) for k = −4.5 and k = 3.5.
	lsdLowHz  = 44.668359215096316
	lsdHighHz = 11220.184543019634
	// lsdBinsPerLowHz sets the FFT length of the log-spectral distance: the
	// bin spacing is at most lsdLowHz / lsdBinsPerLowHz.
	lsdBinsPerLowHz = 4
	// lsdRangeDB is the dynamic range of a spectrum in the log-spectral
	// distance: bins further below the largest one are raised to that level.
	lsdRangeDB = 120.0
)

// analysis holds what Score needs to compare the impulse responses of one
// case.
type analysis struct {
	cfg     config
	fs      float64
	an      *mir.Analyzer
	octaves *bank.Bank
	// filterT60 holds the reverberation time of a unit impulse per band
	// of octaves, NaN where it has none.
	filterT60 []float64
	// band is the band that s excites.
	band Band
}

// compare fills the part of a ChannelReport that compares two impulse
// responses. Both start at their direct path (definition A of
// docs/research.md §3): h and est are the responses from sample PreDelay on.
func (a *analysis) compare(h, est []float64) ChannelReport {
	truth, estimate := a.measure(h), a.measure(est)

	ch := ChannelReport{
		DRR:         difference(truth.DRR, estimate.DRR),
		C50:         difference(truth.C50, estimate.C50),
		C80:         difference(truth.C80, estimate.C80),
		EDCDistance: edcDistance(truth.edc, estimate.edc, a.cfg.edcFloorDB),
	}

	for i, tb := range truth.Bands {
		eb := estimate.Bands[i]

		ch.Bands = append(ch.Bands, BandReport{
			CenterFreq:       tb.CenterFreq,
			T60:              relative(tb.T60, eb.T60),
			T60TrueFrom:      tb.T60From,
			T60EstimateFrom:  eb.T60From,
			EDT:              relative(tb.EDT, eb.EDT),
			FilterT60:        tb.FilterT60,
			T60FilterLimited: Marks{True: tb.T60FilterLimited, Estimate: eb.T60FilterLimited},
			EDTFilterLimited: Marks{True: tb.EDTFilterLimited, Estimate: eb.EDTFilterLimited},
		})
	}

	// Limited as a float first: a very long split need not fit an int.
	longest := float64(max(len(h), len(est)))
	split := max(1, int(math.Min(math.Round(a.cfg.splitMs*1e-3*a.fs), longest)))
	early := logSpectralDistances(h[:min(split, len(h))], est[:min(split, len(est))], a.fs, a.cfg.lsdFraction, a.band)
	late := logSpectralDistances(h[min(split, len(h)):], est[min(split, len(est)):], a.fs, a.cfg.lsdFraction, a.band)
	ch.LSDEarly, ch.LSDEarlySmoothed, ch.LSDEarlyBand, ch.LSDEarlySmoothedBand = early.raw, early.smoothed, early.rawBand, early.smoothedBand
	ch.LSDLate, ch.LSDLateSmoothed, ch.LSDLateBand, ch.LSDLateSmoothedBand = late.raw, late.smoothed, late.rawBand, late.smoothedBand

	return ch
}

// measure computes the room-acoustic quantities of one impulse response that
// starts at its direct path, as defined at Measurement. Every quantity that
// measure/ir cannot give is NaN.
func (a *analysis) measure(h []float64) Measurement {
	nan := math.NaN()
	m := Measurement{DRR: nan, C50: nan, C80: nan, Bands: make([]BandMeasurement, a.octaves.NumBands())}

	var bands []mir.BandMetrics

	// measure/ir reads an impulse response without energy as one with
	// infinite clarity; here it has no clarity at all.
	if sumSquares(h) != 0 {
		m.DRR = a.drr(h)

		if v, err := a.an.Clarity(h, 50); err == nil {
			m.C50 = v
		}

		if v, err := a.an.Clarity(h, 80); err == nil {
			m.C80 = v
		}

		if curve, err := a.an.SchroederIntegral(h); err == nil {
			m.edc = curve
		}

		if a.octaves.NumBands() > 0 {
			if b, err := a.an.AnalyzeBands(h, a.octaves); err == nil {
				bands = b
			}
		}
	}

	for i, band := range a.octaves.Bands() {
		t60, from, edt := decayTimes(bands, i)

		limit := nan
		if i < len(a.filterT60) {
			limit = a.filterT60[i]
		}

		m.Bands[i] = BandMeasurement{
			CenterFreq:       band.CenterFreq,
			T60:              t60,
			T60From:          from,
			EDT:              edt,
			FilterT60:        limit,
			T60FilterLimited: filterLimited(t60, limit),
			EDTFilterLimited: filterLimited(edt, limit),
		}
	}

	return m
}

// filterDecay returns, per band of the octave bank, the reverberation time
// (T30, else T20, as in decayTimes) of a unit impulse followed by
// filterProbeSeconds of zeros at the sample rate fs: the decay of the band
// filter alone. A band without a measurable decay is NaN.
func (a *analysis) filterDecay(fs int) []float64 {
	limits := make([]float64, a.octaves.NumBands())
	for i := range limits {
		limits[i] = math.NaN()
	}

	if len(limits) == 0 {
		return limits
	}

	impulse := make([]float64, max(2, int(filterProbeSeconds*float64(fs))))
	impulse[0] = 1

	bands, err := a.an.AnalyzeBands(impulse, a.octaves)
	if err != nil {
		return limits
	}

	for i := range limits {
		limits[i], _, _ = decayTimes(bands, i)
	}

	return limits
}

// filterLimited reports whether the decay time v is finite and shorter than
// FilterLimitFactor times the decay time limit of the band filter.
func filterLimited(v, limit float64) bool {
	return finite(v) && finite(limit) && v < FilterLimitFactor*limit
}

// decayTimes returns the reverberation time of band i, the range it was
// taken from, and the early decay time. measure/ir reports a decay time it
// cannot measure as 0; here it is NaN.
func decayTimes(bands []mir.BandMetrics, i int) (t60 float64, from DecaySource, edt float64) {
	t60, edt = math.NaN(), math.NaN()

	if i >= len(bands) || bands[i].DecayErr != nil {
		return t60, DecayNone, edt
	}

	d := bands[i].Decay

	switch {
	case d.T30 > 0:
		t60, from = d.T30, DecayT30
	case d.T20 > 0:
		t60, from = d.T20, DecayT20
	}

	if d.EDT > 0 {
		edt = d.EDT
	}

	return t60, from, edt
}

// difference returns a Pair whose error is the estimate minus the truth.
func difference(truth, estimate float64) Pair {
	return Pair{True: truth, Estimate: estimate, Error: estimate - truth}
}

// relative returns a Pair whose error is in % of the true value.
func relative(truth, estimate float64) Pair {
	return Pair{True: truth, Estimate: estimate, Error: 100 * (estimate/truth - 1)}
}

// edcDistance returns the mean absolute difference of two energy decay
// curves in dB, as defined at ChannelReport.EDCDistance. A nil curve is that
// of an impulse response without energy.
func edcDistance(a, b []float64, floor float64) float64 {
	if a == nil || b == nil {
		return math.NaN()
	}

	// The curves do not rise, so each is above the floor on a prefix.
	above := func(curve []float64) int {
		n := 0
		for n < len(curve) && curve[n] > floor {
			n++
		}

		return n
	}

	at := func(curve []float64, i int) float64 {
		if i >= len(curve) {
			return floor
		}

		return math.Max(curve[i], floor)
	}

	n := max(above(a), above(b))
	if n == 0 {
		return math.NaN()
	}

	sum := 0.0
	for i := range n {
		sum += math.Abs(at(a, i) - at(b, i))
	}

	return sum / float64(n)
}

// distances holds the log-spectral distances of two parts of impulse
// responses: on raw bins and smoothed, over the whole range and over the
// excited bins of it.
type distances struct {
	raw, smoothed, rawBand, smoothedBand float64
}

// logSpectralDistances returns the log-spectral distances in dB of two parts
// of impulse responses on raw bins and after smoothing in 1/fraction octave,
// as defined at ChannelReport.LSDEarly and LSDEarlySmoothed, and the same
// restricted to the band, as defined at ChannelReport.LSDEarlyBand and
// LSDEarlySmoothedBand.
func logSpectralDistances(a, b []float64, fs float64, fraction int, band Band) distances {
	nan := math.NaN()
	d := distances{raw: nan, smoothed: nan, rawBand: nan, smoothedBand: nan}

	if sumSquares(a) == 0 || sumSquares(b) == 0 {
		return d
	}

	n := 2
	for n < max(len(a), len(b)) || float64(n) < lsdBinsPerLowHz*fs/lsdLowHz {
		n *= 2
	}

	lo := max(1, int(math.Ceil(lsdLowHz*float64(n)/fs)))
	hi := min(n/2, int(math.Floor(lsdHighHz*float64(n)/fs)))

	if hi < lo {
		return d
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return d
	}

	// The bins whose frequency lies within half a smoothing band of the
	// range lo to hi: with them, every bin of the range is smoothed over its
	// full band, except where the band reaches half the sample rate. The
	// frequency of a bin is proportional to its index, so the band edges in
	// bins are those in Hz. Bin 0 has no octave and is never used.
	halfBand := math.Pow(2, 1/(2*float64(fraction)))
	from := max(1, int(math.Floor(float64(lo)/halfBand)))
	to := min(n/2, int(math.Ceil(float64(hi)*halfBand)))

	powerA, okA := spectrumPower(plan, a, from, to)
	powerB, okB := spectrumPower(plan, b, from, to)

	if !okA || !okB {
		return d
	}

	d.raw = rmsLevelDifference(powerA[lo-from:hi-from+1], powerB[lo-from:hi-from+1])

	freqs := make([]float64, to-from+1)
	for k := range freqs {
		freqs[k] = float64(from+k) * fs / float64(n)
	}

	smoothA, errA := spectrum.SmoothFractionalOctave(freqs, powerA, fraction)
	smoothB, errB := spectrum.SmoothFractionalOctave(freqs, powerB, fraction)

	if errA == nil && errB == nil {
		d.smoothed = rmsLevelDifference(smoothA[lo-from:hi-from+1], smoothB[lo-from:hi-from+1])
	}

	mask, count := band.mask(n, from, to, fs)
	if count == len(mask) {
		// Every bin is excited: the restriction changes nothing.
		d.rawBand, d.smoothedBand = d.raw, d.smoothed

		return d
	}

	d.rawBand, d.smoothedBand = bandDistances(freqs, powerA, powerB, mask, lo-from, hi-from, fraction)

	return d
}

// bandDistances returns the raw and the smoothed log-spectral distance over
// the excited bins of the range: freqs, a, b and mask hold the bins from the
// lower to the upper smoothing edge, and first and last are the indices of
// the range in them. Each excited bin of the range is smoothed over the
// excited bins within half a smoothing band of it: SmoothFractionalOctave
// on the excited bins alone, whose frequencies stay strictly increasing,
// averages exactly those.
func bandDistances(freqs, a, b []float64, mask []bool, first, last, fraction int) (raw, smoothed float64) {
	nan := math.NaN()

	var fx, ax, bx []float64

	inRange := []int{}

	for k, in := range mask {
		if !in {
			continue
		}

		if k >= first && k <= last {
			inRange = append(inRange, len(fx))
		}

		fx = append(fx, freqs[k])
		ax = append(ax, a[k])
		bx = append(bx, b[k])
	}

	if len(inRange) == 0 {
		return nan, nan
	}

	pick := func(x []float64) []float64 {
		out := make([]float64, len(inRange))
		for i, j := range inRange {
			out[i] = x[j]
		}

		return out
	}

	raw = rmsLevelDifference(pick(ax), pick(bx))

	smoothA, errA := spectrum.SmoothFractionalOctave(fx, ax, fraction)
	smoothB, errB := spectrum.SmoothFractionalOctave(fx, bx, fraction)

	if errA != nil || errB != nil {
		return raw, nan
	}

	return raw, rmsLevelDifference(pick(smoothA), pick(smoothB))
}

// spectrumPower returns the power of the bins from to to of the spectrum of
// x, padded with zeros to the length of the plan. It reports false if the
// FFT fails.
func spectrumPower(plan *algofft.PlanReal[float64, complex128], x []float64, from, to int) ([]float64, bool) {
	padded := make([]float64, plan.Len())
	copy(padded, x)

	bins := make([]complex128, plan.SpectrumLen())

	err := plan.Forward(bins, padded)
	if err != nil {
		return nil, false
	}

	return spectrum.Power(bins[from : to+1]), true
}

// rmsLevelDifference returns the root mean square of the difference in dB of
// two power spectra of equal length, each limited from below to lsdRangeDB
// under its own largest value. It is NaN if either has no finite, positive
// largest value.
func rmsLevelDifference(a, b []float64) float64 {
	levelsA, okA := levels(a)
	levelsB, okB := levels(b)

	if !okA || !okB {
		return math.NaN()
	}

	sum := 0.0

	for k := range levelsA {
		d := levelsA[k] - levelsB[k]
		sum += d * d
	}

	return math.Sqrt(sum / float64(len(levelsA)))
}

// levels returns the powers in dB, limited from below to lsdRangeDB under
// the largest one. It reports false if the largest power is not positive and
// finite.
func levels(power []float64) ([]float64, bool) {
	largest := 0.0

	for _, p := range power {
		largest = math.Max(largest, p)
	}

	if !(largest > 0) || math.IsInf(largest, 1) {
		return nil, false
	}

	floor := largest * math.Pow(10, -lsdRangeDB/10)
	out := make([]float64, len(power))

	for k, p := range power {
		out[k] = 10 * math.Log10(math.Max(p, floor))
	}

	return out, true
}

// npm returns the normalised projection misalignment in dB of the estimate
// est against the impulse response h, as defined at ChannelReport.NPM. The
// two are aligned at their direct paths (definition A of docs/research.md
// §3): sample pre of h corresponds to sample preHat of est.
func npm(h []float64, pre int, est []float64, preHat int) float64 {
	hh, he, ee := products(h, pre, est, preHat)

	switch {
	case hh == 0:
		return math.NaN()
	case ee == 0:
		return 0
	}

	return 10 * math.Log10(residual(h, pre, est, preHat, he/ee)/hh)
}

// siSDR returns the scale-invariant signal-to-distortion ratio in dB of the
// estimate est of the dry signal s, as defined at Report.SISDR. est is
// delayed by delay samples first: sample i of s corresponds to sample
// i − delay of est.
func siSDR(s, est []float64, delay int) float64 {
	ss, se, ee := products(s, 0, est, -delay)
	if ss == 0 || ee == 0 {
		return math.NaN()
	}

	alpha := se / ss

	return 10 * math.Log10(alpha*alpha*ss/residual(est, -delay, s, 0, alpha))
}

// products returns the inner products aᵀa, aᵀb and bᵀb of two signals that
// are aligned at one sample each: sample ia of a corresponds to sample ib of
// b. Both are continued by zeros.
func products(a []float64, ia int, b []float64, ib int) (aa, ab, bb float64) {
	for j := -max(ia, ib); j < max(len(a)-ia, len(b)-ib); j++ {
		x, y := at(a, ia+j), at(b, ib+j)
		aa += x * x
		ab += x * y
		bb += y * y
	}

	return aa, ab, bb
}

// residual returns ‖a − gain·b‖² for two signals aligned as in products.
func residual(a []float64, ia int, b []float64, ib int, gain float64) float64 {
	sum := 0.0

	for j := -max(ia, ib); j < max(len(a)-ia, len(b)-ib); j++ {
		d := at(a, ia+j) - gain*at(b, ib+j)
		sum += d * d
	}

	return sum
}

// resynthesisError returns the re-synthesis error in dB, as defined at
// ChannelReport.Resynthesis. s and h are an estimate by definition A of
// docs/research.md §3; the pre-delay of h does not matter here.
func resynthesisError(y, s, h []float64) (float64, error) {
	synthesis, err := conv.Convolve(s, h)
	if err != nil {
		return 0, err
	}

	yy, rr := 0.0, 0.0

	for i := range max(len(y), len(synthesis)) {
		v := at(y, i)
		d := v - at(synthesis, i)
		yy += v * v
		rr += d * d
	}

	if yy == 0 {
		return math.NaN(), nil
	}

	return 10 * math.Log10(rr/yy), nil
}

// at returns x[i], or 0 outside x.
func at(x []float64, i int) float64 {
	if i < 0 || i >= len(x) {
		return 0
	}

	return x[i]
}

// sumSquares returns the energy of x.
func sumSquares(x []float64) float64 {
	e := 0.0
	for _, v := range x {
		e += v * v
	}

	return e
}
