package dereverb

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-vecmath"
)

// Errors returned for input the package cannot use.
var (
	// ErrSampleRate is returned for a sample rate that is not positive or too
	// low for an octave band.
	ErrSampleRate = errors.New("dereverb: sample rate out of range")
	// ErrEmpty is returned for an empty signal.
	ErrEmpty = errors.New("dereverb: the signal is empty")
	// ErrNonFinite is returned for a signal that holds NaN or ±Inf.
	ErrNonFinite = errors.New("dereverb: the signal holds NaN or Inf")
	// ErrRoom is returned for a T60 or a DRR out of range.
	ErrRoom = errors.New("dereverb: room parameter out of range")
	// ErrOption is returned for an option out of range.
	ErrOption = errors.New("dereverb: option out of range")
)

// Model selects how the late reverberation is estimated.
type Model int

const (
	// ModelEnergy uses the T60 and the DRR (Habets, Gannot and Cohen 2009). It
	// is the default.
	ModelEnergy Model = iota
	// ModelLebart uses the T60 alone (Lebart, Boucher and Denbigh 2001).
	ModelLebart
)

// String returns "energy" or "lebart".
func (m Model) String() string {
	switch m {
	case ModelEnergy:
		return "energy"
	case ModelLebart:
		return "lebart"
	default:
		return fmt.Sprintf("Model(%d)", int(m))
	}
}

const (
	// DefaultMaxAttenuationDB is the default of Options.MaxAttenuationDB.
	DefaultMaxAttenuationDB = 12.0
	// DefaultFrameSeconds is the default of Options.FrameSeconds: 4096 samples
	// at 48 kHz.
	DefaultFrameSeconds = 4096.0 / 48000
	// DefaultNeighbourWeight is the default of Options.NeighbourWeight.
	DefaultNeighbourWeight = 0.3
	// DefaultRiseSeconds is the default of Options.RiseSeconds: a weight of 0.3
	// per hop of 1024 samples at 48 kHz.
	DefaultRiseSeconds = 0.01772
	// NoSmoothing, as Options.NeighbourWeight or Options.RiseSeconds, turns
	// that smoothing off.
	NoSmoothing = -1

	// overlap is the number of hops in a frame.
	overlap = 4
	// maxFrame is the longest frame in samples that stft.InverseStream takes.
	maxFrame = 1 << 16
)

// Options sets how the reverberation is suppressed. The zero value selects the
// defaults, which were chosen together on the development set of bench.
type Options struct {
	// Amount scales the attenuation in dB of every bin, from 0 to 1: the gain
	// that is applied is the gain of the rule to the power of Amount. 1 is the
	// whole suppression; at 0 the output equals the input sample for sample.
	// nil selects 1. It is a pointer so that a 0 that the caller sets, from a
	// slider for example, is not taken for a field that is not set.
	Amount *float64
	// MaxAttenuationDB is the largest attenuation of a bin in dB at an Amount
	// of 1; positive, +Inf for no limit. Zero selects
	// DefaultMaxAttenuationDB.
	MaxAttenuationDB float64
	// Model selects the estimate of the late reverberation.
	Model Model
	// Rule is the gain rule. Zero selects restoration.GainSubtraction;
	// restoration.GainWiener is the other one that is accepted, without the
	// decision-directed estimate.
	Rule restoration.GainRule
	// FrameSeconds is the length of a frame in seconds, rounded to the nearest
	// power of two in samples, with a hop of a quarter of it. Zero selects
	// DefaultFrameSeconds.
	FrameSeconds float64
	// NeighbourWeight is the share, up to 1, of a gain that is the mean over
	// the five bins around it. Zero selects DefaultNeighbourWeight,
	// NoSmoothing none.
	NeighbourWeight float64
	// RiseSeconds is the time constant with which a gain rises. Zero selects
	// DefaultRiseSeconds, NoSmoothing a gain that opens at once.
	RiseSeconds float64
}

// config holds validated options.
type config struct {
	amount    float64
	nfft, hop int
	model     Model
	gain      restoration.SpectralGainConfig
}

