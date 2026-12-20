package metrics

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const (
	// DefaultSplitMs is the default time in milliseconds after the direct
	// path at which the impulse response is split into its early and its
	// late part for the log-spectral distance.
	DefaultSplitMs = 50.0
	// DefaultEDCFloorDB is the default level in dB, relative to the start of
	// the energy decay curve, down to which the curves are compared.
	DefaultEDCFloorDB = -60.0
	// DefaultLSDSmoothing is the default N of the 1/N-octave smoothing of
	// ChannelReport.LSDEarlySmoothed and LSDLateSmoothed.
	DefaultLSDSmoothing = 1

	// The octave bands of the band-wise analysis, by nominal centre
	// frequency in Hz.
	bandLowHz  = 63.0
	bandHighHz = 8000.0

	// filterProbeSeconds is the length of the unit impulse whose band-wise
	// decay times are the limits of BandReport.FilterT60. The decay times
	// of a unit impulse are the same from 0.1 s of zeros on.
	filterProbeSeconds = 1.0

	// minEDCFloorDB is the lowest floor Options accepts: measure/ir floors
	// its decay curves at −200 dB.
	minEDCFloorDB = -200.0
)

// Truth is the ground truth of one case: the pair (s, h) and the observation
//
//	Y[c] = S * H[c] + noise
//
// by definition A of docs/research.md §3. S is the anechoic source. H[c]
// contains the direct path at sample PreDelay[c]; by the normalisation of §3
// it is 1.0 there in channel 0, and a further channel keeps its level and
// delay relative to channel 0.
type Truth struct {
	// SampleRate is the sample rate in Hz of every signal of the case, the
	// estimate included.
	SampleRate int
	// S is the dry signal.
	S []float64
	// H holds one impulse response per channel.
	H [][]float64
	// PreDelay holds, per channel, the sample index of the direct path in H.
	PreDelay []int
	// Y holds the observation per channel.
	Y [][]float64
}

// Estimate is what an estimator returns for one case: the direct sound ŝ and
// one impulse response ĥ per channel of the observation, to be read by
// definition A of docs/research.md §3 like Truth. The lengths need not be
// those of the truth.
type Estimate struct {
	// S is the estimated dry signal.
	S []float64
	// H holds one estimated impulse response per channel.
	H [][]float64
	// PreDelay holds, per channel, the sample index of the direct path in H:
	// the sample that Score aligns with the direct path of the truth. By the
	// normalisation of §3 the estimate is 1.0 there in channel 0.
	PreDelay []int
}

// Options sets the parameters of Score. The zero value selects the defaults.
type Options struct {
	// SplitMs is the time in milliseconds after the direct path that
	// separates the early from the late part of an impulse response for
	// ChannelReport.LSDEarly and LSDLate. Zero selects DefaultSplitMs.
	SplitMs float64
	// DRRWindowMs is the half-width in milliseconds of the direct-sound
	// window of the DRR. Zero selects the default of algo-dsp/measure/ir,
	// 2.5 ms.
	DRRWindowMs float64
	// EDCFloorDB is the level in dB, negative and not below −200, down to
	// which ChannelReport.EDCDistance compares the decay curves. Zero selects
	// DefaultEDCFloorDB.
	EDCFloorDB float64
	// LSDSmoothing is N of the 1/N-octave smoothing of the power spectra for
	// ChannelReport.LSDEarlySmoothed and LSDLateSmoothed: 1 for octaves, 3
	// for third octaves. It must not be negative. Zero selects
	// DefaultLSDSmoothing.
	LSDSmoothing int
	// BandSmoothing is N of the 1/N-octave smoothing of the power spectrum
	// of s that defines the excited band (Band). It must not be negative.
	// Zero selects DefaultBandSmoothing.
	BandSmoothing int
	// BandRangeDB is the range R in dB below the largest smoothed power of
	// s within which a frequency belongs to the excited band (Band). It
	// must be positive and finite. Zero selects DefaultBandRangeDB.
	BandRangeDB float64
}

// FilterLimitFactor sets which decay times BandReport marks as limited by
// the octave filter: those shorter than FilterLimitFactor times the
// reverberation time of a unit impulse in the same band (BandReport.FilterT60).
//
// The factor is measured: a tone at the centre of a band under an envelope of
// k times the band's limit reads its T60 within 0.4 % from k = 3 on, and
// −3 % at k = 1.5; the EDT reads −4.3 % to −7.1 % at k = 3 and within 4.6 %
// from k = 4 on, where it is at least 3.3 limits long. Below 3 limits a decay
// time can be off by more than the just-noticeable 5 % of docs/research.md
// §7 because of the filter alone.
const FilterLimitFactor = 3.0

