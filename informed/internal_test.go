package informed

import (
	"math"
	"math/rand"
	"testing"

	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

// TestFirstArrival checks the choice between the first peak and a larger one later.
func TestFirstArrival(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		x      []float64
		direct int
	}{
		{"largest first", []float64{0, 0.1, 1, 0.2, 0, -0.4}, 2},
		{"larger later", []float64{0, 0.2, 0.6, -0.7, 0.1, 0, -1, 0}, 3},
		{"less than half of the largest", []float64{0, 0.4, 0, 0, 0, -1, 0}, 5},
		{"at the start", []float64{-1, 0.5}, 0},
		{"at the end", []float64{0, 0, 1}, 2},
	} {
		if got := firstArrival(tc.x); got != tc.direct {
			t.Errorf("%s: sample %d, want %d", tc.name, got, tc.direct)
		}
	}
}

// TestFind checks that the arrival spans from the first sample that stands out to the largest.
func TestFind(t *testing.T) {
	t.Parallel()

	x := map[int]float64{-30: 0.5, -4: 0.3, -2: 0.2, 6: 1, 9: 0.9}
	at := func(lag int) float64 { return x[lag] }

	for before, want := range map[int]arrival{20: {-4, 6}, 5: {6, 6}, 100: {-30, 6}} {
		if got := find(at, -50, 50, before); got != want {
			t.Errorf("%d samples before: %+v, want %+v", before, got, want)
		}
	}
}

// TestLoudest checks that frames without the signal are not loud, however few hold it, and that
// quiet ones are.
func TestLoudest(t *testing.T) {
	t.Parallel()

	quiet := make([]float64, 100)
	for i := range quiet {
		quiet[i] = 1e-16
	}

	quiet[7], quiet[8], quiet[40] = 2, 3, 1
	if got := loudest(quiet); got != 1 {
		t.Errorf("three frames of a hundred: loud from %g on, want 1", got)
	}

	quiet[60] = 1e-9
	if got := loudest(quiet); got != 1e-9 {
		t.Errorf("a quiet frame: loud from %g on, want 1e-9", got)
	}

	even := make([]float64, 100)
	for i := range even {
		even[i] = float64(i + 1)
	}

	if got := loudest(even); got != 76 {
		t.Errorf("a hundred frames: loud from %g on, want 76", got)
	}

	if got := loudest(make([]float64, 10)); got != 0 {
		t.Errorf("silence: loud from %g on", got)
	}
}

// TestFittedT60 checks the fit that stands in for a T20: on a decay of 1 s that ends in a noise
// 22 dB below its start.
func TestFittedT60(t *testing.T) {
	t.Parallel()

	const fs = 16000

	rng := rand.New(rand.NewSource(1)) //nolint:gosec // reproducible test signals
	x := make([]float64, 2*fs)

	for i := range x {
		x[i] = rng.NormFloat64()*math.Pow(10, -3*float64(i)/fs) + rng.NormFloat64()*0.08
	}

	analyzer := mir.NewAnalyzer(fs)

	decay, _, err := analyzer.CompensatedDecayTimes(x)
	if err != nil {
		t.Fatal(err)
	}

	got := fittedT60(analyzer, x)
	t.Logf("T20 %g s, fitted %.3f s", decay.T20, got)

	if decay.T20 != 0 || !(math.Abs(got-1) <= 0.1) {
		t.Errorf("T20 %g s, fitted %.3f s, want none and 1 s", decay.T20, got)
	}

	if got := fittedT60(analyzer, x[fs:]); !math.IsNaN(got) {
		t.Errorf("%g s from noise alone", got)
	}
}

// TestMatch checks that the level of the tail leaves the noise of the fitted part out.
func TestMatch(t *testing.T) {
	t.Parallel()

	const fs = 16000

	rng := rand.New(rand.NewSource(2)) //nolint:gosec // reproducible test signals
	h, z := make([]float64, fs), make([]float64, fs)

	for i := range h {
		z[i] = rng.NormFloat64()
		h[i] = 0.1*rng.NormFloat64() + 0.2*rng.NormFloat64()
	}

	r := &response{sampleRate: fs, h: h}
	d := Decay{T60: 1, Splice: 0.5, Status: DecayMeasured}

	if got := math.Exp(r.match(h, z, &d, 0.04)); !(math.Abs(got-0.1) <= 0.02) {
		t.Errorf("level %.3f, want 0.1", got)
	}

	if got := r.match(h, z, &d, 0.1); !math.IsNaN(got) || d.Status != DecayNotMeasured || !math.IsNaN(d.T60) || !math.IsNaN(d.Splice) {
		t.Errorf("level %g and %+v for a band that holds noise alone", got, d)
	}
}

// TestSpread checks the values that fill the gaps.
func TestSpread(t *testing.T) {
	t.Parallel()

	nan := math.NaN()

	v := []float64{nan, 1, nan, nan, 4, nan}
	if !spread(v) {
		t.Error("no value found")
	}

	for i, want := range []float64{1, 1, 2, 3, 4, 4} {
		if !(math.Abs(v[i]-want) <= 1e-12) {
			t.Errorf("value %d is %g, want %g", i, v[i], want)
		}
	}

	if spread([]float64{nan, nan}) {
		t.Error("a value found among none")
	}
}

// TestOctaveWeights checks that the bands add up to all of a signal.
func TestOctaveWeights(t *testing.T) {
	t.Parallel()

	centres := []float64{63, 126, 251, 501}
	sum := make([]float64, 500)

	for b := range centres {
		for k, w := range octaveWeights(centres, b, len(sum), 8000) {
			if w < 0 || w > 1 {
				t.Fatalf("band %d has the weight %g at bin %d", b, w, k)
			}

			sum[k] += w
		}
	}

	for k, v := range sum {
		if !(math.Abs(v-1) <= 1e-12) {
			t.Fatalf("the weights at bin %d add up to %g", k, v)
		}
	}
}

// TestFrames checks, for lengths that are and are not a multiple of the hop, that the frames of a
// signal hold its energy and that it comes back from them where nothing exceeds the limit.
func TestFrames(t *testing.T) {
	t.Parallel()

	f, err := newFrames(8000)
	if err != nil {
		t.Fatal(err)
	}

	l := levels{noise: make(curve, f.Bins()), share: make(curve, f.Bins())}
	for k := range l.noise {
		l.noise[k] = 1
	}

	for _, n := range []int{20 * f.Hop(), 20*f.Hop() + 1, 21*f.Hop() - 1} {
		x := make([]float64, n)
		for i := range x {
			x[i] = math.Cos(0.3 * float64(i))
		}

		held := 0.0

		err := f.both(x, x, 0, func([]float64) error {
			for k, v := range f.bins {
				twice := 2.0
				if k == 0 || k == len(f.bins)-1 {
					twice = 1
				}

				held += twice * power(v) / float64(f.NFFT())
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		if want := energy(x); math.Abs(held/want-1) > 1e-12 {
			t.Errorf("%d samples: the frames hold an energy of %.12g, want %.12g", n, held, want)
		}

		got, _, err := f.clip(x, x, l, 1e6)
		if err != nil {
			t.Fatal(err)
		}

		if len(got) != n {
			t.Fatalf("%d samples: got %d", n, len(got))
		}

		for i, v := range got {
			if math.Abs(v-x[i]) > 1e-12 {
				t.Fatalf("%d samples: %g at sample %d, want %g", n, v, i, x[i])
			}
		}
	}
}
