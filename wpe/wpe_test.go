package wpe

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/conv"
)

const testRate = 16000

// shortFrames has frames of 5.3 ms and 200 coefficients at testRate, which
// resolve what the default frame of 171 ms averages: the course of a prediction
// over time and the statistics of many coefficients. The tests of the method use it,
// and pin next to it what the default does.
var shortFrames = Options{
	FrameSeconds: 256.0 / 48000, FilterSeconds: 0.2, MaxAttenuationDB: 20, NeighbourWeight: 0.3, RiseSeconds: 0.0033,
}

// frameName names the setting in the log of a test.
func frameName(o Options) string {
	if o.FrameSeconds == 0 {
		return "default"
	}

	return fmt.Sprintf("frame of %.0f ms", 1000*o.FrameSeconds)
}

// bursts returns white Gaussian noise of level 0.1 in the given spans of
// seconds and silence elsewhere.
func bursts(seconds float64, seed int64, spans ...[2]float64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))

	for _, s := range spans {
		for i := int(s[0] * testRate); i < int(s[1]*testRate); i++ {
			x[i] = 0.1 * rng.NormFloat64()
		}
	}

	return x
}

// tail returns Gaussian noise under the envelope of t60 from the first sample
// after the direct path on, with the energy that drr in dB asks for.
func tail(t60, drr float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	h := make([]float64, int(1.2*t60*testRate))
	sum := 0.0

	for i := 1; i < len(h); i++ {
		h[i] = rng.NormFloat64() * math.Exp(-3*math.Ln10*float64(i)/(t60*testRate))
		sum += h[i] * h[i]
	}

	for i := range h {
		h[i] *= math.Sqrt(math.Pow(10, -drr/10) / sum)
	}

	return h
}

// convolve returns the first len(s) samples of s * h.
func convolve(t *testing.T, s, h []float64) []float64 {
	t.Helper()

	y, err := conv.Convolve(s, h)
	if err != nil {
		t.Fatal(err)
	}

	return y[:len(s)]
}

func suppress(t *testing.T, x []float64, o Options) []float64 {
	t.Helper()

	y, err := Suppress(x, testRate, o)
	if err != nil {
		t.Fatal(err)
	}

	if len(y) != len(x) {
		t.Fatalf("%d samples for %d", len(y), len(x))
	}

	return y
}

// energy returns the sum of squares of x.
func energy(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}

	return sum
}

func levelDB(a, b float64) float64 { return 10 * math.Log10(a/b) }

// predicted returns the power per frame of x and of its prediction, each summed
// over the inner bins, and the configuration used.
func predicted(t *testing.T, x []float64, o Options) (power, late []float64, cfg config) {
	t.Helper()

	cfg, err := o.resolve(testRate)
	if err != nil {
		t.Fatal(err)
	}

	cfg.taps = min(cfg.taps, (len(x)/cfg.Hop-cfg.delay)/framesPerTap)

	g, err := cfg.estimate(x)
	if err != nil {
		t.Fatal(err)
	}

	before := newPast(cfg.Gain.Bins, cfg.delay, cfg.taps)
	l := make([]float64, cfg.Gain.Bins)

	for _, frame := range spectrogram(t, x, cfg) {
		predict(l, g, before)
		before.push(frame)

		power, late = append(power, framePower(frame)), append(late, sum(l[2:len(l)-2]))
	}

	return power, late, cfg
}

// framePower returns the power of a frame over the inner bins.
func framePower(frame []complex128) float64 {
	total := 0.0
	for _, b := range frame[2 : len(frame)-2] {
		total += real(b)*real(b) + imag(b)*imag(b)
	}

	return total
}

func spectrogram(t *testing.T, x []float64, cfg config) [][]complex128 {
	t.Helper()

	transform, err := cfg.Transform()
	if err != nil {
		t.Fatal(err)
	}

	spectrum, err := transform.Forward(x)
	if err != nil {
		t.Fatal(err)
	}

	return spectrum
}

// sum returns the sum of the values of x.
func sum(x []float64) float64 {
	total := 0.0
	for _, v := range x {
		total += v
	}

	return total
}

// correlation returns the correlation of two series.
func correlation(a, b []float64) float64 {
	n := float64(len(a))
	meanA, meanB := sum(a)/n, sum(b)/n
	ab, aa, bb := 0.0, 0.0, 0.0

	for i := range a {
		x, y := a[i]-meanA, b[i]-meanB
		ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
	}

	return ab / math.Sqrt(aa*bb)
}

