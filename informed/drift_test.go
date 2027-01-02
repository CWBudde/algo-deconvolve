package informed

import (
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-dsp/dsp/resample"
)

// slowed returns x as a clock that runs faster by drift records it: sample n is x at n/(1+drift).
// It is a sum over 256 samples by a sinc under a Blackman-Harris window, and shares nothing with
// stretch. With bounds it returns the samples from the first to before the second.
func slowed(x []float64, drift float64, bounds ...int) []float64 {
	// The window over the distance, in steps of 1/density samples and linear between them.
	const half, density = 128, 512

	window := make([]float64, half*density+2)
	for i := range window {
		a := math.Pi * float64(i) / (half * density)
		window[i] = 0.35875 + 0.48829*math.Cos(a) + 0.14128*math.Cos(2*a) + 0.01168*math.Cos(3*a)
	}

	from, to := 0, int(math.Round(float64(len(x))*(1+drift)))
	if len(bounds) == 2 {
		from, to = bounds[0], bounds[1]
	}

	out := make([]float64, to-from)

	for n := range out {
		at := float64(from+n) / (1 + drift)
		whole := int(math.Floor(at))
		part := at - float64(whole)

		if part == 0 {
			if whole < len(x) {
				out[n] = x[whole]
			}

			continue
		}

		// sin(π(part−j)) is ±sin(π·part).
		sin, sum := math.Sin(math.Pi*part)/math.Pi, 0.0

		for k := max(0, whole+1-half); k <= min(len(x)-1, whole+half); k++ {
			u := at - float64(k)
			place := math.Abs(u) * density
			i := int(place)
			v := x[k] * (window[i] + (place-float64(i))*(window[i+1]-window[i])) / u

			if (k-whole)%2 == 0 {
				sum += v
			} else {
				sum -= v
			}
		}

		out[n] = sum * sin
	}

	return out
}

// testSounds is testDry with less and less towards half the sample rate, where nothing is left, as
// it is with what comes out of a converter. Right below half the sample rate no conversion is
// exact: with the white testDry the drift is found as well, but the response is some 20 dB worse
// than without a drift.
func testSounds(seconds float64, seed int64) []float64 {
	x := testDry(seconds, seed)
	out := make([]float64, len(x))

	for i := range x {
		for j, weight := range []float64{1, 4, 6, 4, 1} {
			if k := i + j - 2; k >= 0 && k < len(x) {
				out[i] += weight / 16 * x[k]
			}
		}
	}

	return out
}

// sine returns a sine of a frequency in cycles per sample, read at n/(1+drift).
func sine(frequency, drift float64, samples int) []float64 {
	out := make([]float64, samples)
	for n := range out {
		out[n] = math.Sin(2 * math.Pi * frequency * float64(n) / (1 + drift))
	}

	return out
}

// errorDB returns the energy of a−b over that of b in dB, without the ends, where a filter sees a
// sine begin.
func errorDB(a, b []float64, ends int) float64 {
	rest, whole := 0.0, 0.0

	for i := ends; i < min(len(a), len(b))-ends; i++ {
		rest += (a[i] - b[i]) * (a[i] - b[i])
		whole += b[i] * b[i]
	}

	return 10 * math.Log10(rest/whole)
}

// TestStretch checks stretch, and the slow one of the tests, against sines up to 23 kHz at 48 kHz:
// the ratio, the place of sample 0, and the length.
func TestStretch(t *testing.T) {
	t.Parallel()

	const samples = 20000

	for _, tc := range []struct {
		hz float64
		// The limits in dB for draftTaps and finalTaps. Measured, as the worst of all drifts: −58
		// and −62 dB at 1 and 15 kHz, and −48 dB at 23 kHz with the long filter.
		draft, final float64
	}{
		{1000, -55, -55},
		{15000, -55, -55},
		{23000, math.Inf(1), -40},
	} {
		x := sine(tc.hz/48000, 0, samples)
		worst := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}

		for _, drift := range []float64{1e-4, -1e-4, 3e-4, -3e-4, 1.234e-6, -7.7e-8, 0} {
			want := sine(tc.hz/48000, drift, samples+10)

			for i, taps := range []int{draftTaps, finalTaps} {
				y, err := stretch(x, drift, taps)
				if err != nil {
					t.Fatal(err)
				}

				worst[i] = math.Max(worst[i], errorDB(y, want, 500))

				if off := float64(len(y)) - samples*(1+drift); !(math.Abs(off) <= 1) {
					t.Errorf("%g ppm: %d samples of %d", 1e6*drift, len(y), samples)
				}
			}

			worst[2] = math.Max(worst[2], errorDB(slowed(x, drift), want, 500))
		}

		t.Logf("%5.0f Hz: %.1f dB with %d taps, %.1f dB with %d, and the slow one %.1f dB", tc.hz, worst[0], draftTaps, worst[1], finalTaps, worst[2])

		if !(worst[0] <= tc.draft) || !(worst[1] <= tc.final) || !(worst[2] <= -60) {
			t.Errorf("%g Hz: errors of %.1f dB", tc.hz, worst)
		}
	}
}

