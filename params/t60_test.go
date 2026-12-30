package params

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	algofft "github.com/cwbudde/algo-fft"
)

const testRate = 48000

// gaussian returns n samples of white Gaussian noise of unit variance.
func gaussian(n int, seed uint64) []float64 {
	rng := rand.New(rand.NewPCG(seed, 0x5eed)) //nolint:gosec // reproducible test signals
	out := make([]float64, n)

	for i := range out {
		out[i] = rng.NormFloat64()
	}

	return out
}

// envelope returns the amplitude envelope exp(−3·ln10·t/T60) of a decay of
// the given T60 at sample i.
func envelope(i int, t60 float64) float64 {
	return math.Exp(-3 * math.Ln10 * float64(i) / (t60 * testRate))
}

// bursts returns seconds of exponentially decaying noise bursts that start
// abruptly every period seconds (jittered by up to a tenth of it), each the
// band signals of the octave bank with the envelope of t60s[band] (one value
// for all bands, or one per band), summed. Each burst lasts until the next
// one starts. The peak is 0.5.
func bursts(seconds, period float64, t60s []float64, seed uint64) []float64 {
	n := int(seconds * testRate)
	out := make([]float64, n)
	rng := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // reproducible test signals

	var onsets []int
	for t := 0.05; t < seconds; t += period {
		onsets = append(onsets, int((t+0.1*period*rng.Float64())*testRate))
	}

	b := bank.Octave(1, testRate, bank.WithFrequencyRange(bandLowHz, bandHighHz))

	for j, at := range onsets {
		end := n
		if j+1 < len(onsets) {
			end = onsets[j+1]
		}

		carrier := gaussian(end-at, seed+uint64(j)*7919)

		if len(t60s) == 1 {
			for i, v := range carrier {
				out[at+i] += v * envelope(i, t60s[0])
			}

			continue
		}

		b.Reset()

		for k, band := range b.ProcessBlock(carrier) {
			for i, v := range band {
				out[at+i] += v * envelope(i, t60s[k])
			}
		}
	}

	scale(out, 0.5)

	return out
}

// scale scales x to the peak magnitude peak.
func scale(x []float64, peak float64) {
	largest := 0.0
	for _, v := range x {
		largest = math.Max(largest, math.Abs(v))
	}

	for i := range x {
		x[i] *= peak / largest
	}
}

// addNoise adds white Gaussian noise whose power is snrDB below the mean
// power of x.
func addNoise(x []float64, snrDB float64, seed uint64) {
	p := 0.0
	for _, v := range x {
		p += v * v
	}

	p /= float64(len(x))
	g := math.Sqrt(p * math.Pow(10, -snrDB/10))

	for i, v := range gaussian(len(x), seed) {
		x[i] += g * v
	}
}

// room returns a mono exponential noise tail of the given T60 with a unit
// direct path at sample 0, lasting until it has decayed by 80 dB.
func room(t60 float64, seed uint64) []float64 {
	n := int(t60 * 80 / 60 * testRate)
	h := gaussian(n, seed)

	for i := range h {
		h[i] *= 0.05 * envelope(i, t60)
	}

	h[0] = 1

	return h
}

// convolve returns s * h.
func convolve(t *testing.T, s, h []float64) []float64 {
	t.Helper()

	y := make([]float64, len(s)+len(h)-1)

	err := algofft.ConvolveReal64(y, s, h)
	if err != nil {
		t.Fatal(err)
	}

	return y
}

// estimate runs EstimateT60 and fails the test on an error.
func estimate(t *testing.T, x []float64, opts T60Options) *T60Estimate {
	t.Helper()

	est, err := EstimateT60(x, testRate, opts)
	if err != nil {
		t.Fatal(err)
	}

	return est
}