// TestPredictionFollowsTruth plays noise bursts of 50 to 250 ms in synthetic rooms
// and compares the power of the prediction, frame by frame, with that of the
// reverberation that arrives after the delay, as the mean over the bins and three
// recordings of 20 s.
//
// Measured with short frames: the predicted energy lies between 3.0 dB below the true one (DRR of
// −6 dB) and level with it (+6 dB). By inequality (12) of Kinoshita et al. the
// prediction reads low, the more so the stronger the reverberation. The logarithms
// of the two powers correlate by 0.957 and more over the frames of the upper 40 dB.
// With the default the frames also hold reverberation that is younger than the
// delay, which is not in the truth here and is predicted in part: 1.0 to 10 dB above
// it, with a correlation of 0.73 to 0.94. The limits leave 1 dB and 0.03 and more for
// the seeds.
func TestPredictionFollowsTruth(t *testing.T) {
	t.Parallel()

	const seeds = 3

	for _, tc := range []struct {
		o              Options
		t60, drr       float64
		low, high, min float64
	}{
		{shortFrames, 0.3, 0, -4, 1, 0.93},
		{shortFrames, 0.6, 6, -4, 1, 0.93},
		{shortFrames, 0.6, -6, -4, 1, 0.93},
		{shortFrames, 1.2, 0, -4, 1, 0.93},
		{Options{}, 0.3, 0, 9, 11, 0.7},
		{Options{}, 0.6, 6, 4.4, 6.4, 0.68},
		{Options{}, 0.6, -6, 1.3, 3.3, 0.85},
		{Options{}, 1.2, 0, 0, 2, 0.9},
	} {
		var predictedPower, truth []float64

		for seed := range int64(seeds) {
			var spans [][2]float64

			rng := rand.New(rand.NewSource(50 + seed)) //nolint:gosec // reproducible test signals

			for at := 0.2; at < 19; {
				length := 0.05 + 0.2*rng.Float64()
				spans = append(spans, [2]float64{at, at + length})
				at += length + 0.3 + 0.5*rng.Float64()
			}

			s, h := bursts(20, seed, spans...), tail(tc.t60, tc.drr, 100+seed)
			y := convolve(t, s, h)

			for i, v := range s {
				y[i] += v
			}

			_, late, cfg := predicted(t, y, tc.o)
			clear(h[:cfg.delay*cfg.Hop])

			if truth == nil {
				predictedPower, truth = make([]float64, len(late)), make([]float64, len(late))
			}

			for i, frame := range spectrogram(t, convolve(t, s, h), cfg) {
				predictedPower[i] += late[i]
				truth[i] += framePower(frame)
			}
		}

		// The logarithms over the 40 dB below the strongest frame.
		var logs [2][]float64

		floor := 1e-4 * slices.Max(truth)

		for i, v := range truth {
			if v > floor {
				logs[0], logs[1] = append(logs[0], math.Log(predictedPower[i])), append(logs[1], math.Log(v))
			}
		}

		off, r := levelDB(sum(predictedPower), sum(truth)), correlation(logs[0], logs[1])
		t.Logf("%s, T60 %.1f s, DRR %+.0f dB: predicted %+.2f dB from the truth, correlation %.3f", frameName(tc.o), tc.t60, tc.drr, off, r)

		if off < tc.low || off > tc.high || r < tc.min {
			t.Errorf("%s, T60 %.1f s, DRR %+.0f dB: the prediction does not follow the truth", frameName(tc.o), tc.t60, tc.drr)
		}
	}
}