// Marks says of the two sides of a Pair whether each is marked.
type Marks struct {
	True     bool `json:"true"`
	Estimate bool `json:"estimate"`
}

// DecaySource names the range of the decay curve a reverberation time was
// taken from.
type DecaySource string

const (
	// DecayNone marks a reverberation time that could not be measured.
	DecayNone DecaySource = ""
	// DecayT30 is the slope between −5 dB and −35 dB.
	DecayT30 DecaySource = "T30"
	// DecayT20 is the slope between −5 dB and −25 dB.
	DecayT20 DecaySource = "T20"
)

// Pair holds one quantity as measured on the true and on the estimated
// impulse response, and the error of the estimate. A quantity that does not
// exist is NaN, and so is the error if either side is NaN. A quantity can be
// ±Inf (the DRR of a unit impulse is +Inf); the error is then ±Inf, or NaN
// if both sides are infinite.
type Pair struct {
	True     float64
	Estimate float64
	// Error is the error of the estimate, in the unit the field that holds
	// the Pair states.
	Error float64
}

// BandReport holds the decay times of one octave band.
type BandReport struct {
	// CenterFreq is the exact centre frequency of the band in Hz (IEC 61260,
	// base 10: 63.1 Hz for the band named 63 Hz).
	CenterFreq float64 `json:"center_hz"`
	// T60 is the reverberation time in seconds, with the error in % of the
	// true value. It is NaN where the band has no decay that can be
	// measured.
	T60 Pair `json:"t60"`
	// T60TrueFrom and T60EstimateFrom say which range of the decay curve
	// each side of T60 was taken from.
	T60TrueFrom     DecaySource `json:"t60_true_from"`
	T60EstimateFrom DecaySource `json:"t60_estimate_from"`
	// EDT is the early decay time in seconds (the slope between 0 dB and
	// −10 dB), with the error in % of the true value.
	EDT Pair `json:"edt"`
	// FilterT60 is the reverberation time in seconds that the analysis
	// reads for a unit impulse followed by 1 s of zeros at the sample rate
	// of the case: the decay of the octave filter itself (about 0.066 s at
	// 63 Hz and 0.0005 s at 8 kHz, roughly inversely proportional to the
	// centre frequency; in the top band below half the sample rate it is
	// longer, 0.0013 s at 4 kHz at 16 kHz against 0.0011 s at 48 kHz). A
	// decay time near it is that of the filter, not of the impulse
	// response. It is NaN if the band of a unit impulse has no decay that
	// can be measured.
	FilterT60 float64
	// T60FilterLimited and EDTFilterLimited mark, for the truth and for the
	// estimate, a decay time that is finite and shorter than
	// FilterLimitFactor times FilterT60. The mark is information only: the
	// value and the error stay what they are. A unit impulse followed by
	// 0.1 s of zeros or more is marked in every band; with fewer zeros the
	// analysis has no decay time in some bands, and a NaN is not marked.
	T60FilterLimited Marks
	EDTFilterLimited Marks
}

