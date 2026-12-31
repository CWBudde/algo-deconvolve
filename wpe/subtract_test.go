package wpe

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"sync"
	"testing"
)

func subtract(t *testing.T, x [][]float64, o SubtractOptions) [][]float64 {
	t.Helper()

	y, err := Subtract(x, testRate, o)
	if err != nil {
		t.Fatal(err)
	}

	if len(y) != len(x) {
		t.Fatalf("%d channels for %d", len(y), len(x))
	}

	for c := range y {
		if len(y[c]) != len(x[c]) {
			t.Fatalf("%d samples for %d", len(y[c]), len(x[c]))
		}
	}

	return y
}

// shaped returns the options with the shape p.
func (o SubtractOptions) shaped(p float64) SubtractOptions {
	o.Shape = &p

	return o
}

// inRooms returns s in one synthetic room per channel, with the given T60 in seconds
// and a DRR of 0 dB.
func inRooms(t *testing.T, s []float64, channels int, t60 float64) [][]float64 {
	t.Helper()

	out := make([][]float64, channels)
	for c := range out {
		out[c] = convolve(t, s, tail(t60, 0, int64(200+c)))
		for i, v := range s {
			out[c][i] += v
		}
	}

	return out
}

// difference returns a − b.
func difference(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i, v := range a {
		out[i] = v - b[i]
	}

	return out
}

// distance returns the largest magnitude of a − b.
func distance(a, b []float64) float64 {
	worst := 0.0
	for _, v := range difference(a, b) {
		worst = math.Max(worst, math.Abs(v))
	}

	return worst
}

// noisy returns the channels with independent Gaussian noise of the given level.
func noisy(x [][]float64, level float64) [][]float64 {
	out := make([][]float64, len(x))

	for c := range x {
		rng := rand.New(rand.NewSource(int64(900 + c))) //nolint:gosec // reproducible test signals
		out[c] = slices.Clone(x[c])

		for i := range out[c] {
			out[c][i] += level * rng.NormFloat64()
		}
	}

	return out
}

// quickOptions has frames of 32 ms and few coefficients, for tests of properties
// that hold for any setting.
var quickOptions = SubtractOptions{FrameSeconds: 0.032, FilterSeconds: 0.08}

// testRecording returns three seconds of bursts in a room with the given number of
// channels.
func testRecording(t *testing.T, channels int) [][]float64 {
	t.Helper()

	return inRooms(t, bursts(3, 9, [2]float64{0.1, 0.3}, [2]float64{1, 1.2}, [2]float64{1.8, 2.3}), channels, 0.4)
}

// TestInvertibleRoom: one channel has no exact inverse of a room that is short enough to
// fit a short filter, and two have, unless their responses share a zero (Miyoshi &
// Kaneda 1988, as cited by Jukić 2015). The room is one echo per channel, of 0.9 after 50 ms and of −0.8
// after 60 ms. Both come after the delay, so all of them may go. The inverse of one echo
// of 0.9 alone takes the powers of 0.9 every 50 ms, far beyond a filter of 0.1 s.
//
// The noise is 40 dB below the bursts. With shape 1 two channels leave 14 dB less of the
// echo and one channel 1 dB less. Shape 0 takes 2.5 dB in three iterations from two
// channels, and nothing at all if the pauses hold digital silence.
func TestInvertibleRoom(t *testing.T) {
	t.Parallel()

	var spans [][2]float64

	rng := rand.New(rand.NewSource(7)) //nolint:gosec // reproducible test signals
	for at := 0.1; at < 11.5; at += 0.25 + 0.3*rng.Float64() {
		spans = append(spans, [2]float64{at, at + 0.05 + 0.1*rng.Float64()})
	}

	s := bursts(12, 5, spans...)
	x := [][]float64{slices.Clone(s), slices.Clone(s)}

	for i, v := range s {
		if at := i + 800; at < len(s) {
			x[0][at] += 0.9 * v
		}

		if at := i + 960; at < len(s) {
			x[1][at] -= 0.8 * v
		}
	}

	left := func(level float64, channels int, p float64) float64 {
		o := SubtractOptions{FrameSeconds: 0.032, FilterSeconds: 0.1, Loading: 1e-4, Iterations: 3}
		y := subtract(t, noisy(x[:channels], level), o.shaped(p))

		return levelDB(energy(difference(y[0], s)), energy(difference(x[0], s)))
	}

	for _, tc := range []struct{ level, shape, one, two float64 }{
		{1e-3, 0, 0, -2.5},
		{1e-3, 1, -1.1, -14.3},
		// In digital silence the frames after an echo count 1e10 times as much as
		// the loudest one, and whatever the filter leaves there weighs more than the echo.
		{0, 0, 0, 0},
		{0, 1, 0, -12.3},
	} {
		t.Run(fmt.Sprintf("noise of %g, shape %g", tc.level, tc.shape), func(t *testing.T) {
			t.Parallel()

			one, two := left(tc.level, 1, tc.shape), left(tc.level, 2, tc.shape)
			t.Logf("%+.2f dB of the echo is left from one channel, %+.2f dB from two", one, two)

			if math.Abs(one-tc.one) > 0.5 || math.Abs(two-tc.two) > 1 {
				t.Errorf("%+.2f and %+.2f dB are left, measured %+.1f and %+.1f dB", one, two, tc.one, tc.two)
			}
		})
	}
}

