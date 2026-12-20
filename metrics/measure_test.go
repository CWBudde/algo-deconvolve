package metrics

import (
	"math"
	"strings"
	"testing"
)

// same reports whether two values are equal bit for bit, NaN included.
func same(a, b float64) bool {
	return math.Float64bits(a) == math.Float64bits(b)
}

// TestMeasureIsScore checks that Measure gives bit for bit the values that
// Score reports on the True and on the Estimate side, for responses with a
// tail, a unit impulse followed by zeros (decay times of the filter, a DRR
// of +Inf), and at two sample rates and DRR windows.
func TestMeasureIsScore(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	delta := make([]float64, testRate/2)
	delta[0] = 1

	for _, opts := range []Options{{}, {DRRWindowMs: 1}} {
		for _, est := range []struct {
			h   []float64
			pre int
		}{
			{buildIR(20, decaying(gaussian(13, tailSamples(0.9)), 0.9), -2), 20},
			{delta, 0},
		} {
			r, err := Score(tc.truth, &Estimate{S: tc.s, H: [][]float64{est.h}, PreDelay: []int{est.pre}}, opts)
			if err != nil {
				t.Fatal(err)
			}

			truth, err := Measure(tc.h, tc.pre, testRate, opts)
			if err != nil {
				t.Fatal(err)
			}

			estimate, err := Measure(est.h, est.pre, testRate, opts)
			if err != nil {
				t.Fatal(err)
			}

			ch := r.Channels[0]

			for _, side := range []struct {
				name string
				m    *Measurement
				pick func(Pair) float64
				mark func(Marks) bool
				from func(BandReport) DecaySource
			}{
				{"truth", truth, func(p Pair) float64 { return p.True }, func(m Marks) bool { return m.True }, func(b BandReport) DecaySource { return b.T60TrueFrom }},
				{"estimate", estimate, func(p Pair) float64 { return p.Estimate }, func(m Marks) bool { return m.Estimate }, func(b BandReport) DecaySource { return b.T60EstimateFrom }},
			} {
				m := side.m
				if !same(m.DRR, side.pick(ch.DRR)) || !same(m.C50, side.pick(ch.C50)) || !same(m.C80, side.pick(ch.C80)) {
					t.Errorf("%+v, %s: DRR %v, C50 %v, C80 %v; Score reports %v, %v, %v", opts, side.name, m.DRR, m.C50, m.C80,
						side.pick(ch.DRR), side.pick(ch.C50), side.pick(ch.C80))
				}

				if len(m.Bands) != len(ch.Bands) {
					t.Fatalf("%s: %d bands, Score reports %d", side.name, len(m.Bands), len(ch.Bands))
				}

				for i, b := range m.Bands {
					rb := ch.Bands[i]
					if !same(b.CenterFreq, rb.CenterFreq) || !same(b.T60, side.pick(rb.T60)) || !same(b.EDT, side.pick(rb.EDT)) ||
						b.T60From != side.from(rb) || !same(b.FilterT60, rb.FilterT60) ||
						b.T60FilterLimited != side.mark(rb.T60FilterLimited) || b.EDTFilterLimited != side.mark(rb.EDTFilterLimited) {
						t.Errorf("%+v, %s, band %d: %+v; Score reports %+v", opts, side.name, i, b, rb)
					}
				}
			}
		}
	}
}

// TestMeasureSampleRate checks the bands at 16 kHz: seven, the 8 kHz band
// being absent, as in Score.
func TestMeasureSampleRate(t *testing.T) {
	t.Parallel()

	h := make([]float64, 16000)
	h[0] = 1

	m, err := Measure(h, 0, 16000, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if len(m.Bands) != 7 || !math.IsInf(m.DRR, 1) {
		t.Errorf("unit impulse at 16 kHz: %d bands, DRR %v; want 7 and +Inf", len(m.Bands), m.DRR)
	}

	for _, b := range m.Bands {
		if !b.T60FilterLimited || b.T60 != b.FilterT60 {
			t.Errorf("unit impulse, %.0f Hz: T60 %v against the filter's %v, mark %v; want equal and marked", b.CenterFreq, b.T60, b.FilterT60, b.T60FilterLimited)
		}
	}

	silent, err := Measure([]float64{0, 0, 0}, 1, 16000, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if !math.IsNaN(silent.DRR) || !math.IsNaN(silent.Bands[0].T60) {
		t.Errorf("silent response: DRR %v, T60 %v; want NaN", silent.DRR, silent.Bands[0].T60)
	}
}

func TestMeasureRejects(t *testing.T) {
	t.Parallel()

	h := []float64{1, 0.5}

	for name, tc := range map[string]struct {
		h    []float64
		pre  int
		fs   int
		opts Options
		want string
	}{
		"sample rate":   {h, 0, 0, Options{}, "sample rate 0"},
		"empty":         {nil, 0, testRate, Options{}, "pre-delay 0 is outside the 0 samples"},
		"pre-delay":     {h, 2, testRate, Options{}, "pre-delay 2 is outside the 2 samples"},
		"negative":      {h, -1, testRate, Options{}, "pre-delay -1"},
		"not finite":    {[]float64{1, math.NaN()}, 0, testRate, Options{}, "not finite at sample 1"},
		"option":        {h, 0, testRate, Options{DRRWindowMs: -1}, "DRR window of -1 ms"},
		"other options": {h, 0, testRate, Options{EDCFloorDB: 1}, "EDC floor of 1 dB"},
	} {
		m, err := Measure(tc.h, tc.pre, tc.fs, tc.opts)
		if m != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: measurement %v, error %v; want an error containing %q", name, m, err, tc.want)
		}
	}
}
