package params

import (
	"errors"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/synth"
)

// distribution runs EstimateT60Distribution and fails the test on an error.
func distribution(t *testing.T, x []float64) *DistributionEstimate {
	t.Helper()

	est, err := EstimateT60Distribution(x, testRate)
	if err != nil {
		t.Fatal(err)
	}

	return est
}

// logDistribution logs every band of an estimate.
func logDistribution(t *testing.T, label string, est *DistributionEstimate) {
	t.Helper()

	for _, b := range est.Bands {
		t.Logf("%s %6.0f Hz: T60 %.4f s [%.4f, %.4f], span %.3f s, %d spans, %d separate, excess %.2f, noise %.3g, %v",
			label, b.CenterFreq, b.T60, b.Low, b.High, b.SpanSeconds, b.Spans, b.Separate, b.Excess, b.NoisePower, b.Status)
	}
}

// checkDistribution checks that every band has an estimate within lowTol of
// want in the bands below 200 Hz and within tol in the others.
func checkDistribution(t *testing.T, label string, est *DistributionEstimate, want []float64, lowTol, tol float64) {
	t.Helper()
	logDistribution(t, label, est)

	for k, b := range est.Bands {
		truth := want[min(k, len(want)-1)]

		limit := tol
		if b.CenterFreq < 200 {
			limit = lowTol
		}

		if e := b.T60/truth - 1; !(math.Abs(e) <= limit) {
			t.Errorf("%s, %.0f Hz: T60 %.4f s, error %+.1f %% (%v), want within %.0f %% of %.2f s",
				label, b.CenterFreq, b.T60, 100*e, b.Status, 100*limit, truth)
		}

		if !(b.Low <= b.T60 && b.T60 <= b.High) || b.Separate < minSlopeSpans || b.Spans < b.Separate || !(b.Excess >= minSlopeExcess && b.Excess <= 1) {
			t.Errorf("%s, %.0f Hz: inconsistent estimate %+v", label, b.CenterFreq, b)
		}
	}
}

// TestDistributionBursts checks the estimate on decaying noise bursts of a
// known T60 with and without stationary noise.
func TestDistributionBursts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		t60, period float64
		snr         float64
		lowTol, tol float64
	}{
		// Measured largest errors at 63 and 125 Hz, and from 250 Hz up:
		// 1.8 and 0.8 %, 9.2 and 2.4 %, 8.2 and 1.9 %, 1.5 and 2.6 %, 4.3
		// and 4.8 %. The two low bands hold few independent energies per
		// span, so they scatter.
		{"0.3 s", 0.3, 0.5, math.Inf(1), 0.04, 0.03},
		{"0.8 s", 0.8, 0.8, math.Inf(1), 0.12, 0.04},
		{"0.8 s in noise", 0.8, 0.8, 30, 0.12, 0.04},
		{"1.5 s in noise", 1.5, 1.2, 30, 0.05, 0.04},
		{"0.5 s in strong noise", 0.5, 1.0, 20, 0.08, 0.07},
	} {
		x := bursts(10, tc.period, []float64{tc.t60}, 11)
		if !math.IsInf(tc.snr, 1) {
			addNoise(x, tc.snr, 99)
		}

		checkDistribution(t, tc.name, distribution(t, x), []float64{tc.t60}, tc.lowTol, tc.tol)
	}
}

// TestDistributionTilted checks a T60 that falls with frequency.
func TestDistributionTilted(t *testing.T) {
	t.Parallel()

	want := []float64{0.9, 0.85, 0.8, 0.75, 0.7, 0.6, 0.5, 0.4}
	x := bursts(10, 0.8, want, 5)
	addNoise(x, 40, 7)

	// Measured: −5.5 % at 63 Hz, +0.9 % to +5.6 % above.
	checkDistribution(t, "tilted", distribution(t, x), want, 0.1, 0.08)
}

// TestDistributionNoisePower checks that the noise floor is the mean power per
// sample of the band, in the unit of BandT60.NoisePower.
func TestDistributionNoisePower(t *testing.T) {
	t.Parallel()

	x := gaussian(10*testRate, 5)
	est := distribution(t, x)

	for k, xb := range octaves(testRate).ProcessBlock(x) {
		p := 0.0
		for _, v := range xb {
			p += v * v
		}

		p /= float64(len(xb))
		t.Logf("%.0f Hz: floor %.3f of the noise power", est.Bands[k].CenterFreq, est.Bands[k].NoisePower/p)

		// Measured: 0.58 to 0.72. The floor is the lowest value the tracker
		// takes, so it lies below the mean power.
		if r := est.Bands[k].NoisePower / p; !(r > 0.45 && r < 0.9) {
			t.Errorf("%.0f Hz: floor %.3f of the noise power", est.Bands[k].CenterFreq, r)
		}
	}
}