// TestWhiteNoise checks that white noise without a room comes back nearly
// unchanged from a long recording, and that the share that is predicted anyway is
// the one that noiseShares works out, for the default delay and for two shorter
// ones. Measured at the default delay: 2.0 % and a level of −0.74 dB in 10 s, 0.7 %
// and −0.35 dB in 30 s, where the change is 23.8 dB below the noise. The default
// setting has fewer coefficients per frame of the recording: −0.24 dB and 28.4 dB.
func TestWhiteNoise(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		seconds float64
		delay   int
	}{{10, 3}, {30, 3}, {10, 2}, {10, 1}} {
		x := bursts(tc.seconds, 3, [2]float64{0, tc.seconds})
		o := shortFrames
		o.DelaySeconds = float64(tc.delay) * 0.001

		power, late, cfg := predicted(t, x, o)
		if cfg.delay != tc.delay || cfg.taps != 200 {
			t.Fatalf("%d taps after %d hops", cfg.taps, cfg.delay)
		}

		shared, scatter := noiseShares(t, cfg.delay, cfg.taps, cfg.loading)
		got, want := sum(late)/sum(power), shared+scatter/float64(len(power))
		t.Logf("%g s, delay of %d hops: %.4f of the power predicted, expected %.4f", tc.seconds, tc.delay, got, want)

		if math.Abs(got/want-1) > 0.1 {
			t.Errorf("%g s, delay of %d hops: %.4f of the power predicted, expected %.4f", tc.seconds, tc.delay, got, want)
		}
	}

	x := bursts(30, 3, [2]float64{0, 30})

	for _, tc := range []struct {
		o               Options
		level, distance float64
	}{{shortFrames, -0.35, -23.8}, {Options{}, -0.24, -28.4}} {
		y := suppress(t, x, tc.o)
		change := make([]float64, len(x))

		for i, v := range x {
			change[i] = y[i] - v
		}

		level, distance := levelDB(energy(y), energy(x)), levelDB(energy(change), energy(x))
		t.Logf("30 s of noise, %s: level %+.2f dB, change %.1f dB", frameName(tc.o), level, distance)

		if math.Abs(level-tc.level) > 0.1 || math.Abs(distance-tc.distance) > 1 {
			t.Errorf("30 s of white noise: level %+.2f dB, change %.1f dB, measured %+.2f and %.1f dB", level, distance, tc.level, tc.distance)
		}
	}
}

// tone returns four seconds with a tone from the second one to the third.
func tone(frequency float64) []float64 {
	x := make([]float64, 4*testRate)
	for i := testRate; i < 3*testRate; i++ {
		x[i] = 0.3 * math.Sin(2*math.Pi*frequency*float64(i)/testRate)
	}

	return x
}

// TestHeldTone pins what the package comment says of a held tone in a recording
// without a room: it is predictable from its own past, so it falls by nearly the
// largest attenuation. With short frames it does so within 20 ms (measured −17.1 dB
// of −20 dB from 20 to 30 ms); with the default the first tenth of a second stays.
func TestHeldTone(t *testing.T) {
	t.Parallel()

	limited := func(limit, amount float64) Options {
		o := shortFrames
		o.MaxAttenuationDB, o.Amount = limit, &amount

		return o
	}
	x := tone(100)

	for _, tc := range []struct {
		o Options
		// limit is the largest attenuation, early and held the level from 20 to
		// 30 ms and from 0.5 s on.
		limit, early, held float64
	}{
		{limited(20, 1), 20, -17.1, -20},
		{limited(6, 1), 6, -6, -6},
		{limited(12, 0.5), 6, -5.9, -6},
		{Options{}, DefaultMaxAttenuationDB, 0, -9.4},
	} {
		y := suppress(t, x, tc.o)
		level := func(from, to float64) float64 {
			i, j := int(from*testRate), int(to*testRate)

			return levelDB(energy(y[i:j]), energy(x[i:j]))
		}

		onset, early, held := level(1, 1.005), level(1.02, 1.03), level(1.5, 2.8)
		t.Logf("%s, limit %g dB: %+.2f dB in the first 5 ms, %+.2f dB from 20 to 30 ms, %+.2f dB around 0.1 s, %+.2f dB from 0.5 s on",
			frameName(tc.o), tc.limit, onset, early, level(1.1, 1.15), held)

		if math.Abs(held-tc.held) > 0.05 || math.Abs(early-tc.early) > 0.3 {
			t.Errorf("limit %g dB: %+.2f dB from 20 to 30 ms and %+.2f dB from 0.5 s on, measured %+.1f and %+.1f dB", tc.limit, early, held, tc.early, tc.held)
		}

		if onset < -2 {
			t.Errorf("the onset of the tone falls by %.2f dB", -onset)
		}
	}

	// In the middle of a bin the tone falls less, because the smoothing over the
	// bins mixes in the open gains of the empty neighbours.
	x = tone(1000)
	from, to := int(1.5*testRate), int(2.8*testRate)
	unsmoothed := shortFrames
	unsmoothed.NeighbourWeight = NoSmoothing

	for _, tc := range []struct {
		o    Options
		want float64
	}{{shortFrames, -15.4}, {unsmoothed, -20}, {Options{}, -6.4}, {Options{NeighbourWeight: NoSmoothing}, -10}} {
		y := suppress(t, x, tc.o)
		if held := levelDB(energy(y[from:to]), energy(x[from:to])); math.Abs(held-tc.want) > 0.2 {
			t.Errorf("a tone at 1 kHz, %s, neighbour weight %g: %.2f dB, measured %.1f dB", frameName(tc.o), tc.o.NeighbourWeight, held, tc.want)
		}
	}
}