// resolve validates the options and fills in the defaults.
func (o Options) resolve(sampleRate int) (config, error) {
	cfg := config{amount: 1, model: o.Model}

	if o.Amount != nil {
		cfg.amount = *o.Amount
	}

	attenuation := orDefault(o.MaxAttenuationDB, DefaultMaxAttenuationDB)
	frame := orDefault(o.FrameSeconds, DefaultFrameSeconds) * float64(sampleRate)
	neighbours := orDefault(o.NeighbourWeight, DefaultNeighbourWeight)
	rise := orDefault(o.RiseSeconds, DefaultRiseSeconds)

	rule := o.Rule
	if rule == 0 {
		rule = restoration.GainSubtraction
	}

	switch {
	case !(cfg.amount >= 0 && cfg.amount <= 1):
		return cfg, fmt.Errorf("%w: amount %g outside 0 to 1", ErrOption, cfg.amount)
	case !(attenuation > 0):
		return cfg, fmt.Errorf("%w: largest attenuation of %g dB", ErrOption, attenuation)
	case o.Model != ModelEnergy && o.Model != ModelLebart:
		return cfg, fmt.Errorf("%w: %v", ErrOption, o.Model)
	case rule != restoration.GainSubtraction && rule != restoration.GainWiener:
		return cfg, fmt.Errorf("%w: gain rule %v", ErrOption, rule)
	case !(frame >= 2*overlap && frame <= maxFrame):
		return cfg, fmt.Errorf("%w: a frame of %g samples, want %d to %d", ErrOption, frame, 2*overlap, maxFrame)
	case neighbours != NoSmoothing && !(neighbours >= 0 && neighbours <= 1):
		return cfg, fmt.Errorf("%w: neighbour weight %g outside 0 to 1", ErrOption, neighbours)
	case rise != NoSmoothing && !(rise >= 0 && !math.IsInf(rise, 1)):
		return cfg, fmt.Errorf("%w: rise time of %g s", ErrOption, rise)
	}

	cfg.nfft = 1 << int(math.Round(math.Log2(frame)))
	cfg.hop = cfg.nfft / overlap

	weight := 0.0
	if rise > 0 {
		weight = math.Exp(-float64(cfg.hop) / (rise * float64(sampleRate)))
	}

	if !(weight < 1) {
		return cfg, fmt.Errorf("%w: rise time of %g s", ErrOption, rise)
	}

	cfg.gain = restoration.SpectralGainConfig{
		Bins:             cfg.nfft/2 + 1,
		Rule:             rule,
		MaxAttenuationDB: attenuation,
		OverSubtraction:  1,
		RiseSmoothing:    weight,
		NeighbourWeight:  math.Max(neighbours, 0),
	}

	return cfg, nil
}

func orDefault(v, def float64) float64 {
	if v == 0 {
		return def
	}

	return v
}

// Suppress returns x, one channel of a recording, with the late reverberation
// of the room attenuated, as the package comment describes: a new slice of the
// length of x on the same time axis. It does not change x. Silence stays
// silence, and a signal shorter than a frame is continued by zeros.
//
// It fails for an empty signal (ErrEmpty), NaN or Inf in it (ErrNonFinite), and
// parameters or options out of range (ErrSampleRate, ErrRoom, ErrOption). It
// keeps no state and may be called from several goroutines at once. Equal input
// gives equal output, and a signal scaled by a power of two gives the output
// scaled by it.
func Suppress(x []float64, room Room, opts Options) ([]float64, error) {
	if len(x) == 0 {
		return nil, ErrEmpty
	}

	for i, v := range x {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: sample %d", ErrNonFinite, i)
		}
	}

	err := room.check()
	if err != nil {
		return nil, err
	}

	cfg, err := opts.resolve(room.SampleRate)
	if err != nil {
		return nil, err
	}

	out := make([]float64, len(x))
	copy(out, x)

	peak := vecmath.MaxAbs(x)
	if cfg.amount == 0 || peak == 0 || math.IsInf(room.DRR, 1) {
		return out, nil
	}

	// A peak between 0.5 and 1 keeps the powers in range at any level.
	_, exponent := math.Frexp(peak)
	for i, v := range out {
		out[i] = math.Ldexp(v, -exponent)
	}

	late, err := NewLatePSD(room, cfg.model, cfg.nfft, cfg.hop)
	if err != nil {
		return nil, err
	}

	err = cfg.apply(out, late.Update)
	if err != nil {
		return nil, err
	}

	for i, v := range out {
		out[i] = math.Ldexp(v, exponent)
	}

	return out, nil
}

// apply multiplies the frames of x by the gains that suppress an interference
// whose power estimate writes per frame, given the power of the frame, and
// writes the result back to x. The estimate is the only part that depends on
// how the interference is modelled.
func (cfg config) apply(x []float64, estimate func(late, power []float64) error) error {
	transform, err := stft.New(cfg.nfft, cfg.hop)
	if err != nil {
		return fmt.Errorf("dereverb: %w", err)
	}

	inverse, err := transform.InverseStream(int64(len(x)))
	if err != nil {
		return fmt.Errorf("dereverb: %w", err)
	}

	rule, err := restoration.NewSpectralGain(cfg.gain)
	if err != nil {
		return fmt.Errorf("dereverb: %w", err)
	}

	bins := make([]complex128, cfg.gain.Bins)
	power, late, gains := make([]float64, len(bins)), make([]float64, len(bins)), make([]float64, len(bins))
	y := make([]float64, len(x))
	emit := func(at int64, block []float64) error {
		copy(y[at:], block)

		return nil
	}

	for frame := range transform.FrameCount(len(x)) {
		err = transform.FrameInto(bins, x, frame)
		if err != nil {
			return fmt.Errorf("dereverb: %w", err)
		}

		for k, b := range bins {
			power[k] = real(b)*real(b) + imag(b)*imag(b)
		}

		err = estimate(late, power)
		if err != nil {
			return err
		}

		err = rule.GainsInto(gains, power, late)
		if err != nil {
			return fmt.Errorf("dereverb: %w", err)
		}

		for k, g := range gains {
			if cfg.amount != 1 {
				g = math.Pow(g, cfg.amount)
			}

			bins[k] *= complex(g, 0)
		}

		err = inverse.ProcessFrame(bins, emit)
		if err != nil {
			return fmt.Errorf("dereverb: %w", err)
		}
	}

	for done := false; !done; {
		done, err = inverse.FinishStep(1<<16, emit)
		if err != nil {
			return fmt.Errorf("dereverb: %w", err)
		}
	}

	copy(x, y)

	return nil
}