// TestSubtractHeldTone pins what the package comment says of a tone of 1 kHz in a recording
// of 10 s without a room, with noise 40 dB below it. The tone starts after one second and
// lasts until the recording ends, or until a second before that.
//
// Without the pause nothing tells the tone from a room, and it falls by 23 dB with shape
// 0, 29 dB with the default and 41 dB, down to the noise, from shape 1 on. A pause after it
// holds the filter back, because what it predicts there is wrong and quiet frames count
// most: with the default the tone then stays as it is, with shape 1 it loses 3.4 dB and
// without weights, shape 2, 38 dB. The first tenth of a second loses up to 2.2 dB,
// because its frames reach into what follows.
func TestSubtractHeldTone(t *testing.T) {
	t.Parallel()

	const seconds = 10

	for _, tc := range []struct {
		// pause is in seconds, noise relative to the level of the tone.
		pause, noise, shape float64
		// first is the level in the first tenth of a second, held that from 0.5 s on.
		first, held float64
	}{
		{0, 1e-2, 0, -0.34, -23.3},
		{0, 1e-2, DefaultShape, -0.86, -29.3},
		{0, 1e-2, 1, -2.11, -40.9},
		{0, 1e-2, 2, -2.15, -40.9},
		{1, 1e-2, 0, 0, 0},
		{1, 1e-2, DefaultShape, -0.01, -0.03},
		{1, 1e-2, 0.5, -0.05, -0.16},
		{1, 1e-2, 1, -0.83, -3.44},
		{1, 1e-2, 2, -2.24, -38},
		{1, 1e-3, DefaultShape, 0, 0},
		{0, 0, DefaultShape, -2.15, -58.1},
		{1, 0, DefaultShape, 0, 0},
	} {
		t.Run(fmt.Sprintf("pause of %g s, noise %g, shape %g", tc.pause, tc.noise, tc.shape), func(t *testing.T) {
			t.Parallel()

			x := make([]float64, seconds*testRate)
			for i := testRate; i < len(x)-int(tc.pause*testRate); i++ {
				x[i] = 0.3 * math.Sin(2*math.Pi*1000*float64(i)/testRate)
			}

			y := noisy([][]float64{x}, 0.2*tc.noise)
			out := subtract(t, y, SubtractOptions{}.shaped(tc.shape))[0]
			level := func(from, to float64) float64 {
				i, j := int(from*testRate), int(to*testRate)

				return levelDB(energy(out[i:j]), energy(y[0][i:j]))
			}

			first, held := level(1, 1.1), level(1.5, 8.5)
			t.Logf("%+.2f dB in the first tenth of a second, %+.2f dB from 0.5 s on", first, held)

			if math.Abs(first-tc.first) > 0.1 || math.Abs(held-tc.held) > math.Max(0.1, -0.1*tc.held) {
				t.Errorf("measured %+.2f and %+.2f dB", tc.first, tc.held)
			}
		})
	}
}

