package params

import (
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	"github.com/cwbudde/algo-dsp/dsp/spectrum"
	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-vecmath"
)

const (
	// frameSeconds is the least length of an STFT frame. The main lobe of
	// the Hann window is 4/T wide; at 80 ms that is 50 Hz, about the width
	// of the 63 Hz octave (44 Hz), the narrowest band to be told from its
	// neighbour. The frame is the next power of two: 85 ms at 48 kHz.
	frameSeconds = 0.08
	// framesPerWindow is the overlap of the STFT: a hop of a quarter frame.
	framesPerWindow = 4

	// spanDropDB is the fall in dB that a span should hold: the span of a
	// decay time T is T·spanDropDB/60. The slope of a longer span scatters
	// less, but fewer spans fit between two events of the source.
	spanDropDB = 15.0

	// spanFallDB is the least fall in dB that a span must hold for its slope
	// to be read as a decay. The slope over 0.5 s in the 63 Hz band
	// scatters by 6.4 dB/s (see slopeKernel), 3.2 dB over the span: a fall
	// of less than about twice that is not told from an energy that only
	// fluctuates, as that of a held chord does. With the longest span of
	// 0.5 s it limits the T60 to 5 s.
	spanFallDB = 6.0

	// spanGateRatio is how far the band energy of every frame of a span must
	// lie above the noise floor, after the floor is subtracted, as a ratio:
	// below it the logarithm of the remainder is mostly the scatter of the
	// noise.
	spanGateRatio = 4.0

	// spanFloorRatio is the band energy, relative to its largest value,
	// below which a frame counts as silent: −120 dB.
	spanFloorRatio = 1e-12

	// slopeKernel is the standard deviation of the Gaussian kernel of the
	// density of slopes, in ln T60. The least-squares slope over a span of
	// L seconds in a band of B Hz scatters by √(12/(B·L³)) (B·L independent
	// energies of relative variance 1); over a fall of 15 dB in 0.2 s that
	// is 34 % of the slope at 63 Hz, 12 % at 500 Hz and 3 % at 8 kHz.
	slopeKernel = 0.12
	// slopeKernelReach is the half-width of the kernel, and slopeModeReach
	// the half-width of a mode, in units of slopeKernel.
	slopeKernelReach = 3.0
	slopeModeReach   = 1.5

	// The density of slopes is tabulated over ln T60 from densityLow
	// seconds on, in densityBins steps of densityStep, which reaches 25 s.
	densityLow  = 0.05
	densityStep = 0.02
	densityBins = 330

	// minSlopeExcess is the smallest excess of falling over rising spans at
	// the mode: (falling − rising)/(falling + rising). At 0.5 a slope falls
	// three times as often as its mirror image rises.
	minSlopeExcess = 0.5
	// minSlopeSpans is the number of spans without a common frame that a
	// mode needs, the counterpart of DefaultMinDecays.
	minSlopeSpans = 3
	// minSlopeOverlap is the least ratio of all spans in the mode to those
	// without a common frame. In a decay the spans that overlap read the
	// same slope and confirm each other; slopes that only pass through the
	// mode by chance leave single spans.
	minSlopeOverlap = 2
)

// slopeSpans returns the lengths of a span in seconds, longest first. All are
// longer than a frame at 48 kHz, so a source that stops in a room without
// reverberation fills no span while it leaves the window.
func slopeSpans() []float64 {
	return []float64{0.5, 0.42, 0.35, 0.3, 0.25, 0.21, 0.18, 0.15, 0.125, 0.1}
}

