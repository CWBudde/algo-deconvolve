package params

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	"github.com/cwbudde/algo-dsp/dsp/separate"
	"github.com/cwbudde/algo-dsp/measure/music/features"
	"github.com/cwbudde/algo-dsp/measure/music/onset"
)

const (
	// The octave bands of the estimate, by nominal centre frequency in Hz
	// (IEC 61260, base 10), as metrics.Measure and synth.Bands have them.
	bandLowHz  = 63.0
	bandHighHz = 8000.0

	// smoothingDOF is B·T of the moving average that smooths the sub-frame
	// energy of a band of bandwidth B before the runs of falling energy are
	// searched: a band-limited noise has about B·T independent values in a
	// span T, so its energy over that span fluctuates by about 1/√(B·T),
	// here ±50 %, or −3…+1.8 dB. A box average leaves the slope of an
	// exponential decay as it is.
	smoothingDOF = 4.0

	// noiseMarginDB ends a run where the smoothed energy has come within
	// this many dB of the noise floor: below it the decay holds little
	// that the noise term of the fit does not already explain.
	noiseMarginDB = 3.0

	// concaveLimitDB rejects a candidate whose decay curve, fitted by a
	// parabola in dB over its part 10 dB or more above the noise, bends
	// down (concave) so that its middle lies more than this many dB above
	// the straight line through its ends. See the package comment.
	concaveLimitDB = 3.0

	// mixingTimeSeconds is the time from the start of a run before which
	// no candidate starts: the late reverberation, whose decay the T60
	// describes, begins at the mixing time (20 to 80 ms, docs/research.md
	// §1.1; 50 ms is DefaultMixingTime of package synth). Before it the
	// direct sound of a source that stops and the early reflections make
	// the decay faster.
	mixingTimeSeconds = 0.05

	// onsetGuardSeconds ends a candidate this long before the next onset.
	onsetGuardSeconds = 0.005
	// onsetMergeSeconds merges onsets of the signal and of its percussive
	// part that lie closer than this.
	onsetMergeSeconds = 0.02
	// onsetRMSGateDB is the frame RMS, in dB below the loudest frame, below
	// which onset.Detect reports no onset.
	onsetRMSGateDB = 40.0

	// everyFrameSeconds and everyFrameHop are the window and the hop of the
	// candidates when the selection is switched off (tests only): Ratnam
	// et al. (2003) fit every window of the signal.
	everyFrameSeconds = 0.5
	everyFrameHop     = 0.25
)

