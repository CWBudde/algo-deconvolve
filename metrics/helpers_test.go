package metrics

import (
	"math"
	"math/rand"
	"testing"

	algofft "github.com/cwbudde/algo-fft"
)

const (
	testRate = 48000
	// testGap is the silence in samples between the direct path and the tail
	// of the test impulse responses: 5 ms, longer than the ±2.5 ms
	// direct-sound window of the DRR.
	testGap = 240
)

// gaussian returns n samples of seeded Gaussian noise.
func gaussian(seed int64, n int) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals, not security randomness

	x := make([]float64, n)
	for i := range x {
		x[i] = rng.NormFloat64()
	}

	return x
}

// decaying returns the carrier under the amplitude envelope of the
// reverberation time t60 in seconds: 60 dB of decay per t60 (a tail after
// Polack's model).
func decaying(carrier []float64, t60 float64) []float64 {
	x := make([]float64, len(carrier))
	for i, v := range carrier {
		x[i] = v * math.Pow(10, -3*float64(i)/(t60*testRate))
	}

	return x
}

// toneTail returns a tail without the statistics of noise: one tone at the
// centre of each octave band from 63 Hz to 8 kHz, with seeded phases, under
// the envelope of the reverberation time t60. Every band then decays
// smoothly at exactly that rate.
func toneTail(seed int64, t60 float64, n int) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals, not security randomness
	x := make([]float64, n)

	for k := -4; k <= 3; k++ {
		f := 1000 * math.Pow(10, 0.3*float64(k))
		phase := 2 * math.Pi * rng.Float64()

		for i := range x {
			x[i] += math.Sin(2*math.Pi*f*float64(i)/testRate + phase)
		}
	}

	return decaying(x, t60)
}

// tailSamples is the number of samples in which a tail of t60 seconds decays
// by 90 dB.
func tailSamples(t60 float64) int {
	return int(1.5 * t60 * testRate)
}

// buildIR returns an impulse response by definition A: 1.0 at sample pre,
// zeros before it, testGap samples of silence after it and then the tail,
// scaled so that the direct path is drr dB above the energy of the tail.
func buildIR(pre int, tail []float64, drr float64) []float64 {
	gain := math.Sqrt(math.Pow(10, -drr/10) / sumSquares(tail))
	h := make([]float64, pre+1+testGap+len(tail))
	h[pre] = 1

	for i, v := range tail {
		h[pre+1+testGap+i] = gain * v
	}

	return h
}

func dot(a, b []float64) float64 {
	d := 0.0
	for i := range a {
		d += a[i] * b[i]
	}

	return d
}

func scaled(x []float64, g float64) []float64 {
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = g * v
	}

	return out
}

func added(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] + b[i]
	}

	return out
}

// orthogonalTo returns x without its component along ref, scaled to the
// level dB relative to the norm of ref.
func orthogonalTo(x, ref []float64, level float64) []float64 {
	out := added(x, scaled(ref, -dot(x, ref)/dot(ref, ref)))
	// A second pass removes what rounding left of the first.
	out = added(out, scaled(ref, -dot(out, ref)/dot(ref, ref)))

	return scaled(out, math.Sqrt(dot(ref, ref)/dot(out, out))*math.Pow(10, level/20))
}

// convolve is the reference convolution of the tests.
func convolve(t *testing.T, a, b []float64) []float64 {
	t.Helper()

	out := make([]float64, len(a)+len(b)-1)

	err := algofft.ConvolveReal64(out, a, b)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// monoTruth returns the truth of a noiseless mono case: y = s * h.
func monoTruth(t *testing.T, s, h []float64, pre int) *Truth {
	t.Helper()

	return &Truth{
		SampleRate: testRate,
		S:          s,
		H:          [][]float64{h},
		PreDelay:   []int{pre},
		Y:          [][]float64{convolve(t, s, h)},
	}
}

// mustScore scores a mono estimate and fails the test on an error.
func mustScore(t *testing.T, truth *Truth, s, h []float64, pre int) *Report {
	t.Helper()

	r, err := Score(truth, &Estimate{S: s, H: [][]float64{h}, PreDelay: []int{pre}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if len(r.Channels) != 1 {
		t.Fatalf("got %d channel reports, want 1", len(r.Channels))
	}

	return r
}

// testCase is a small truth shared by several tests: a dry burst of noise
// and a tail of 0.4 s with the direct path at sample 96.
type testCase struct {
	truth *Truth
	s, h  []float64
	pre   int
}

func newTestCase(t *testing.T) testCase {
	t.Helper()

	const pre = 96

	s := gaussian(11, testRate/10)
	h := buildIR(pre, decaying(gaussian(12, tailSamples(0.4)), 0.4), 3)

	return testCase{truth: monoTruth(t, s, h, pre), s: s, h: h, pre: pre}
}