// TestChannels: identical channels, whose equations are singular without the loading,
// and a silent one.
func TestChannels(t *testing.T) {
	t.Parallel()

	x := testRecording(t, 3)

	// Two identical channels halve the filter between them, which costs half the
	// loading: they come out as one channel with half of it.
	for _, p := range []float64{0, 1} {
		o := quickOptions.shaped(p)
		o.Loading = 0.02
		twins := subtract(t, [][]float64{x[0], x[0]}, o)
		o.Loading = 0.01
		alone := subtract(t, x[:1], o)

		if d := distance(twins[0], alone[0]); d > 1e-12 || !slices.Equal(twins[0], twins[1]) {
			t.Errorf("shape %g: two identical channels are %g away from one", p, d)
		}

		o.Loading = minLoading
		twins = subtract(t, [][]float64{x[0], x[0]}, o)

		if d := distance(twins[0], alone[0]); d > 0.05 {
			t.Errorf("shape %g: two identical channels with the least loading are %g away from one", p, d)
		}
	}

	// A silent channel stays silent, and next to the loading, which it halves, it
	// changes nothing.
	o := quickOptions
	o.Loading = 0.01
	alone := subtract(t, x[:1], o)
	o.Loading = 0.02
	silent := subtract(t, [][]float64{x[0], make([]float64, len(x[0]))}, o)

	if d := distance(silent[0], alone[0]); d > 1e-12 || energy(silent[1]) != 0 {
		t.Errorf("a silent channel changes the other one by %g and has the energy %g", d, energy(silent[1]))
	}

	// The level comes from the loudest channel, not from the first: measured by a first
	// one 2^700 below it, the powers of the second would be infinite.
	quiet := slices.Clone(x[0])
	for i, v := range quiet {
		quiet[i] = math.Ldexp(v, -700)
	}

	if y := subtract(t, [][]float64{quiet, x[1]}, quickOptions)[1]; !(distance(y, x[1]) > 1e-3 && energy(y) < 2*energy(x[1])) {
		t.Errorf("after a quiet channel a loud one has the energy %g, %g before", energy(y), energy(x[1]))
	}

	// The order of the channels does not matter, and each is predicted from all.
	forth := subtract(t, x, quickOptions)
	back := subtract(t, [][]float64{x[2], x[0], x[1]}, quickOptions)

	for c := range x {
		if d := distance(forth[c], back[(c+1)%3]); d > 1e-10 {
			t.Errorf("channel %d is %g away in another order of the channels", c, d)
		}

		if own := subtract(t, x[c:c+1], quickOptions)[0]; distance(forth[c], own) < 1e-3 {
			t.Errorf("channel %d does not use the others", c)
		}
	}
}

func TestSubtractAmount(t *testing.T) {
	t.Parallel()

	x := testRecording(t, 2)
	zero, quarter := 0.0, 0.25
	o := quickOptions
	whole := subtract(t, x, o)
	o.Amount = &zero
	none := subtract(t, x, o)
	o.Amount = &quarter
	part := subtract(t, x, o)

	for c := range x {
		if !slices.Equal(none[c], x[c]) || &none[c][0] == &x[c][0] {
			t.Errorf("channel %d: amount 0 does not return a copy of the input", c)
		}

		if slices.Equal(whole[c], x[c]) {
			t.Errorf("channel %d: no amount set returns the input: nil must mean 1", c)
		}

		for i, v := range x[c] {
			if math.Abs(part[c][i]-(0.75*v+0.25*whole[c][i])) > 1e-14 {
				t.Fatalf("channel %d, sample %d: an amount of a quarter does not subtract a quarter of the prediction", c, i)
			}
		}
	}
}

