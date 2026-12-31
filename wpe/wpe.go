package wpe

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
	"github.com/cwbudde/algo-vecmath"
)

// Errors returned for input the package cannot use.
var (
	// ErrSampleRate is returned for a sample rate that is not positive.
	ErrSampleRate = errors.New("wpe: sample rate out of range")
	// ErrEmpty is returned for an empty signal.
	ErrEmpty = errors.New("wpe: the signal is empty")
	// ErrNonFinite is returned for a signal that holds NaN or ±Inf.
	ErrNonFinite = errors.New("wpe: the signal holds NaN or Inf")
	// ErrOption is returned for an option out of range.
	ErrOption = errors.New("wpe: option out of range")
)

const (
	// DefaultMaxAttenuationDB is the default of Options.MaxAttenuationDB.
	DefaultMaxAttenuationDB = 10.0
	// DefaultFrameSeconds is the default of Options.FrameSeconds: 8192 samples at
	// 48 kHz.
	DefaultFrameSeconds = 8192.0 / 48000
	// DefaultFilterSeconds is the default of Options.FilterSeconds.
	DefaultFilterSeconds = 0.6
	// DefaultLoading is the default of Options.Loading.
	DefaultLoading = 1e-2
	// DefaultNeighbourWeight is the default of Options.NeighbourWeight.
	DefaultNeighbourWeight = 1.0
	// DefaultRiseSeconds is the default of Options.RiseSeconds: a gain opens at
	// once.
	DefaultRiseSeconds = NoSmoothing
	// NoSmoothing, as Options.NeighbourWeight or Options.RiseSeconds, turns
	// that smoothing off.
	NoSmoothing = gainstage.NoSmoothing

	// defaultDelay is the default of Options.DelaySeconds in hops, the shortest
	// one at which two frames share next to nothing (see the package comment).
	defaultDelay = gainstage.Overlap - 1
	// framesPerTap is the least number of frames per coefficient.
	framesPerTap = 8
	// maxDelay and maxTaps bound the delay and the filter in frames.
	maxDelay, maxTaps = 512, 512
	// maxValues bounds the memory of the equations: values of 16 bytes over all
	// bins, 1 GiB.
	maxValues = 1 << 26
	// minLoading keeps the loaded matrices away from the singular ones that
	// linalg.CholeskyComplex does not detect.
	minLoading, maxLoading = 1e-9, 1.0
	// minTrace is the power, summed over the frames of a signal with a peak of 0.5
	// to 1, below which a bin counts as empty.
	minTrace = 1e-250
)

// Options sets how the reverberation is predicted and suppressed. The zero value
// selects the defaults, which were chosen together on the development set of
// bench.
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
	// FrameSeconds is the length of a frame in seconds, rounded to the nearest
	// power of two in samples, with a hop of a quarter of it. A shorter
	// frame follows impulses better and lowers tones more. Zero selects
	// DefaultFrameSeconds.
	FrameSeconds float64
	// DelaySeconds is the time between a frame and the latest one it is
	// predicted from, rounded to the nearest hop, at least one and at most 512
	// hops. What arrives within it is kept. Zero selects three hops, three
	// quarters of a frame; with a shorter delay the direct sound is predicted from
	// the samples that the frames share.
	DelaySeconds float64
	// FilterSeconds is the time that the frames span that a prediction is made
	// from, rounded to the nearest hop, at least one and at most 512 hops. A
	// short recording gets a shorter filter: one coefficient per 8 frames. The
	// memory grows with the square of the filter times the number of bins, and a
	// filter that would need more than 1 GiB is out of range. Zero selects
	// DefaultFilterSeconds.
	FilterSeconds float64
	// Loading is added to the diagonal of the normal equations of a bin, as a
	// share of the power of that bin, from 1e-9 to 1. Zero selects
	// DefaultLoading.
	Loading float64
	// NeighbourWeight is the share, up to 1, of a gain that is the mean over
	// the five bins around it. Zero selects DefaultNeighbourWeight,
	// NoSmoothing none.
	NeighbourWeight float64
	// RiseSeconds is the time constant with which a gain rises. Zero selects
	// DefaultRiseSeconds, which is NoSmoothing: a gain that opens at once.
	RiseSeconds float64
}

// config holds validated options.
type config struct {
	gainstage.Config

	// delay and taps are the delay and the length of the filter in frames.
	delay, taps int
	loading     float64
}

