package bench

import (
	"math"
	"testing"
)

func TestDryBasics(t *testing.T) {
	t.Parallel()

	for _, kind := range DryKinds() {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()

			cfg := DryConfig{Kind: kind, SampleRate: testRate, Duration: 4, Seed: 3}

			x, err := Dry(cfg)
			if err != nil {
				t.Fatal(err)
			}

			if len(x) != 4*testRate {
				t.Fatalf("len = %d, want %d", len(x), 4*testRate)
			}

			peak := 0.0

			for i, v := range x {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					t.Fatalf("sample %d is not finite", i)
				}

				peak = math.Max(peak, math.Abs(v))
			}

			if math.Abs(peak-DryPeak) > 1e-12 {
				t.Fatalf("peak = %g, want %g", peak, DryPeak)
			}

			again, err := Dry(cfg)
			if err != nil {
				t.Fatal(err)
			}

			if !equalSamples(x, again) {
				t.Fatal("equal seeds gave different samples")
			}

			cfg.Seed = 4

			other, err := Dry(cfg)
			if err != nil {
				t.Fatal(err)
			}

			if equalSamples(x, other) {
				t.Fatal("different seeds gave equal samples")
			}
		})
	}
}

// activeFraction returns the share of 10 ms frames whose energy is within
// 40 dB of the loudest frame.
func activeFraction(x []float64, rate int) float64 {
	frame := rate / 100
	count := len(x) / frame
	e := make([]float64, count)
	top := 0.0

	for f := range e {
		e[f] = energy(x[f*frame : (f+1)*frame])
		top = math.Max(top, e[f])
	}

	active := 0

	for _, v := range e {
		if v > top*1e-4 {
			active++
		}
	}

	return float64(active) / float64(count)
}

// longestSilence returns the length in samples of the longest run of exact
// zeros that lies between two non-zero samples.
func longestSilence(x []float64) int {
	best, run, started := 0, 0, false

	for _, v := range x {
		switch {
		case v != 0:
			if started {
				best = max(best, run)
			}

			run, started = 0, true
		default:
			run++
		}
	}

	return best
}

func TestDryDensityRunsFromSparseToSustained(t *testing.T) {
	t.Parallel()

	fraction := map[DryKind]float64{}

	for _, kind := range DryKinds() {
		x, err := Dry(DryConfig{Kind: kind, SampleRate: testRate, Duration: 8, Seed: 11})
		if err != nil {
			t.Fatal(err)
		}

		fraction[kind] = activeFraction(x, testRate)
		t.Logf("%-12s active in %4.1f %% of the frames", kind, 100*fraction[kind])
	}

	if f := fraction[DryImpulses]; f > 0.05 {
		t.Errorf("impulses are active in %.1f %% of the frames, want at most 5 %%", 100*f)
	}

	if f := fraction[DryChirps]; f < 0.05 || f > 0.4 {
		t.Errorf("chirps are active in %.1f %% of the frames, want 5 to 40 %%", 100*f)
	}

	if f := fraction[DryNotesHard]; f < 0.3 || f > 0.9 {
		t.Errorf("hard notes are active in %.1f %% of the frames, want 30 to 90 %%", 100*f)
	}

	// A release or a decay fills the gaps that hard offsets leave.
	if fraction[DryNotesSoft] <= fraction[DryNotesHard] || fraction[DryPlucked] <= fraction[DryNotesHard] {
		t.Errorf("soft notes (%.1f %%) and plucked tones (%.1f %%) must be active longer than hard notes (%.1f %%)",
			100*fraction[DryNotesSoft], 100*fraction[DryPlucked], 100*fraction[DryNotesHard])
	}

	if f := fraction[DrySustained]; f < 0.99 {
		t.Errorf("sustained tones are active in %.1f %% of the frames, want at least 99 %%", 100*f)
	}
}

func TestDryOffsets(t *testing.T) {
	t.Parallel()

	gen := func(kind DryKind) []float64 {
		x, err := Dry(DryConfig{Kind: kind, SampleRate: testRate, Duration: 8, Seed: 5})
		if err != nil {
			t.Fatal(err)
		}

		return x
	}

	// Hard offsets leave true silence between the notes: a free decay of the
	// room can be observed there.
	if gap := longestSilence(gen(DryNotesHard)); gap < testRate/20 {
		t.Errorf("hard notes: longest silence is %d samples, want at least 50 ms", gap)
	}

	// Soft offsets and plucked tones decay by themselves and never reach
	// exact silence between events (docs/research.md §8, pitfall 3).
	for _, kind := range []DryKind{DryNotesSoft, DryPlucked, DrySustained} {
		if gap := longestSilence(gen(kind)); gap > testRate/100 {
			t.Errorf("%s: silence of %d samples between events, want less than 10 ms", kind, gap)
		}
	}
}

func TestDryRate(t *testing.T) {
	t.Parallel()

	count := func(rate float64) int {
		x, err := Dry(DryConfig{Kind: DryImpulses, SampleRate: testRate, Duration: 10, Rate: rate, Seed: 1})
		if err != nil {
			t.Fatal(err)
		}

		n := 0

		for _, v := range x {
			if v != 0 {
				n++
			}
		}

		return n
	}

	if got := count(1); got != 10 {
		t.Errorf("rate 1/s over 10 s gave %d impulses, want 10", got)
	}

	if got := count(8); got != 80 {
		t.Errorf("rate 8/s over 10 s gave %d impulses, want 80", got)
	}
}

func TestDryRejectsBadConfig(t *testing.T) {
	t.Parallel()

	bad := []DryConfig{
		{Kind: DryImpulses, SampleRate: 0, Duration: 1},
		{Kind: DryImpulses, SampleRate: testRate, Duration: 0},
		{Kind: DryImpulses, SampleRate: testRate, Duration: 1, Rate: -1},
		{Kind: DryImpulses, SampleRate: testRate, Duration: 1, Rate: math.Inf(1)},
		{Kind: DryKind(99), SampleRate: testRate, Duration: 1},
	}

	for i, cfg := range bad {
		if _, err := Dry(cfg); err == nil {
			t.Errorf("config %d: no error", i)
		}
	}
}
