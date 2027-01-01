package bench

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	algofft "github.com/cwbudde/algo-fft"
)

// This file makes the second sounds of docs/decisions.md item 4.5: something else that is heard in
// the recording now and then while the dry signal plays. Kinds, numbers and seeds were fixed on
// 2027-01-01, before any of them was added to a recording of Grid.

// burstKind is a kind of second sound.
type burstKind int

const (
	// burstNoise is one burst of noise per second on average, at random times: 50 to 300 ms
	// under an exponential that falls by 43 dB, through a lowpass of first order at 0.5 to
	// 8 kHz, ±6 dB loud.
	burstNoise burstKind = iota
	// burstVoice is someone who says 0.5 s four times in 10 s, at random times, in a response
	// of its own with a T60 of 0.5 s and a DRR of 0 dB.
	burstVoice
	burstKinds
)

func (k burstKind) String() string { return [...]string{"noise", "voice"}[k] }

const (
	// burstDevelopmentSeed and burstTestSeed are the first seeds of the bursts of the
	// development set and of Grid.
	burstDevelopmentSeed, burstTestSeed = 3200000, 3300000

	voiceBurst = 0.5
)

// burstLevels are the levels of the recording over the bursts in dB, both as energies over the
// whole length.
func burstLevels() []float64 { return []float64{10, 0} }

// withBursts returns a copy of y with bursts of a total energy of ratio dB below that of y.
func withBursts(y []float64, kind burstKind, ratio float64, seed int64) ([]float64, error) {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals, not security randomness
	out, fs := make([]float64, len(y)), float64(GridSampleRate)
	seconds := float64(len(y)) / fs

	add := func(x []float64) {
		at := rng.Intn(len(out))
		for i, v := range x[:min(len(x), len(out)-at)] {
			out[at+i] += v
		}
	}

	switch kind {
	case burstNoise:
		for range int(math.Round(seconds)) {
			x := make([]float64, int((0.05+0.25*rng.Float64())*fs))
			pole := math.Exp(-2 * math.Pi * 500 * math.Pow(16, rng.Float64()) / fs)
			state := 0.0

			for i := range x {
				state += (1 - pole) * (rng.NormFloat64() - state)
				x[i] = state * math.Exp(-5*float64(i)/float64(len(x)))
			}

			gain := math.Pow(10, (12*rng.Float64()-6)/20) / math.Sqrt(energy(x)/float64(len(x)))
			for i := range x {
				x[i] *= gain
			}

			add(x)
		}
	case burstVoice:
		h, err := PolackIR(TailConfig{SampleRate: GridSampleRate, T60: []float64{0.5}, Seed: seed + 50000})
		if err != nil {
			return nil, err
		}

		for i := range int(math.Round(0.4 * seconds)) {
			s, err := Voice(VoiceConfig{SampleRate: GridSampleRate, Duration: voiceBurst, Seed: 10*seed + int64(i)})
			if err != nil {
				return nil, err
			}

			x := make([]float64, len(s)+h.Len()-1)

			err = algofft.ConvolveReal64(x, s, h.Channels[0])
			if err != nil {
				return nil, err
			}

			add(x)
		}
	default:
		return nil, fmt.Errorf("unknown kind of burst %d", kind)
	}

	gain := math.Sqrt(energy(y) / energy(out) * math.Pow(10, -ratio/10))
	for i, v := range y {
		out[i] = v + gain*out[i]
	}

	return out, nil
}

// TestBursts checks the level of the bursts, and that they leave most of the recording alone.
func TestBursts(t *testing.T) {
	t.Parallel()

	y := make([]float64, 11*GridSampleRate)
	for i := range y {
		y[i] = math.Sin(0.1 * float64(i))
	}

	for kind := range burstKinds {
		for seed := range int64(3) {
			z, err := withBursts(y, kind, 10, burstTestSeed+seed)
			if err != nil {
				t.Fatal(err)
			}

			rest, loud := make([]float64, len(y)), 0
			for i := range rest {
				rest[i] = z[i] - y[i]
			}

			// 20 ms at a time: louder than 20 dB below the mean power.
			const frame = GridSampleRate / 50
			for i := 0; i+frame <= len(rest); i += frame {
				if energy(rest[i:i+frame])/frame > 0.01*energy(rest)/float64(len(rest)) {
					loud++
				}
			}

			share := float64(loud*frame) / float64(len(rest))
			ratio := 10 * math.Log10(energy(y)/energy(rest))
			t.Logf("%v: %.2f dB below the recording, heard in %.0f %% of it", kind, ratio, 100*share)

			if math.Abs(ratio-10) > 1e-6 || share < 0.05 || share > 0.5 {
				t.Errorf("%v: %.2f dB below the recording, heard in %.0f %% of it", kind, ratio, 100*share)
			}
		}
	}
}
