package synth

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const (
	// The octave bands in which Params.T60 is given, by nominal centre
	// frequency in Hz (IEC 61260, base 10), as metrics.Score reports them.
	bandLowHz  = 63.0
	bandHighHz = 8000.0

	// DefaultGap is the default time in seconds from the direct path before
	// which no reflection arrives (Options.Gap): twice the 2.5 ms direct-sound window of
	// algo-dsp/measure/ir (DefaultDRRWindowMs), so that the first reflection
	// lies a whole window clear of it. It is a choice of this package, not a
	// value from the literature; bench.PolackIR uses the same gap.
	DefaultGap = 0.005
	// DefaultMixingTime is the default time in seconds from the direct path
	// to the mixing time (Options.MixingTime). It lies within the 20 to
	// 80 ms that docs/research.md §1.1 gives as typical. Measured on the
	// responses of this package with the normalised echo density of Abel and
	// Huang (2006, 20 ms window, in a probe outside this repository), the
	// noise tail reads 0.12 at 5 ms, 0.55 at 10 ms, 0.83 at 20 ms and 1.0
	// from 40 ms on (T60 1 s, 10 seeds): the response turns from separate
	// pulses into a dense, Gaussian-like signal at about the mixing time.
	DefaultMixingTime = 0.05
	// DefaultDecayDB is the default decay in dB at which the response ends
	// (Options.DecayDB): the decay that defines the reverberation time
	// (ISO 3382-1), so that the response lasts as long as its longest T60.
	DefaultDecayDB = 60.0
	// VelvetDensity is the pulse density in pulses per second of the velvet
	// tail (TailVelvet). Välimäki and Prawda (2021) report that velvet noise
	// of 2000 pulses per second sounds as smooth as Gaussian noise. After the
	// band split of this package a tail of 2000 pulses per second reads a
	// normalised echo density (Abel and Huang 2006, 20 ms window) of only
	// 0.70 to 0.73 from 60 ms on: in the high bands, which hold most of the
	// energy of a white tail, the filtered pulses do not overlap. Of the
	// densities tried (1000, 2000, 3000, 4000, 5000, 6000 and 8000 per
	// second, T60 1 s, 10 seeds, measured in a probe outside this
	// repository), 5000 is the lowest whose tail reads an echo density of
	// about 1, as the noise tail does: 0.96 at 50 ms and 0.99 to 1.02 from
	// 60 ms on, where 4000 reads 0.92 to 0.97.
	VelvetDensity = 5000.0

	// DefaultCalibrationPasses is the default number of calibration passes
	// (Options.Calibration): see the package comment.
	DefaultCalibrationPasses = 2
	// NoCalibration, as Options.Calibration, turns the calibration off:
	// the response is synthesised once, from Params.T60, at the length that
	// Params.T60 needs.
	NoCalibration = -1
	// MaxCalibrationPasses is the largest number of calibration passes that
	// Options.Calibration accepts.
	MaxCalibrationPasses = 16

	// maxDuration is the longest response in seconds after the direct path
	// that Synthesize renders.
	maxDuration = 60.0
)

// Resolution selects the bands in which the decay is synthesised.
type Resolution int

const (
	// ResolutionThirdOctave synthesises in the third-octave bands of
	// dsp/filter/bank that tile the octave bands of Bands, three per
	// octave, with a T60 interpolated linearly in log T60 over log
	// frequency between the centres of the octave bands (see the package
	// comment). It is the default.
	ResolutionThirdOctave Resolution = iota
	// ResolutionOctave synthesises in the octave bands of Bands, each with
	// the T60 of its band, so that the decay time steps at the band edges:
	// the construction before the third-octave bands.
	ResolutionOctave
)

// String returns "third-octave" or "octave".
func (r Resolution) String() string {
	switch r {
	case ResolutionThirdOctave:
		return "third-octave"
	case ResolutionOctave:
		return "octave"
	default:
		return fmt.Sprintf("Resolution(%d)", int(r))
	}
}

// Tail selects the carrier of the late part.
type Tail int

const (
	// TailNoise is band-filtered white noise (Moorer 1979; Polack 1988), a
	// carrier on every sample. It is the default.
	TailNoise Tail = iota
	// TailVelvet is band-filtered velvet noise (Välimäki et al. 2017): one
	// pulse of random sign in every period of fs/VelvetDensity samples.
	TailVelvet
)

// String returns "noise" or "velvet".
func (t Tail) String() string {
	switch t {
	case TailNoise:
		return "noise"
	case TailVelvet:
		return "velvet"
	default:
		return fmt.Sprintf("Tail(%d)", int(t))
	}
}

// Carrier selects what is done to each band signal before its envelope is
// applied.
type Carrier int