// ChannelReport holds the scores of one channel: of the impulse response
// ĥ[c] against h[c], aligned at their direct paths (definition A of
// docs/research.md §3), and of the re-synthesis against Y[c]. Unless a field
// says otherwise, an impulse response is taken from its direct path on and
// what precedes it is ignored.
type ChannelReport struct {
	// PreDelayError is the pre-delay of the estimate minus that of the
	// truth, in samples: positive if the direct path of ĥ is late.
	PreDelayError int
	// PreDelayErrorMs is PreDelayError in milliseconds.
	PreDelayErrorMs float64
	// Bands holds the decay times per octave band from 63 Hz to 8 kHz, low
	// to high. Bands whose upper edge is not below half the sample rate are
	// absent. The noise-compensated decay times of
	// measure/ir.Analyzer.AnalyzeBands are used.
	Bands []BandReport
	// DRR is the direct-to-reverberant ratio in dB, with the error in dB: the
	// energy from the direct path to Options.DRRWindowMs after it, both
	// included, over the energy after that. The window sits at PreDelay
	// (definition A), not at the largest sample as in
	// measure/ir.Analyzer.DRR, so a reflection that is louder than the direct
	// path counts as reverberant. Where the direct path is the largest sample
	// and nothing precedes it, the two agree. It is +Inf if nothing follows
	// the window and −Inf if the window holds no energy.
	DRR Pair
	// C50 and C80 are the clarity in dB, the energy of the first 50 ms and
	// 80 ms from the direct path on over the energy after them
	// (measure/ir.Analyzer.Clarity), with the error in dB.
	C50 Pair
	C80 Pair
	// EDCDistance is the mean absolute difference in dB of the two energy
	// decay curves. Each curve is the Schroeder integral of the impulse
	// response from its direct path on (measure/ir.Analyzer.SchroederIntegral,
	// without the noise compensation of the decay times, so that a noise
	// floor in ĥ counts), in dB relative to its first value, and is limited
	// from below to the floor F = Options.EDCFloorDB; past the end of an
	// impulse response the curve is at F. The mean is taken over the samples
	// at which at least one of the two curves is above F, that is from the
	// direct path to where the slower of the two has decayed by |F| dB. The
	// distance is symmetric, 0 for equal curves and at most |F|; a level
	// error of ĥ as a whole does not enter. It is NaN if either impulse
	// response has no energy from its direct path on.
	EDCDistance float64
	// NPM is the normalised projection misalignment in dB (Morgan, Benesty,
	// Sondhi 1998):
	//
	//	20·log10( ‖h − (hᵀĥ / ĥᵀĥ)·ĥ‖ / ‖h‖ )
	//
	// with the two impulse responses aligned at their direct paths and
	// continued by zeros on both sides, so that what an estimate holds
	// before its direct path counts as well. It does not depend on the
	// scale of ĥ. It is −Inf for a perfect estimate, 0 for one that is
	// orthogonal to h or has no energy, and NaN if h has no energy.
	NPM float64
	// LSDEarly and LSDLate are the log-spectral distance in dB of the early
	// and of the late part of the impulse response:
	//
	//	sqrt( mean over k of (20·log10|H[k]| − 20·log10|Ĥ[k]|)² )
	//
	// The early part runs from the direct path to Options.SplitMs after it,
	// the direct path included, and the late part from there to the end.
	// The parts are cut out without a taper, which would remove the direct
	// path at the first sample, and padded with zeros to the FFT length:
	// the smallest power of two that holds the longer of the two parts and
	// gives a bin spacing of at most a quarter of the lowest frequency
	// compared. The mean runs over the bins from 44.7 Hz to 11.2 kHz, the
	// outer edges of the octave bands from 63 Hz to 8 kHz, or to half the
	// sample rate if that is lower. Each spectrum is limited from below to
	// 120 dB under its largest bin in that range. The distance is NaN if
	// the part of either impulse response is empty or has no energy. A
	// level error of ĥ as a whole enters both distances in full.
	LSDEarly float64
	LSDLate  float64
	// LSDEarlySmoothed and LSDLateSmoothed are the same distances with both
	// power spectra smoothed in 1/N octave (N = Options.LSDSmoothing) before
	// the logarithm, by spectrum.SmoothFractionalOctave: each bin becomes
	// the mean power of the bins within ±1/(2N) octave of it. The bins
	// outside the range compared enter the means of the bins near its
	// edges, so every bin of the range is averaged over its full band,
	// unless the band reaches half the sample rate, where the mean is over
	// the bins that exist. The floor of 120 dB under the largest bin, the
	// parts, the FFT length and the range are those of LSDEarly and
	// LSDLate, and so are the cases in which the distance is NaN.
	//
	// On raw bins a noise-like tail has the level of a Rayleigh magnitude in
	// every bin, and two realisations of one tail differ by about 7.9 dB
	// (7.7 to 8.3 dB late on the Polack tails of the tests) although their
	// statistics are the same. The smoothing averages that
	// spread out, so these distances separate an estimate of the same
	// statistics from one of another decay or level. A level error that is
	// the same in all bins enters in full, as in LSDEarly and LSDLate.
	LSDEarlySmoothed float64
	LSDLateSmoothed  float64
	// NPMBand, DRRBand, LSDEarlyBand, LSDLateBand, LSDEarlySmoothedBand
	// and LSDLateSmoothedBand are the scores of h and ĥ after both are
	// limited in the same way to the band that s excites (Report.Band): no
	// blind method recovers h where s has no energy (docs/research.md §1.2),
	// and an estimate that is right there and wrong elsewhere is as good as
	// the data allow. The whole-band scores above keep their meaning. With
	// every frequency excited, as for a unit impulse as s, each equals its
	// whole-band twin: the log-spectral distances and the DRR exactly, the
	// NPM up to rounding (1e-13 dB in the tests).
	//
	// NPMBand is the NPM in dB over the excited frequencies. The two
	// responses are aligned at their direct paths and continued by zeros as
	// for NPM, and transformed on one FFT grid that holds the aligned span of
	// both, the smallest power of two. Over the excited bins B, a bin with a
	// mirror counted twice and the bins at 0 Hz and half the sample rate
	// once,
	//
	//	hh = Σ_B |H|²,  he = Re Σ_B H·conj(Ĥ),  ee = Σ_B |Ĥ|²,  g = he/ee
	//	NPMBand = 10·log10( Σ_B |H − g·Ĥ|² / hh )
	//
	// with the residual summed bin by bin, so that a perfect estimate reads
	// −Inf. It does not depend on the scale of ĥ. It is NaN if the band
	// holds no bin of the grid or h has no energy in it, and 0 if ĥ has
	// none there.
	NPMBand float64
	// DRRBand is the DRR in dB of both responses after each is limited to
	// the band, with the error in dB: each whole response, what precedes
	// its direct path included, is transformed on one FFT grid for both,
	// the smallest power of two that holds twice the longer response, the
	// bins outside the band are set to zero, and the DRR is measured on the
	// result as DRR is, from the direct path on, up to halfway into the
	// padding of the longer response. The truth is thus smeared exactly as an
	// ideal estimate that only knows the band is: DRRBand.True is the DRR of
	// the band-limited h, not that of h. Limited to a band of width W the
	// direct path is a pulse that rings on both sides for about 1/W, so the
	// window of 2.5 ms cuts it where the band is narrow. If every bin of the
	// grid is excited the response is measured as it is, and DRRBand equals
	// DRR. Each side is NaN if the band holds no bin of its grid or the
	// response has no energy from its direct path on, and ±Inf as for DRR.
	DRRBand Pair
	// LSDEarlyBand and LSDLateBand are LSDEarly and LSDLate with the mean
	// over the excited bins of the range only. The parts, the FFT length,
	// the range and the floor of 120 dB are those of LSDEarly and LSDLate,
	// the floor taken under the largest excited bin of the range.
	//
	// LSDEarlySmoothedBand and LSDLateSmoothedBand are the smoothed
	// distances over the excited bins of the range, each smoothed over the
	// excited bins only: it becomes the mean power of the excited bins
	// within ±1/(2N) octave of it (N = Options.LSDSmoothing). A mean that
	// included the bins where s has no energy would read an estimate that is
	// right in the band low by the share of such bins.
	//
	// The four are NaN where their whole-band twin is NaN, if no bin of the
	// range is excited, and if either part has no energy in the excited
	// bins of the range.
	LSDEarlyBand         float64
	LSDLateBand          float64
	LSDEarlySmoothedBand float64
	LSDLateSmoothedBand  float64
	// Resynthesis is the re-synthesis error in dB:
	//
	//	20·log10( ‖y − ŝ * ĥ‖ / ‖y‖ )
	//
	// with y and ŝ * ĥ both starting at sample 0 and the shorter one
	// continued by zeros. It needs no alignment: delay moved between ŝ and
	// ĥ leaves the convolution unchanged. For the true pair it is the level
	// of the noise in y. Without noise it is −Inf only where the convolution
	// is exact; the FFT convolution of longer signals leaves about −300 dB.
	// It is NaN if y has no energy.
	Resynthesis float64
}