// TestLoudestStretches checks the places with the most energy.
func TestLoudestStretches(t *testing.T) {
	t.Parallel()

	x := map[int]float64{-9: 3, -4: 1, -3: 1, 2: 2, 4: 2, 15: 2.5}
	at := func(lag int) float64 { return x[lag] }

	for _, tc := range []struct {
		half, count int
		want        []int
	}{
		{0, 3, []int{-9, 15, 2}},
		{1, 2, []int{-10, 3}},
		{1, 8, []int{-10, 3, 14, -4}},
		{40, 2, []int{-10}},
	} {
		if got := loudestStretches(at, -10, 19, tc.half, tc.count); !slices.Equal(got, tc.want) {
			t.Errorf("%d places with %d samples on either side: %v, want %v", tc.count, tc.half, got, tc.want)
		}
	}

	if got := loudestStretches(func(int) float64 { return 0 }, -10, 19, 2, 3); !slices.Equal(got, []int{-10}) {
		t.Errorf("silence: %v", got)
	}
}

// TestAlignPlaces checks that the places to look at for a drift follow the delay between two
// channels.
func TestAlignPlaces(t *testing.T) {
	t.Parallel()

	const shift = testRate / 20

	s := testSounds(4, 29)
	x := played(t, slowed(s, 200e-6), testResponse(t, 29), 50, 29)
	y := [][]float64{append(x, make([]float64, shift)...), append(make([]float64, shift), x...)}

	band, err := metrics.ExcitedBand(s, testRate, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	_, loud, err := align(y, s, band, testRate, testRate)
	if err != nil {
		t.Fatal(err)
	}

	// The drift and the response move the loudest part by some samples.
	if first := loud[0]; !(math.Abs(float64(first[0]-testPre)) <= 200) || !(math.Abs(float64(first[1]-first[0]-shift)) <= 5) {
		t.Errorf("places %v, want the direct paths at %d and %d", loud, testPre, testPre+shift)
	}
}

// TestEstimateDrift checks that a drift of either sign is found with both solvers, and that the
// response, its place and its level are those without the drift.
func TestEstimateDrift(t *testing.T) {
	t.Parallel()

	s, h := testSounds(4, 21), testResponse(t, 21)

	for _, solver := range []Solver{SolverRobust, SolverWiener} {
		opts := testOptions()
		opts.Solver = solver
		clean := estimate(t, [][]float64{played(t, s, h, 50, 21)}, s, opts)
		without := score(t, clean, 0, s, h, testPre).NPMBand

		for _, ppm := range []float64{100, -100, 30, -7, 1, -290} {
			y := [][]float64{played(t, slowed(s, ppm*1e-6), h, 50, 21)}
			res := estimate(t, y, s, opts)
			npm := score(t, res, 0, s, h, testPre).NPMBand
			t.Logf("%v, %+g ppm: found %+.4f ppm, delay %d, level %.4f, NPM %.1f dB, %.1f dB without a drift",
				solver, ppm, res.Drift, res.Offset+res.PreDelay[0], res.Level, npm, without)

			// Measured: within 0.006 ppm and 0.7 dB. A hundredth of a sample from start to end is
			// 0.16 ppm.
			if !(math.Abs(res.Drift-ppm) <= 0.03) || !(npm <= without+2) {
				t.Errorf("%v, %g ppm: found %g ppm, NPM %.1f dB, %.1f dB without a drift", solver, ppm, res.Drift, npm, without)
			}

			if res.Offset+res.PreDelay[0] != testPre || !(math.Abs(res.Level-clean.Level) <= 0.002) || res.IR[0][res.PreDelay[0]] != 1 {
				t.Errorf("%v, %g ppm: delay %d, level %g, %g without a drift", solver, ppm, res.Offset+res.PreDelay[0], res.Level, clean.Level)
			}

			opts := opts
			opts.NoDrift = true

			off := estimate(t, y, s, opts)
			if loss := score(t, off, 0, s, h, testPre).NPMBand - without; off.Drift != 0 || (math.Abs(ppm) >= 30 && !(loss > 20)) {
				t.Errorf("%v, %g ppm and NoDrift: %g ppm corrected, a loss of %.1f dB", solver, ppm, off.Drift, loss)
			}
		}
	}
}

// same reports whether two results hold the same bits, but for Decays, which follow from IR.
func same(a, b *Result) bool {
	return a.Drift == b.Drift && a.Level == b.Level && a.Offset == b.Offset &&
		slices.Equal(a.PreDelay, b.PreDelay) && slices.Equal(a.Explained, b.Explained) &&
		slices.EqualFunc(a.IR, b.IR, func(x, y []float64) bool { return slices.Equal(x, y) })
}

// TestEstimateNoDrift checks that nothing is corrected, and not a bit of the result changes, where
// there is no drift, where it is beyond the range, and where the two signals do not belong
// together.
func TestEstimateNoDrift(t *testing.T) {
	t.Parallel()

	s, h := testSounds(4, 22), testResponse(t, 22)

	for _, tc := range []struct {
		name string
		y    []float64
	}{
		{"no drift", played(t, s, h, 50, 22)},
		{"no drift, much noise", played(t, s, h, 10, 22)},
		{"no noise", played(t, s, h, math.Inf(1), 22)},
		{"600 ppm", played(t, slowed(s, 600e-6), h, 50, 22)},
		{"-2000 ppm", played(t, slowed(s, -2000e-6), h, 50, 22)},
		{"another signal", played(t, testSounds(4, 23), h, 50, 22)},
		{"one second", played(t, s, h, 50, 22)[:testRate]},
	} {
		for _, solver := range []Solver{SolverRobust, SolverWiener} {
			opts := testOptions()
			opts.Solver = solver
			with := estimate(t, [][]float64{tc.y}, s, opts)
			opts.NoDrift = true

			if with.Drift != 0 || !same(with, estimate(t, [][]float64{tc.y}, s, opts)) {
				t.Errorf("%s, %v: a drift of %g ppm, or another result than with NoDrift", tc.name, solver, with.Drift)
			}
		}
	}
}

// TestEstimateDriftPlayed gets the recording back by the formula at Result, with the conversion
// that is written there.
func TestEstimateDriftPlayed(t *testing.T) {
	t.Parallel()

	for _, ppm := range []float64{100, -100} {
		s, h := testSounds(4, 24), testResponse(t, 24)
		y := played(t, slowed(s, ppm*1e-6), h, math.Inf(1), 24)
		res := estimate(t, [][]float64{y}, s, testOptions())

		n := int(math.Round(1e6 / math.Abs(res.Drift)))

		up, down := n+1, n
		if res.Drift < 0 {
			up, down = n-1, n
		}

		r, err := resample.NewRational(up, down, resample.WithTapsPerPhase(64), resample.WithCutoffScale(1))
		if err != nil {
			t.Fatal(err)
		}

		x := r.Process(append(slices.Clone(s), make([]float64, 64)...))
		x = x[int(math.Round(r.GroupDelayOutput())):]

		with, without := explains(t, res, 0, y, x), explains(t, res, 0, y, s)
		t.Logf("%+g ppm: %.1f dB of the recording left with the dry signal converted, %.1f dB with it as it is", ppm, with, without)

		// Measured: −43 dB, which is the part of a sample that the recipe leaves, and +1 dB.
		if !(with < -35) || !(without > -10) {
			t.Errorf("%g ppm: %.1f dB of the recording left, %.1f dB without the conversion", ppm, with, without)
		}
	}
}

// TestEstimateDriftOffsets checks files that do not start together: the drift counts from sample 0
// of the dry signal, whatever the recording holds of it.
func TestEstimateDriftOffsets(t *testing.T) {
	t.Parallel()

	const ppm = 80

	s, h := testSounds(6, 25), testResponse(t, 25)
	lead := make([]float64, 2*testRate)
	y := played(t, slowed(s, ppm*1e-6), h, 50, 25)
	late := slices.Concat(lead, s)

	for _, tc := range []struct {
		name  string
		y, s  []float64
		delay int
	}{
		{"together", y, s, testPre},
		{"dry signal early", slices.Concat(lead, y), s, testPre + len(lead)},
		{"dry signal late", played(t, slowed(late, ppm*1e-6), h, 50, 25)[len(lead):], late, testPre - len(lead)},
		{"from the middle of the dry signal on", y[2*testRate:], s, testPre - 2*testRate},
	} {
		res := estimate(t, [][]float64{tc.y}, tc.s, testOptions())
		npm := score(t, res, 0, s, h, testPre).NPMBand
		t.Logf("%-36s found %.4f ppm, delay %d, want %d, NPM %.1f dB", tc.name, res.Drift, res.Offset+res.PreDelay[0], tc.delay, npm)

		// Measured: within 0.004 ppm.
		if !(math.Abs(res.Drift-ppm) <= 0.03) || res.Offset+res.PreDelay[0] != tc.delay || !(npm < -30) {
			t.Errorf("%s: %g ppm, delay %d, want %d, NPM %.1f dB", tc.name, res.Drift, res.Offset+res.PreDelay[0], tc.delay, npm)
		}
	}
}

// TestEstimateDriftStereo checks that the two channels share one drift, and keep their delay and
// their level against each other, also if one of them is much quieter.
func TestEstimateDriftStereo(t *testing.T) {
	t.Parallel()

	const shift, gain = 37, 0.02

	s := testSounds(4, 26)
	h := [2][]float64{testResponse(t, 26), testResponse(t, 27)}

	for _, ppm := range []float64{120, -120} {
		x := slowed(s, ppm*1e-6)
		y := [][]float64{played(t, x, h[0], 50, 26), make([]float64, len(x)+len(h[1])-1)}

		for i, v := range played(t, x, h[1], 50, 27)[:len(y[1])-shift] {
			y[1][i+shift] = gain * v
		}

		before := [][]float64{slices.Clone(y[0]), slices.Clone(y[1]), slices.Clone(s)}
		res := estimate(t, y, s, testOptions())
		delay, ratio := res.PreDelay[1]-res.PreDelay[0], res.IR[1][res.PreDelay[1]]
		t.Logf("%+g ppm: found %+.4f ppm, channel 1 %d samples later, %.5f as loud", ppm, res.Drift, delay, ratio)

		if !(math.Abs(res.Drift-ppm) <= 0.03) || delay != shift || !(math.Abs(ratio/gain-1) <= 0.02) {
			t.Errorf("%g ppm: found %g ppm, channel 1 %d samples later, %g as loud", ppm, res.Drift, delay, ratio)
		}

		if !slices.Equal(y[0], before[0]) || !slices.Equal(y[1], before[1]) || !slices.Equal(s, before[2]) {
			t.Errorf("%g ppm: the input was changed", ppm)
		}

		if !same(res, estimate(t, y, s, testOptions())) {
			t.Errorf("%g ppm: equal calls give different results", ppm)
		}
	}
}

// TestEstimateDriftBursts checks that loud sounds of something else do not lead the search astray.
func TestEstimateDriftBursts(t *testing.T) {
	t.Parallel()

	s, h := testSounds(5, 28), testResponse(t, 28)
	rng := rand.New(rand.NewSource(28)) //nolint:gosec // reproducible test signals

	for _, ppm := range []float64{0, 60} {
		y := played(t, slowed(s, ppm*1e-6), h, 50, 28)

		for _, at := range []float64{0.9, 2.2, 3.4, 4.1} {
			for i := range testRate / 5 {
				y[int(at*testRate)+i] += 0.1 * rng.NormFloat64()
			}
		}

		res := estimate(t, [][]float64{y}, s, testOptions())
		npm := score(t, res, 0, s, h, testPre).NPMBand
		t.Logf("%g ppm: found %.4f ppm, explained %.3f, NPM %.1f dB", ppm, res.Drift, res.Explained[0], npm)

		// Measured: 0.04 ppm, and 0.43 ppm if the residual counts squared.
		if !(math.Abs(res.Drift-ppm) <= 0.2) || !(npm < -15) {
			t.Errorf("%g ppm: found %g ppm, NPM %.1f dB", ppm, res.Drift, npm)
		}
	}
}

// TestEstimateDriftFar checks a short recording from far inside of a long dry signal. 28 ppm are
// less than a sample from start to end of it, so that the rough search leaves them to the fine one,
// but they move its place by 99 samples, more than the response holds before the direct path: the
// recording has to be aligned again with what the fine search found.
func TestEstimateDriftFar(t *testing.T) {
	t.Parallel()

	const at, length = 220, 2

	s, h := testSounds(at+length+1, 31), testResponse(t, 31)

	for _, ppm := range []float64{28, -28} {
		// The response lasts half a second.
		y := played(t, slowed(s, ppm*1e-6, (at-1)*testRate, (at+length)*testRate), h, 50, 31)[testRate:][:length*testRate]
		opts := testOptions()
		opts.MaxOffsetSeconds = at + 20
		res := estimate(t, [][]float64{y}, s, opts)
		t.Logf("%+g ppm: found %+.3f ppm, delay %d, explained %.4f", ppm, res.Drift, res.Offset+res.PreDelay[0], res.Explained[0])

		// The search ends within a hundredth of a sample from start to end, which is 0.3 ppm here
		// and a sample at this distance. Measured: 0.22 and 0.05 ppm, 0.9985 and 0.9993.
		off := res.Offset + res.PreDelay[0] - (testPre - at*testRate)
		if !(math.Abs(res.Drift-ppm) <= 0.4) || max(off, -off) > 1 || !(res.Explained[0] > 0.997) {
			t.Errorf("%g ppm: found %g ppm, delay %d, want %d, explained %.4f", ppm, res.Drift,
				res.Offset+res.PreDelay[0], testPre-at*testRate, res.Explained[0])
		}
	}
}

// TestEstimateDriftNoRoom checks recordings that hold little more than the direct path, which a
// drift smears until no single sample of the response stands out.
func TestEstimateDriftNoRoom(t *testing.T) {
	t.Parallel()

	for seed := range int64(3) {
		for _, ppm := range []float64{100, -200} {
			s, h := testSounds(10, 101+seed), make([]float64, testPre+1)
			h[testPre] = 1
			res := estimate(t, [][]float64{played(t, slowed(s, ppm*1e-6), h, 50, seed)}, s, testOptions())

			if !(math.Abs(res.Drift-ppm) <= 0.02) || res.Offset+res.PreDelay[0] != testPre {
				t.Errorf("seed %d, %g ppm: found %g ppm, delay %d", seed, ppm, res.Drift, res.Offset+res.PreDelay[0])
			}
		}
	}
}

// ringingNotes returns plucked notes with many partials that ring on into the next ones, and the
// same as a clock that runs faster by drift records them. Both are read off a formula, so that no
// conversion has a part in it.
func ringingNotes(seconds, drift float64, seed int64) (dry, heard []float64) {
	type partial struct{ at, hz, level, decay float64 }

	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals

	var partials []partial

	for at := 0.05; at < seconds-0.3; at += 0.12 + 0.35*rng.Float64() {
		hz := 80 * math.Pow(2, 4*rng.Float64())
		for k := 1.0; k*hz < 0.44*testRate && k < 60; k++ {
			partials = append(partials, partial{at, k * hz * (1 + 2e-5*k*k), (0.5 + rng.Float64()) * math.Pow(k, -0.6), 0.5 / (1 + 0.15*k)})
		}
	}

	read := func(clock float64) []float64 {
		out := make([]float64, int(seconds*testRate))

		for _, p := range partials {
			for n := int(math.Ceil(p.at * clock)); n < len(out); n++ {
				t := float64(n)/clock - p.at
				if t > 10*p.decay {
					break
				}

				rise := 1 - math.Exp(-t/0.0008)
				out[n] += p.level * rise * rise * math.Exp(-t/p.decay) * math.Sin(2*math.Pi*p.hz*t)
			}
		}

		return out
	}

	return read(testRate), read(testRate * (1 + drift))
}

// TestEstimateDriftRinging checks notes that ring into each other in a reverberant room. The
// cross-correlations of their blocks have little in common but the drift. Where that is large, it
// takes the prominence and not the coherence to find it.
func TestEstimateDriftRinging(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		ppm  float64
		seed int64
	}{{60, 41}, {-110, 42}, {-250, 46}} {
		ppm, seed := tc.ppm, tc.seed
		s, heard := ringingNotes(20, ppm*1e-6, seed)
		rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals

		// A reverberation of 0.35 s that is much louder than the direct path.
		h := make([]float64, testPre+testRate*3/10)
		for n := testPre + testRate/300; n < len(h); n++ {
			h[n] = 0.25 * rng.NormFloat64() * math.Pow(10, -3*float64(n-testPre)/(0.35*testRate))
		}

		h[testPre] = 1

		res := estimate(t, [][]float64{played(t, heard, h, 50, seed)}, s, testOptions())
		npm := score(t, res, 0, s, h, testPre).NPMBand
		t.Logf("%+g ppm: found %+.4f ppm, delay %d, NPM %.1f dB", ppm, res.Drift, res.Offset+res.PreDelay[0], npm)

		if !(math.Abs(res.Drift-ppm) <= 0.05) || res.Offset+res.PreDelay[0] != testPre || !(npm < -25) {
			t.Errorf("%g ppm: found %g ppm, delay %d, NPM %.1f dB", ppm, res.Drift, res.Offset+res.PreDelay[0], npm)
		}
	}
}