// EstimateT60 estimates the reverberation time per octave band from one
// channel x of a recording at the given sample rate, without knowing the
// source: blindly, from the free decays the recording contains (PLAN item
// 2.1, docs/research.md §5.1). See the package comment for the method.
//
// The bands are the octave bands from 63 Hz to 8 kHz whose upper edge lies
// below half the sample rate, those of metrics.Measure and of synth.Bands, so
// that T60Estimate.T60s can fill synth.Params.T60. A band without an
// estimate has T60 NaN and a Status that says why; a silent signal gives
// StatusNoEnergy in every band.
//
// It returns an error for a sample rate that is not positive (ErrSampleRate),
// an empty signal (ErrEmpty), NaN or Inf in the signal (ErrNonFinite), a
// signal shorter than one sub-frame (ErrTooShort), an option out of range
// (ErrOption), and a sample rate below 178 Hz, where no band fits
// (ErrNoBands). It does not change x and is safe for concurrent use.
func EstimateT60(x []float64, sampleRate int, opts T60Options) (*T60Estimate, error) {
	cfg, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	switch {
	case sampleRate <= 0:
		return nil, fmt.Errorf("%w: %d", ErrSampleRate, sampleRate)
	case len(x) == 0:
		return nil, ErrEmpty
	}

	for i, v := range x {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: sample %d is %v", ErrNonFinite, i, v)
		}
	}

	fs := float64(sampleRate)

	sub := int(math.Round(cfg.subframe * fs))
	if sub < 1 || len(x) < sub {
		return nil, fmt.Errorf("%w: %d samples, sub-frame of %d", ErrTooShort, len(x), sub)
	}

	b := octaves(fs)
	if b.NumBands() == 0 {
		return nil, fmt.Errorf("%w: %d Hz", ErrNoBands, sampleRate)
	}

	est := &T60Estimate{SampleRate: sampleRate, Bands: make([]BandT60, b.NumBands())}
	for i, band := range b.Bands() {
		est.Bands[i] = BandT60{
			CenterFreq: band.CenterFreq,
			T60:        math.NaN(), Low: math.NaN(), High: math.NaN(),
			EarlyT60: math.NaN(), LateT60: math.NaN(),
			PeakToNoiseDB: math.Inf(-1),
		}
	}

	quiet, err := digitalSilence(x, fs, cfg.subframe)
	if err != nil {
		return nil, err
	}

	if len(quiet) == 1 && quiet[0].Start == 0 && quiet[0].End*fs >= float64(len(x))-0.5 {
		for i := range est.Bands {
			est.Bands[i].Status = StatusNoEnergy
		}

		return est, nil
	}

	var onsets []float64
	if !cfg.opts.noHelpers {
		onsets, err = findOnsets(x, fs)
		if err != nil {
			return nil, err
		}
	}

	est.Onsets = len(onsets)

	// A run also ends where the signal falls silent: a decay cut off by
	// digital silence is no free decay from there on.
	bounds := slices.Clone(onsets)
	for _, q := range quiet {
		bounds = append(bounds, q.Start)
	}

	sort.Float64s(bounds)

	bandSignals := b.ProcessBlock(x)
	frames := len(x) / sub

	energies := make([][]float64, len(bandSignals))
	for i, xb := range bandSignals {
		energies[i] = subframeEnergies(xb, sub, frames)
	}

	noise, err := noiseFloor(energies, cfg.subframe)
	if err != nil {
		return nil, err
	}

	for i, band := range b.Bands() {
		a := bandAnalysis{
			cfg:    cfg,
			fs:     fs,
			sub:    sub,
			x:      bandSignals[i],
			energy: energies[i],
			noise:  noise[i],
			width:  band.HighCutoff - band.LowCutoff,
			high:   band.HighCutoff,
			onsets: bounds,
		}
		a.run(&est.Bands[i])
	}

	return est, nil
}

// octaves returns the octave bank of the estimate at the sample rate fs, with
// the default filters of dsp/filter/bank (Butterworth of order 4), as
// metrics.Measure and synth use it.
func octaves(fs float64) *bank.Bank {
	return bank.Octave(1, fs, bank.WithFrequencyRange(bandLowHz, bandHighHz))
}

// digitalSilence returns the intervals in which x is exactly zero for at
// least one sub-frame, by features.Silence with a threshold of 0.
func digitalSilence(x []float64, fs, subframe float64) ([]features.Interval, error) {
	quiet, err := features.Silence([][]float64{x}, fs, math.Inf(-1), subframe)
	if err != nil {
		return nil, fmt.Errorf("params: silence: %w", err)
	}

	return quiet, nil
}

// subframeEnergies returns the mean power per sample of x in each of frames
// consecutive sub-frames of sub samples.
func subframeEnergies(x []float64, sub, frames int) []float64 {
	out := make([]float64, frames)

	for k := range out {
		sum := 0.0
		for _, v := range x[k*sub : (k+1)*sub] {
			sum += v * v
		}

		out[k] = sum / float64(sub)
	}

	return out
}

// noiseFloor returns the noise power per sample of each band: the lowest
// value over time of the minimum-statistics estimate (Martin 2001, by
// restoration.MinimumStatistics of algo-dsp) of the sub-frame energies of the
// bands, taken over the frames after the first search window (over all frames
// if the signal is shorter than that). The search window is that of the
// paper, 1.536 s, or longer if the sub-frames are too long for it.
func noiseFloor(energies [][]float64, hop float64) ([]float64, error) {
	bands, frames := len(energies), len(energies[0])
	window := math.Max(1.536, 3*8*hop)

	ms, err := restoration.NewMinimumStatistics(restoration.MinimumStatisticsConfig{
		Bins:          bands,
		HopSeconds:    hop,
		WindowSeconds: window,
	})
	if err != nil {
		return nil, fmt.Errorf("params: noise floor: %w", err)
	}

	settle := int(math.Ceil(window / hop))
	if settle >= frames {
		settle = 0
	}

	tracks := make([][]float64, bands)
	frame := make([]float64, bands)
	est := make([]float64, bands)

	for k := range frames {
		for b := range bands {
			frame[b] = energies[b][k]
		}

		err = ms.Update(frame)
		if err != nil {
			return nil, fmt.Errorf("params: noise floor: %w", err)
		}

		if k < settle {
			continue
		}

		err = ms.NoiseInto(est)
		if err != nil {
			return nil, fmt.Errorf("params: noise floor: %w", err)
		}

		for b := range bands {
			tracks[b] = append(tracks[b], est[b])
		}
	}

	out := make([]float64, bands)
	for b, tr := range tracks {
		out[b] = slices.Min(tr)
	}

	return out, nil
}