// logBands logs every band of an estimate.
func logBands(t *testing.T, label string, est *T60Estimate) {
	t.Helper()

	for _, b := range est.Bands {
		t.Logf("%s %6.0f Hz: T60 %.4f s [%.4f, %.4f], %d of %d decays, %d rejected, peak %.1f dB over the floor, %v",
			label, b.CenterFreq, b.T60, b.Low, b.High, b.Decays, b.Candidates, b.Rejected, b.PeakToNoiseDB, b.Status)
	}
}

// TestT60Bursts checks the estimate on decaying noise bursts of a known T60,
// equal in every band, with and without stationary noise.
func TestT60Bursts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		t60    float64
		period float64
		snr    float64 // dB below the mean power; +Inf for none
		tol    float64 // largest relative error in any band
	}{
		// Measured largest errors over the eight bands: 0.5 %, 2.4 %,
		// 4.8 % and 12.0 %. In noise the 63 and 125 Hz bands read long
		// (+4 % to +12 %), because the minimum-statistics floor reads
		// their noise power low (0.71 and 0.78 of the truth in a probe of
		// the signal of TestT60NoiseTerm, 0.94 to 1.04 from 250 Hz up),
		// so the noise term explains too little of the end of a decay.
		{"0.3 s", 0.3, 0.5, math.Inf(1), 0.03},
		{"0.8 s", 0.8, 0.8, math.Inf(1), 0.04},
		{"0.8 s in noise", 0.8, 0.8, 30, 0.07},
		{"1.5 s in noise", 1.5, 1.2, 30, 0.15},
	} {
		x := bursts(10, tc.period, []float64{tc.t60}, 11)
		if !math.IsInf(tc.snr, 1) {
			addNoise(x, tc.snr, 99)
		}

		est := estimate(t, x, T60Options{})
		logBands(t, tc.name, est)

		for _, b := range est.Bands {
			if b.Status != StatusOK {
				t.Errorf("%s, %.0f Hz: %v, want an estimate", tc.name, b.CenterFreq, b.Status)

				continue
			}

			if e := (b.T60 - tc.t60) / tc.t60; !(math.Abs(e) <= tc.tol) {
				t.Errorf("%s, %.0f Hz: T60 %.4f s, error %+.1f %%, want within %.0f %%", tc.name, b.CenterFreq, b.T60, 100*e, 100*tc.tol)
			}

			if !(b.Low <= b.T60 && b.T60 <= b.High) || b.Decays < DefaultMinDecays || b.Decays > b.Candidates {
				t.Errorf("%s, %.0f Hz: T60 %.4f outside [%.4f, %.4f] or %d of %d decays", tc.name, b.CenterFreq, b.T60, b.Low, b.High, b.Decays, b.Candidates)
			}
		}
	}
}

// TestT60BurstsTilted checks a T60 that falls with frequency. The octave
// filters let a slower band below into a band (docs/decisions.md item 1.7), so the upper
// bands read somewhat long.
func TestT60BurstsTilted(t *testing.T) {
	t.Parallel()

	want := []float64{0.9, 0.85, 0.8, 0.75, 0.7, 0.6, 0.5, 0.4}

	x := bursts(10, 0.8, want, 5)
	addNoise(x, 40, 7)

	est := estimate(t, x, T60Options{})
	logBands(t, "tilted", est)

	for k, b := range est.Bands {
		// Measured: +1.2 % to +6.9 %, all long: each band holds some of
		// the slower band below it.
		if e := (b.T60 - want[k]) / want[k]; !(math.Abs(e) <= 0.1) {
			t.Errorf("%.0f Hz: T60 %.4f s, want %.2f s within 10 %% (error %+.1f %%, %v)", b.CenterFreq, b.T60, want[k], 100*e, b.Status)
		}
	}
}