// TestProminence checks the measure against scores with a known one.
func TestProminence(t *testing.T) {
	t.Parallel()

	score := make([]float64, 101)
	for i := range score {
		score[i] = float64(i * 37 % 101)
	}

	score[slices.Index(score, 100)] = 390

	// The median is 50, and 16 and 84 % are 16 and 84.
	if got := prominence(score); got != 10 {
		t.Errorf("prominence %g, want 10", got)
	}

	if got := prominence(make([]float64, 9)); got != 0 {
		t.Errorf("prominence %g of silence", got)
	}
}

// lostSignal returns 1.5 s at 8 kHz of two to four low tones that swell and fade.
func lostSignal(rng *rand.Rand) []float64 {
	const fs = 8000

	x := make([]float64, fs*3/2)

	for range 2 + rng.Intn(3) {
		step, phase := 2*math.Pi*(20+40*rng.Float64())/fs, 2*math.Pi*rng.Float64()
		at, width := rng.Float64()*float64(len(x)), 500+4000*rng.Float64()

		for i := range x {
			x[i] += math.Exp(-math.Abs(float64(i)-at)/width) * math.Sin(step*float64(i)+phase)
		}
	}

	return x
}

// TestEstimateDriftLost checks that a search whose steps go astray ends without a drift, and with
// the result of NoDrift. With these signals, chosen among 2500, the drift grows from step to step
// until no filter converts by it, if nothing stops it.
func TestEstimateDriftLost(t *testing.T) {
	t.Parallel()

	for _, seed := range []int64{49, 213, 249, 254, 515, 605, 1054, 1192, 1640, 1868} {
		rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
		s, y := lostSignal(rng), lostSignal(rng)
		share := rng.Float64()

		for i := range y {
			y[i] += share*s[i] + 0.01*rng.NormFloat64()
		}

		opts := Options{Solver: SolverWiener, LengthSeconds: 0.2}

		with, err := Estimate([][]float64{y}, s, 8000, opts)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		opts.NoDrift = true

		without, err := Estimate([][]float64{y}, s, 8000, opts)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		if !same(with, without) {
			t.Errorf("seed %d: %g ppm corrected, or another result than with NoDrift", seed, with.Drift)
		}
	}
}