// Report is the result of Score for one estimate.
type Report struct {
	// SampleRate is the sample rate in Hz of the case.
	SampleRate int
	// SISDR is the scale-invariant signal-to-distortion ratio of ŝ in dB
	// (Le Roux, Wisdom, Erdogan, Hershey 2019):
	//
	//	10·log10( ‖α·s‖² / ‖ŝ − α·s‖² ),  α = ŝᵀs / sᵀs
	//
	// with ŝ delayed by the pre-delay error of channel 0 and both signals
	// continued by zeros where the other one has samples. It does not
	// depend on the scale of ŝ. It is +Inf for a perfect estimate and NaN
	// if s or ŝ has no energy.
	SISDR float64
	// Band is the band that s excites, the same for every channel; the
	// band-restricted scores of ChannelReport compare h and ĥ there only.
	Band Band
	// Channels holds one report per channel of the observation.
	Channels []ChannelReport
}

// Score compares the estimate with the truth and returns one ChannelReport
// per channel, plus the SI-SDR of ŝ.
//
// Both impulse responses are read by definition A of docs/research.md §3:
// they contain the direct path, at the sample index PreDelay names, and they
// are compared with those two samples aligned. The room-acoustic quantities,
// the decay curve and the spectra are taken from that sample on; the NPM
// also counts what a response holds before it. The difference of the
// pre-delays is reported as ChannelReport.PreDelayError and enters no other
// value. ŝ is delayed by the pre-delay error of channel 0, the reference
// channel of the normalisation, before it is compared with s. No lag is
// searched.
//
// A quantity that does not exist for the given input is NaN in the report:
// the reverberation time of a unit impulse of one sample, the late spectrum
// of an impulse response that ends before the split. A unit impulse that is
// followed by zeros is not such a case: its decay times are those of the
// octave filters (about 0.07 s at 63 Hz once 0.1 s of zeros follow), and
// BandReport marks them (T60FilterLimited, EDTFilterLimited). Score returns an error only for input
// that is not a case at all: a nil argument, a sample rate that is not
// positive, an empty signal, channel counts that do not agree, a pre-delay
// outside its impulse response, a sample that is not finite, or an option
// out of range.
func Score(truth *Truth, estimate *Estimate, opts Options) (*Report, error) {
	cfg, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	err = validate(truth, estimate)
	if err != nil {
		return nil, err
	}

	fs := float64(truth.SampleRate)
	a := analysis{
		cfg:     cfg,
		fs:      fs,
		an:      mir.NewAnalyzer(fs),
		octaves: bank.Octave(1, fs, bank.WithFrequencyRange(bandLowHz, bandHighHz)),
	}

	a.filterT60 = a.filterDecay(truth.SampleRate)

	a.band, err = excitedBand(truth.S, fs, cfg.bandFraction, cfg.bandRangeDB)
	if err != nil {
		return nil, err
	}

	report := &Report{
		SampleRate: truth.SampleRate,
		Band:       a.band,
		SISDR:      siSDR(truth.S, estimate.S, estimate.PreDelay[0]-truth.PreDelay[0]),
		Channels:   make([]ChannelReport, len(truth.H)),
	}

	for c := range truth.H {
		pre, preHat := truth.PreDelay[c], estimate.PreDelay[c]
		ch := a.compare(truth.H[c][pre:], estimate.H[c][preHat:])

		ch.PreDelayError = preHat - pre
		ch.PreDelayErrorMs = 1000 * float64(preHat-pre) / fs
		ch.NPM = npm(truth.H[c], pre, estimate.H[c], preHat)
		ch.NPMBand = npmBand(truth.H[c], pre, estimate.H[c], preHat, a.band, fs)
		n, end := drrGrid(len(truth.H[c]), len(estimate.H[c]))
		ch.DRRBand = difference(a.drrBand(truth.H[c], pre, n, end), a.drrBand(estimate.H[c], preHat, n, end))

		ch.Resynthesis, err = resynthesisError(truth.Y[c], estimate.S, estimate.H[c])
		if err != nil {
			return nil, fmt.Errorf("metrics: re-synthesis of channel %d: %w", c, err)
		}

		report.Channels[c] = ch
	}

	return report, nil
}