const (
	// CarrierEqualised divides each band signal, from the mixing time on, by
	// its RMS over a sliding window and multiplies it by the mean power of
	// the band, so that its short-time energy is nearly constant before the
	// envelope makes it decay. The window is centred and lasts about four
	// periods of the centre frequency of the band (of the edge frequency for
	// the two outer bands; 2·⌊w/2⌋+1 samples for w samples of four periods),
	// and at least four grid periods of the carrier (one
	// sample for the noise tail, fs/VelvetDensity for the velvet tail), so
	// that it spans several velvet pulses. It is the default: over flat T60
	// of 0.3, 0.6, 1.2, 2 and 3 s and a tilted one (0.72 s at 63 Hz to
	// 0.42 s at 8 kHz), 40 seeds each at a DRR of 0 dB, the largest error
	// of the T60 that measure/ir reads (T30, else T20) is 30.1 % for the
	// noise tail and 21.7 % for the velvet tail, against 46.3 % and 24.8 %
	// with CarrierPlain, each at 63 Hz for the decay of 0.3 s. Over the
	// first 20 of these seeds alone the plain velvet tail reads the smaller
	// error (18.0 % against 21.7 %); the default is one for both tails, and
	// over both it is the equalised carrier in either count.
	//
	// The division is an amplitude modulation by a gain that varies over
	// about the window, so it widens the spectrum of the band by about a
	// quarter of its centre frequency; the white start of the tail holds
	// within the tolerance of the tests. It makes the band signal less
	// peaky: see the excess kurtosis that the tests log.
	CarrierEqualised Carrier = iota
	// CarrierPlain leaves each band signal as the band filter gives it: a
	// stationary carrier times the envelope, as in the literature.
	CarrierPlain
)

// String returns "equalised" or "plain".
func (c Carrier) String() string {
	switch c {
	case CarrierEqualised:
		return "equalised"
	case CarrierPlain:
		return "plain"
	default:
		return fmt.Sprintf("Carrier(%d)", int(c))
	}
}

// Params are the room parameters an impulse response is synthesised from.
// They hold one reverberation time per octave band and nothing about the
// shape of the decay: a decay that is not exponential (a double slope, the
// non-exponential decays that Fagerström et al. 2024 model with dark velvet
// noise) cannot be given.
type Params struct {
	// SampleRate is the sample rate in Hz.
	SampleRate int
	// T60 is the reverberation time in seconds, one value for all bands or
	// one value per band of Bands(SampleRate), low to high. Every value must
	// be positive and finite.
	//
	// The T60 of a band is the decay time that the octave-band analysis of
	// metrics.Measure with its default options reads from the response:
	// the noise-compensated T30 of algo-dsp/measure/ir, else its T20, in
	// the octave band of bank.Octave with Butterworth filters of order 4.
	// It is not the time constant of an envelope. With the default
	// calibration (Options.Calibration) the response is made to read these
	// values; how close it comes is measured in the tests and stated in the
	// package comment. Without calibration T60 sets the decay of the
	// envelopes, and the reading differs from it where the decay time
	// changes between neighbouring bands, since the octave filter of the
	// analysis passes part of the neighbour.
	T60 []float64
	// DRR is the direct-to-reverberant ratio in dB: the energy of the direct
	// path over the energy of everything after it. +Inf gives the unit
	// impulse alone; NaN and −Inf are errors, and so is a finite DRR so
	// large that the tail would vanish in float64 (about 3000 dB).
	DRR float64
	// PreDelay is the sample index of the direct path, not negative.
	PreDelay int
}

// Options sets how the impulse response is synthesised. The zero value
// selects the defaults.
type Options struct {
	// Tail selects the carrier of the late part. Zero selects TailNoise.
	Tail Tail
	// Carrier selects what is done to each band signal before its envelope.
	// Zero selects CarrierEqualised.
	Carrier Carrier
	// Resolution selects the bands of the synthesis. Zero selects
	// ResolutionThirdOctave.
	Resolution Resolution
	// Calibration is the number of calibration passes per channel, from 1
	// to MaxCalibrationPasses: after the first synthesis, each pass reads
	// the T60 of the response with metrics.Measure and synthesises again
	// with the same carriers and corrected envelopes (see the package
	// comment). Zero selects DefaultCalibrationPasses; NoCalibration turns
	// the calibration off. With calibration the band signals of every
	// channel are kept between the passes, over twice the length of the
	// response: 26 bands of 8 bytes per sample at 48 kHz, about 60 MB per
	// channel for a T60 of 3 s.
	Calibration int
	// MixingTime is the time in seconds from the direct path at which the
	// early part has become dense, later than Gap. Zero selects
	// DefaultMixingTime.
	MixingTime float64
	// Gap is the time in seconds from the direct path before which nothing
	// arrives: the response is zero between the direct path and the gap,
	// the grid of the early part starts at the gap, and the first
	// reflection is the first pulse of it that is kept (see the package
	// comment), at or after the gap. Rounded to samples, it must be longer
	// than the 2.5 ms direct-sound window of measure/ir.Analyzer.DRR, also
	// rounded to samples, so that the DRR that measure/ir reads with its
	// default window is the DRR of Params. Zero selects DefaultGap.
	Gap float64
	// Channels is the number of channels, 1 or 2. Zero selects 1.
	Channels int
	// Seed selects the random carriers. Equal parameters, options and seeds
	// give equal samples on one platform.
	Seed int64
	// DecayDB is the decay in dB, after the direct path, at which the slowest
	// band ends: the response lasts DecayDB/60 times the longest T60 after
	// the direct path, with calibration the longest of Params.T60 and of the
	// calibrated values (see Synthesize). It must be positive. Zero selects
	// DefaultDecayDB.
	DecayDB float64
}