// TestT60NoiseTerm checks that the noise term of the fit keeps the estimate
// from reading long where the decays run into a stationary noise floor.
func TestT60NoiseTerm(t *testing.T) {
	t.Parallel()

	// Long decays, close together, in strong noise: every decay reaches the
	// floor before the next burst.
	x := bursts(10, 1.0, []float64{0.5}, 21)
	addNoise(x, 20, 23)

	est := estimate(t, x, T60Options{})
	logBands(t, "noise term", est)

	for _, b := range est.Bands {
		// Measured from 250 Hz up: −2.6 % to −0.2 %; without the noise
		// term these bands read +4.1 % to +14.7 %. The 63 and 125 Hz
		// bands read +10.9 % and +6.9 % with it (+26.6 % and +27.0 %
		// without), because the floor reads their noise low (see
		// TestT60Bursts).
		tol := 0.04
		if b.CenterFreq < 200 {
			tol = 0.15
		}

		if e := (b.T60 - 0.5) / 0.5; !(math.Abs(e) <= tol) {
			t.Errorf("%.0f Hz: T60 %.4f s, error %+.1f %% (%v), want within %.0f %%", b.CenterFreq, b.T60, 100*e, b.Status, 100*tol)
		}
	}
}

// TestT60GatedDecays checks decays that digital silence cuts off: bursts
// of 0.5 s whose decay stops abruptly into exact zeros, without any noise.
// The start of the silence ends a candidate like an onset, so the cut is
// not read as a concave decay.
func TestT60GatedDecays(t *testing.T) {
	t.Parallel()

	const truth = 0.5

	x := make([]float64, 6*testRate)

	for j := range 6 {
		at := j * testRate
		for i, v := range gaussian(testRate/2, uint64(100+j)) {
			x[at+i] = 0.5 * v * envelope(i, truth)
		}
	}

	est := estimate(t, x, T60Options{})
	logBands(t, "gated", est)

	estimated := 0

	for _, b := range est.Bands {
		if b.Rejected != 0 {
			t.Errorf("%.0f Hz: %d runs rejected as concave, want none", b.CenterFreq, b.Rejected)
		}

		if b.Status != StatusOK {
			continue
		}

		estimated++

		// Measured: −0.7 % to +3.5 % in the seven bands from 125 Hz up;
		// at 63 Hz three candidates give no consistent mode (StatusFitFailed).
		if e := (b.T60 - truth) / truth; !(math.Abs(e) <= 0.05) {
			t.Errorf("%.0f Hz: T60 %.4f s, error %+.1f %%, want within 5 %%", b.CenterFreq, b.T60, 100*e)
		}
	}

	if estimated < 7 {
		t.Errorf("%d bands with an estimate, measured 7", estimated)
	}
}

// TestT60NoFreeDecay checks that a signal without a free decay gives no
// estimate in any band, rather than a wrong one.
func TestT60NoFreeDecay(t *testing.T) {
	t.Parallel()

	n := 10 * testRate
	tone := make([]float64, n)

	for i := range tone {
		for k := 1; k <= 12; k++ {
			tone[i] += math.Sin(2*math.Pi*220*float64(k)*float64(i)/testRate) / float64(k)
		}
	}

	scale(tone, 0.5)

	noise := gaussian(n, 3)
	scale(noise, 0.5)

	for name, x := range map[string][]float64{"steady tone": tone, "steady noise": noise} {
		est := estimate(t, x, T60Options{})
		logBands(t, name, est)

		for _, b := range est.Bands {
			if b.Status == StatusOK || !math.IsNaN(b.T60) || b.Status == StatusNone {
				t.Errorf("%s, %.0f Hz: T60 %.4f s (%v), want no estimate and a reason", name, b.CenterFreq, b.T60, b.Status)
			}
		}
	}
}

// releasedNotes returns notes of white noise held for held seconds that then
// fade with the given T60 (the release of the source), one every period
// seconds; release 0 stops them abruptly.
func releasedNotes(seconds, period, held, release float64, seed uint64) []float64 {
	n := int(seconds * testRate)
	s := make([]float64, n)
	h := int(held * testRate)

	for j, at := 0, int(0.05*testRate); at < n; j, at = j+1, at+int(period*testRate) {
		carrier := gaussian(min(n-at, int(period*testRate)), seed+uint64(j))

		for i, v := range carrier {
			switch {
			case i < h:
				s[at+i] += v
			case release > 0:
				s[at+i] += v * envelope(i-h, release)
			}
		}
	}

	scale(s, 0.5)

	return s
}