// BandDistribution is the estimate of one octave band from the distribution
// of the slopes of its energy.
type BandDistribution struct {
	// CenterFreq is the exact centre frequency of the band in Hz, as
	// BandT60.CenterFreq.
	CenterFreq float64
	// T60 is the estimated reverberation time in seconds, the median over
	// the spans in the mode, NaN unless Status is StatusOK.
	T60 float64
	// Low and High are the quartiles of the decay times of the spans in the
	// mode, in seconds. They are a spread, not a confidence interval. NaN
	// unless Status is StatusOK.
	Low, High float64
	// SpanSeconds is the length of the spans the slopes were read over; 0
	// without an estimate.
	SpanSeconds float64
	// Spans is the number of spans in the mode, which overlap, and Separate
	// how many of them can be chosen without a common frame.
	Spans, Separate int
	// Excess is (falling − rising)/(falling + rising) at the mode, in
	// [0.5, 1]: how much more often the energy falls at this slope than it
	// rises at it. 0 without an estimate.
	Excess float64
	// NoisePower is the noise floor of the band as power per sample, in the
	// squared units of the signal and in the unit of BandT60.NoisePower, but
	// from a tracker of its own. It is the lowest value the tracker takes, so
	// it reads low: 0.58 to 0.72 of the mean power of a white noise of 10 s.
	NoisePower float64
	// Status says whether the band has an estimate: StatusNoEnergy if the
	// energy stays nowhere above the noise floor for a span, StatusNoDecay
	// if it does but its slopes have no mode of falling energy that
	// enough spans agree on.
	Status Status
}

// DistributionEstimate is the result of EstimateT60Distribution.
type DistributionEstimate struct {
	// SampleRate is the sample rate of the signal in Hz.
	SampleRate int
	// Bands holds one estimate per octave band, the bands of
	// T60Estimate.Bands.
	Bands []BandDistribution
}

// T60s returns the estimated T60 of every band, low to high, NaN where a
// band has none: the form of synth.Params.T60.
func (e *DistributionEstimate) T60s() []float64 {
	out := make([]float64, len(e.Bands))
	for i, b := range e.Bands {
		out[i] = b.T60
	}

	return out
}

// EstimateT60Distribution estimates the reverberation time per octave band
// from one channel x of a recording at the given sample rate by the
// distribution of the slopes of its short-time energy (docs/decisions.md item 2.2, after
// Wen et al. 2008 and Eaton et al. 2013). It looks for no onsets and no
// decays and shares no step with EstimateT60, except for the bands. See the
// package comment for the method.
//
// A band without an estimate has T60 NaN and a Status that says why; a
// silent signal gives StatusNoEnergy in every band.
//
// It returns ErrSampleRate, ErrEmpty, ErrNonFinite and ErrNoBands as
// EstimateT60 does, and ErrTooShort for a signal shorter than one STFT frame
// (the power of two from 80 ms on, 4096 samples at 48 kHz). It does not
// change x and is safe for concurrent use.
func EstimateT60Distribution(x []float64, sampleRate int) (*DistributionEstimate, error) {
	err := checkSignal(x, sampleRate)
	if err != nil {
		return nil, err
	}

	fs := float64(sampleRate)

	octs := octaves(fs).Bands()
	if len(octs) == 0 {
		return nil, fmt.Errorf("%w: %d Hz", ErrNoBands, sampleRate)
	}

	nfft := framesPerWindow
	for float64(nfft) < frameSeconds*fs {
		nfft *= 2
	}

	if len(x) < nfft {
		return nil, fmt.Errorf("%w: %d samples, STFT frame of %d", ErrTooShort, len(x), nfft)
	}

	energies, noise, err := bandEnergies(x, fs, nfft, octs)
	if err != nil {
		return nil, err
	}

	est := &DistributionEstimate{SampleRate: sampleRate, Bands: make([]BandDistribution, len(octs))}
	hop := float64(nfft/framesPerWindow) / fs

	for i, band := range octs {
		est.Bands[i] = slopeEstimate(energies[i], noise[i], hop)
		est.Bands[i].CenterFreq = band.CenterFreq
	}

	return est, nil
}

// checkSignal returns the error for a sample rate or a signal that no
// estimator of the package reads.
func checkSignal(x []float64, sampleRate int) error {
	switch {
	case sampleRate <= 0:
		return fmt.Errorf("%w: %d", ErrSampleRate, sampleRate)
	case len(x) == 0:
		return ErrEmpty
	}

	for i, v := range x {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%w: sample %d is %v", ErrNonFinite, i, v)
		}
	}

	return nil
}