// TestSubtractOptionsTakeEffect: each option changes the output, and its default written
// out does not.
func TestSubtractOptionsTakeEffect(t *testing.T) {
	t.Parallel()

	x := testRecording(t, 1)
	one, half := 1.0, 0.5
	want := subtract(t, x, SubtractOptions{})[0]
	same := SubtractOptions{
		Amount: &one, FrameSeconds: DefaultSubtractFrameSeconds, DelaySeconds: 0.096,
		FilterSeconds: DefaultSubtractFilterSeconds, LowFilterSeconds: DefaultSubtractFilterSeconds, Iterations: DefaultIterations,
		Loading: DefaultSubtractLoading,
	}.shaped(DefaultShape)

	if !slices.Equal(subtract(t, x, same)[0], want) {
		t.Error("the defaults written out give another output")
	}

	for name, o := range map[string]SubtractOptions{
		"amount":     {Amount: &half},
		"frame":      {FrameSeconds: DefaultSubtractFrameSeconds / 2},
		"delay":      {DelaySeconds: 1.5 * DefaultSubtractFrameSeconds},
		"filter":     {FilterSeconds: 0.05},
		"low filter": {LowFilterSeconds: 0.05},
		"shape":      SubtractOptions{}.shaped(0.77),
		"iterations": {Iterations: DefaultIterations + 1},
		"loading":    {Loading: 10 * DefaultSubtractLoading},
	} {
		if slices.Equal(subtract(t, x, o)[0], want) {
			t.Errorf("%s has no effect", name)
		}
	}
}

// TestLowFilter: LowFilterSeconds changes what is below LowHz and nothing far above it.
func TestLowFilter(t *testing.T) {
	t.Parallel()

	x := testRecording(t, 2)
	o := quickOptions
	long := subtract(t, x, o)[0]
	o.LowFilterSeconds = 0.016
	change := difference(subtract(t, x, o)[0], long)
	low, high := bandEnergy(t, change, 0, LowHz), bandEnergy(t, change, LowHz+200, testRate/2)
	t.Logf("a shorter filter below %g Hz changes the energy by %.3g there and by %.3g above", LowHz, low, high)

	if low < 1e-3 || high > 1e-4*low {
		t.Errorf("the low filter changes %g below its edge and %g above", low, high)
	}
}

// TestBands: the bins from LowHz on have the filter of FilterSeconds and those below it
// that of LowFilterSeconds, and at a sample rate that ends below LowHz all are low.
func TestBands(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		rate, nfft int
		// edge is the first bin that is not low.
		edge int
	}{{16000, 512, 16}, {44100, 1024, 12}, {1100, 32, 15}, {1000, 32, 16}, {900, 32, 17}} {
		o := SubtractOptions{FrameSeconds: float64(tc.nfft) / float64(tc.rate), FilterSeconds: 0.2, LowFilterSeconds: 0.1}

		s, err := o.resolve(tc.rate, 1)
		if err != nil {
			t.Fatal(err)
		}

		low, bins := s.bands[0], tc.nfft/2+1
		if s.nfft != tc.nfft || low.from != 0 || low.to != tc.edge || s.bands[len(s.bands)-1].to != bins || len(s.bands) == 2 && s.bands[1].from != tc.edge {
			t.Errorf("%d Hz, frame of %d: bands %v of %d bins, want an edge at %d", tc.rate, s.nfft, s.bands, bins, tc.edge)
		}

		hop := float64(s.hop) / float64(tc.rate)
		if low.taps != int(math.Round(0.1/hop)) || len(s.bands) == 2 && s.bands[1].taps != int(math.Round(0.2/hop)) {
			t.Errorf("%d Hz: filters of %v frames of %g s, want 0.1 and 0.2 s", tc.rate, s.bands, hop)
		}

		if tc.edge == bins && len(s.bands) != 1 {
			t.Errorf("%d Hz: an empty band in %v", tc.rate, s.bands)
		}

		x := bursts(1, 3, [2]float64{0, 0.5})
		if _, err = Subtract([][]float64{x}, tc.rate, o); err != nil {
			t.Errorf("%d Hz: %v", tc.rate, err)
		}
	}
}

// bandEnergy returns the energy of x between two frequencies in Hz, in frames of 32 ms
// that overlap four times.
func bandEnergy(t *testing.T, x []float64, from, to float64) float64 {
	t.Helper()

	cfg, err := Options{FrameSeconds: 0.032}.resolve(testRate)
	if err != nil {
		t.Fatal(err)
	}

	total := 0.0

	for _, frame := range spectrogram(t, x, cfg) {
		for k, b := range frame {
			if f := float64(k) * testRate / float64(cfg.NFFT); f >= from && f <= to {
				total += real(b)*real(b) + imag(b)*imag(b)
			}
		}
	}

	return total
}