// config holds the resolved options.
type config struct {
	splitMs     float64
	drrWindowMs float64
	edcFloorDB  float64
	lsdFraction int
	// bandFraction and bandRangeDB are N and R of Band.
	bandFraction int
	bandRangeDB  float64
}

// resolve validates the options and fills in the defaults.
func (o Options) resolve() (config, error) {
	cfg := config{
		splitMs:     DefaultSplitMs,
		drrWindowMs: mir.DefaultDRRWindowMs,
		edcFloorDB:  DefaultEDCFloorDB,
		lsdFraction: DefaultLSDSmoothing,

		bandFraction: DefaultBandSmoothing,
		bandRangeDB:  DefaultBandRangeDB,
	}

	switch {
	case o.SplitMs != 0 && !positiveFinite(o.SplitMs):
		return cfg, fmt.Errorf("metrics: split of %g ms must be positive and finite", o.SplitMs)
	case o.DRRWindowMs != 0 && !positiveFinite(o.DRRWindowMs):
		return cfg, fmt.Errorf("metrics: DRR window of %g ms must be positive and finite", o.DRRWindowMs)
	case o.EDCFloorDB != 0 && !(o.EDCFloorDB < 0 && o.EDCFloorDB >= minEDCFloorDB):
		return cfg, fmt.Errorf("metrics: EDC floor of %g dB must be negative and not below %g dB", o.EDCFloorDB, minEDCFloorDB)
	case o.LSDSmoothing < 0:
		return cfg, fmt.Errorf("metrics: LSD smoothing of 1/%d octave must not be negative", o.LSDSmoothing)
	case o.BandSmoothing < 0:
		return cfg, fmt.Errorf("metrics: band smoothing of 1/%d octave must not be negative", o.BandSmoothing)
	case o.BandRangeDB != 0 && !positiveFinite(o.BandRangeDB):
		return cfg, fmt.Errorf("metrics: band range of %g dB must be positive and finite", o.BandRangeDB)
	}

	if o.SplitMs != 0 {
		cfg.splitMs = o.SplitMs
	}

	if o.DRRWindowMs != 0 {
		cfg.drrWindowMs = o.DRRWindowMs
	}

	if o.EDCFloorDB != 0 {
		cfg.edcFloorDB = o.EDCFloorDB
	}

	if o.LSDSmoothing != 0 {
		cfg.lsdFraction = o.LSDSmoothing
	}

	if o.BandSmoothing != 0 {
		cfg.bandFraction = o.BandSmoothing
	}

	if o.BandRangeDB != 0 {
		cfg.bandRangeDB = o.BandRangeDB
	}

	return cfg, nil
}