// TestT60SlowRelease checks a source that is still fading when the room
// decays: the estimate never reads shorter than the room, because a decay
// that the source prolongs reads long. It is an upper bound of the T60 of
// the room. A source that fades faster than the room leaves the estimate
// close to the room.
func TestT60SlowRelease(t *testing.T) {
	t.Parallel()

	const truth = 0.4

	h := room(truth, 41)

	for _, tc := range []struct {
		name    string
		release float64
		// lo and hi bound the estimate relative to the room's T60.
		lo, hi float64
	}{
		// Measured: 3.00 to 3.24 times the room from 250 Hz up, the
		// release of the source (1.2 s) and a little more; the 63 and
		// 125 Hz bands give no estimate. Between 2 and 3 of the 6 to 10
		// runs per band are rejected as concave, but the rest still
		// read the release: the estimate is an upper bound of the room.
		{"release 1.2 s", 1.2, 1, 4},
		// Measured: 0.973 to 1.016 times the room: a release shorter
		// than the room leaves the decay to the room.
		{"release 0.1 s", 0.1, 0.95, 1.05},
	} {
		s := releasedNotes(10, 1.0, 0.3, tc.release, 43)
		y := convolve(t, s, h)
		addNoise(y, 40, 47)

		est := estimate(t, y, T60Options{})
		logBands(t, tc.name, est)

		for _, b := range est.Bands {
			if b.Status != StatusOK {
				// No estimate is no wrong estimate.
				continue
			}

			if r := b.T60 / truth; !(r >= tc.lo && r <= tc.hi) {
				t.Errorf("%s, %.0f Hz: T60 %.4f s, %.2f times the room, want %.2f to %.2f", tc.name, b.CenterFreq, b.T60, r, tc.lo, tc.hi)
			}
		}
	}
}

// TestT60Aggregation checks that the estimate leans to the shortest
// consistent decays: one note in three stops abruptly and two fade slowly,
// so most candidates read the release of the source and a third read the
// room. The estimate is that of the room; the median of all candidates
// reads the release.
func TestT60Aggregation(t *testing.T) {
	t.Parallel()

	const (
		truth  = 0.4
		period = 0.8
	)

	h := room(truth, 51)
	abrupt := releasedNotes(12, period, 0.3, 0, 53)
	slow := releasedNotes(12, period, 0.3, 1.5, 59)

	// Note k (0.05 s + k·period on) is abrupt for k divisible by 3.
	s := make([]float64, len(abrupt))
	for i := range s {
		k := int((float64(i)/testRate - 0.05) / period)
		if k%3 == 0 {
			s[i] = abrupt[i]
		} else {
			s[i] = slow[i]
		}
	}

	y := convolve(t, s, h)
	addNoise(y, 40, 61)

	est := estimate(t, y, T60Options{})
	logBands(t, "mixed", est)

	median := estimate(t, y, T60Options{Aggregate: AggregateMedian})
	logBands(t, "mixed, median", median)

	for k, b := range est.Bands {
		// Measured from 250 Hz up: −4.7 % to +3.5 %, where the median of
		// all candidates reads 1.36 to 1.53 s. The 63 and 125 Hz bands
		// have 7 and 9 candidates (the concavity check rejects 7 and 6
		// runs) and read +14.6 % and +22.4 %, the median +53 % and +39 %.
		tol := 0.1
		if b.CenterFreq < 200 {
			tol = 0.3
		}

		if e := (b.T60 - truth) / truth; !(math.Abs(e) <= tol) || !(b.T60 < median.Bands[k].T60) {
			t.Errorf("%.0f Hz: T60 %.4f s, error %+.1f %% (%v), want within %.0f %% and below the median rule's %.4f s",
				b.CenterFreq, b.T60, 100*e, b.Status, 100*tol, median.Bands[k].T60)
		}
	}
}