// TestDistributionNoDecay checks signals without a free decay, which must
// give no estimate rather than a wrong one.
func TestDistributionNoDecay(t *testing.T) {
	t.Parallel()

	const n = 10 * testRate

	tone, chord, swell, gated := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	noise, carrier := gaussian(n, 3), gaussian(n, 4)

	for i := range tone {
		at := float64(i) / testRate

		for k := 1; k <= 12; k++ {
			tone[i] += math.Sin(2*math.Pi*220*float64(k)*at) / float64(k)
		}

		// Two partials 0.13 Hz apart in every octave: their beat falls by
		// a few dB per second for seconds, and rises for as long.
		for f := 63.0; f < 9000; f *= 2 {
			chord[i] += math.Sin(2*math.Pi*f*at) + 0.6*math.Sin(2*math.Pi*(f+0.13)*at)
		}

		// The level rises and falls by 60 dB/s in turns of 0.4 s.
		phase := math.Mod(at, 0.8)
		swell[i] = carrier[i] * math.Pow(10, -3*math.Min(phase, 0.8-phase))

		// A source that stops in a room without reverberation.
		if math.Mod(at, 1) < 0.5 {
			gated[i] = carrier[i]
		}
	}

	addNoise(gated, 50, 8)

	for name, x := range map[string][]float64{
		"steady tone": tone, "steady noise": noise, "slow beat": chord, "swell": swell, "stops without a room": gated,
	} {
		est := distribution(t, x)
		logDistribution(t, name, est)

		for _, b := range est.Bands {
			if b.Status == StatusOK || b.Status == StatusNone || !math.IsNaN(b.T60) || !math.IsNaN(b.Low) || !math.IsNaN(b.High) {
				t.Errorf("%s, %.0f Hz: T60 %.4f s (%v), want no estimate and a reason", name, b.CenterFreq, b.T60, b.Status)
			}
		}
	}
}

// TestDistributionSlowRelease checks a source that fades more slowly than the
// room: the estimate reads long, never short.
func TestDistributionSlowRelease(t *testing.T) {
	t.Parallel()

	const truth = 0.4

	y := convolve(t, releasedNotes(10, 1.0, 0.3, 1.2, 43), room(truth, 41))
	addNoise(y, 40, 47)

	est := distribution(t, y)
	logDistribution(t, "release 1.2 s", est)

	for _, b := range est.Bands {
		// Measured: 1.21 to 1.29 s, the release of the source.
		if !(b.T60 >= truth && b.T60 <= 1.4) {
			t.Errorf("%.0f Hz: T60 %.4f s (%v), want the release of 1.2 s and never less than the room's %.1f s", b.CenterFreq, b.T60, b.Status, truth)
		}
	}
}

// TestDistributionFalseAlarms counts the estimates that signals without a
// decay get over several seeds: noise that is gated in a room without
// reverberation, and noise whose level swells and fades at the same rate.
func TestDistributionFalseAlarms(t *testing.T) {
	t.Parallel()

	const (
		n     = 10 * testRate
		seeds = 8
	)

	counts := map[string]int{}

	for seed := range uint64(seeds) {
		gated, swell := gaussian(n, 900+seed), gaussian(n, 900+seed)

		for i := range gated {
			at := float64(i) / testRate
			if math.Mod(at, 1) >= 0.5 {
				gated[i] = 0
			}

			phase := math.Mod(at, 0.8)
			swell[i] *= math.Pow(10, -3*math.Min(phase, 0.8-phase))
		}

		addNoise(gated, 50, seed)

		for name, x := range map[string][]float64{"gated": gated, "swell": swell} {
			for _, b := range distribution(t, x).Bands {
				if b.Status == StatusOK {
					counts[name]++
				}
			}
		}
	}

	t.Logf("estimates in %d bands each: %v", 8*seeds, counts)

	// Measured over 16 seeds: none for gated noise and 1 of 128 for the
	// swell; without minSlopeOverlap 40 and 13.
	if counts["gated"] > 1 || counts["swell"] > 3 {
		t.Errorf("%v estimates of a decay that is not there in %d bands each", counts, 8*seeds)
	}
}