// Bands returns the exact centre frequencies in Hz of the octave bands in
// which Params.T60 is given at the given sample rate: the bands of
// bank.Octave(1, sampleRate) from 63 Hz to 8 kHz (IEC 61260, base 10, so
// 63.1 Hz to 7943 Hz) whose upper edge lies below half the sample rate.
// These are the bands of metrics.Score. At 48 kHz and 44.1 kHz there are
// eight, at 16 kHz seven. It returns nil for a sample rate that is not
// positive.
func Bands(sampleRate int) []float64 {
	if sampleRate <= 0 {
		return nil
	}

	b := octaves(float64(sampleRate))
	out := make([]float64, b.NumBands())

	for i, band := range b.Bands() {
		out[i] = band.CenterFreq
	}

	return out
}

// octaves returns the octave bank of Params.T60 at the sample rate fs, with
// the default filters of dsp/filter/bank (Butterworth of order 4).
func octaves(fs float64) *bank.Bank {
	return bank.Octave(1, fs, bank.WithFrequencyRange(bandLowHz, bandHighHz))
}

// config holds validated parameters and options.
type config struct {
	fs       float64
	t60      []float64 // per band of Bands
	drr      float64
	pre      int
	tail     Tail
	carrier  Carrier
	res      Resolution
	passes   int // calibration passes, 0 for none
	gap      int // samples after the direct path
	mix      int // samples after the direct path
	channels int
	seed     int64
	length   int     // samples from the direct path on, the direct path included
	decay    float64 // Options.DecayDB, resolved
	// render is the number of samples from the direct path on of the band
	// signals: length without calibration, with it enough for the longest
	// T60 that the calibration may ask (maxAskedRatio times the longest
	// target), up to maxDuration.
	render int
}