// TestSubtractShortRecordings covers what is shorter than a frame, than the delay and one
// coefficient, and than the filter, which is then cut.
func TestSubtractShortRecordings(t *testing.T) {
	t.Parallel()

	x := [][]float64{bursts(4, 8, [2]float64{0, 4}), bursts(4, 9, [2]float64{0, 4})}
	short := SubtractOptions{FrameSeconds: 256.0 / 48000, FilterSeconds: 0.2}
	cut := func(channels, n int) [][]float64 {
		out := make([][]float64, channels)
		for c := range out {
			out[c] = x[c][:n]
		}

		return out
	}

	for channels := 1; channels <= 2; channels++ {
		// One coefficient per channel needs 8 frames per channel after the delay of 3,
		// and a frame starts every 16 samples.
		enough := 16*(2+8*channels) + 1

		for _, n := range []int{1, 2, 63, 64, 65, enough - 1} {
			if y := subtract(t, cut(channels, n), short); !slices.Equal(y[0], x[0][:n]) {
				t.Errorf("%d channels: %d samples are changed", channels, n)
			}
		}

		for _, taps := range []int{1, 2, 7} {
			n := 16*(2+8*channels*taps) + 1
			y := subtract(t, cut(channels, n), short)
			level := levelDB(energy(y[0]), energy(x[0][:n]))
			t.Logf("%d channels, %d samples: %+.2f dB", channels, n, level)

			if slices.Equal(y[0], x[0][:n]) || math.Abs(level) > 4 {
				t.Errorf("%d channels, %d samples: a level of %+.2f dB", channels, n, level)
			}

			// The filter that the recording is long enough for, asked for.
			own := short
			own.FilterSeconds = float64(taps) * 0.001

			if !slices.Equal(subtract(t, cut(channels, n), own)[0], y[0]) {
				t.Errorf("%d channels, %d samples: the filter is not cut to %d coefficients", channels, n, taps)
			}
		}
	}

	for _, n := range []int{1, 100, 3000} {
		if y := subtract(t, cut(2, n), SubtractOptions{}); !slices.Equal(y[1], x[1][:n]) {
			t.Errorf("default: %d samples are changed", n)
		}
	}
}

// TestSubtractVanishingPower: almost silent noise next to a loud end, whose powers are
// subnormal or 0, is no error.
func TestSubtractVanishingPower(t *testing.T) {
	t.Parallel()

	for _, level := range []float64{1e-120, 1e-130, 1e-160, 2e-162, 5e-163, 1e-170, 1e-300} {
		x := bursts(1, 4, [2]float64{0, 1})
		for i := range x {
			x[i] *= 10 * level
			if i >= len(x)-10 {
				x[i] = 0.5
			}
		}

		for _, p := range []float64{0, 1} {
			o := quickOptions.shaped(p)
			o.Loading = minLoading

			for _, v := range subtract(t, [][]float64{x, make([]float64, len(x))}, o)[0] {
				if math.IsNaN(v) || math.Abs(v) > 1 {
					t.Fatalf("level %g: a sample of %g", level, v)
				}
			}
		}
	}
}

func TestSubtractEdgeCases(t *testing.T) {
	t.Parallel()

	for _, y := range subtract(t, [][]float64{make([]float64, 9000), make([]float64, 9000)}, quickOptions) {
		if energy(y) != 0 {
			t.Error("silence does not stay silence")
		}
	}

	x := testRecording(t, 2)
	before := [][]float64{slices.Clone(x[0]), slices.Clone(x[1])}
	want := subtract(t, x, quickOptions)

	if !slices.Equal(x[0], before[0]) || !slices.Equal(x[1], before[1]) {
		t.Error("the input was changed")
	}

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			got, err := Subtract(x, testRate, quickOptions)
			if err != nil || !slices.Equal(got[0], want[0]) || !slices.Equal(got[1], want[1]) {
				t.Errorf("equal input gives another output (%v)", err)
			}
		})
	}

	wg.Wait()

	for _, exponent := range []int{-900, -20, 20, 900} {
		scaled := [][]float64{slices.Clone(x[0]), slices.Clone(x[1])}
		for _, y := range scaled {
			for i := range y {
				y[i] = math.Ldexp(y[i], exponent)
			}
		}

		for c, y := range subtract(t, scaled, quickOptions) {
			for i, v := range y {
				if math.Ldexp(v, -exponent) != want[c][i] {
					t.Fatalf("scaled by 2^%d: sample %d of channel %d differs", exponent, i, c)
				}
			}
		}
	}

	// The defaults are in range at every usual sample rate.
	for _, rate := range []int{8000, 11025, 22050, 32000, 44100, 48000, 96000, 192000} {
		_, err := Subtract([][]float64{x[0][:4000], x[1][:4000]}, rate, SubtractOptions{})
		if err != nil {
			t.Errorf("%d Hz: %v", rate, err)
		}
	}
}