// TestDistributionDeterministic checks that equal input gives equal output,
// also from concurrent calls, and that the input is not changed.
func TestDistributionDeterministic(t *testing.T) {
	t.Parallel()

	x := bursts(4, 0.5, []float64{0.5}, 77)
	addNoise(x, 40, 78)

	before := slices.Clone(x)
	want := distribution(t, x)

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			est, err := EstimateT60Distribution(x, testRate)
			if err != nil {
				t.Error(err)

				return
			}

			for k, b := range est.Bands {
				if math.Float64bits(b.T60) != math.Float64bits(want.Bands[k].T60) || b.Spans != want.Bands[k].Spans || b.Status != want.Bands[k].Status {
					t.Errorf("band %d differs between calls: %+v and %+v", k, b, want.Bands[k])
				}
			}
		})
	}

	wg.Wait()

	if !slices.Equal(x, before) {
		t.Error("the input was changed")
	}
}

// TestDistributionScale checks that the estimate does not depend on the level
// of the signal.
func TestDistributionScale(t *testing.T) {
	t.Parallel()

	x := bursts(6, 0.6, []float64{0.6}, 9)
	want := distribution(t, x)

	// A power of two scales every value exactly.
	for i := range x {
		x[i] *= math.Ldexp(1, -40)
	}

	for k, b := range distribution(t, x).Bands {
		if !(math.Abs(b.T60-want.Bands[k].T60) <= 1e-9) {
			t.Errorf("%.0f Hz: T60 %v s at −240 dB, %v s at full level", b.CenterFreq, b.T60, want.Bands[k].T60)
		}
	}
}

// TestDistributionSilence checks digital silence, and a signal of one frame.
func TestDistributionSilence(t *testing.T) {
	t.Parallel()

	for _, n := range []int{4096, 10 * testRate} {
		for _, b := range distribution(t, make([]float64, n)).Bands {
			if b.Status != StatusNoEnergy || !math.IsNaN(b.T60) || b.NoisePower != 0 {
				t.Errorf("%d samples, %.0f Hz: %+v, want no energy", n, b.CenterFreq, b)
			}
		}
	}
}

// TestDistributionErrors checks the errors for input that cannot be read.
func TestDistributionErrors(t *testing.T) {
	t.Parallel()

	ok := make([]float64, testRate)

	for name, tc := range map[string]struct {
		x    []float64
		fs   int
		want error
	}{
		"zero rate":     {ok, 0, ErrSampleRate},
		"negative rate": {ok, -1, ErrSampleRate},
		"empty":         {nil, testRate, ErrEmpty},
		"NaN":           {append(slices.Clone(ok), math.NaN()), testRate, ErrNonFinite},
		"Inf":           {append(slices.Clone(ok), math.Inf(1)), testRate, ErrNonFinite},
		"short":         {make([]float64, 4095), testRate, ErrTooShort},
		"no band":       {ok, 150, ErrNoBands},
	} {
		est, err := EstimateT60Distribution(tc.x, tc.fs)
		if !errors.Is(err, tc.want) || est != nil {
			t.Errorf("%s: estimate %v, error %v; want %v", name, est, err, tc.want)
		}

		fused, err := EstimateT60Fused(tc.x, tc.fs, T60Options{})
		if !errors.Is(err, tc.want) || fused != nil {
			t.Errorf("%s: fused estimate %v, error %v; want %v", name, fused, err, tc.want)
		}
	}

	// A bad option is reported first, as by EstimateT60.
	for _, x := range [][]float64{ok, ok[:100]} {
		_, err := EstimateT60Fused(x, testRate, T60Options{MinDecays: -1})
		if !errors.Is(err, ErrOption) {
			t.Errorf("bad option, %d samples: error %v, want %v", len(x), err, ErrOption)
		}
	}
}

// TestDistributionBands checks that the bands are those of synth.Bands at
// every sample rate, down to rates where only a few bands fit.
func TestDistributionBands(t *testing.T) {
	t.Parallel()

	for _, fs := range []int{200, 1000, 16000, 44100, 96000} {
		x := gaussian(3*fs, 1)

		est, err := EstimateT60Fused(x, fs, T60Options{})
		if err != nil {
			t.Fatalf("%d Hz: %v", fs, err)
		}

		var centres []float64
		for _, b := range est.Bands {
			centres = append(centres, b.CenterFreq)
		}

		if want := synth.Bands(fs); !slices.Equal(centres, want) || len(est.T60s()) != len(want) {
			t.Errorf("%d Hz: bands %v, synth.Bands %v", fs, centres, want)
		}
	}
}