// TestT60TwoSlope checks the option of two slopes on bursts whose energy is
// the sum of a fast and a slow decay.
func TestT60TwoSlope(t *testing.T) {
	t.Parallel()

	const fast, slow = 0.3, 1.5

	n := 10 * testRate
	x := make([]float64, n)

	for at := int(0.05 * testRate); at < n; at += int(1.5 * testRate) {
		a := gaussian(min(n-at, int(1.5*testRate)), uint64(at))
		b := gaussian(len(a), uint64(at)+1)

		for i := range a {
			// The slow term starts 20 dB below the fast one.
			x[at+i] += a[i]*envelope(i, fast) + 0.1*b[i]*envelope(i, slow)
		}
	}

	scale(x, 0.5)
	addNoise(x, 50, 3)

	est := estimate(t, x, T60Options{TwoSlope: true})
	logBands(t, "two slopes", est)

	for _, b := range est.Bands {
		t.Logf("%.0f Hz: early %.4f s, late %.4f s", b.CenterFreq, b.EarlyT60, b.LateT60)

		// Measured from 500 Hz up: early 0.304 to 0.344 s, late 1.474 to
		// 1.510 s. Below 500 Hz fewer than three candidates resolve both
		// terms, so there is no two-slope estimate (NaN).
		if b.CenterFreq < 400 {
			continue
		}

		if !(math.Abs(b.EarlyT60-fast)/fast <= 0.2) || !(math.Abs(b.LateT60-slow)/slow <= 0.05) {
			t.Errorf("%.0f Hz: early %.4f s and late %.4f s, want %.1f s within 20 %% and %.1f s within 5 %%",
				b.CenterFreq, b.EarlyT60, b.LateT60, fast, slow)
		}
	}

	single := estimate(t, x, T60Options{})
	for _, b := range single.Bands {
		if !math.IsNaN(b.EarlyT60) || !math.IsNaN(b.LateT60) {
			t.Errorf("%.0f Hz: early %v and late %v without TwoSlope, want NaN", b.CenterFreq, b.EarlyT60, b.LateT60)
		}
	}
}

// TestT60Deterministic checks that equal input gives equal output, also from
// concurrent calls, and that the input is not changed.
func TestT60Deterministic(t *testing.T) {
	t.Parallel()

	x := bursts(4, 0.5, []float64{0.5}, 77)
	addNoise(x, 40, 78)
	before := slices.Clone(x)

	first := estimate(t, x, T60Options{})

	var wg sync.WaitGroup

	results := make([]*T60Estimate, 4)
	for i := range results {
		wg.Go(func() {
			est, err := EstimateT60(x, testRate, T60Options{})
			if err != nil {
				t.Error(err)
			}

			results[i] = est
		})
	}

	wg.Wait()

	for _, r := range results {
		if r == nil || !equalEstimates(first, r) {
			t.Fatalf("estimates differ between calls")
		}
	}

	if !slices.Equal(x, before) {
		t.Errorf("the input was changed")
	}
}

// equalEstimates compares two estimates bit for bit, NaN equal to NaN.
func equalEstimates(a, b *T60Estimate) bool {
	if a.SampleRate != b.SampleRate || a.Onsets != b.Onsets || len(a.Bands) != len(b.Bands) {
		return false
	}

	same := func(x, y float64) bool { return math.Float64bits(x) == math.Float64bits(y) }

	for k := range a.Bands {
		p, q := a.Bands[k], b.Bands[k]
		if !same(p.T60, q.T60) || !same(p.Low, q.Low) || !same(p.High, q.High) || !same(p.NoisePower, q.NoisePower) ||
			p.Decays != q.Decays || p.Candidates != q.Candidates || p.Rejected != q.Rejected || p.Status != q.Status {
			return false
		}
	}

	return true
}

