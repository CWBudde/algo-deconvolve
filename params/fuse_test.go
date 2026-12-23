package params

import (
	"errors"
	"math"
	"testing"
)

// pair returns estimates of one band with the given decay times, NaN for a
// missing one.
func pair(a, b float64) (*T60Estimate, *DistributionEstimate) {
	p := BandT60{CenterFreq: 1000, T60: a, Status: StatusOK}
	if math.IsNaN(a) {
		p.Status = StatusFitFailed
	}

	q := BandDistribution{CenterFreq: 1000, T60: b, Status: StatusOK}
	if math.IsNaN(b) {
		q.Status = StatusNoDecay
	}

	return &T60Estimate{SampleRate: testRate, Bands: []BandT60{p}},
		&DistributionEstimate{SampleRate: testRate, Bands: []BandDistribution{q}}
}

// TestFuseT60 checks the rule of the fusion and the ends of the range of the
// confidence value.
func TestFuseT60(t *testing.T) {
	t.Parallel()

	nan := math.NaN()

	for _, tc := range []struct {
		name            string
		a, b            float64
		t60, confidence float64
		status          Status
	}{
		{"equal", 0.5, 0.5, 0.5, 1, StatusOK},
		{"agree", 0.8, 1.0, math.Sqrt(0.8), 0.8, StatusOK},
		{"distribution long", 0.5, 1.0, 0.5, 0.5, StatusOK},
		{"decays long", 2.0, 0.5, 0.5, 0.25, StatusOK},
		{"no decays", nan, 0.7, 0.7, 0, StatusOK},
		{"no distribution", 0.7, nan, 0.7, 0, StatusOK},
		{"none", nan, nan, nan, 0, StatusFitFailed},
	} {
		a, b := pair(tc.a, tc.b)

		got, err := FuseT60(a, b)
		if err != nil {
			t.Fatal(err)
		}

		f := got.Bands[0]
		near := math.Abs(f.T60-tc.t60) <= 1e-12 || (math.IsNaN(f.T60) && math.IsNaN(tc.t60))

		if !near || math.Abs(f.Confidence-tc.confidence) > 1e-12 || f.Status != tc.status {
			t.Errorf("%s: T60 %v, confidence %v, %v; want %v, %v, %v", tc.name, f.T60, f.Confidence, f.Status, tc.t60, tc.confidence, tc.status)
		}

		if f.Decays.Status != a.Bands[0].Status || f.Distribution.Status != b.Bands[0].Status {
			t.Errorf("%s: the single estimates are not kept", tc.name)
		}

		if v := got.T60s()[0]; math.Float64bits(v) != math.Float64bits(f.T60) {
			t.Errorf("%s: T60s gives %v, the band %v", tc.name, v, f.T60)
		}
	}
}

// TestFuseT60Mismatch checks estimates that do not belong together.
func TestFuseT60Mismatch(t *testing.T) {
	t.Parallel()

	a, b := pair(1, 1)
	rate, bands, centre := *b, *b, *b
	rate.SampleRate = 44100
	bands.Bands = nil
	centre.Bands = []BandDistribution{{CenterFreq: 500, T60: 1, Status: StatusOK}}

	for name, tc := range map[string]struct {
		a *T60Estimate
		b *DistributionEstimate
	}{
		"no decays": {nil, b}, "no distribution": {a, nil}, "rate": {a, &rate}, "bands": {a, &bands}, "centre": {a, &centre},
	} {
		got, err := FuseT60(tc.a, tc.b)
		if !errors.Is(err, ErrMismatch) || got != nil {
			t.Errorf("%s: %v, error %v; want %v", name, got, err, ErrMismatch)
		}
	}
}

// TestT60FusedBursts checks the single call: the fused estimate is that of
// FuseT60 on the two estimates of the signal.
func TestT60FusedBursts(t *testing.T) {
	t.Parallel()

	x := bursts(10, 0.8, []float64{0.8}, 11)
	addNoise(x, 30, 99)

	got, err := EstimateT60Fused(x, testRate, T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	want, err := FuseT60(estimate(t, x, T60Options{}), distribution(t, x))
	if err != nil {
		t.Fatal(err)
	}

	for k, b := range got.Bands {
		t.Logf("%6.0f Hz: decays %.4f s, distribution %.4f s, fused %.4f s, confidence %.3f",
			b.CenterFreq, b.Decays.T60, b.Distribution.T60, b.T60, b.Confidence)

		if b.T60 != want.Bands[k].T60 || b.Confidence != want.Bands[k].Confidence {
			t.Errorf("%.0f Hz: %v s at %v, FuseT60 gives %v s at %v", b.CenterFreq, b.T60, b.Confidence, want.Bands[k].T60, want.Bands[k].Confidence)
		}

		if !(math.Abs(b.T60/0.8-1) <= 0.08) || !(b.Confidence >= 0.85) {
			t.Errorf("%.0f Hz: T60 %.4f s with confidence %.3f, want 0.8 s within 8 %% and at least 0.85", b.CenterFreq, b.T60, b.Confidence)
		}
	}
}

// BenchmarkT60Distribution and BenchmarkT60Fused measure one estimate of 10 s
// of audio at 48 kHz.
func BenchmarkT60Distribution(b *testing.B) {
	x := bursts(10, 0.8, []float64{0.8}, 11)

	for b.Loop() {
		_, err := EstimateT60Distribution(x, testRate)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkT60Fused(b *testing.B) {
	x := bursts(10, 0.8, []float64{0.8}, 11)

	for b.Loop() {
		_, err := EstimateT60Fused(x, testRate, T60Options{})
		if err != nil {
			b.Fatal(err)
		}
	}
}