// findOnsets returns the onset times in seconds of x and of its percussive
// part (separate.HPSS), merged and sorted: features.Extract and onset.Detect
// on each, with an RMS gate onsetRMSGateDB below the loudest frame.
func findOnsets(x []float64, fs float64) ([]float64, error) {
	nfft := 1
	for float64(nfft) < 0.04*fs {
		nfft *= 2
	}

	nfft = max(nfft, 64)
	hop := nfft / 4

	hpss, err := separate.NewHPSS(separate.WithSTFT(nfft, hop))
	if err != nil {
		return nil, fmt.Errorf("params: HPSS: %w", err)
	}

	_, perc, _, err := hpss.SeparateSignal(x)
	if err != nil {
		return nil, fmt.Errorf("params: HPSS: %w", err)
	}

	var times []float64

	for _, sig := range [][]float64{x, perc} {
		t, err := detectOnsets(sig, fs, nfft, hop)
		if err != nil {
			return nil, err
		}

		times = append(times, t...)
	}

	sort.Float64s(times)

	merged := times[:0]
	for _, t := range times {
		if n := len(merged); n > 0 && t-merged[n-1] < onsetMergeSeconds {
			continue
		}

		merged = append(merged, t)
	}

	return merged, nil
}

// detectOnsets runs features.Extract and onset.Detect on one signal.
func detectOnsets(x []float64, fs float64, nfft, hop int) ([]float64, error) {
	edges := []float64{}
	for _, e := range features.DefaultBandEdges() {
		if e < fs/2 {
			edges = append(edges, e)
		}
	}

	if len(edges) < 2 {
		edges = []float64{0, fs / 2}
	}

	ch := [][]float64{x}

	frames, err := features.Extract(ch, features.Config{
		SampleRate: fs, FFTSize: nfft, Hop: hop, BandEdges: edges, Gate: 0,
	})
	if err != nil {
		return nil, fmt.Errorf("params: features: %w", err)
	}

	loudest := 0.0
	for _, r := range frames.RMS {
		loudest = math.Max(loudest, r)
	}

	if !(loudest > 0) {
		return nil, nil
	}

	events, err := onset.Detect(ch, frames, onset.WithRMSGate(loudest*math.Pow(10, -onsetRMSGateDB/20)))
	if err != nil {
		return nil, fmt.Errorf("params: onsets: %w", err)
	}

	out := make([]float64, len(events))
	for i, e := range events {
		out[i] = e.Time
	}

	return out, nil
}

// candidate is a stretch of a band signal, in samples, to be fitted.
type candidate struct {
	from, to int
}

// bandAnalysis holds what the analysis of one band needs.
type bandAnalysis struct {
	cfg    config
	fs     float64
	sub    int
	x      []float64 // band signal
	energy []float64 // sub-frame power per sample
	noise  float64   // noise power per sample
	width  float64   // bandwidth in Hz
	high   float64   // upper edge in Hz
	onsets []float64 // onsets and starts of digital silence, seconds
}