func TestAmountZero(t *testing.T) {
	t.Parallel()

	zero := 0.0
	x := bursts(1, 5, [2]float64{0.1, 0.5})

	if out := suppress(t, x, Options{Amount: &zero}); !slices.Equal(out, x) || &out[0] == &x[0] {
		t.Error("amount 0 does not return a copy of the input")
	}

	if slices.Equal(suppress(t, x, Options{}), x) {
		t.Error("no amount set returns the input: nil must mean 1")
	}
}

// TestOptionsTakeEffect: each option changes the output, and its default written out
// does not.
func TestOptionsTakeEffect(t *testing.T) {
	t.Parallel()

	s := bursts(3, 9, [2]float64{0.1, 0.3}, [2]float64{1, 1.2}, [2]float64{1.8, 2.3})
	x := convolve(t, s, tail(0.6, 0, 2))

	for i, v := range s {
		x[i] += v
	}

	one, half := 1.0, 0.5
	want := suppress(t, x, Options{})

	same := Options{
		Amount: &one, MaxAttenuationDB: DefaultMaxAttenuationDB, FrameSeconds: DefaultFrameSeconds, FilterSeconds: DefaultFilterSeconds,
		DelaySeconds: 0.096, Loading: DefaultLoading, NeighbourWeight: DefaultNeighbourWeight, RiseSeconds: DefaultRiseSeconds,
	}
	if !slices.Equal(suppress(t, x, same), want) {
		t.Error("the defaults written out give another output")
	}

	for name, o := range map[string]Options{
		"amount":      {Amount: &half},
		"attenuation": {MaxAttenuationDB: 6},
		"frame":       {FrameSeconds: 2 * DefaultFrameSeconds},
		"delay":       {DelaySeconds: 0.2},
		"filter":      {FilterSeconds: DefaultFilterSeconds / 2},
		"loading":     {Loading: 10 * DefaultLoading},
		"neighbours":  {NeighbourWeight: NoSmoothing},
		"rise":        {RiseSeconds: 0.05},
	} {
		if slices.Equal(suppress(t, x, o), want) {
			t.Errorf("%s has no effect", name)
		}
	}
}

// TestVanishingPower: almost silent noise next to a loud end, whose powers are
// subnormal or 0, is no error.
func TestVanishingPower(t *testing.T) {
	t.Parallel()

	for _, level := range []float64{1e-120, 1e-130, 1e-140, 1e-160, 2e-162, 1e-162, 5e-163, 2e-163, 1e-170, 1e-300} {
		x := bursts(1, 4, [2]float64{0, 1})
		for i := range x {
			x[i] *= 10 * level
			if i >= len(x)-10 {
				x[i] = 0.5
			}
		}

		for _, v := range suppress(t, x, Options{Loading: minLoading}) {
			if math.IsNaN(v) || math.Abs(v) > 1 {
				t.Fatalf("level %g: a sample of %g", level, v)
			}
		}
	}
}

// TestShortRecordings covers what is shorter than a frame, than the delay and one
// coefficient, and than the filter, which is then cut. Noise of 0.1 s in short frames
// loses 2 dB: one coefficient per 8 frames predicts an eighth of it. Without the
// cut every frame of it could be predicted and all of it would fall to the largest
// attenuation.
func TestShortRecordings(t *testing.T) {
	t.Parallel()

	x := bursts(4, 8, [2]float64{0, 4})

	for _, tc := range []struct {
		o Options
		// hop is the distance between two frames in samples.
		hop int
	}{{shortFrames, 16}, {Options{}, 512}} {
		// Ten frames are one too few for a coefficient.
		for _, n := range []int{1, 2, 4*tc.hop - 1, 4 * tc.hop, 4*tc.hop + 1, 10 * tc.hop} {
			if !slices.Equal(suppress(t, x[:n], tc.o), x[:n]) {
				t.Errorf("%s: %d samples are changed", frameName(tc.o), n)
			}
		}

		for _, n := range []int{10*tc.hop + 1, 25 * tc.hop, 100 * tc.hop} {
			y := suppress(t, x[:n], tc.o)
			level := levelDB(energy(y), energy(x[:n]))
			t.Logf("%s, %d samples: %+.2f dB", frameName(tc.o), n, level)

			if slices.Equal(y, x[:n]) || level < -4 || level > 0 {
				t.Errorf("%s, %d samples: a level of %+.2f dB", frameName(tc.o), n, level)
			}
		}
	}
}