// TestSubtractManyChannels: the default filter is shortened where its equations would
// need more than 1 GiB, and one that is asked for is out of range.
func TestSubtractManyChannels(t *testing.T) {
	t.Parallel()

	for _, rate := range []int{8000, 48000, 192000} {
		for _, channels := range []int{1, 2, 3, 4, 8, 16} {
			s, err := SubtractOptions{}.resolve(rate, channels)
			if err != nil {
				t.Fatalf("%d Hz, %d channels: %v", rate, channels, err)
			}

			hop, whole := float64(s.hop)/float64(rate), 0.0

			for _, b := range s.bands {
				e := newNormals(b.to-b.from, channels*b.taps, channels)
				whole += float64(len(e.matrix) + len(e.right))
			}

			t.Logf("%d Hz, %d channels: a filter of %.2f s, %.0f MiB", rate, channels, float64(s.bands[1].taps)*hop, whole/(1<<16))

			if whole > maxValues || s.bands[0].taps < 1 {
				t.Errorf("%d Hz, %d channels: %g values, bands %v", rate, channels, whole, s.bands)
			}

			// It is not shorter than it has to be.
			longer := equationValues(channels, s.bins, float64(s.bands[1].taps+1))
			if s.bands[1].taps != int(math.Round(DefaultSubtractFilterSeconds/hop)) && longer <= maxValues {
				t.Errorf("%d Hz, %d channels: the filter of %d coefficients could be longer", rate, channels, s.bands[1].taps)
			}
		}
	}

	// Frames of 5 ms would take 750 coefficients for the default filter.
	s, err := SubtractOptions{FrameSeconds: 0.005}.resolve(48000, 1)
	if err != nil || s.bands[0].taps > maxTaps {
		t.Errorf("frames of 5 ms: %v, bands %v", err, s.bands)
	}

	// The bound counts the right-hand sides, which one coefficient per channel has as many
	// of as it has matrix entries.
	_, err = SubtractOptions{}.resolve(48000, 90)
	if err != nil {
		t.Errorf("90 channels: %v", err)
	}

	_, err = SubtractOptions{}.resolve(48000, 91)
	if !errors.Is(err, ErrOption) {
		t.Errorf("91 channels: %v", err)
	}

	// A length for the low bins leaves the others what remains.
	s, err = SubtractOptions{LowFilterSeconds: 2}.resolve(48000, 8)
	if err != nil || s.bands[0].taps != 47 || s.bands[1].taps != 14 {
		t.Errorf("8 channels with 2 s at low frequencies: %v, bands %v", err, s.bands)
	}

	_, err = SubtractOptions{FilterSeconds: 60}.resolve(48000, 1)
	if !errors.Is(err, ErrOption) {
		t.Errorf("a filter of 60 s: %v", err)
	}

	_, err = SubtractOptions{FilterSeconds: 2}.resolve(48000, 8)
	if !errors.Is(err, ErrOption) {
		t.Errorf("8 channels with a filter of 2 s: %v", err)
	}
}

