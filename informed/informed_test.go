package informed

import (
	"errors"
	"math"
	"math/rand"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/synth"
	algofft "github.com/cwbudde/algo-fft"
)

// The tests work at 16 kHz with responses of half a second, where an estimate takes some 0.2 s.
// bench scores the package at 48 kHz on the recordings of Grid.

const (
	testRate = 16000
	testPre  = 120
)

// testOptions ask for a response of 0.5 s.
func testOptions() Options { return Options{LengthSeconds: 0.5} }

// testResponse returns half a second of a response with a T60 of 0.3 s, its direct path of 1 at
// testPre.
func testResponse(t testing.TB, seed int64) []float64 {
	t.Helper()

	h, err := synth.Synthesize(synth.Params{SampleRate: testRate, T60: []float64{0.3}, DRR: 0, PreDelay: testPre}, synth.Options{Seed: seed})
	if err != nil {
		t.Fatal(err)
	}

	return append(h.Channels[0], make([]float64, testRate/2)...)[:testRate/2]
}

// testDry returns a dry signal of decaying noise bursts, three per second.
func testDry(seconds float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))

	for at := 200; at < len(x); at += testRate/4 + rng.Intn(testRate/6) {
		for i := 0; i < testRate/10 && at+i < len(x); i++ {
			x[at+i] += rng.NormFloat64() * 0.2 * math.Exp(-float64(i)/300)
		}
	}

	return x
}

// played returns s through h with white noise at an SNR in dB.
func played(t testing.TB, s, h []float64, snr float64, seed int64) []float64 {
	t.Helper()

	y := make([]float64, len(s)+len(h)-1)

	err := algofft.ConvolveReal64(y, s, h)
	if err != nil {
		t.Fatal(err)
	}

	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	level := math.Sqrt(energy(y) / float64(len(y)) * math.Pow(10, -snr/10))

	for i := range y {
		y[i] += level * rng.NormFloat64()
	}

	return y
}