// TestT60Silence checks that digital silence gives every band
// StatusNoEnergy and no error.
func TestT60Silence(t *testing.T) {
	t.Parallel()

	est := estimate(t, make([]float64, testRate), T60Options{})

	for _, b := range est.Bands {
		if b.Status != StatusNoEnergy || !math.IsNaN(b.T60) || !math.IsInf(b.PeakToNoiseDB, -1) {
			t.Errorf("%.0f Hz: %v, T60 %v, peak %v dB; want no energy, NaN and −Inf", b.CenterFreq, b.Status, b.T60, b.PeakToNoiseDB)
		}
	}
}

// TestT60Errors checks the errors for input that cannot be read.
func TestT60Errors(t *testing.T) {
	t.Parallel()

	ok := make([]float64, testRate)

	for name, tc := range map[string]struct {
		x    []float64
		fs   int
		opts T60Options
		want error
	}{
		"zero rate":       {ok, 0, T60Options{}, ErrSampleRate},
		"negative rate":   {ok, -48000, T60Options{}, ErrSampleRate},
		"empty":           {nil, testRate, T60Options{}, ErrEmpty},
		"NaN":             {append(slices.Clone(ok), math.NaN()), testRate, T60Options{}, ErrNonFinite},
		"Inf":             {append(slices.Clone(ok), math.Inf(-1)), testRate, T60Options{}, ErrNonFinite},
		"short":           {make([]float64, 479), testRate, T60Options{}, ErrTooShort},
		"no band":         {ok, 150, T60Options{}, ErrNoBands},
		"sub-frame":       {ok, testRate, T60Options{SubframeSeconds: -1}, ErrOption},
		"drop":            {ok, testRate, T60Options{MinDropDB: math.Inf(1)}, ErrOption},
		"decay":           {ok, testRate, T60Options{MinDecaySeconds: math.NaN()}, ErrOption},
		"decays":          {ok, testRate, T60Options{MinDecays: -1}, ErrOption},
		"fit":             {ok, testRate, T60Options{Fit: 7}, ErrOption},
		"aggregate":       {ok, testRate, T60Options{Aggregate: -1}, ErrOption},
		"group width":     {ok, testRate, T60Options{GroupWidth: 0.5}, ErrOption},
		"quantile":        {ok, testRate, T60Options{LowQuantile: 1}, ErrOption},
		"sub-frame in fs": {make([]float64, 3), 400, T60Options{}, ErrTooShort},
	} {
		est, err := EstimateT60(tc.x, tc.fs, tc.opts)
		if !errors.Is(err, tc.want) || est != nil {
			t.Errorf("%s: estimate %v, error %v; want %v", name, est, err, tc.want)
		}
	}

	// One sub-frame is enough to give a result.
	_, err := EstimateT60(make([]float64, 480), testRate, T60Options{})
	if err != nil {
		t.Errorf("one sub-frame: %v", err)
	}
}

// TestT60Bands checks that the bands are those of synth.Bands, so that
// T60s can fill synth.Params.T60.
func TestT60Bands(t *testing.T) {
	t.Parallel()

	for _, fs := range []int{16000, 44100, 48000, 96000} {
		x := gaussian(fs, 1)

		est, err := EstimateT60(x, fs, T60Options{})
		if err != nil {
			t.Fatal(err)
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

// TestStatusStrings checks the names of the enumerations.
func TestStatusStrings(t *testing.T) {
	t.Parallel()

	for v, want := range map[interface{ String() string }]string{
		StatusNone: "none", StatusOK: "ok", StatusNoEnergy: "no energy above the noise",
		StatusNoDecay: "no free decay", StatusFitFailed: "fit failed", Status(9): "Status(9)",
		FitLikelihood: "likelihood", FitDecayCurve: "decay-curve", FitMethod(9): "FitMethod(9)",
		AggregateFirstMode: "first-mode", AggregateShortestGroup: "shortest-group",
		AggregateLowQuantile: "low-quantile", AggregateMedian: "median", Aggregation(9): "Aggregation(9)",
	} {
		if got := v.String(); got != want {
			t.Errorf("%T(%v): %q, want %q", v, v, got, want)
		}
	}
}
