package bench

import (
	"math"
	"testing"
)

// TestVoiceBasics checks the length, the peak, that equal seeds give equal
// samples and others do not, and the errors.
func TestVoiceBasics(t *testing.T) {
	t.Parallel()

	for _, rate := range []int{voiceMinRate, 44100, 48000} {
		cfg := VoiceConfig{SampleRate: rate, Duration: 3, Seed: 5}

		x, err := Voice(cfg)
		if err != nil {
			t.Fatal(err)
		}

		if len(x) != 3*rate {
			t.Errorf("%d Hz: %d samples, want %d", rate, len(x), 3*rate)
		}

		peak := 0.0

		for i, v := range x {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("%d Hz: sample %d is %v", rate, i, v)
			}

			peak = math.Max(peak, math.Abs(v))
		}

		if math.Abs(peak-DryPeak) > 1e-12 {
			t.Errorf("%d Hz: peak %g, want %g", rate, peak, DryPeak)
		}

		again, err := Voice(cfg)
		if err != nil {
			t.Fatal(err)
		}

		if !equalSamples(x, again) {
			t.Errorf("%d Hz: equal seeds gave different samples", rate)
		}

		cfg.Seed++

		other, err := Voice(cfg)
		if err != nil {
			t.Fatal(err)
		}

		if equalSamples(x, other) {
			t.Errorf("%d Hz: different seeds gave equal samples", rate)
		}
	}

	for name, cfg := range map[string]VoiceConfig{
		"sample rate":       {SampleRate: voiceMinRate - 1, Duration: 1},
		"no duration":       {SampleRate: 48000},
		"negative duration": {SampleRate: 48000, Duration: -1},
		"NaN":               {SampleRate: 48000, Duration: math.NaN()},
		"infinite":          {SampleRate: 48000, Duration: math.Inf(1)},
		"below one sample":  {SampleRate: 48000, Duration: 1e-6},
		"nothing said":      {SampleRate: 48000, Duration: 1e-4, Seed: 1},
	} {
		x, err := Voice(cfg)
		if err == nil || x != nil {
			t.Errorf("%s: %d samples, %v, want an error", name, len(x), err)
		}
	}
}

// TestVoiceIsVaried checks what the voice is for: pauses that are silent and
// from short to long, and syllables that end fast and slowly.
func TestVoiceIsVaried(t *testing.T) {
	t.Parallel()

	const rate, frame = 48000, 480

	var pauses, falls []float64

	for seed := range int64(6) {
		x, err := Voice(VoiceConfig{SampleRate: rate, Duration: 10, Seed: seed})
		if err != nil {
			t.Fatal(err)
		}

		level := make([]float64, len(x)/frame)
		for k := range level {
			level[k] = 10 * math.Log10(energy(x[k*frame:(k+1)*frame])/frame/(DryPeak*DryPeak)+1e-12)
		}

		// A pause is a run of frames 50 dB below the peak; the fall before it the
		// time from the last frame above −30 dB.
		loud, quiet := -1, 0

		for k, l := range level {
			switch {
			case l < -50:
				quiet++
			case quiet > 0:
				if loud >= 0 {
					pauses = append(pauses, float64(quiet)*0.01)
					falls = append(falls, float64(k-quiet-loud)*0.01)
				}

				quiet = 0
			}

			if l > -30 {
				loud = k
			}
		}
	}

	count := func(v []float64, lo, hi float64) int {
		n := 0
		for _, x := range v {
			if x >= lo && x < hi {
				n++
			}
		}

		return n
	}
	short, medium, long := count(pauses, 0, 0.2), count(pauses, 0.2, 0.6), count(pauses, 0.6, 2)
	fast, slow := count(falls, 0, 0.045), count(falls, 0.095, 1)
	t.Logf("pauses: %d short, %d medium, %d long; %d ends within 40 ms, %d of 100 ms and more", short, medium, long, fast, slow)

	for name, n := range map[string]int{"short pauses": short, "medium pauses": medium, "long pauses": long, "fast ends": fast, "slow ends": slow} {
		if n < 8 {
			t.Errorf("%d %s in a minute, want 8 or more", n, name)
		}
	}
}