func estimate(t testing.TB, recording [][]float64, dry []float64, opts Options) *Result {
	t.Helper()

	res, err := Estimate(recording, dry, testRate, opts)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

// score returns the scores of channel c of a result.
func score(t testing.TB, res *Result, c int, s, h []float64, pre int) metrics.ChannelReport {
	t.Helper()

	r, err := metrics.Score(
		&metrics.Truth{SampleRate: testRate, S: s, H: [][]float64{h}, PreDelay: []int{pre}, Y: [][]float64{{1}}},
		&metrics.Estimate{S: []float64{1}, H: res.IR[c : c+1], PreDelay: res.PreDelay[c : c+1]}, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	return r.Channels[0]
}

// explains returns the energy of y less the dry signal through a result, by the formula at
// Result, over that of y in dB.
func explains(t testing.TB, res *Result, c int, y, s []float64) float64 {
	t.Helper()

	z := make([]float64, len(s)+len(res.IR[c])-1)

	err := algofft.ConvolveReal64(z, s, res.IR[c])
	if err != nil {
		t.Fatal(err)
	}

	rest := 0.0

	for n, v := range y {
		if i := n - res.Offset; i >= 0 && i < len(z) {
			v -= res.Level * z[i]
		}

		rest += v * v
	}

	return 10 * math.Log10(rest/energy(y))
}

// TestEstimateExact checks the response, its normalisation, its level and its place in a recording
// without noise, with both solvers.
func TestEstimateExact(t *testing.T) {
	t.Parallel()

	s, h := testDry(3, 1), testResponse(t, 1)
	y := played(t, s, h, math.Inf(1), 1)

	for i := range y {
		y[i] *= -0.3
	}

	for _, tc := range []struct {
		solver       Solver
		npm, resynth float64
	}{
		// Measured: NPM −91 and −78 dB, re-synthesis −90 and −78 dB, level within 0.0001 dB.
		{solver: SolverRobust, npm: -80, resynth: -80},
		{solver: SolverWiener, npm: -65, resynth: -65},
	} {
		opts := testOptions()
		opts.Solver = tc.solver
		res := estimate(t, [][]float64{y}, s, opts)
		r, rest := score(t, res, 0, s, h, testPre), explains(t, res, 0, y, s)
		level := 20 * math.Log10(-res.Level/0.3)

		t.Logf("%v: NPM %.1f dB, in the band %.1f dB, re-synthesis %.1f dB, level %+.4f dB, explained %.8f",
			tc.solver, r.NPM, r.NPMBand, rest, level, res.Explained[0])

		switch {
		case res.IR[0][res.PreDelay[0]] != 1:
			t.Errorf("%v: the direct path is %g", tc.solver, res.IR[0][res.PreDelay[0]])
		case res.PreDelay[0] != testRate/200 || res.Offset+res.PreDelay[0] != testPre:
			t.Errorf("%v: the direct path is at %d with an offset of %d", tc.solver, res.PreDelay[0], res.Offset)
		case !(r.NPMBand < tc.npm) || !(rest < tc.resynth) || !(math.Abs(level) < 0.001):
			t.Errorf("%v: NPM %.1f dB, re-synthesis %.1f dB, level %+.3f dB", tc.solver, r.NPMBand, rest, level)
		case !(res.Explained[0] > 0.9999 && res.Explained[0] <= 1):
			t.Errorf("%v: %g of the recording explained", tc.solver, res.Explained[0])
		}
	}
}

// TestEstimateOffsets checks files that do not start together or do not hold the same.
func TestEstimateOffsets(t *testing.T) {
	t.Parallel()

	s, h := testDry(3, 2), testResponse(t, 2)
	y := played(t, s, h, 50, 2)
	lead := make([]float64, 2*testRate)

	for _, tc := range []struct {
		name   string
		y, s   []float64
		delay  int
		npm    float64
		offset float64
	}{
		{name: "together", y: y, s: s, delay: testPre, npm: -50},
		{name: "dry signal early", y: slices.Concat(lead, y), s: s, delay: testPre + len(lead), npm: -50},
		{name: "dry signal late", y: y, s: slices.Concat(lead, s), delay: testPre - len(lead), npm: -50},
		{name: "near the limit", y: slices.Concat(lead, y), s: s, delay: testPre + len(lead), npm: -50, offset: 2.01},
		{name: "recording from 1 s to 2 s", y: y[testRate : 2*testRate], s: s, delay: testPre - testRate, npm: -35},
		{name: "recording that ends early", y: y[:2*testRate], s: s, delay: testPre, npm: -45},
		{name: "dry signal that starts late", y: y, s: s[testRate:], delay: testPre + testRate, npm: -28},
	} {
		opts := testOptions()
		opts.MaxOffsetSeconds = tc.offset

		res := estimate(t, [][]float64{tc.y}, tc.s, opts)
		r := score(t, res, 0, s, h, testPre)
		t.Logf("%-28s delay %d, want %d; level %.3f; NPM in the band %.1f dB; explained %.4f",
			tc.name, res.Offset+res.PreDelay[0], tc.delay, res.Level, r.NPMBand, res.Explained[0])

		if got := res.Offset + res.PreDelay[0]; got != tc.delay || !(r.NPMBand < tc.npm) || !(math.Abs(res.Level-1) <= 0.1) {
			t.Errorf("%s: delay %d, want %d; NPM %.1f dB, level %.3f", tc.name, got, tc.delay, r.NPMBand, res.Level)
		}
	}

	// Beyond the limit the true delay is not among those that are looked at.
	opts := testOptions()
	opts.MaxOffsetSeconds = 1

	if res := estimate(t, [][]float64{slices.Concat(lead, y)}, s, opts); res.Offset > testRate {
		t.Errorf("an offset of %d samples with a limit of %d", res.Offset, testRate)
	}
}

// TestEstimateStereo checks the delay and the level of channel 1, also if it is the earlier and
// the louder one.
func TestEstimateStereo(t *testing.T) {
	t.Parallel()

	s := testDry(3, 3)
	h := [2][]float64{testResponse(t, 3), testResponse(t, 4)}
	y := [2][]float64{played(t, s, h[0], 50, 3), played(t, s, h[1], 50, 4)}

	const shift, gain = 37, 0.5

	// Channel 1 comes later and at half the level.
	second := make([]float64, len(y[1]))
	for i := shift; i < len(second); i++ {
		second[i] = gain * y[1][i-shift]
	}

	for _, tc := range []struct {
		name      string
		recording [][]float64
		first     int
		delay     int
		level     float64
		ratio     float64
	}{
		{"channel 1 late", [][]float64{y[0], second}, 0, shift, 1, gain},
		{"channel 1 early", [][]float64{second, y[0]}, 1, -shift, gain, 1 / gain},
	} {
		res := estimate(t, tc.recording, s, testOptions())
		delay, ratio := res.PreDelay[1]-res.PreDelay[0], res.IR[1][res.PreDelay[1]]
		t.Logf("%s: %d samples later, %.4f as loud, level %.4f", tc.name, delay, ratio, res.Level)

		if delay != tc.delay || !(math.Abs(ratio/tc.ratio-1) <= 0.02) || !(math.Abs(res.Level/tc.level-1) <= 0.02) {
			t.Errorf("%s: %d samples later, %.3f as loud, level %.3f", tc.name, delay, ratio, res.Level)
		}

		if res.IR[0][res.PreDelay[0]] != 1 || len(res.IR[0]) != len(res.IR[1]) || min(res.PreDelay[0], res.PreDelay[1]) != testRate/200 {
			t.Errorf("%s: direct path %g, lengths %d and %d, pre-delays %d", tc.name,
				res.IR[0][res.PreDelay[0]], len(res.IR[0]), len(res.IR[1]), res.PreDelay)
		}

		for c := range 2 {
			if r := score(t, res, c, s, h[(c+tc.first)%2], testPre); !(r.NPMBand < -35) {
				t.Errorf("%s: NPM of channel %d is %.1f dB", tc.name, c, r.NPMBand)
			}
		}
	}
}

// TestEstimateBursts checks that the robust solver holds off a loud sound that the Wiener filter
// takes into the response, at each setting of its constant, and what Limit does.
func TestEstimateBursts(t *testing.T) {
	t.Parallel()

	s, h := testDry(4, 5), testResponse(t, 5)
	y := played(t, s, h, 50, 5)
	rng := rand.New(rand.NewSource(6)) //nolint:gosec // reproducible test signals

	for _, at := range []float64{0.9, 2.2, 3.4} {
		for i := range testRate / 5 {
			y[int(at*testRate)+i] += 0.1 * rng.NormFloat64()
		}
	}

	npm := func(o Options) float64 {
		return score(t, estimate(t, [][]float64{y}, s, o), 0, s, h, testPre).NPMBand
	}

	robust, best := npm(testOptions()), math.Inf(1)

	for _, share := range []float64{1, 1e-1, 1e-2, 1e-3, 1e-4} {
		opts := testOptions()
		opts.Solver, opts.WienerShare = SolverWiener, share
		best = math.Min(best, npm(opts))
	}

	opts := testOptions()
	opts.Limit = math.Inf(1)
	squares := npm(opts)

	t.Logf("NPM in the band: robust %.1f dB, least squares %.1f dB, best Wiener filter %.1f dB", robust, squares, best)

	if !(robust < best-8) || !(robust < squares-8) {
		t.Errorf("robust %.1f dB, least squares %.1f dB, Wiener %.1f dB", robust, squares, best)
	}
}

// TestEstimateSparse checks that bursts are held off as well if the dry signal is silent for most of a
// long recording, and if most of a long recording lies outside of it.
func TestEstimateSparse(t *testing.T) {
	t.Parallel()

	s, h := testDry(4, 5), testResponse(t, 5)
	y := played(t, s, h, 50, 5)
	rng := rand.New(rand.NewSource(6)) //nolint:gosec // reproducible test signals

	for _, at := range []float64{0.9, 2.2, 3.4} {
		for i := range testRate / 5 {
			y[int(at*testRate)+i] += 0.1 * rng.NormFloat64()
		}
	}

	silence := make([]float64, 26*testRate)

	// Measured: −27.4 dB and −16.7 dB. The best Wiener filter reads −10 dB.
	for _, tc := range []struct {
		name  string
		y, s  []float64
		limit float64
	}{
		{"long recording", slices.Concat(y, silence), s, -23},
		{"both long", slices.Concat(y, silence), slices.Concat(s, silence), -14},
	} {
		npm := score(t, estimate(t, [][]float64{tc.y}, tc.s, testOptions()), 0, s, h, testPre).NPMBand
		t.Logf("%s: NPM in the band %.1f dB", tc.name, npm)

		if !(npm < tc.limit) {
			t.Errorf("%s: NPM %.1f dB", tc.name, npm)
		}
	}
}

// TestEstimateChannels checks channels of very different levels, and the largest delay between them.
func TestEstimateChannels(t *testing.T) {
	t.Parallel()

	s := testDry(2, 18)
	h := [2][]float64{testResponse(t, 18), testResponse(t, 19)}
	y := [2][]float64{played(t, s, h[0], 50, 18), played(t, s, h[1], 50, 19)}

	for _, tc := range []struct{ first, second, shift int }{
		{-20, 0, 0},
		{-500, 0, 0},
		{0, -500, 0},
		{0, 0, testRate * 95 / 1000},
	} {
		a, b := make([]float64, len(y[0])), make([]float64, len(y[1]))
		for i := range a {
			a[i] = math.Ldexp(y[0][i], tc.first)
			if i >= tc.shift {
				b[i] = math.Ldexp(y[1][i-tc.shift], tc.second)
			}
		}

		for _, solver := range []Solver{SolverRobust, SolverWiener} {
			opts := testOptions()
			opts.Solver = solver
			res := estimate(t, [][]float64{a, b}, s, opts)
			ratio := math.Ldexp(res.IR[1][res.PreDelay[1]], tc.first-tc.second)

			if res.PreDelay[1]-res.PreDelay[0] != tc.shift || !(math.Abs(ratio-1) <= 0.02) || !(math.Abs(math.Ldexp(res.Level, -tc.first)-1) <= 0.02) ||
				!(res.Explained[0] > 0.99 && res.Explained[1] > 0.95) {
				t.Errorf("%+v, %v: %d samples later, level %g of 1, explained %.3f", tc, solver, res.PreDelay[1]-res.PreDelay[0], ratio, res.Explained)
			}
		}
	}
}

// TestEstimateTail checks that the response goes on below the noise with the decay above it.
func TestEstimateTail(t *testing.T) {
	t.Parallel()

	s, h := testDry(4, 7), testResponse(t, 7)
	y := [][]float64{played(t, s, h, 20, 7)}

	with := estimate(t, y, s, testOptions())
	opts := testOptions()
	opts.NoTail = true
	without := estimate(t, y, s, opts)

	// The level of 20 ms of a response.
	edge := func(res *Result, seconds float64) float64 {
		at := res.PreDelay[0] + int(seconds*testRate)

		return 10 * math.Log10(energy(res.IR[0][at:at+testRate/50]))
	}

	t.Logf("from 0.25 s on: %.1f dB with the tail, %.1f dB without", edge(with, 0.25), edge(without, 0.25))

	if !(edge(with, 0.25) < edge(without, 0.25)-6) {
		t.Errorf("from 0.25 s on: %.1f dB with the tail, %.1f dB without", edge(with, 0.25), edge(without, 0.25))
	}

	measured := 0

	for b, d := range with.Decays[0] {
		t.Logf("%5.0f Hz: %v, T60 %.3f s, splice at %.3f s", d.CenterFreq, d.Status, d.T60, d.Splice)

		if d.Status == DecayMeasured {
			measured++

			if !(math.Abs(d.T60/0.3-1) <= 0.35) || !(d.Splice >= 0.05 && d.Splice < 0.5) {
				t.Errorf("%g Hz: T60 %g s, splice at %g s", d.CenterFreq, d.T60, d.Splice)
			}
		} else if !math.IsNaN(d.T60) || !math.IsNaN(d.Splice) {
			t.Errorf("%g Hz: %v with a T60 of %g s", d.CenterFreq, d.Status, d.T60)
		}

		if got := without.Decays[0][b]; got.Status != d.Status {
			t.Errorf("%g Hz: %v without the tail and %v with it", d.CenterFreq, got.Status, d.Status)
		}
	}

	if measured < 5 {
		t.Errorf("%d bands have a decay", measured)
	}

	// Up to the first splice the two are the same.
	first := 1.0
	for _, d := range with.Decays[0] {
		if d.Status == DecayMeasured {
			first = math.Min(first, d.Splice-fadeShare*d.T60)
		}
	}

	for i := range with.PreDelay[0] + int((first-0.03)*testRate) {
		if !(math.Abs(with.IR[0][i]-without.IR[0][i]) <= 2e-3) {
			t.Fatalf("sample %d differs before the splice: %g and %g", i, with.IR[0][i], without.IR[0][i])
		}
	}
}

// TestEstimateNoRoom checks a recording without a room: there is no decay to continue.
func TestEstimateNoRoom(t *testing.T) {
	t.Parallel()

	s := testDry(3, 8)
	res := estimate(t, [][]float64{played(t, s, []float64{1}, 40, 8)}, s, testOptions())

	short := 0

	for _, d := range res.Decays[0] {
		if d.Status == DecayMeasured {
			t.Errorf("%g Hz: a T60 of %g s", d.CenterFreq, d.T60)
		}

		if d.Status == DecayTooShort {
			short++
		}
	}

	if short < 4 {
		t.Errorf("%d bands are as short as their filter", short)
	}

	rest := energy(res.IR[0]) - 1
	t.Logf("energy beside the direct path %.1f dB", 10*math.Log10(rest))

	if !(rest < 1e-3) || res.Offset+res.PreDelay[0] != 0 {
		t.Errorf("%g beside the direct path, which is at %d", rest, res.Offset+res.PreDelay[0])
	}
}

// bandLimited returns x between two frequencies.
func bandLimited(t testing.TB, x []float64, lo, hi float64) []float64 {
	t.Helper()

	f, err := newTransform(len(x))
	if err != nil {
		t.Fatal(err)
	}

	bins := f.bins()

	err = f.spectrum(bins, x, 0)
	if err != nil {
		t.Fatal(err)
	}

	for k := range bins {
		if hz := float64(k) * testRate / float64(f.Len()); hz < lo || hz > hi {
			bins[k] = 0
		}
	}

	out, err := f.signal(bins)
	if err != nil {
		t.Fatal(err)
	}

	return append([]float64(nil), out[:len(x)]...)
}

// TestEstimateBand checks a dry signal that excites some frequencies only: the band that is
// reported, the level, and what the response holds outside of the band.
func TestEstimateBand(t *testing.T) {
	t.Parallel()

	s, h := bandLimited(t, testDry(4, 9), 300, 2000), testResponse(t, 9)
	y := [][]float64{played(t, s, h, 50, 9)}

	// A tone that the recording holds besides is not in the band of the dry signal.
	for i := range y[0] {
		y[0][i] += 0.001 * math.Sin(2*math.Pi*5000/testRate*float64(i))
	}

	filled := estimate(t, y, s, testOptions())
	opts := testOptions()
	opts.NoFill = true
	empty := estimate(t, y, s, opts)

	want, err := metrics.ExcitedBand(s, testRate, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(filled.Band.Intervals, want.Intervals) {
		t.Errorf("band %v, metrics says %v", filled.Band, want)
	}

	// The energy of a response from lo to hi Hz over that of the truth in dB.
	over := func(res *Result, lo, hi float64) float64 {
		x := res.IR[0]

		return 10 * math.Log10(energy(bandLimited(t, x, lo, hi))/energy(bandLimited(t, append(h, make([]float64, len(x))...), lo, hi)))
	}

	t.Logf("filled: level %.3f, in the band %+.2f dB, above it %+.2f dB", filled.Level, over(filled, 400, 1800), over(filled, 3000, 7000))
	t.Logf("empty: level %.3f, in the band %+.2f dB, above it %+.2f dB", empty.Level, over(empty, 400, 1800), over(empty, 3000, 7000))

	// The level reads up to 8 % low, because the dry signal ends at 2 kHz and the band at 2.2 kHz.
	// The direct path takes a part of the band that the dry signal excites, and that is how much
	// louder the response is without the rest.
	if !(math.Abs(filled.Level-1) <= 0.15) || !(math.Abs(over(filled, 400, 1800)) <= 1.5) || !(math.Abs(over(filled, 3000, 7000)) <= 3) {
		t.Errorf("filled: level %.3f, in the band %+.2f dB, above it %+.2f dB", filled.Level, over(filled, 400, 1800), over(filled, 3000, 7000))
	}

	louder := over(empty, 400, 1800)
	if !(over(empty, 3000, 7000) < -35) || !(louder > 8 && louder < 16) || !(math.Abs(20*math.Log10(empty.Level)+louder) <= 1) {
		t.Errorf("empty: level %.3f, in the band %+.2f dB, above it %+.2f dB", empty.Level, louder, over(empty, 3000, 7000))
	}

	for _, res := range []*Result{filled, empty} {
		if res.IR[0][res.PreDelay[0]] != 1 {
			t.Errorf("the direct path is %g", res.IR[0][res.PreDelay[0]])
		}

		// The synthetic tail is not the true one: −25 dB.
		if rest := explains(t, res, 0, y[0], s); !(rest < -20) {
			t.Errorf("the dry signal through the response leaves %.1f dB of the recording", rest)
		}
	}

	top := filled.Decays[0][len(filled.Decays[0])-1]
	if top.Status != DecayNotExcited || top.Excited > 0.1 {
		t.Errorf("the band at %g Hz: %v, %g excited", top.CenterFreq, top.Status, top.Excited)
	}
}

// TestEstimateForeign checks that Explained tells a dry signal that does not belong to the
// recording.
func TestEstimateForeign(t *testing.T) {
	t.Parallel()

	h := testResponse(t, 10)
	y := [][]float64{played(t, testDry(4, 10), h, 40, 10)}

	own := estimate(t, y, testDry(4, 10), testOptions()).Explained[0]
	other := estimate(t, y, testDry(4, 11), testOptions()).Explained[0]
	t.Logf("explained: %.4f of the recording, %.4f by another dry signal", own, other)

	if !(own > 0.999) || !(other < 0.25) {
		t.Errorf("explained: %.4f of the recording, %.4f by another dry signal", own, other)
	}
}

// TestEstimateScale checks that powers of two in the signals change the level alone, bit for bit.
func TestEstimateScale(t *testing.T) {
	t.Parallel()

	s := testDry(2, 12)
	y := played(t, s, testResponse(t, 12), 40, 12)
	want := estimate(t, [][]float64{y}, s, testOptions())

	scaledBy := func(x []float64, exponent int) []float64 {
		out := make([]float64, len(x))
		for i, v := range x {
			out[i] = math.Ldexp(v, exponent)
		}

		return out
	}

	got := estimate(t, [][]float64{scaledBy(y, 100)}, scaledBy(s, -200), testOptions())
	if got.Level != math.Ldexp(want.Level, 300) || !slices.Equal(got.IR[0], want.IR[0]) || got.Offset != want.Offset {
		t.Errorf("level %g, want %g; the responses agree: %v", got.Level, math.Ldexp(want.Level, 300), slices.Equal(got.IR[0], want.IR[0]))
	}
}

// TestEstimateConcurrent checks that equal calls at the same time give equal results and leave
// their input alone, and that the seed changes the synthetic parts.
func TestEstimateConcurrent(t *testing.T) {
	t.Parallel()

	s := testDry(2, 13)
	y := [][]float64{played(t, s, testResponse(t, 13), 30, 13), played(t, s, testResponse(t, 14), 30, 14)}
	before := [][]float64{slices.Clone(s), slices.Clone(y[0]), slices.Clone(y[1])}
	opts := testOptions()

	var wg sync.WaitGroup

	results := make([]*Result, 3)
	errs := make([]error, len(results))

	for i := range results {
		wg.Go(func() { results[i], errs[i] = Estimate(y, s, testRate, opts) })
	}

	wg.Wait()

	for i, res := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}

		if !slices.Equal(res.IR[0], results[0].IR[0]) || !slices.Equal(res.IR[1], results[0].IR[1]) || res.Level != results[0].Level {
			t.Error("equal calls give different results")
		}
	}

	if !slices.Equal(s, before[0]) || !slices.Equal(y[0], before[1]) || !slices.Equal(y[1], before[2]) || opts != testOptions() {
		t.Error("the input was changed")
	}

	opts.Seed = 1
	if slices.Equal(estimate(t, y, s, opts).IR[0], results[0].IR[0]) {
		t.Error("another seed gives the same response")
	}
}

func TestEstimateErrors(t *testing.T) {
	t.Parallel()

	s, y := testDry(1, 15), testDry(1, 16)
	with := func(x []float64, v float64) []float64 {
		out := slices.Clone(x)
		out[100] = v

		return out
	}

	for _, tc := range []struct {
		name string
		y    [][]float64
		s    []float64
		rate int
		opts Options
		want error
	}{
		{name: "no channel", s: s, rate: testRate, want: ErrChannels},
		{name: "three channels", y: [][]float64{y, y, y}, s: s, rate: testRate, want: ErrChannels},
		{name: "unequal channels", y: [][]float64{y, y[1:]}, s: s, rate: testRate, want: ErrChannels},
		{name: "NaN in the recording", y: [][]float64{y, with(y, math.NaN())}, s: s, rate: testRate, want: ErrNonFinite},
		{name: "Inf in the dry signal", y: [][]float64{y}, s: with(s, math.Inf(-1)), rate: testRate, want: ErrNonFinite},
		{name: "silent dry signal", y: [][]float64{y}, s: make([]float64, len(s)), rate: testRate, want: ErrSilent},
		{name: "silent channel", y: [][]float64{y, make([]float64, len(y))}, s: s, rate: testRate, want: ErrSilent},
		{name: "short recording", y: [][]float64{y[:testRate/10-1]}, s: s, rate: testRate, want: ErrTooShort},
		{name: "short dry signal", y: [][]float64{y}, s: s[:testRate/10-1], rate: testRate, want: ErrTooShort},
		{name: "no dry signal", y: [][]float64{y}, rate: testRate, want: ErrTooShort},
		{name: "low sample rate", y: [][]float64{y}, s: s, rate: 7999, want: ErrSampleRate},
		{name: "high sample rate", y: [][]float64{y}, s: s, rate: 384001, want: ErrSampleRate},
		{name: "solver", y: [][]float64{y}, s: s, rate: testRate, opts: Options{Solver: 2}, want: ErrOption},
		{name: "limit", y: [][]float64{y}, s: s, rate: testRate, opts: Options{Limit: -1}, want: ErrOption},
		{name: "NaN as limit", y: [][]float64{y}, s: s, rate: testRate, opts: Options{Limit: math.NaN()}, want: ErrOption},
		{name: "Wiener constant", y: [][]float64{y}, s: s, rate: testRate, opts: Options{WienerShare: math.Inf(1)}, want: ErrOption},
		{name: "short response", y: [][]float64{y}, s: s, rate: testRate, opts: Options{LengthSeconds: 0.09}, want: ErrOption},
		{name: "long response", y: [][]float64{y}, s: s, rate: testRate, opts: Options{LengthSeconds: 10.1}, want: ErrOption},
		{name: "offset", y: [][]float64{y}, s: s, rate: testRate, opts: Options{MaxOffsetSeconds: -1}, want: ErrOption},
	} {
		res, err := Estimate(tc.y, tc.s, tc.rate, tc.opts)
		if !errors.Is(err, tc.want) || res != nil {
			t.Errorf("%s: %v and the error %v, want %v", tc.name, res, err, tc.want)
		}
	}
}

// TestEstimateShortest checks the shortest input that is no error, at the lowest and at a high
// sample rate.
func TestEstimateShortest(t *testing.T) {
	t.Parallel()

	for _, rate := range []int{minSampleRate, 96000} {
		x := testDry(float64(rate)/10/testRate, 17)[:rate/10]

		res, err := Estimate([][]float64{x}, x, rate, Options{})
		if err != nil {
			t.Fatalf("%d Hz: %v", rate, err)
		}

		for i, v := range res.IR[0] {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("%d Hz: sample %d is %g", rate, i, v)
			}
		}

		if res.Offset+res.PreDelay[0] != 0 || !(math.Abs(res.Level-1) <= 0.05) {
			t.Errorf("%d Hz: delay %d, level %g", rate, res.Offset+res.PreDelay[0], res.Level)
		}
	}
}

func TestNames(t *testing.T) {
	t.Parallel()

	for got, want := range map[string]string{
		SolverRobust.String(): "robust", SolverWiener.String(): "wiener", Solver(7).String(): "Solver(7)",
		DecayMeasured.String(): "measured", DecayNotExcited.String(): "not excited", DecayNotMeasured.String(): "not measured",
		DecayTooShort.String(): "too short", DecayStatus(9).String(): "DecayStatus(9)",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
