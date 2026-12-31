package wpe

import (
	"errors"
	"math"
	"math/rand"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/conv"
)

const testRate = 16000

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
// Measured: the predicted energy lies between 3.0 dB below the true one (DRR of
// −6 dB) and level with it (+6 dB). By inequality (12) of Kinoshita et al. the
// prediction reads low, the more so the stronger the reverberation. The logarithms
// of the two powers correlate by 0.957 and more over the frames of the upper 40 dB.
// The limits leave 1 dB and 0.03 for the seeds.
func TestPredictionFollowsTruth(t *testing.T) {
	t.Parallel()

	const seeds = 3

	for _, room := range []struct{ t60, drr float64 }{{0.3, 0}, {0.6, 6}, {0.6, -6}, {1.2, 0}} {
		var predictedPower, truth []float64

		for seed := range int64(seeds) {
			var spans [][2]float64

			rng := rand.New(rand.NewSource(50 + seed)) //nolint:gosec // reproducible test signals

			for at := 0.2; at < 19; {
				length := 0.05 + 0.2*rng.Float64()
				spans = append(spans, [2]float64{at, at + length})
				at += length + 0.3 + 0.5*rng.Float64()
			}

			s, h := bursts(20, seed, spans...), tail(room.t60, room.drr, 100+seed)
			y := convolve(t, s, h)

			for i, v := range s {
				y[i] += v
			}

			_, late, cfg := predicted(t, y, Options{})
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

		for i, v := range truth {
			if v > 1e-4*slices.Max(truth) {
				logs[0], logs[1] = append(logs[0], math.Log(predictedPower[i])), append(logs[1], math.Log(v))
			}
		}

		off, r := levelDB(sum(predictedPower), sum(truth)), correlation(logs[0], logs[1])
		t.Logf("T60 %.1f s, DRR %+.0f dB: predicted %+.2f dB from the truth, correlation %.3f", room.t60, room.drr, off, r)

		if off < -4 || off > 1 || r < 0.93 {
			t.Errorf("T60 %.1f s, DRR %+.0f dB: the prediction does not follow the truth", room.t60, room.drr)
		}
	}
}

// TestWhiteNoise checks that white noise without a room comes back nearly
// unchanged from a long recording, and that the share that is predicted anyway is
// the one that noiseShares works out, for the default delay and for two shorter
// ones. Measured at the default delay: 2.0 % and a level of −0.74 dB in 10 s, 0.7 %
// and −0.35 dB in 30 s, where the change is 23.8 dB below the noise.
func TestWhiteNoise(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		seconds float64
		delay   int
	}{{10, 3}, {30, 3}, {10, 2}, {10, 1}} {
		x := bursts(tc.seconds, 3, [2]float64{0, tc.seconds})
		o := Options{DelaySeconds: float64(tc.delay) * 0.001}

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
	y := suppress(t, x, Options{})
	change := make([]float64, len(x))

	for i, v := range x {
		change[i] = y[i] - v
	}

	level, distance := levelDB(energy(y), energy(x)), levelDB(energy(change), energy(x))
	t.Logf("30 s of noise: level %+.2f dB, change %.1f dB", level, distance)

	if level < -0.5 || distance > -22 {
		t.Errorf("30 s of white noise: level %+.2f dB, change %.1f dB, measured -0.35 and -23.8 dB", level, distance)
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
// without a room: it is predictable from its own past, so it falls to the largest
// attenuation, whatever that is, most of the way within 20 ms (measured −17.1 dB of
// −20 dB from 20 to 30 ms).
func TestHeldTone(t *testing.T) {
	t.Parallel()

	half := 0.5
	x := tone(100)

	for _, tc := range []struct {
		o     Options
		limit float64
	}{{Options{}, 20}, {Options{MaxAttenuationDB: 6}, 6}, {Options{MaxAttenuationDB: 12, Amount: &half}, 6}} {
		y := suppress(t, x, tc.o)
		level := func(from, to float64) float64 {
			i, j := int(from*testRate), int(to*testRate)

			return levelDB(energy(y[i:j]), energy(x[i:j]))
		}

		t.Logf("limit %g dB: %+.2f dB in the first 5 ms, %+.2f dB from 20 to 30 ms, %+.2f dB from 0.1 s on", tc.limit, level(1, 1.005), level(1.02, 1.03), level(1.1, 2.9))

		if held := level(1.1, 2.9); math.Abs(held+tc.limit) > 0.02 {
			t.Errorf("the held tone falls by %.2f dB, want the limit of %g dB", -held, tc.limit)
		}

		if early := level(1.02, 1.03); early > -0.8*tc.limit {
			t.Errorf("after 20 ms the tone has fallen by %.2f dB, with a limit of %g dB", -early, tc.limit)
		}

		if onset := level(1, 1.005); onset < -2 {
			t.Errorf("the onset of the tone falls by %.2f dB", -onset)
		}
	}

	// In the middle of a bin the tone falls less, because the smoothing over the
	// bins mixes in the open gains of the empty neighbours.
	x = tone(1000)
	from, to := int(1.5*testRate), int(2.9*testRate)

	for _, tc := range []struct{ neighbours, want float64 }{{DefaultNeighbourWeight, -15.4}, {NoSmoothing, -20}} {
		y := suppress(t, x, Options{NeighbourWeight: tc.neighbours})
		if held := levelDB(energy(y[from:to]), energy(x[from:to])); math.Abs(held-tc.want) > 0.2 {
			t.Errorf("a tone at 1 kHz, neighbour weight %g: %.2f dB, measured %.1f dB", tc.neighbours, held, tc.want)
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
		DelaySeconds: 0.003, Loading: DefaultLoading, NeighbourWeight: DefaultNeighbourWeight, RiseSeconds: DefaultRiseSeconds,
	}
	if !slices.Equal(suppress(t, x, same), want) {
		t.Error("the defaults written out give another output")
	}

	for name, o := range map[string]Options{
		"amount":      {Amount: &half},
		"attenuation": {MaxAttenuationDB: 10},
		"frame":       {FrameSeconds: 2 * DefaultFrameSeconds},
		"delay":       {DelaySeconds: 0.01},
		"filter":      {FilterSeconds: DefaultFilterSeconds / 2},
		"loading":     {Loading: 10 * DefaultLoading},
		"neighbours":  {NeighbourWeight: NoSmoothing},
		"rise":        {RiseSeconds: NoSmoothing},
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
// coefficient, and than the filter, which is then cut. Noise of 0.1 s loses 2 dB:
// one coefficient per 8 frames predicts an eighth of it. Without the cut every
// frame of it could be predicted and all of it would fall to the largest
// attenuation.
func TestShortRecordings(t *testing.T) {
	t.Parallel()

	x := bursts(1, 8, [2]float64{0, 1})

	// Ten frames of 16 samples are one too few for a coefficient.
	for _, n := range []int{1, 2, 63, 64, 65, 160} {
		if !slices.Equal(suppress(t, x[:n], Options{}), x[:n]) {
			t.Errorf("%d samples are changed", n)
		}
	}

	for _, n := range []int{161, 400, testRate / 10, testRate / 5} {
		y := suppress(t, x[:n], Options{})
		level := levelDB(energy(y), energy(x[:n]))
		t.Logf("%d samples: %+.2f dB", n, level)

		if slices.Equal(y, x[:n]) || level < -4 || level > 0 {
			t.Errorf("%d samples: a level of %+.2f dB", n, level)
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
		"rate 1000":           {x, 1000, Options{}, ErrOption},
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