func TestSubtractErrors(t *testing.T) {
	t.Parallel()

	x := [][]float64{{1, 2, 3}, {3, 2, 1}}
	number := func(v float64) *float64 { return &v }

	for name, tc := range map[string]struct {
		x    [][]float64
		rate int
		o    SubtractOptions
		want error
	}{
		"no channel":           {nil, testRate, SubtractOptions{}, ErrEmpty},
		"empty channels":       {[][]float64{{}, {}}, testRate, SubtractOptions{}, ErrEmpty},
		"different length":     {[][]float64{{1, 2}, {1}}, testRate, SubtractOptions{}, ErrChannels},
		"second channel empty": {[][]float64{{1, 2}, nil}, testRate, SubtractOptions{}, ErrChannels},
		"NaN":                  {[][]float64{{0, 1}, {0, math.NaN()}}, testRate, SubtractOptions{}, ErrNonFinite},
		"Inf":                  {[][]float64{{math.Inf(-1)}}, testRate, SubtractOptions{}, ErrNonFinite},
		"rate 0":               {x, 0, SubtractOptions{}, ErrSampleRate},
		"rate -1":              {x, -1, SubtractOptions{}, ErrSampleRate},
		"rate 40":              {x, 40, SubtractOptions{}, ErrOption},
		"amount 1.1":           {x, testRate, SubtractOptions{Amount: number(1.1)}, ErrOption},
		"amount NaN":           {x, testRate, SubtractOptions{Amount: number(math.NaN())}, ErrOption},
		"frame of a day":       {x, testRate, SubtractOptions{FrameSeconds: 86400}, ErrOption},
		"frame of NaN":         {x, testRate, SubtractOptions{FrameSeconds: math.NaN()}, ErrOption},
		"delay of 0.1 ms":      {x, testRate, SubtractOptions{DelaySeconds: 1e-4}, ErrOption},
		"delay of -1 s":        {x, testRate, SubtractOptions{DelaySeconds: -1}, ErrOption},
		"delay of NaN":         {x, testRate, SubtractOptions{DelaySeconds: math.NaN()}, ErrOption},
		"delay of infinity":    {x, testRate, SubtractOptions{DelaySeconds: math.Inf(1)}, ErrOption},
		"filter of 5 minutes":  {x, testRate, SubtractOptions{FilterSeconds: 300}, ErrOption},
		"filter of -1 s":       {x, testRate, SubtractOptions{FilterSeconds: -1}, ErrOption},
		"filter of NaN":        {x, testRate, SubtractOptions{FilterSeconds: math.NaN()}, ErrOption},
		"low filter of -1 s":   {x, testRate, SubtractOptions{LowFilterSeconds: -1}, ErrOption},
		"low filter of NaN":    {x, testRate, SubtractOptions{LowFilterSeconds: math.NaN()}, ErrOption},
		"shape -0.1":           {x, testRate, SubtractOptions{}.shaped(-0.1), ErrOption},
		"shape 2.1":            {x, testRate, SubtractOptions{}.shaped(2.1), ErrOption},
		"shape NaN":            {x, testRate, SubtractOptions{}.shaped(math.NaN()), ErrOption},
		"iterations -1":        {x, testRate, SubtractOptions{Iterations: -1}, ErrOption},
		"iterations 101":       {x, testRate, SubtractOptions{Iterations: 101}, ErrOption},
		"loading -1":           {x, testRate, SubtractOptions{Loading: -1}, ErrOption},
		"loading 1e-12":        {x, testRate, SubtractOptions{Loading: 1e-12}, ErrOption},
		"loading NaN":          {x, testRate, SubtractOptions{Loading: math.NaN()}, ErrOption},
		"4 GiB of equations":   {x, 48000, SubtractOptions{FrameSeconds: 0.043, FilterSeconds: 3}, ErrOption},
	} {
		_, err := Subtract(tc.x, tc.rate, tc.o)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

// BenchmarkSubtract measures one and two channels of noise at 48 kHz.
func BenchmarkSubtract(b *testing.B) {
	for name, seconds := range map[string]float64{"10s": 10, "3min": 180} {
		x := [][]float64{bursts(seconds*3, 1, [2]float64{0, seconds * 3}), bursts(seconds*3, 2, [2]float64{0, seconds * 3})}

		for channels := 1; channels <= 2; channels++ {
			b.Run(fmt.Sprintf("%s/%dch", name, channels), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					_, err := Subtract(x[:channels], 3*testRate, SubtractOptions{})
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