// resolve validates the options and fills in the defaults.
func (o Options) resolve(sampleRate int) (config, error) {
	stage, err := gainstage.Options{
		Amount:           o.Amount,
		MaxAttenuationDB: gainstage.OrDefault(o.MaxAttenuationDB, DefaultMaxAttenuationDB),
		FrameSeconds:     gainstage.OrDefault(o.FrameSeconds, DefaultFrameSeconds),
		NeighbourWeight:  gainstage.OrDefault(o.NeighbourWeight, DefaultNeighbourWeight),
		RiseSeconds:      gainstage.OrDefault(o.RiseSeconds, DefaultRiseSeconds),
	}.Resolve(sampleRate)
	if err != nil {
		return config{}, fmt.Errorf("%w: %w", ErrOption, err)
	}

	hop := float64(stage.Hop) / float64(sampleRate)
	delay := math.Round(gainstage.OrDefault(o.DelaySeconds, defaultDelay*hop) / hop)
	taps := math.Round(gainstage.OrDefault(o.FilterSeconds, DefaultFilterSeconds) / hop)
	loading := gainstage.OrDefault(o.Loading, DefaultLoading)

	switch {
	case !(delay >= 1 && delay <= maxDelay):
		return config{}, fmt.Errorf("%w: a delay of %g frames, want 1 to %d", ErrOption, delay, maxDelay)
	case !(taps >= 1 && taps <= maxTaps):
		return config{}, fmt.Errorf("%w: a filter of %g frames, want 1 to %d", ErrOption, taps, maxTaps)
	case taps*taps*float64(stage.Gain.Bins) > maxValues:
		return config{}, fmt.Errorf("%w: a filter of %g frames for %d bins needs more than 1 GiB", ErrOption, taps, stage.Gain.Bins)
	case !(loading >= minLoading && loading <= maxLoading):
		return config{}, fmt.Errorf("%w: a loading of %g, want %g to %g", ErrOption, loading, minLoading, maxLoading)
	}

	return config{Config: stage, delay: int(delay), taps: int(taps), loading: loading}, nil
}

// Suppress returns x, one channel of a recording, with the part attenuated that
// is predictable from its own past, as the package comment describes: a new slice
// of the length of x on the same time axis. It does not change x.
//
// What it aims at is the direct sound with the early reflections, closer to definition B of docs/research.md §3 than to A. It works
// from the recording alone and does not find out whether there is a room: a dry
// recording is changed as well, and a held tone is lowered by up to
// Options.MaxAttenuationDB (see the package comment).
//
// Silence stays silence. A recording that is too short for one coefficient, of
// fewer than 11 frames at the default delay (0.43 s), comes back unchanged.
//
// It fails for an empty signal (ErrEmpty), NaN or Inf in it (ErrNonFinite), a
// sample rate that is not positive (ErrSampleRate) and options out of range
// (ErrOption), also those that a low sample rate makes so: a frame has at least 8
// samples. It keeps no state and may be called from several goroutines at once.
// Equal input gives equal output, and a signal scaled by a power of two gives the
// output scaled by it.
func Suppress(x []float64, sampleRate int, opts Options) ([]float64, error) {
	if len(x) == 0 {
		return nil, ErrEmpty
	}

	for i, v := range x {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: sample %d", ErrNonFinite, i)
		}
	}

	if sampleRate <= 0 {
		return nil, fmt.Errorf("%w: %d Hz", ErrSampleRate, sampleRate)
	}

	cfg, err := opts.resolve(sampleRate)
	if err != nil {
		return nil, err
	}

	out := make([]float64, len(x))
	copy(out, x)

	transform, err := cfg.Transform()
	if err != nil {
		return nil, fmt.Errorf("wpe: %w", err)
	}

	cfg.taps = min(cfg.taps, (transform.FrameCount(len(x))-cfg.delay)/framesPerTap)

	peak := vecmath.MaxAbs(x)
	if cfg.Amount == 0 || peak == 0 || cfg.taps < 1 {
		return out, nil
	}

	// A peak between 0.5 and 1 keeps the powers in range at any level.
	_, exponent := math.Frexp(peak)
	gainstage.Scale(out, -exponent)

	coefficients, err := cfg.estimate(out)
	if err != nil {
		return nil, fmt.Errorf("wpe: %w", err)
	}

	before := newPast(cfg.Gain.Bins, cfg.delay, cfg.taps)

	err = cfg.Apply(out, func(late []float64, bins []complex128, _ []float64) error {
		predict(late, coefficients, before)
		before.push(bins)

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("wpe: %w", err)
	}

	gainstage.Scale(out, exponent)

	return out, nil
}

// estimate returns the coefficients that predict the frames of x with the least
// energy of the error, cfg.taps per bin.
func (cfg config) estimate(x []float64) ([]complex128, error) {
	transform, err := cfg.Transform()
	if err != nil {
		return nil, err
	}

	frame := make([]complex128, cfg.Gain.Bins)
	before, equations := newPast(len(frame), cfg.delay, cfg.taps), newNormal(len(frame), cfg.taps)

	for i := range transform.FrameCount(len(x)) {
		if i > 0 {
			before.push(frame)
		}

		err = transform.FrameInto(frame, x, i)
		if err != nil {
			return nil, err
		}

		equations.add(frame, before)
	}

	equations.complete(before)

	return equations.solve(cfg.loading)
}
