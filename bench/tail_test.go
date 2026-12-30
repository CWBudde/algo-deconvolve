package bench

import (
	"math"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const testRate = 48000

// tailTolerances are the acceptance limits of docs/decisions.md item 1.1 for Polack tails.
const (
	tailT60Tolerance = 0.05 // relative
	tailDRRTolerance = 0.5  // dB
)

func TestPolackIRNormalisation(t *testing.T) {
	t.Parallel()

	h, err := PolackIR(TailConfig{SampleRate: testRate, T60: []float64{0.5}, DRR: -5, PreDelay: 240, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}

	if len(h.Channels) != 1 || len(h.PreDelay) != 1 {
		t.Fatalf("got %d channels and %d pre-delays, want 1 and 1", len(h.Channels), len(h.PreDelay))
	}

	x := h.Channels[0]
	if h.PreDelay[0] != 240 {
		t.Fatalf("PreDelay = %d, want 240", h.PreDelay[0])
	}

	if x[240] != 1 {
		t.Fatalf("direct path = %g, want exactly 1", x[240])
	}

	for i, v := range x[:240] {
		if v != 0 {
			t.Fatalf("sample %d before the direct path is %g, want 0", i, v)
		}
	}

	for i, v := range x {
		if i != 240 && math.Abs(v) >= 1 {
			t.Fatalf("sample %d has magnitude %g, not below the direct path", i, math.Abs(v))
		}
	}
}

func TestPolackIRMeetsTargets(t *testing.T) {
	t.Parallel()

	// A fall of about 10 % per octave towards high frequencies, as in a
	// furnished room.
	mild := []float64{1.2, 1.15, 1.1, 1.0, 0.95, 0.9, 0.8, 0.7}
	// A fall of up to a third per octave. An octave filter then also passes
	// the slower decay of the band below, which dominates the late part of the
	// decay curve: the 8 kHz band reads 14 % long with the default bank of
	// algo-dsp and 5.5 % long with an eighth-order bank. The limit below
	// records that, it is not a target.
	steep := []float64{1.4, 1.3, 1.2, 1.0, 0.9, 0.8, 0.6, 0.4}

	cases := []struct {
		name string
		t60  []float64
		drr  float64
		tol  float64
	}{
		{"short, wet", []float64{0.3}, -5, tailT60Tolerance},
		{"short, dry", []float64{0.3}, 10, tailT60Tolerance},
		{"medium", []float64{1}, 0, tailT60Tolerance},
		{"long, wet", []float64{3}, -5, tailT60Tolerance},
		{"long, dry", []float64{3}, 10, tailT60Tolerance},
		{"mild tilt", mild, 2, tailT60Tolerance},
		{"steep tilt", steep, 2, 0.15},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, err := PolackIR(TailConfig{SampleRate: testRate, T60: tc.t60, DRR: tc.drr, PreDelay: 100, Seed: 7})
			if err != nil {
				t.Fatal(err)
			}

			an := mir.NewAnalyzer(testRate)

			drr, err := an.DRR(h.Channels[0], mir.DefaultDRRWindowMs)
			if err != nil {
				t.Fatal(err)
			}

			t.Logf("DRR %.3f dB, target %g dB", drr, tc.drr)

			if math.Abs(drr-tc.drr) > tailDRRTolerance {
				t.Errorf("DRR = %.2f dB, want %.2f ± %.1f", drr, tc.drr, tailDRRTolerance)
			}

			bands, err := an.AnalyzeBands(h.Channels[0], bank.Octave(1, testRate, bank.WithFrequencyRange(TailBands()[0], TailBands()[len(TailBands())-1])))
			if err != nil {
				t.Fatal(err)
			}

			if len(bands) != len(TailBands()) {
				t.Fatalf("analysed %d bands, want %d", len(bands), len(TailBands()))
			}

			for i, b := range bands {
				want := tc.t60[0]
				if len(tc.t60) > 1 {
					want = tc.t60[i]
				}

				if b.DecayErr != nil {
					t.Errorf("%.0f Hz: %v", b.CenterFreq, b.DecayErr)
					continue
				}

				rel := b.Decay.T30/want - 1
				t.Logf("%5.0f Hz: T30 %.3f s, target %.3f s (%+.1f %%)", b.CenterFreq, b.Decay.T30, want, 100*rel)

				if math.Abs(rel) > tc.tol {
					t.Errorf("%.0f Hz: T30 = %.3f s, want %.3f s ± %.0f %%", b.CenterFreq, b.Decay.T30, want, 100*tc.tol)
				}
			}
		})
	}
}

func TestPolackIRIsDeterministic(t *testing.T) {
	t.Parallel()

	cfg := TailConfig{SampleRate: testRate, T60: []float64{0.4}, DRR: 3, Seed: 42}

	a, err := PolackIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	b, err := PolackIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if !equalSamples(a.Channels[0], b.Channels[0]) {
		t.Fatal("equal seeds gave different samples")
	}

	cfg.Seed = 43

	c, err := PolackIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if equalSamples(a.Channels[0], c.Channels[0]) {
		t.Fatal("different seeds gave equal samples")
	}
}

func TestPolackIRRejectsBadConfig(t *testing.T) {
	t.Parallel()

	bad := []TailConfig{
		{SampleRate: 0, T60: []float64{1}},
		{SampleRate: testRate},
		{SampleRate: testRate, T60: []float64{1, 2}},
		{SampleRate: testRate, T60: []float64{-1}},
		{SampleRate: testRate, T60: []float64{1}, PreDelay: -1},
		{SampleRate: testRate, T60: []float64{1}, DRR: math.NaN()},
	}

	for i, cfg := range bad {
		if _, err := PolackIR(cfg); err == nil {
			t.Errorf("config %d: no error", i)
		}
	}
}

func TestPolackIRGapAndLength(t *testing.T) {
	t.Parallel()

	cfg := TailConfig{SampleRate: testRate, T60: []float64{0.4}, DRR: 0, PreDelay: 10, Gap: 0.02, Seed: 1}

	h, err := PolackIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	x := h.Channels[0]
	onset := 10 + testRate/50

	for i := 11; i < onset; i++ {
		if x[i] != 0 {
			t.Fatalf("sample %d inside the gap of 20 ms is %g, want 0", i, x[i])
		}
	}

	// The tail is cut at 75 dB of decay: 0.4 s · 75/60 = 0.5 s after its
	// onset.
	if want := onset + testRate/2; absInt(len(x)-want) > 1 {
		t.Errorf("len = %d, want %d ± 1", len(x), want)
	}

	// A gap below one sample would put the tail on the direct path.
	cfg.Gap = 1e-6

	if h, err := PolackIR(cfg); err == nil || h != nil {
		t.Errorf("gap of 1 µs: got IR %v and error %v, want nil and an error", h != nil, err)
	}
}

func equalSamples(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
