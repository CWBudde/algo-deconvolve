package deconvolve

import (
	"errors"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/wpe"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

// stereoEstimate returns a recording of two channels as recording does, with its
// source and its room estimate.
func stereoEstimate(t *testing.T, delay int) (s []float64, y [][]float64, room *params.RoomEstimate) {
	t.Helper()

	s, y = recording(t, 2, delay)

	room, err := params.EstimateRoom(y, testRate, params.T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	if room.Status != params.StatusOK {
		t.Fatalf("no room estimate: %v", room.Status)
	}

	return s, y, room
}

func splitRoom(t *testing.T, y [][]float64, room *params.RoomEstimate, o Options) *Result {
	t.Helper()

	res, err := SplitRoom(y, testRate, room, o)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

// stages returns ŝ without the step that matches its level: wpe.Subtract with the amount
// subtract, then dereverb.Suppress with the amount suppress and the room as estimated.
func stages(t *testing.T, y [][]float64, room *params.RoomEstimate, o wpe.SubtractOptions, subtract, suppress float64) []float64 {
	t.Helper()

	o.Amount = &subtract

	out, err := wpe.Subtract(y, testRate, o)
	if err != nil {
		t.Fatal(err)
	}

	parameters, ok := dereverb.FromEstimate(room)
	if !ok {
		t.Fatal("no room")
	}

	x, err := dereverb.Suppress(out[0], parameters, dereverb.Options{Amount: &suppress})
	if err != nil {
		t.Fatal(err)
	}

	return x
}

// levelOf returns the gain that SplitRoom has to give x, the output of stages, so that its
// convolution with the response of channel 0 in res has the energy of y, as far as that
// lowers it: by the share amount in dB.
func levelOf(t *testing.T, y, x []float64, res *Result, amount float64) float64 {
	t.Helper()

	z, err := conv.Convolve(centre(x, 0), res.IR[0][res.PreDelay[0]:])
	if err != nil {
		t.Fatal(err)
	}

	return math.Pow(min(1, energy(centre(y, 0))/energy(z)), amount/2)
}

// sameRoom checks that everything but Direct is the same in both results, to the bit.
func sameRoom(t *testing.T, name string, got, want *Result) {
	t.Helper()

	if !reflect.DeepEqual(got.IR, want.IR) || !slices.Equal(got.PreDelay, want.PreDelay) || got.DRR != want.DRR || got.SampleRate != want.SampleRate {
		t.Errorf("%s: the option changes the impulse response, its pre-delay or its DRR", name)
	}
}

// TestSplitSubtract: with the option Direct is that of wpe.Subtract on both channels and
// then dereverb.Suppress with the room as it was estimated, lowered to the level of the
// recording, and nothing else changes, whichever channel is the earlier one.
func TestSplitSubtract(t *testing.T) {
	t.Parallel()

	for _, delay := range []int{12, -12} {
		s, y, room := stereoEstimate(t, delay)
		before := [][]float64{slices.Clone(y[0]), slices.Clone(y[1])}
		plain := splitRoom(t, y, room, Options{Seed: 3})

		// Measured: 1.11 and 1.13 dB more than without the option, and 0.27 and 0.28 dB
		// with the long frame.
		for name, more := range map[string]float64{"defaults": 0.7, "long frame": 0.15} {
			o := wpe.SubtractOptions{}
			if name == "long frame" {
				o.FrameSeconds = 2 * wpe.DefaultSubtractFrameSeconds
			}

			given := o
			res := splitRoom(t, y, room, Options{Seed: 3, Subtract: &given})

			if given != o || !reflect.DeepEqual(y, before) {
				t.Errorf("%s: the options of the caller or the recording were changed", name)
			}

			sameRoom(t, name, res, plain)

			if res.Room != room || plain.PreDelay[0] != max(0, -delay) {
				t.Errorf("%s: another room, or a pre-delay of %d for a delay of %d", name, plain.PreDelay[0], delay)
			}

			want := stages(t, y, room, o, 1, 1)
			gain := levelOf(t, y[0], want, res, 1)

			for i, v := range want {
				if math.Abs(res.Direct[i]-gain*v) > 1e-12 {
					t.Fatalf("%s: sample %d is %g, want %g of %g", name, i, res.Direct[i], gain, v)
				}
			}

			// The long frame leaves so much that the level has to be matched: by −0.19 and
			// −0.16 dB.
			if name == "long frame" && !(gain < 0.99) {
				t.Errorf("%s: a gain of %g, which shows nothing about the level", name, gain)
			}

			input, with, without := siSDR(s, y[0]), siSDR(s, res.Direct), siSDR(s, plain.Direct)
			t.Logf("delay %+d, %s: SI-SDR %+.2f dB with the option, %+.2f dB without; level step %.2f dB", delay, name, with-input, without-input, 20*math.Log10(gain))

			if !(with > without+more) {
				t.Errorf("%s: %.2f dB with the option and %.2f dB without", name, with, without)
			}
		}
	}
}

// TestSplitSubtractNoEffect: with one channel, without a room estimate and with Dry the
// result is that without the option, to the bit, from Split as from SplitRoom.
func TestSplitSubtractNoEffect(t *testing.T) {
	t.Parallel()

	_, mono := recording(t, 1, 0)
	_, stereo := recording(t, 2, -12)
	dry := drySound(6, 4)

	for name, tc := range map[string]struct {
		y      [][]float64
		o      Options
		status bool // whether there is a room estimate
	}{
		"one channel":          {mono, Options{Seed: 3}, true},
		"no estimate":          {[][]float64{dry, dry}, Options{}, false},
		"silence":              {[][]float64{make([]float64, 2*testRate), make([]float64, 2*testRate)}, Options{}, false},
		"dry, two channels":    {stereo, Options{Dry: true}, true},
		"dry, one channel":     {mono, Options{Dry: true}, true},
		"amount 0 of Subtract": {stereo, Options{Subtract: &wpe.SubtractOptions{Amount: new(float64)}}, true},
	} {
		with, without := tc.o, tc.o
		without.Subtract = nil

		if with.Subtract == nil {
			with.Subtract = &wpe.SubtractOptions{}
		}

		want, got := split(t, tc.y, without), split(t, tc.y, with)
		again := splitRoom(t, tc.y, want.Room, with)

		if (want.Room.Status == params.StatusOK) != tc.status {
			t.Errorf("%s: status %v", name, want.Room.Status)
		}

		for _, res := range []*Result{got, again} {
			sameRoom(t, name, res, want)

			if !slices.Equal(res.Direct, want.Direct) || res.Room.Status != want.Room.Status {
				t.Errorf("%s: the option changes the result", name)
			}

			if &res.Direct[0] == &tc.y[0][0] {
				t.Errorf("%s: Direct is the recording and not a copy", name)
			}
		}
	}
}

// TestSplitSubtractAmount: Dereverb.Amount scales both stages and the step of the level,
// Subtract.Amount only the first stage.
func TestSplitSubtractAmount(t *testing.T) {
	t.Parallel()

	_, y, room := stereoEstimate(t, 12)
	zero, half, one := 0.0, 0.5, 1.0
	run := func(whole, subtract *float64) *Result {
		return splitRoom(t, y, room, Options{Dereverb: dereverb.Options{Amount: whole}, Subtract: &wpe.SubtractOptions{Amount: subtract}})
	}

	if res := run(&zero, nil); !slices.Equal(res.Direct, y[0]) || &res.Direct[0] == &y[0][0] {
		t.Error("at amount 0 Direct is not a copy of channel 0")
	}

	if !slices.Equal(run(nil, nil).Direct, run(&one, &one).Direct) {
		t.Error("nil is not an amount of 1")
	}

	for name, tc := range map[string]struct {
		whole, subtract *float64
		first, second   float64
	}{
		"half of all":          {&half, nil, 0.5, 0.5},
		"half of Subtract":     {nil, &half, 0.5, 1},
		"half of all, of half": {&half, &half, 0.25, 0.5},
	} {
		want := stages(t, y, room, wpe.SubtractOptions{}, tc.first, tc.second)
		res := run(tc.whole, tc.subtract)
		gain := levelOf(t, y[0], want, res, tc.second)
		t.Logf("%s: level step %.2f dB", name, 20*math.Log10(gain))

		for i, v := range want {
			if math.Abs(res.Direct[i]-gain*v) > 1e-12 {
				t.Fatalf("%s: sample %d is %g, want %g of %g", name, i, res.Direct[i], gain, v)
			}
		}
	}

	if half != 0.5 {
		t.Errorf("the amount of the caller is %g now", half)
	}
}

// TestSplitSubtractLevel: the option keeps what Split promises: a recording scaled by a
// power of two gives Direct scaled by it, equal input gives equal output, and calls may
// run at once.
func TestSplitSubtractLevel(t *testing.T) {
	t.Parallel()

	_, y, room := stereoEstimate(t, -12)
	opts := Options{Subtract: &wpe.SubtractOptions{}}
	want := splitRoom(t, y, room, opts)

	var wg sync.WaitGroup

	for _, gain := range []int{0, 0, 9, -9, 300, -300} {
		wg.Go(func() {
			z := make([][]float64, len(y))

			for c, x := range y {
				for _, v := range x {
					z[c] = append(z[c], math.Ldexp(v, gain))
				}
			}

			res, err := SplitRoom(z, testRate, room, opts)
			if err != nil {
				t.Error(err)

				return
			}

			for i, v := range want.Direct {
				if res.Direct[i] != math.Ldexp(v, gain) {
					t.Errorf("gain 2^%d: sample %d is %g, want %g", gain, i, res.Direct[i], math.Ldexp(v, gain))

					return
				}
			}

			sameRoom(t, "scaled", res, want)
		})
	}

	wg.Wait()
}

// TestSplitSubtractErrors: an option out of range is an error also where the option has
// no effect, and the errors for the recording are those without the option.
func TestSplitSubtractErrors(t *testing.T) {
	t.Parallel()

	x := drySound(1, 1)
	bad := slices.Clone(x)
	bad[7] = math.Inf(1)
	one, two, three, minus := estimate(testRate, 0.5, 0, 0.005), 2.0, 3.0, -1.0
	pair, none := estimate(testRate, 0.5, 0, 0.005), estimate(testRate, 0.5, 0, 0.005)
	pair.T60 = append(pair.T60, pair.T60[0])
	none.T60, none.Status = pair.T60, params.StatusNoDecay
	zero := 0.0

	for name, o := range map[string]wpe.SubtractOptions{
		"amount":     {Amount: &two},
		"shape":      {Shape: &three},
		"loading":    {Loading: -1},
		"iterations": {Iterations: -1},
		"frame":      {FrameSeconds: 1e6},
		"filter":     {FilterSeconds: math.NaN()},
		"1 GiB":      {FilterSeconds: 20, FrameSeconds: 0.1, DelaySeconds: 0.1},
	} {
		for where, tc := range map[string]struct {
			y    [][]float64
			room *params.RoomEstimate
			o    Options
		}{
			"two channels": {[][]float64{x, x}, pair, Options{}},
			"one channel":  {[][]float64{x}, one, Options{}},
			"no estimate":  {[][]float64{x, x}, none, Options{}},
			"dry":          {[][]float64{x, x}, pair, Options{Dry: true}},
			"amount 0":     {[][]float64{x, x}, pair, Options{Dereverb: dereverb.Options{Amount: &zero}}},
		} {
			tc.o.Subtract = &o

			_, err := SplitRoom(tc.y, testRate, tc.room, tc.o)
			if !errors.Is(err, wpe.ErrOption) {
				t.Errorf("%s, %s: %v, want %v", name, where, err, wpe.ErrOption)
			}
		}
	}

	for name, tc := range map[string]struct {
		y    [][]float64
		room *params.RoomEstimate
		o    dereverb.Options
		want error
	}{
		"Inf in 1":        {[][]float64{x, bad}, pair, dereverb.Options{}, params.ErrNonFinite},
		"Inf in 0":        {[][]float64{bad, x}, pair, dereverb.Options{}, dereverb.ErrNonFinite},
		"empty":           {[][]float64{{}, {}}, pair, dereverb.Options{}, dereverb.ErrEmpty},
		"unequal":         {[][]float64{x, x[1:]}, pair, dereverb.Options{}, params.ErrChannels},
		"no room":         {[][]float64{x, x}, nil, dereverb.Options{}, ErrRoom},
		"silent channel":  {[][]float64{make([]float64, len(x)), x}, pair, dereverb.Options{}, ErrSilentReference},
		"dereverb amount": {[][]float64{x, x}, pair, dereverb.Options{Amount: &minus}, dereverb.ErrOption},
	} {
		for _, subtract := range []*wpe.SubtractOptions{nil, {}} {
			_, err := SplitRoom(tc.y, testRate, tc.room, Options{Dereverb: tc.o, Subtract: subtract})
			if !errors.Is(err, tc.want) {
				t.Errorf("%s, option %t: %v, want %v", name, subtract != nil, err, tc.want)
			}
		}
	}
}

// TestSplitSubtractRate: the default frame is out of range above 384 kHz, as Options.Subtract
// says, and a shorter one is not.
func TestSplitSubtractRate(t *testing.T) {
	t.Parallel()

	x := drySound(2, 1)

	for _, tc := range []struct {
		rate  int
		frame float64
		want  error
	}{{384000, 0, nil}, {400000, 0, wpe.ErrOption}, {400000, 0.08, nil}} {
		room := estimate(tc.rate, 0.5, 0, 0.005)
		room.T60 = append(room.T60, room.T60[0])

		_, err := SplitRoom([][]float64{x, x}, tc.rate, room, Options{Subtract: &wpe.SubtractOptions{FrameSeconds: tc.frame}})
		if !errors.Is(err, tc.want) {
			t.Errorf("%d Hz, frame %g s: %v, want %v", tc.rate, tc.frame, err, tc.want)
		}
	}
}

// TestSplitSubtractShort: recordings down to one sample, where the filter of wpe.Subtract
// has no coefficient, and noise that is equal in both channels.
func TestSplitSubtractShort(t *testing.T) {
	t.Parallel()

	room := estimate(testRate, 0.5, 0, 0.005)
	room.T60 = append(room.T60, room.T60[0])
	rng := rand.New(rand.NewSource(8)) //nolint:gosec // reproducible test signals

	for _, n := range []int{1, 2, 100, 2048, 5000, 20000} {
		x := make([]float64, n)
		for i := range x {
			x[i] = rng.NormFloat64()
		}

		if n == 1 {
			x[0] = 0.5
		}

		res, err := SplitRoom([][]float64{x, x}, testRate, room, Options{Subtract: &wpe.SubtractOptions{}})
		if n == 1 {
			// A single sample has no energy beside its mean, with the option or without.
			if !errors.Is(err, ErrSilentReference) {
				t.Errorf("one sample: %v", err)
			}

			continue
		}

		if err != nil {
			t.Fatalf("%d samples: %v", n, err)
		}

		if len(res.Direct) != n || slices.ContainsFunc(res.Direct, func(v float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) }) {
			t.Errorf("%d samples: %d of Direct, or not finite", n, len(res.Direct))
		}
	}
}