func TestSuppressEdgeCases(t *testing.T) {
	t.Parallel()

	if out := suppress(t, make([]float64, 5000), Options{}); energy(out) != 0 {
		t.Error("silence does not stay silence")
	}

	s := bursts(2, 9, [2]float64{0.1, 0.3}, [2]float64{1, 1.2})
	x := convolve(t, s, tail(0.6, 0, 2))

	for i, v := range s {
		x[i] += v
	}

	before := slices.Clone(x)
	want := suppress(t, x, Options{})

	if !slices.Equal(x, before) {
		t.Error("the input was changed")
	}

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			got, err := Suppress(x, testRate, Options{})
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("equal input gives another output (%v)", err)
			}
		})
	}

	wg.Wait()

	for _, exponent := range []int{-900, -20, 20, 900} {
		scaled := slices.Clone(x)
		for i := range scaled {
			scaled[i] = math.Ldexp(scaled[i], exponent)
		}

		for i, v := range suppress(t, scaled, Options{}) {
			if math.Ldexp(v, -exponent) != want[i] {
				t.Fatalf("scaled by 2^%d: sample %d differs", exponent, i)
			}
		}
	}

	// The defaults are in range at every usual sample rate.
	for _, rate := range []int{8000, 11025, 22050, 32000, 44100, 48000, 96000, 192000} {
		_, err := Suppress(x[:4000], rate, Options{})
		if err != nil {
			t.Errorf("%d Hz: %v", rate, err)
		}
	}
}

func TestSuppressErrors(t *testing.T) {
	t.Parallel()

	x := []float64{1, 2, 3}
	number := func(v float64) *float64 { return &v }

	for name, tc := range map[string]struct {
		x    []float64
		rate int
		o    Options
		want error
	}{
		"empty":               {nil, testRate, Options{}, ErrEmpty},
		"NaN":                 {[]float64{0, math.NaN()}, testRate, Options{}, ErrNonFinite},
		"Inf":                 {[]float64{math.Inf(-1)}, testRate, Options{}, ErrNonFinite},
		"rate 0":              {x, 0, Options{}, ErrSampleRate},
		"rate -1":             {x, -1, Options{}, ErrSampleRate},
		"rate 40":             {x, 40, Options{}, ErrOption},
		"amount 1.1":          {x, testRate, Options{Amount: number(1.1)}, ErrOption},
		"amount NaN":          {x, testRate, Options{Amount: number(math.NaN())}, ErrOption},
		"attenuation -1":      {x, testRate, Options{MaxAttenuationDB: -1}, ErrOption},
		"frame of a day":      {x, testRate, Options{FrameSeconds: 86400}, ErrOption},
		"frame of NaN":        {x, testRate, Options{FrameSeconds: math.NaN()}, ErrOption},
		"delay of 0.1 ms":     {x, testRate, Options{DelaySeconds: 1e-4}, ErrOption},
		"delay of -1 s":       {x, testRate, Options{DelaySeconds: -1}, ErrOption},
		"delay of NaN":        {x, testRate, Options{DelaySeconds: math.NaN()}, ErrOption},
		"filter of a minute":  {x, testRate, Options{FilterSeconds: 60}, ErrOption},
		"filter of -1 s":      {x, testRate, Options{FilterSeconds: -1}, ErrOption},
		"loading -1":          {x, testRate, Options{Loading: -1}, ErrOption},
		"loading 1e-12":       {x, testRate, Options{Loading: 1e-12}, ErrOption},
		"loading 1.1":         {x, testRate, Options{Loading: 1.1}, ErrOption},
		"loading 1e305":       {x, testRate, Options{Loading: 1e305}, ErrOption},
		"7 GiB of equations":  {x, 48000, Options{FrameSeconds: 0.085, FilterSeconds: 10}, ErrOption},
		"loading Inf":         {x, testRate, Options{Loading: math.Inf(1)}, ErrOption},
		"loading NaN":         {x, testRate, Options{Loading: math.NaN()}, ErrOption},
		"neighbours 2":        {x, testRate, Options{NeighbourWeight: 2}, ErrOption},
		"rise of -2 s":        {x, testRate, Options{RiseSeconds: -2}, ErrOption},
		"attenuation NaN":     {x, testRate, Options{MaxAttenuationDB: math.NaN()}, ErrOption},
		"a delay of infinity": {x, testRate, Options{DelaySeconds: math.Inf(1)}, ErrOption},
	} {
		_, err := Suppress(tc.x, tc.rate, tc.o)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

// BenchmarkSuppress measures one channel of noise at 48 kHz.
func BenchmarkSuppress(b *testing.B) {
	for name, seconds := range map[string]float64{"10s": 10, "3min": 180} {
		x := bursts(seconds*3, 1, [2]float64{0, seconds * 3})

		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := Suppress(x, 3*testRate, Options{})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