func positiveFinite(v float64) bool {
	return v > 0 && !math.IsInf(v, 1)
}

// validate checks that truth and estimate form a case that can be scored.
func validate(truth *Truth, estimate *Estimate) error {
	switch {
	case truth == nil:
		return errors.New("metrics: the truth is nil")
	case estimate == nil:
		return errors.New("metrics: the estimate is nil")
	case truth.SampleRate <= 0:
		return fmt.Errorf("metrics: sample rate %d must be positive", truth.SampleRate)
	case len(truth.Y) != len(truth.H):
		return fmt.Errorf("metrics: the truth has %d impulse responses and %d observed channels", len(truth.H), len(truth.Y))
	case len(estimate.H) != len(truth.H):
		return fmt.Errorf("metrics: the estimate has %d impulse responses, the truth has %d", len(estimate.H), len(truth.H))
	}

	err := validateSignal("s", truth.S)
	if err != nil {
		return err
	}

	err = validateSignal("ŝ", estimate.S)
	if err != nil {
		return err
	}

	err = validateResponses("h", truth.H, truth.PreDelay)
	if err != nil {
		return err
	}

	err = validateResponses("ĥ", estimate.H, estimate.PreDelay)
	if err != nil {
		return err
	}

	for c, y := range truth.Y {
		err = validateSignal(fmt.Sprintf("y of channel %d", c), y)
		if err != nil {
			return err
		}
	}

	return nil
}

// validateResponses checks the impulse responses of one side and their
// pre-delays.
func validateResponses(name string, h [][]float64, preDelay []int) error {
	if len(h) == 0 || len(h) != len(preDelay) {
		return fmt.Errorf("metrics: %s has %d channels and %d pre-delays", name, len(h), len(preDelay))
	}

	for c, x := range h {
		err := validateSignal(fmt.Sprintf("%s of channel %d", name, c), x)
		if err != nil {
			return err
		}

		if preDelay[c] < 0 || preDelay[c] >= len(x) {
			return fmt.Errorf("metrics: pre-delay %d of %s of channel %d is outside its %d samples", preDelay[c], name, c, len(x))
		}
	}

	return nil
}

// validateSignal checks that x is not empty and finite.
func validateSignal(name string, x []float64) error {
	if len(x) == 0 {
		return fmt.Errorf("metrics: %s is empty", name)
	}

	for i, v := range x {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("metrics: %s is not finite at sample %d", name, i)
		}
	}

	return nil
}