// resolve validates p and o and fills in the defaults.
func resolve(p Params, o Options) (config, error) {
	cfg := config{}

	if p.SampleRate <= 0 {
		return cfg, fmt.Errorf("synth: sample rate %d Hz must be positive", p.SampleRate)
	}

	fs := float64(p.SampleRate)
	bands := len(Bands(p.SampleRate))

	switch {
	case bands == 0:
		return cfg, fmt.Errorf("synth: sample rate %d Hz has no octave band from 63 Hz on below half of it", p.SampleRate)
	case len(p.T60) != 1 && len(p.T60) != bands:
		return cfg, fmt.Errorf("synth: T60 needs 1 or %d values at %d Hz, got %d", bands, p.SampleRate, len(p.T60))
	case math.IsNaN(p.DRR) || math.IsInf(p.DRR, -1):
		return cfg, fmt.Errorf("synth: DRR of %g dB must be a number or +Inf", p.DRR)
	case p.PreDelay < 0:
		return cfg, fmt.Errorf("synth: pre-delay of %d samples must not be negative", p.PreDelay)
	case float64(p.PreDelay) > maxDuration*fs:
		return cfg, fmt.Errorf("synth: pre-delay of %d samples is longer than the %g s Synthesize renders", p.PreDelay, maxDuration)
	case o.Tail == TailVelvet && fs < VelvetDensity:
		return cfg, fmt.Errorf("synth: the velvet tail of %g pulses per second needs a sample rate of at least %g Hz, got %d Hz",
			VelvetDensity, VelvetDensity, p.SampleRate)
	case o.Tail != TailNoise && o.Tail != TailVelvet:
		return cfg, fmt.Errorf("synth: tail %d is not a Tail", int(o.Tail))
	case o.Carrier != CarrierEqualised && o.Carrier != CarrierPlain:
		return cfg, fmt.Errorf("synth: carrier %d is not a Carrier", int(o.Carrier))
	case o.Resolution != ResolutionThirdOctave && o.Resolution != ResolutionOctave:
		return cfg, fmt.Errorf("synth: resolution %d is not a Resolution", int(o.Resolution))
	case o.Calibration < NoCalibration || o.Calibration > MaxCalibrationPasses:
		return cfg, fmt.Errorf("synth: %d calibration passes, want 1 to %d, 0 for the default or %d for none",
			o.Calibration, MaxCalibrationPasses, NoCalibration)
	case o.Channels < 0 || o.Channels > 2:
		return cfg, fmt.Errorf("synth: %d channels, want 1 or 2", o.Channels)
	case !nonNegativeFinite(o.Gap):
		return cfg, fmt.Errorf("synth: gap of %g s must be finite and not negative", o.Gap)
	case !nonNegativeFinite(o.MixingTime):
		return cfg, fmt.Errorf("synth: mixing time of %g s must be finite and not negative", o.MixingTime)
	case !nonNegativeFinite(o.DecayDB):
		return cfg, fmt.Errorf("synth: decay of %g dB must be finite and not negative", o.DecayDB)
	}

	cfg.t60 = make([]float64, bands)
	longest := 0.0

	for b := range cfg.t60 {
		v := p.T60[min(b, len(p.T60)-1)]
		switch {
		case !(v > 0) || math.IsInf(v, 1):
			return cfg, fmt.Errorf("synth: T60 of %g s in band %d must be positive and finite", v, b)
		case v*fs < 1:
			return cfg, fmt.Errorf("synth: T60 of %g s in band %d is shorter than one sample", v, b)
		}

		cfg.t60[b] = v
		longest = math.Max(longest, v)
	}

	gap, mix, decay := DefaultGap, DefaultMixingTime, DefaultDecayDB
	if o.Gap != 0 {
		gap = o.Gap
	}

	if o.MixingTime != 0 {
		mix = o.MixingTime
	}

	if o.DecayDB != 0 {
		decay = o.DecayDB
	}

	// The first reflection must lie after the direct-sound window of
	// measure/ir.Analyzer.DRR, which ends DefaultDRRWindowMs after the
	// direct path, rounded to samples. Both durations are bounded before the
	// conversion to int.
	window := int(math.Round(mir.DefaultDRRWindowMs * 1e-3 * fs))

	switch {
	case gap > maxDuration:
		return cfg, fmt.Errorf("synth: gap of %g s is longer than the %g s Synthesize renders", gap, maxDuration)
	case mix > maxDuration:
		return cfg, fmt.Errorf("synth: mixing time of %g s is longer than the %g s Synthesize renders", mix, maxDuration)
	}

	cfg.gap = int(math.Round(gap * fs))
	cfg.mix = int(math.Round(mix * fs))

	switch {
	case cfg.gap <= window:
		return cfg, fmt.Errorf("synth: gap of %g s is %d samples, not more than the %d samples of the %g ms direct window of measure/ir",
			gap, cfg.gap, window, mir.DefaultDRRWindowMs)
	case cfg.mix <= cfg.gap:
		return cfg, fmt.Errorf("synth: mixing time of %g s must be later than the gap of %g s", mix, gap)
	}

	duration := decay / 60 * longest
	if duration > maxDuration {
		return cfg, fmt.Errorf("synth: a T60 of %g s and a decay of %g dB give %g s, longer than the %g s Synthesize renders",
			longest, decay, duration, maxDuration)
	}

	cfg.fs = fs
	cfg.drr = p.DRR
	cfg.pre = p.PreDelay
	cfg.tail = o.Tail
	cfg.carrier = o.Carrier
	cfg.res = o.Resolution

	switch o.Calibration {
	case 0:
		cfg.passes = DefaultCalibrationPasses
	case NoCalibration:
		cfg.passes = 0
	default:
		cfg.passes = o.Calibration
	}

	cfg.channels = max(1, o.Channels)
	cfg.seed = o.Seed
	cfg.decay = decay
	cfg.length = max(cfg.mix, int(math.Round(duration*fs))) + 1
	cfg.render = cfg.length

	if cfg.passes > 0 {
		longer := math.Min(maxAskedRatio*duration, maxDuration)
		cfg.render = max(cfg.length, int(math.Round(longer*fs))+1)
	}

	return cfg, nil
}

func nonNegativeFinite(v float64) bool {
	return v >= 0 && !math.IsInf(v, 1)
}

// ErrPeak is returned, wrapped with the level, the time and the parameter to
// change, when a sample after the direct path would reach the magnitude of
// the direct path. Synthesize neither clips nor rescales: the direct path
// stays 1.0.
var ErrPeak = errors.New("synth: a sample after the direct path reaches the level of the direct path")