// bandEnergies returns the energy of every band in every STFT frame and the
// noise floor of every band, both as mean power per sample. The bins of a
// frame are weighted by the squared magnitude of the octave filters that
// EstimateT60, metrics and synth use, so the band is the same one.
//
// The floor is that of minimum statistics (Martin 2001, by
// restoration.MinimumStatistics), tracked per bin, summed over the band with
// the same weights and taken at its lowest after the first search window (at
// its lowest overall if the signal is shorter than that).
func bandEnergies(x []float64, fs float64, nfft int, octs []bank.Band) ([][]float64, []float64, error) {
	hop := nfft / framesPerWindow

	// Hann is the default window of stft.
	tr, err := stft.New(nfft, hop, stft.WithCenter(stft.PadNone))
	if err != nil {
		return nil, nil, fmt.Errorf("params: STFT: %w", err)
	}

	bins, frames := tr.Bins(), tr.FrameCount(len(x))
	hopSeconds := float64(hop) / fs
	// Long hops, at low sample rates, need a longer search window: three
	// frames in each of its eight sub-windows.
	window := math.Max(1.536, 3*8*hopSeconds)

	ms, err := restoration.NewMinimumStatistics(restoration.MinimumStatisticsConfig{
		Bins: bins, HopSeconds: hopSeconds, WindowSeconds: window,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("params: noise floor: %w", err)
	}

	settle := int(math.Ceil(window / hopSeconds))
	if settle >= frames {
		settle = 0
	}

	weights := binWeights(octs, fs, nfft, tr.Window())
	energies := make([][]float64, len(octs))
	noise := make([]float64, len(octs))

	for b := range octs {
		energies[b] = make([]float64, frames)
		noise[b] = math.Inf(1)
	}

	var (
		spec  = make([]complex128, bins)
		power = make([]float64, bins)
		floor = make([]float64, bins)
	)

	for m := range frames {
		err = tr.FrameInto(spec, x, m)
		if err != nil {
			return nil, nil, fmt.Errorf("params: STFT: %w", err)
		}

		err = spectrum.PowerInto(power, spec)
		if err != nil {
			return nil, nil, fmt.Errorf("params: STFT: %w", err)
		}

		for b, w := range weights {
			energies[b][m] = vecmath.DotProduct(power, w)
		}

		err = ms.Update(power)
		if err != nil {
			return nil, nil, fmt.Errorf("params: noise floor: %w", err)
		}

		if m < settle {
			continue
		}

		err = ms.NoiseInto(floor)
		if err != nil {
			return nil, nil, fmt.Errorf("params: noise floor: %w", err)
		}

		for b, w := range weights {
			noise[b] = math.Min(noise[b], vecmath.DotProduct(floor, w))
		}
	}

	return energies, noise, nil
}

// binWeights returns per band the weight of every STFT bin: the squared
// magnitude of the octave filter, scaled so that the weighted sum over the
// power of a frame is the mean power per sample of the filtered signal.
func binWeights(octs []bank.Band, fs float64, nfft int, window []float64) [][]float64 {
	// Parseval for the one-sided spectrum: Σ|X|² = nfft·Σw²·P/2.
	scale := 2 / (float64(nfft) * vecmath.DotProduct(window, window))
	out := make([][]float64, len(octs))

	for b := range octs {
		out[b] = make([]float64, nfft/2+1)

		// The weights of 0 Hz and of half the sample rate stay 0: the
		// filters have a zero at one or at both.
		for k := 1; k < nfft/2; k++ {
			out[b][k] = scale * math.Pow(10, octs[b].MagnitudeDB(float64(k)*fs/float64(nfft), fs)/10)
		}
	}

	return out
}

// slopeEstimate returns the estimate of one band from its energy per frame.
// hop is the time between frames in seconds.
//
// The span follows from the decay time it finds: from the longest span on, the
// first whose mode is a decay that needs a span at least as long for a fall
// of spanDropDB. If every decay is faster than that, it is the shortest span
// with a mode.
func slopeEstimate(energy []float64, noise, hop float64) BandDistribution {
	none := BandDistribution{
		T60: math.NaN(), Low: math.NaN(), High: math.NaN(),
		NoisePower: noise, Status: StatusNoEnergy,
	}
	logs := logEnergies(energy, noise)
	best := none

	for _, span := range slopeSpans() {
		length := max(3, int(math.Round(span/hop)))

		slopes, starts := spanSlopes(logs, length, hop)
		if len(slopes) == 0 {
			continue
		}

		if best.Status == StatusNoEnergy {
			best.Status = StatusNoDecay
		}

		mode, ok := slopeMode(slopes, starts, length)
		if !ok || span < mode.T60*spanFallDB/60 {
			continue
		}

		mode.SpanSeconds = float64(length) * hop
		mode.NoisePower = noise
		mode.Status = StatusOK
		best = mode

		if mode.T60*spanDropDB/60 >= span {
			break
		}
	}

	return best
}

// logEnergies returns the natural logarithm of the energy above the noise
// floor, NaN for frames too close to the floor or silent.
func logEnergies(energy []float64, noise float64) []float64 {
	silent := spanFloorRatio * slices.Max(energy)
	out := make([]float64, len(energy))

	for m, e := range energy {
		if e > silent && e-noise > spanGateRatio*noise {
			out[m] = math.Log(e - noise)
		} else {
			out[m] = math.NaN()
		}
	}

	return out
}

// spanSlopes returns the decay rate in 1/s, the negative least-squares slope
// of logs, over every span of length frames that holds no NaN, and the first
// frame of each.
func spanSlopes(logs []float64, length int, hop float64) (rates []float64, starts []int) {
	centre := float64(length-1) / 2
	norm := 0.0

	for i := range length {
		norm += (float64(i) - centre) * (float64(i) - centre)
	}

	for m := 0; m+length <= len(logs); m++ {
		sum := 0.0
		for i, v := range logs[m : m+length] {
			sum += (float64(i) - centre) * v
		}

		if !math.IsNaN(sum) {
			rates = append(rates, -sum/(norm*hop))
			starts = append(starts, m)
		}
	}

	return rates, starts
}

// slopeMode returns the mode of the density of falling minus rising slopes
// over ln T60, and whether it is one: minSlopeExcess and minSlopeSpans hold.
func slopeMode(rates []float64, starts []int, length int) (BandDistribution, bool) {
	var net, total [densityBins]float64

	for _, r := range rates {
		// A slope of 0 gives +Inf, which lies beyond the last bin.
		pos := math.Round(math.Log(ln10e6/math.Abs(r)/densityLow) / densityStep)
		if !(pos >= 0 && pos < densityBins) {
			continue
		}

		total[int(pos)]++
		net[int(pos)] += math.Copysign(1, r)
	}

	reach := int(math.Round(slopeKernelReach * slopeKernel / densityStep))
	kernel := make([]float64, 2*reach+1)

	for j := range kernel {
		z := float64(j-reach) * densityStep / slopeKernel
		kernel[j] = math.Exp(-0.5 * z * z)
	}

	peak, at := 0.0, -1

	for i := reach; i < densityBins-reach; i++ {
		if d := vecmath.DotProduct(net[i-reach:i+reach+1], kernel); d > peak {
			peak, at = d, i
		}
	}

	if at < 0 {
		return BandDistribution{}, false
	}

	excess := peak / vecmath.DotProduct(total[at-reach:at+reach+1], kernel)
	centre := ln10e6 / (densityLow * math.Exp(float64(at)*densityStep))

	var (
		times    []float64
		separate int
		free     int // first frame after the last separate span
	)

	for i, r := range rates {
		if math.Abs(r/centre-1) > slopeModeReach*slopeKernel {
			continue
		}

		times = append(times, ln10e6/r)

		if starts[i] >= free {
			separate++
			free = starts[i] + length
		}
	}

	if excess < minSlopeExcess || separate < minSlopeSpans || len(times) < minSlopeOverlap*separate {
		return BandDistribution{}, false
	}

	slices.Sort(times)

	return BandDistribution{
		T60: median(times), Low: quantile(times, 0.25), High: quantile(times, 0.75),
		Spans: len(times), Separate: separate, Excess: excess,
	}, true
}