// run fills out with the estimate of the band.
func (a *bandAnalysis) run(out *BandT60) {
	out.NoisePower = a.noise

	smooth := a.smoothed()

	peak := 0.0
	for _, v := range smooth {
		peak = math.Max(peak, v)
	}

	switch {
	case !(peak > 0):
		out.PeakToNoiseDB = math.Inf(-1)
	case !(a.noise > 0):
		out.PeakToNoiseDB = math.Inf(1)
	default:
		out.PeakToNoiseDB = dB(peak / a.noise)
	}

	if !(out.PeakToNoiseDB >= a.cfg.minDropDB) {
		out.Status = StatusNoEnergy

		return
	}

	var cands []candidate
	if a.cfg.opts.everyFrame {
		cands = a.everyFrame()
	} else {
		cands, out.Rejected = a.selectRuns(smooth)
	}

	if len(cands) == 0 {
		out.Status = StatusNoDecay

		return
	}

	var t60s, early, late []float64

	for _, c := range cands {
		t, ok := a.fit(c)
		if ok {
			t60s = append(t60s, t)
		}

		if a.cfg.twoSlope {
			e, l, ok := a.fitTwoSlope(c)
			if ok {
				early = append(early, e)
				late = append(late, l)
			}
		}
	}

	out.Candidates = len(t60s)

	agg, ok := aggregate(t60s, a.cfg)
	if !ok {
		out.Status = StatusFitFailed

		return
	}

	out.T60, out.Low, out.High, out.Decays = agg.value, agg.low, agg.high, agg.count
	out.Status = StatusOK

	if a.cfg.twoSlope {
		e, okE := aggregate(early, a.cfg)
		l, okL := aggregate(late, a.cfg)

		if okE && okL {
			out.EarlyT60, out.LateT60 = e.value, l.value
		}
	}
}

// smoothingWindow returns the length in sub-frames of the moving average of
// smoothed: about smoothingDOF/B seconds (B the bandwidth), at least one.
func (a *bandAnalysis) smoothingWindow() int {
	w := int(math.Ceil(smoothingDOF / (a.width * float64(a.sub) / a.fs)))

	return max(w, 1)
}

// smoothed returns the sub-frame energy averaged over a centred window of
// smoothingWindow sub-frames (fewer at the ends of the signal). The window
// is summed directly, not from a running sum, so that a band whose energy
// spans more than the precision of a float64 keeps its low values.
func (a *bandAnalysis) smoothed() []float64 {
	w := a.smoothingWindow()
	half := w / 2
	n := len(a.energy)
	out := make([]float64, n)

	for k := range out {
		lo, hi := max(0, k-half), min(n, k-half+w)

		sum := 0.0
		for _, v := range a.energy[lo:hi] {
			sum += v
		}

		out[k] = sum / float64(hi-lo)
	}

	return out
}

// selectRuns returns the candidate decays of the band and the number of runs
// rejected as concave. A run starts at a local maximum of the smoothed
// sub-frame energy and lasts while that energy falls from one sub-frame to
// the next (Löllmann et al. 2010), down to noiseMarginDB above the noise
// floor. The fitted stretch starts half a smoothing window after the
// maximum, where the source has stopped if it was steady, and ends at the
// end of the run or onsetGuardSeconds before the next onset, whichever
// comes first. A stretch is a candidate if it lasts MinDecaySeconds, its
// smoothed energy falls by MinDropDB, and its decay curve is not concave.
func (a *bandAnalysis) selectRuns(smooth []float64) ([]candidate, int) {
	var (
		cands    []candidate
		rejected int
	)

	n := len(smooth)
	half := a.smoothingWindow() / 2
	floor := a.noise * math.Pow(10, noiseMarginDB/10)
	minLen := int(math.Ceil(a.cfg.minDecay * a.fs))
	guard := int(math.Round(onsetGuardSeconds * a.fs))
	skip := int(math.Ceil(mixingTimeSeconds * a.fs / float64(a.sub)))

	for k := 0; k+1 < n; {
		// A run starts at a sub-frame from which the energy falls and
		// which is not lower than the one before it.
		if !(smooth[k+1] < smooth[k]) || (k > 0 && smooth[k-1] > smooth[k]) {
			k++

			continue
		}

		peak := smooth[k]

		stop := n
		if on := a.nextOnset(k * a.sub); on >= 0 {
			stop = min(stop, (on-guard)/a.sub)
		}

		end := k + 1
		for end+1 < stop && smooth[end+1] <= peak && smooth[end] > floor {
			end++
		}

		// End at the lowest point: what follows it rises.
		lowest := end
		for j := k + 1; j <= end; j++ {
			if smooth[j] < smooth[lowest] {
				lowest = j
			}
		}

		end = lowest

		next := end + 1
		start := max(k+half, k+skip)

		if start >= end {
			k = next

			continue
		}

		from := start * a.sub
		to := (end + 1) * a.sub

		if on := a.nextOnset(from); on >= 0 {
			to = min(to, on-guard)
		}

		k = next

		if to-from < minLen {
			continue
		}

		last := min(to/a.sub, n) - 1
		if last <= start || !(dB(smooth[start]/smooth[last]) >= a.cfg.minDropDB) {
			continue
		}

		if !a.cfg.opts.keepConcave && a.concave(start, last) {
			rejected++

			continue
		}

		cands = append(cands, candidate{from: from, to: to})
	}

	return cands, rejected
}

