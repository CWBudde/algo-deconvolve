package dereverb

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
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
	DefaultMaxAttenuationDB = gainstage.DefaultMaxAttenuationDB
	// DefaultFrameSeconds is the default of Options.FrameSeconds: 4096 samples
	// at 48 kHz.
	DefaultFrameSeconds = gainstage.DefaultFrameSeconds
	// DefaultNeighbourWeight is the default of Options.NeighbourWeight.
	DefaultNeighbourWeight = gainstage.DefaultNeighbourWeight
	// DefaultRiseSeconds is the default of Options.RiseSeconds: a weight of 0.3
	// per hop of 1024 samples at 48 kHz.
	DefaultRiseSeconds = gainstage.DefaultRiseSeconds
	// NoSmoothing, as Options.NeighbourWeight or Options.RiseSeconds, turns
	// that smoothing off.
	NoSmoothing = gainstage.NoSmoothing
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
	gainstage.Config

	model Model
}

// resolve validates the options and fills in the defaults.
func (o Options) resolve(sampleRate int) (config, error) {
	stage, err := gainstage.Options{
		Amount:           o.Amount,
		MaxAttenuationDB: o.MaxAttenuationDB,
		Rule:             o.Rule,
		FrameSeconds:     o.FrameSeconds,
		NeighbourWeight:  o.NeighbourWeight,
		RiseSeconds:      o.RiseSeconds,
	}.Resolve(sampleRate)
	if err != nil {
		return config{}, fmt.Errorf("%w: %w", ErrOption, err)
	}

	if o.Model != ModelEnergy && o.Model != ModelLebart {
		return config{}, fmt.Errorf("%w: %v", ErrOption, o.Model)
	}

	return config{Config: stage, model: o.Model}, nil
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
	if cfg.Amount == 0 || peak == 0 || math.IsInf(room.DRR, 1) {
		return out, nil
	}

	// A peak between 0.5 and 1 keeps the powers in range at any level.
	_, exponent := math.Frexp(peak)
	gainstage.Scale(out, -exponent)

	late, err := NewLatePSD(room, cfg.model, cfg.NFFT, cfg.Hop)
	if err != nil {
		return nil, err
	}

	err = cfg.apply(out, late.Update)
	if err != nil {
		return nil, err
	}

	gainstage.Scale(out, exponent)

	return out, nil
}

// apply suppresses in x the interference whose power estimate writes per frame,
// given the power of the frame (see gainstage.Config.Apply).
func (cfg config) apply(x []float64, estimate func(late, power []float64) error) error {
	err := cfg.Apply(x, func(late []float64, _ []complex128, power []float64) error { return estimate(late, power) })
	if err != nil && !errors.Is(err, ErrOption) {
		return fmt.Errorf("dereverb: %w", err)
	}

	return err
}
