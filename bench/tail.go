package bench

import (
	"errors"
	"fmt"
	"math"
	"math/rand"

	"github.com/cwbudde/algo-acoustics/acoustics"
	air "github.com/cwbudde/algo-acoustics/ir"
)

const (
	// defaultTailGap is the default time between the direct path and the
	// start of the tail. It is longer than the ±2.5 ms direct-sound window of
	// algo-dsp/measure/ir, so that the whole tail counts as reverberant.
	defaultTailGap = 0.005
	// defaultTailVolume is the default room volume in m³. It sets the echo
	// density of the tail and nothing else.
	defaultTailVolume = 200.0
	// tailBinDuration is the step of the energy envelope handed to the
	// Poisson renderer.
	tailBinDuration = 0.005
	// tailDecayDB is the decay at which the tail is cut.
	tailDecayDB = 75.0
)

// TailBands returns the centre frequencies in Hz of the octave bands in which
// TailConfig.T60 is given: 63 Hz to 8 kHz.
func TailBands() []float64 {
	return append([]float64(nil), acoustics.Octave8.CenterFreqs...)
}

// TailConfig describes a synthetic impulse response made of a unit direct path
// and a stochastic, exponentially decaying tail.
type TailConfig struct {
	SampleRate int
	// T60 is the reverberation time in seconds, either one value for all
	// bands or one value per band of TailBands.
	T60 []float64
	// DRR is the direct-to-reverberant ratio in dB: the energy of the direct
	// path over the energy of the tail. Because the tail starts after Gap,
	// this equals the DRR of algo-dsp/measure/ir with its default window.
	DRR float64
	// PreDelay is the sample index of the direct path.
	PreDelay int
	// Gap is the time in seconds between the direct path and the start of
	// the tail, at least one sample. Zero selects 5 ms.
	Gap float64
	// Volume is the room volume in m³ that sets the echo density of the
	// tail. Zero selects 200 m³.
	Volume float64
	Seed   int64
}

// PolackIR returns a mono impulse response after Polack's statistical model
// (Polack 1988; Moorer 1979): per octave band, noise with the energy envelope
// exp(−6·ln10·t/T60). The direct path is 1.0 at cfg.PreDelay (definition A of
// docs/research.md §3) and every sample before it is zero.
//
// The tail is rendered by algo-acoustics' ir.RenderMonoPoisson. This deviates
// from Polack's Gaussian noise in three ways: the noise is a Poisson pulse
// sequence whose density grows as t² up to 10 000 pulses per second (the
// reflection density of a room of cfg.Volume), so the first milliseconds of
// the tail are sparse; the envelope is a staircase with 5 ms steps; and the
// tail is band-limited to the bands of TailBands (45 Hz to 11.3 kHz). At its
// start the tail is white: the band energies are proportional to the
// bandwidths, so only the decay differs between bands (the colouration
// convention of docs/research.md §1.2). The tail is cut where the slowest band
// has decayed by 75 dB.
func PolackIR(cfg TailConfig) (*IR, error) {
	t60, gap, volume, err := cfg.resolve()
	if err != nil {
		return nil, err
	}

	spec := acoustics.Octave8
	maxT60 := 0.0

	for _, v := range t60 {
		maxT60 = math.Max(maxT60, v)
	}

	duration := maxT60 * tailDecayDB / 60
	bins := make([]air.EnergyBin, int(math.Ceil(duration/tailBinDuration)))

	for k := range bins {
		t0 := float64(k) * tailBinDuration
		bins[k] = air.EnergyBin{TimeSeconds: t0, BandEnergy: make([]float64, len(t60))}

		for b, t := range t60 {
			// The integral of w·exp(−a·t) over the bin, with a = 6·ln10/T60.
			a := 6 * math.Ln10 / t
			w := spec.UpperEdges[b] - spec.LowerEdges[b]
			bins[k].BandEnergy[b] = w * (math.Exp(-a*t0) - math.Exp(-a*(t0+tailBinDuration))) / a
		}
	}

	rng := rand.New(rand.NewSource(cfg.Seed)) //nolint:gosec // reproducible test signals, not security randomness

	tail, err := air.RenderMonoPoisson(air.PoissonConfig{
		Bins:        bins,
		BinDuration: tailBinDuration,
		Volume:      volume,
		BandSpec:    spec,
		SampleRate:  cfg.SampleRate,
	}, rng)
	if err != nil {
		return nil, fmt.Errorf("bench: render tail: %w", err)
	}

	tailEnergy := energy(tail.Samples)
	if tailEnergy <= 0 {
		return nil, fmt.Errorf("bench: the rendered tail has no energy; a T60 of %g s is too short", maxT60)
	}

	// The direct path has energy 1, so DRR = −10·log10(gain²·tailEnergy).
	gain := math.Sqrt(math.Pow(10, -cfg.DRR/10) / tailEnergy)
	onset := cfg.PreDelay + int(math.Round(gap*float64(cfg.SampleRate)))
	if onset <= cfg.PreDelay {
		return nil, fmt.Errorf("bench: a gap of %g s is shorter than one sample", gap)
	}

	x := make([]float64, onset+len(tail.Samples))
	x[cfg.PreDelay] = 1

	for i, v := range tail.Samples {
		x[onset+i] = gain * v
	}

	if p := peakIndex(x, onset, len(x)); math.Abs(x[p]) >= 1 {
		return nil, fmt.Errorf("bench: tail peak %.3g at sample %d is not below the direct path; raise DRR or T60",
			math.Abs(x[p]), p)
	}

	h := &IR{SampleRate: cfg.SampleRate, Channels: [][]float64{x}, PreDelay: []int{cfg.PreDelay}}

	err = h.validate()
	if err != nil {
		return nil, err
	}

	return h, nil
}

// resolve validates the configuration and fills in the defaults.
func (cfg TailConfig) resolve() (t60 []float64, gap, volume float64, err error) {
	bands := len(acoustics.Octave8.CenterFreqs)

	switch {
	case cfg.SampleRate <= 0:
		return nil, 0, 0, errors.New("bench: sample rate must be positive")
	case len(cfg.T60) != 1 && len(cfg.T60) != bands:
		return nil, 0, 0, fmt.Errorf("bench: T60 needs 1 or %d values, got %d", bands, len(cfg.T60))
	case cfg.PreDelay < 0:
		return nil, 0, 0, errors.New("bench: pre-delay must not be negative")
	case math.IsNaN(cfg.DRR) || math.IsInf(cfg.DRR, 0):
		return nil, 0, 0, errors.New("bench: DRR must be finite")
	case cfg.Gap < 0 || math.IsNaN(cfg.Gap) || math.IsInf(cfg.Gap, 0):
		return nil, 0, 0, errors.New("bench: gap must be finite and not negative")
	case cfg.Volume < 0 || math.IsNaN(cfg.Volume) || math.IsInf(cfg.Volume, 0):
		return nil, 0, 0, errors.New("bench: volume must be finite and not negative")
	}

	t60 = make([]float64, bands)
	for b := range t60 {
		t60[b] = cfg.T60[min(b, len(cfg.T60)-1)]
		if !(t60[b] > 0) || math.IsInf(t60[b], 0) {
			return nil, 0, 0, fmt.Errorf("bench: T60 of band %d must be positive and finite, got %g", b, t60[b])
		}
	}

	gap, volume = cfg.Gap, cfg.Volume
	if gap == 0 {
		gap = defaultTailGap
	}

	if volume == 0 {
		volume = defaultTailVolume
	}

	return t60, gap, volume, nil
}