// nextOnset returns the first onset after sample from, in samples, or −1.
func (a *bandAnalysis) nextOnset(from int) int {
	t := float64(from) / a.fs

	i := sort.SearchFloat64s(a.onsets, t)
	for ; i < len(a.onsets); i++ {
		if a.onsets[i] > t {
			return int(a.onsets[i] * a.fs)
		}
	}

	return -1
}

// concave reports whether the decay curve over the sub-frames first…last,
// in dB of the raw sub-frame energy and restricted to the sub-frames at
// least 10 dB above the noise floor, bends down by more than concaveLimitDB:
// a parabola fitted by least squares lies that far above the chord through
// its values at the two ends, at the middle (it falls slowly first and
// faster later).
func (a *bandAnalysis) concave(first, last int) bool {
	limit := a.noise * 10

	var ts, ys []float64

	for k := first; k <= last; k++ {
		if a.energy[k] > limit && a.energy[k] > 0 {
			ts = append(ts, float64(k-first))
			ys = append(ys, dB(a.energy[k]))
		}
	}

	if len(ts) < 5 {
		return false
	}

	c := parabolaCurvature(ts, ys)
	span := ts[len(ts)-1] - ts[0]

	// A parabola c·t² lies c·span²/4 off its chord at the middle.
	return -c*span*span/4 > concaveLimitDB
}

// everyFrame returns windows of everyFrameSeconds every everyFrameHop over
// the whole band signal, without selection (tests only).
func (a *bandAnalysis) everyFrame() []candidate {
	w := int(everyFrameSeconds * a.fs)
	h := int(everyFrameHop * a.fs)

	var out []candidate
	for from := 0; from+w <= len(a.x); from += h {
		out = append(out, candidate{from: from, to: from + w})
	}

	return out
}

// parabolaCurvature returns c of the least-squares parabola a + b·t + c·t²
// through the points, 0 if it is not determined.
func parabolaCurvature(ts, ys []float64) float64 {
	// Centre t for conditioning.
	mean := 0.0
	for _, t := range ts {
		mean += t
	}

	mean /= float64(len(ts))

	var (
		s [5]float64 // Σ t^k, k = 0…4
		r [3]float64 // Σ y·t^k, k = 0…2
	)

	for i, t0 := range ts {
		t := t0 - mean
		p := 1.0

		for k := range 5 {
			s[k] += p
			if k < 3 {
				r[k] += ys[i] * p
			}

			p *= t
		}
	}

	// Normal equations, solved by Cramer's rule.
	m := [3][3]float64{{s[0], s[1], s[2]}, {s[1], s[2], s[3]}, {s[2], s[3], s[4]}}

	det := det3(m)
	if det == 0 || math.IsNaN(det) {
		return 0
	}

	m[0][2], m[1][2], m[2][2] = r[0], r[1], r[2]

	return det3(m) / det
}

func det3(m [3][3]float64) float64 {
	return m[0][0]*(m[1][1]*m[2][2]-m[1][2]*m[2][1]) -
		m[0][1]*(m[1][0]*m[2][2]-m[1][2]*m[2][0]) +
		m[0][2]*(m[1][0]*m[2][1]-m[1][1]*m[2][0])
}

func dB(ratio float64) float64 {
	return 10 * math.Log10(ratio)
}

// median returns the median of v, NaN for an empty v. It does not change v.
func median(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}

	s := slices.Clone(v)
	sort.Float64s(s)

	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}

	return (s[n/2-1] + s[n/2]) / 2
}
