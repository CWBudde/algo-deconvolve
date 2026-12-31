// Package gainstage attenuates an interference in a recording by a gain per bin
// and frame of a short-time Fourier transform. It is the part that the packages
// dereverb and wpe share: they differ only in where the power of the
// interference, the late reverberation, comes from (docs/research.md §5.2).
//
// The gain is a rule of algo-dsp/dsp/effects/restoration.SpectralGain, power
// subtraction by default, never below the largest attenuation, with a smoothing
// over the bins and one of the rise over time. The defaults were chosen on the
// development set of bench for package dereverb (docs/decisions.md item 2.5); its
// package comment says what each of them does.
package gainstage

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-dsp/dsp/stft"
)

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

	// Overlap is the number of hops in a frame.
	Overlap = 4
	// maxFrame is the longest frame in samples that stft.InverseStream takes.
	maxFrame = 1 << 16
)

// Options sets the gain stage. The zero value selects the defaults. The fields
// mean what the fields of the same name of dereverb.Options mean.
type Options struct {
	Amount           *float64
	MaxAttenuationDB float64
	Rule             restoration.GainRule
	FrameSeconds     float64
	NeighbourWeight  float64
	RiseSeconds      float64
}

// Config holds validated options for one sample rate.
type Config struct {
	// Amount is the exponent of the gains, from 0 to 1.
	Amount float64
	// NFFT is the length of a frame in samples, a power of two, and Hop the
	// distance between two frames, NFFT/Overlap.
	NFFT, Hop int
	// Gain configures the rule.
	Gain restoration.SpectralGainConfig
}

// Resolve validates the options and fills in the defaults. The error names the
// option and its value; the caller adds the name of its package.
func (o Options) Resolve(sampleRate int) (Config, error) {
	cfg := Config{Amount: 1}

	if o.Amount != nil {
		cfg.Amount = *o.Amount
	}

	attenuation := OrDefault(o.MaxAttenuationDB, DefaultMaxAttenuationDB)
	frame := OrDefault(o.FrameSeconds, DefaultFrameSeconds) * float64(sampleRate)
	neighbours := OrDefault(o.NeighbourWeight, DefaultNeighbourWeight)
	rise := OrDefault(o.RiseSeconds, DefaultRiseSeconds)

	rule := o.Rule
	if rule == 0 {
		rule = restoration.GainSubtraction
	}

	switch {
	case !(cfg.Amount >= 0 && cfg.Amount <= 1):
		return cfg, fmt.Errorf("amount %g outside 0 to 1", cfg.Amount)
	case !(attenuation > 0):
		return cfg, fmt.Errorf("largest attenuation of %g dB", attenuation)
	case rule != restoration.GainSubtraction && rule != restoration.GainWiener:
		return cfg, fmt.Errorf("gain rule %v", rule)
	case !(frame >= 2*Overlap && frame <= maxFrame):
		return cfg, fmt.Errorf("a frame of %g samples, want %d to %d", frame, 2*Overlap, maxFrame)
	case neighbours != NoSmoothing && !(neighbours >= 0 && neighbours <= 1):
		return cfg, fmt.Errorf("neighbour weight %g outside 0 to 1", neighbours)
	case rise != NoSmoothing && !(rise >= 0 && !math.IsInf(rise, 1)):
		return cfg, fmt.Errorf("rise time of %g s", rise)
	}

	cfg.NFFT = 1 << int(math.Round(math.Log2(frame)))
	cfg.Hop = cfg.NFFT / Overlap

	weight := 0.0
	if rise > 0 {
		weight = math.Exp(-float64(cfg.Hop) / (rise * float64(sampleRate)))
	}

	if !(weight < 1) {
		return cfg, fmt.Errorf("rise time of %g s", rise)
	}

	cfg.Gain = restoration.SpectralGainConfig{
		Bins:             cfg.NFFT/2 + 1,
		Rule:             rule,
		MaxAttenuationDB: attenuation,
		OverSubtraction:  1,
		RiseSmoothing:    weight,
		NeighbourWeight:  math.Max(neighbours, 0),
	}

	return cfg, nil
}

// OrDefault returns v, or def if v is 0.
func OrDefault(v, def float64) float64 {
	if v == 0 {
		return def
	}

	return v
}

// Scale multiplies x by 2^exponent in place, which is exact as long as the
// result is a normal number.
func Scale(x []float64, exponent int) {
	for i, v := range x {
		x[i] = math.Ldexp(v, exponent)
	}
}

// Estimate writes the power of the interference per bin of the next frame to
// late. bins is the spectrum of that frame and power its squared magnitude. It
// must not change bins or power, nor keep any of the three slices.
type Estimate func(late []float64, bins []complex128, power []float64) error

// Transform returns the transform that Apply reads the frames of x with, so
// that a caller can go through the same frames before.
func (cfg Config) Transform() (*stft.STFT, error) {
	return stft.New(cfg.NFFT, cfg.Hop)
}

// Apply multiplies the frames of x by the gains that suppress the interference
// that estimate returns frame by frame, first to last, and writes the result
// back to x. The estimate is the only part that depends on how the interference
// is modelled. An error of estimate is returned as it is.
func (cfg Config) Apply(x []float64, estimate Estimate) error {
	if estimate == nil {
		return errors.New("no estimate of the interference")
	}

	transform, err := cfg.Transform()
	if err != nil {
		return err
	}

	inverse, err := transform.InverseStream(int64(len(x)))
	if err != nil {
		return err
	}

	rule, err := restoration.NewSpectralGain(cfg.Gain)
	if err != nil {
		return err
	}

	bins := make([]complex128, cfg.Gain.Bins)
	power, late, gains := make([]float64, len(bins)), make([]float64, len(bins)), make([]float64, len(bins))
	y := make([]float64, len(x))
	emit := func(at int64, block []float64) error {
		copy(y[at:], block)

		return nil
	}

	for frame := range transform.FrameCount(len(x)) {
		err = transform.FrameInto(bins, x, frame)
		if err != nil {
			return err
		}

		// On some processors the compiler joins a product and the sum into one
		// instruction, which rounds once. The conversion settles which of the
		// two products it may take, so that the result does not depend on the
		// code around it.
		for k, b := range bins {
			power[k] = float64(real(b)*real(b)) + imag(b)*imag(b)
		}

		err = estimate(late, bins, power)
		if err != nil {
			return err
		}

		err = rule.GainsInto(gains, power, late)
		if err != nil {
			return err
		}

		for k, g := range gains {
			if cfg.Amount != 1 {
				g = math.Pow(g, cfg.Amount)
			}

			bins[k] *= complex(g, 0)
		}

		err = inverse.ProcessFrame(bins, emit)
		if err != nil {
			return err
		}
	}

	for done := false; !done; {
		done, err = inverse.FinishStep(1<<16, emit)
		if err != nil {
			return err
		}
	}

	copy(x, y)

	return nil
}
