package deconvolve

import (
	"errors"
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/conv"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const testRate = 16000

// drySound returns bursts of white noise of 0.05 to 0.3 s, each after a pause of
// 0.4 to 0.8 s.
func drySound(seconds float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))

	for at := testRate / 10; at < len(x); {
		end := at + int((0.05+0.25*rng.Float64())*testRate)
		for i := at; i < min(end, len(x)); i++ {
			x[i] = 0.1 * rng.NormFloat64()
		}

		at = end + int((0.4+0.4*rng.Float64())*testRate)
	}

	return x
}

// recording returns drySound in a synthetic room of 0.6 s and 0 dB with the
// given channels. Channel 1 has the level 0.5 and arrives delay samples after
// channel 0, or before it.
func recording(tb testing.TB, channels, delay int) (s []float64, y [][]float64) {
	tb.Helper()

	const early = 20

	h, err := synth.Synthesize(synth.Params{SampleRate: testRate, T60: []float64{0.6}, DRR: 0},
		synth.Options{Channels: channels, Seed: 5, Calibration: synth.NoCalibration})
	if err != nil {
		tb.Fatal(err)
	}

	s = drySound(8, 1)
	rng := rand.New(rand.NewSource(2)) //nolint:gosec // reproducible test signals

	for c, x := range h.Channels {
		r, err := conv.Convolve(s, x)
		if err != nil {
			tb.Fatal(err)
		}

		level, at := 1.0, early
		if c == 1 {
			level, at = 0.5, early+delay
		}

		z := make([]float64, len(s))
		for i := range z {
			z[i] = 1e-4 * rng.NormFloat64()
			if i >= at {
				z[i] += level * r[i-at]
			}
		}

		y = append(y, z)
	}

	return append(make([]float64, early), s...)[:len(s)], y
}

// siSDR returns the scale-invariant signal-to-distortion ratio of x in dB.
func siSDR(s, x []float64) float64 {
	dot := 0.0
	for i, v := range s {
		dot += v * x[i]
	}

	target := dot * dot / energy(s)

	return 10 * math.Log10(target/(energy(x)-target))
}

func split(t *testing.T, y [][]float64, o Options) *Result {
	t.Helper()

	res, err := Split(y, testRate, o)
	if err != nil {
		t.Fatal(err)
	}

	if len(res.Direct) != len(y[0]) || len(res.IR) != len(y) || len(res.PreDelay) != len(y) || res.SampleRate != testRate {
		t.Fatalf("%d samples of ŝ for %d, %d responses for %d channels", len(res.Direct), len(y[0]), len(res.IR), len(y))
	}

	return res
}

// checkNormalisation checks definition A: the direct path at PreDelay with the
// given level, zeros before it, a gap after it, and the DRR.
func checkNormalisation(t *testing.T, res *Result, c int, level float64) {
	t.Helper()

	h, pre := res.IR[c], res.PreDelay[c]
	if math.Abs(h[pre]-level) > 0.05*level || (c == 0 && h[pre] != 1) {
		t.Errorf("channel %d: the direct path is %g, want %g", c, h[pre], level)
	}

	if energy(h[:pre]) != 0 {
		t.Errorf("channel %d: samples before the direct path", c)
	}

	if drr := 10 * math.Log10(h[pre]*h[pre]/energy(h[pre+1:])); math.Abs(drr-res.DRR) > 1e-6 {
		t.Errorf("channel %d: DRR of %.3f dB, want %.3f dB", c, drr, res.DRR)
	}
}

func TestSplitMono(t *testing.T) {
	t.Parallel()

	s, y := recording(t, 1, 0)
	before := slices.Clone(y[0])
	res := split(t, y, Options{Seed: 3})

	if res.Room.Status != params.StatusOK {
		t.Fatalf("no room estimate: %v", res.Room.Status)
	}

	if !slices.Equal(before, y[0]) {
		t.Error("the recording was changed")
	}

	if res.PreDelay[0] != 0 || res.DRR != res.Room.EnergyRatio.Value {
		t.Errorf("pre-delay %d, DRR %g dB of %g dB", res.PreDelay[0], res.DRR, res.Room.EnergyRatio.Value)
	}

	checkNormalisation(t, res, 0, 1)

	gain := siSDR(s, res.Direct) - siSDR(s, y[0])
	z, err := conv.Convolve(res.Direct, res.IR[0])
	if err != nil {
		t.Fatal(err)
	}

	level := 10 * math.Log10(energy(z)/energy(y[0]))
	t.Logf("SI-SDR %+.2f dB; ŝ * ĥ stands %+.2f dB from y; DRR %.1f dB of 0", gain, level, res.DRR)

	// Measured: +0.97 dB.
	if !(gain > 0.6) {
		t.Errorf("the SI-SDR changes by %.2f dB, want more than 0.6", gain)
	}

	// Without the step that matches the level it is 1.90 dB.
	if math.Abs(level) > 0.01 {
		t.Errorf("ŝ * ĥ stands %.2f dB from y", level)
	}

	m, err := metrics.Measure(res.IR[0], 0, testRate, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	for _, b := range m.Bands[2:] {
		if math.Abs(b.T60-0.6) > 0.15 {
			t.Errorf("ĥ decays in %.2f s at %.0f Hz, want about 0.6 s", b.T60, b.CenterFreq)
		}
	}
}

func TestSplitStereo(t *testing.T) {
	t.Parallel()

	for _, delay := range []int{12, -12} {
		s, y := recording(t, 2, delay)
		res := split(t, y, Options{})

		if res.Room.Status != params.StatusOK {
			t.Fatalf("no room estimate: %v", res.Room.Status)
		}

		if want := []int{max(0, -delay), max(0, delay)}; !slices.Equal(res.PreDelay, want) {
			t.Errorf("pre-delays %v, want %v", res.PreDelay, want)
		}

		checkNormalisation(t, res, 0, 1)
		checkNormalisation(t, res, 1, 0.5)

		if len(res.IR[0]) != len(res.IR[1]) {
			t.Errorf("responses of %d and %d samples", len(res.IR[0]), len(res.IR[1]))
		}

		// Independent tails: no common part beyond the scatter 1/√n.
		a, b := res.IR[0][res.PreDelay[0]+1:], res.IR[1][res.PreDelay[1]+1:]
		dot := 0.0

		for i := range min(len(a), len(b)) {
			dot += a[i] * b[i]
		}

		if r := dot / math.Sqrt(energy(a)*energy(b)); math.Abs(r) > 0.1 {
			t.Errorf("the tails correlate by %.3f", r)
		}

		// ŝ is on the time axis of channel 0. Measured: +0.92 and +0.93 dB.
		if gain := siSDR(s, res.Direct) - siSDR(s, y[0]); !(gain > 0.6) {
			t.Errorf("the SI-SDR changes by %.2f dB, want more than 0.6", gain)
		}
	}
}

func TestSplitAmountAndSeed(t *testing.T) {
	t.Parallel()

	_, y := recording(t, 1, 0)
	res := split(t, y, Options{})

	again := func(o Options) *Result {
		r, err := SplitRoom(y, testRate, res.Room, o)
		if err != nil {
			t.Fatal(err)
		}

		return r
	}

	if r := again(Options{}); !slices.Equal(r.Direct, res.Direct) || !slices.Equal(r.IR[0], res.IR[0]) {
		t.Error("equal input gives another result, or SplitRoom another one than Split")
	}

	// The seed changes the response, and of ŝ only the level, slightly.
	r := again(Options{Seed: 1})
	if slices.Equal(r.IR[0], res.IR[0]) {
		t.Error("the seed does not change the response")
	}

	if d, same := 10*math.Log10(energy(r.Direct)/energy(res.Direct)), siSDR(res.Direct, r.Direct); math.Abs(d) > 0.5 || same < 100 {
		t.Errorf("another seed changes ŝ by %.2f dB, with an SI-SDR of %.0f dB", d, same)
	}

	// The level of ŝ falls with the amount, from that of the recording on.
	before := energy(y[0])

	for _, amount := range []float64{0.25, 0.5, 0.75, 1} {
		got := energy(again(Options{Dereverb: dereverb.Options{Amount: &amount}}).Direct)
		if !(got < 0.95*before) {
			t.Errorf("amount %g: energy %g after %g", amount, got, before)
		}

		before = got
	}

	zero := 0.0
	if r := again(Options{Dereverb: dereverb.Options{Amount: &zero}}); !slices.Equal(r.Direct, y[0]) || !slices.Equal(r.IR[0], res.IR[0]) {
		t.Error("amount 0 must return the recording and the same response")
	}
}

// TestSplitLevel: neither the level of the recording nor a DC offset changes
// what is done to the level of ŝ, whatever the seed.
func TestSplitLevel(t *testing.T) {
	t.Parallel()

	room := estimate(testRate, 0.6, 0, 0.005)
	room.T60 = append(room.T60, room.T60[0])
	_, y := recording(t, 2, 0)

	run := func(gain int, offset float64, seed int64) (float64, float64) {
		z := make([][]float64, 2)

		for c, x := range y {
			for _, v := range x {
				z[c] = append(z[c], math.Ldexp(v+offset, gain))
			}
		}

		res, err := SplitRoom(z, testRate, room, Options{Seed: seed})
		if err != nil {
			t.Fatal(err)
		}

		// Without the mean, over the scale of the recording.
		return energy(centre(res.Direct, gain)), res.IR[1][res.PreDelay[1]]
	}

	want, level := run(0, 0, 0)

	for _, tc := range []struct {
		gain   int
		offset float64
		seed   int64
	}{{600, 0, 0}, {-600, 0, 0}, {0, 0.2, 0}, {0, 0.2, 1}, {0, 0.2, 2}, {0, 0, 2}} {
		got, l := run(tc.gain, tc.offset, tc.seed)
		if d := 10 * math.Log10(got/want); math.Abs(d) > 0.3 {
			t.Errorf("%+v: ŝ stands %+.2f dB from that of the plain recording", tc, d)
		}

		if math.Abs(l/level-1) > 1e-6 {
			t.Errorf("%+v: channel 1 has the level %g, want %g", tc, l, level)
		}
	}
}

// TestSplitWithoutRoom: a dry sound and silence have no room estimate.
func TestSplitWithoutRoom(t *testing.T) {
	t.Parallel()

	dry := drySound(6, 4)

	for name, y := range map[string][][]float64{
		"dry":     {dry},
		"stereo":  {dry, dry},
		"silence": {make([]float64, 2*testRate)},
	} {
		res := split(t, y, Options{})

		if res.Room.Status == params.StatusOK || res.Room.Status == params.StatusNone {
			t.Errorf("%s: status %v", name, res.Room.Status)
		}

		if !slices.Equal(res.Direct, y[0]) || &res.Direct[0] == &y[0][0] || !math.IsInf(res.DRR, 1) {
			t.Errorf("%s: ŝ is not a copy of the recording, or the DRR %g dB is not +Inf", name, res.DRR)
		}

		for c := range y {
			if !slices.Equal(res.IR[c], []float64{1}) || res.PreDelay[c] != 0 {
				t.Errorf("%s: channel %d is no unit impulse", name, c)
			}
		}
	}
}

// TestSplitDry checks the option for a recording that the caller knows to be dry:
// with a room estimate or without one, Split and SplitRoom return what a
// recording without an estimate gives, and Result.Room stays what was found.
func TestSplitDry(t *testing.T) {
	t.Parallel()

	for _, channels := range []int{1, 2} {
		// Channel 1 is the earlier one, which moves the direct path of channel 0
		// unless the room is set aside.
		_, y := recording(t, channels, -12)
		wet := split(t, y, Options{Seed: 3})

		if wet.Room.Status != params.StatusOK || slices.Equal(wet.Direct, y[0]) {
			t.Fatalf("%d channels: %v, and Direct must differ from channel 0 without the option", channels, wet.Room.Status)
		}

		amount := 0.5
		whole := split(t, y, Options{Dry: true})

		again, err := SplitRoom(y, testRate, wet.Room, Options{Dry: true, Seed: 3, Dereverb: dereverb.Options{Amount: &amount}})
		if err != nil {
			t.Fatal(err)
		}

		for name, res := range map[string]*Result{"Split": whole, "SplitRoom": again} {
			if !slices.Equal(res.Direct, y[0]) || &res.Direct[0] == &y[0][0] || !math.IsInf(res.DRR, 1) {
				t.Errorf("%s, %d channels: Direct is not a copy of channel 0, or the DRR %g dB is not +Inf", name, channels, res.DRR)
			}

			for c := range y {
				if !slices.Equal(res.IR[c], []float64{1}) || res.PreDelay[c] != 0 {
					t.Errorf("%s, %d channels: channel %d has a tail or a delay", name, channels, c)
				}
			}

			if res.Room.Status != params.StatusOK || res.Room.DRR != wet.Room.DRR || res.Room.EnergyRatio != wet.Room.EnergyRatio {
				t.Errorf("%s, %d channels: Room is %v with a DRR of %+v, want the estimate %+v", name, channels, res.Room.Status, res.Room.DRR, wet.Room.DRR)
			}
		}

		if again.Room != wet.Room {
			t.Error("SplitRoom must hand the estimate back that it was given")
		}

		// The zero value changes nothing.
		plain, err := SplitRoom(y, testRate, wet.Room, Options{Seed: 3, Dry: false})
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(plain.Direct, wet.Direct) || !slices.Equal(plain.IR[channels-1], wet.IR[channels-1]) || plain.DRR != wet.DRR {
			t.Errorf("%d channels: Dry: false changes the result", channels)
		}
	}

	// The checks of the input and of the options stay.
	two := 2.0
	x := drySound(1, 1)

	_, err := SplitRoom([][]float64{x}, testRate, estimate(testRate, 0.5, 0, 0.005), Options{Dry: true, Dereverb: dereverb.Options{Amount: &two}})
	if !errors.Is(err, dereverb.ErrOption) {
		t.Errorf("an amount of 2: %v, want %v", err, dereverb.ErrOption)
	}

	_, err = SplitRoom([][]float64{x}, testRate, nil, Options{Dry: true})
	if !errors.Is(err, ErrRoom) {
		t.Errorf("no estimate: %v, want %v", err, ErrRoom)
	}
}

// TestSplitPeak: a low ratio with a short decay asks for reflections above the
// direct path, and the ratio is raised until none is.
func TestSplitPeak(t *testing.T) {
	t.Parallel()

	room := estimate(testRate, 0.15, -20, 0.005)
	y := [][]float64{drySound(1, 1)}

	res, err := SplitRoom(y, testRate, room, Options{})
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("DRR %g dB for %g dB", res.DRR, room.EnergyRatio.Value)

	if !(res.DRR > -20 && res.DRR < 0) {
		t.Errorf("DRR of %g dB", res.DRR)
	}

	checkNormalisation(t, res, 0, 1)
}

// estimate returns a room estimate of one channel with a flat T60.
func estimate(rate int, t60, ratio, gap float64) *params.RoomEstimate {
	f := &params.FusedT60{SampleRate: rate}
	for range synth.Bands(rate) {
		f.Bands = append(f.Bands, params.FusedBand{T60: t60, Confidence: 1})
	}

	return &params.RoomEstimate{
		SampleRate:   rate,
		Status:       params.StatusOK,
		T60:          []*params.FusedT60{f},
		EnergyRatio:  params.Interval{Value: ratio, Low: ratio - 5, High: ratio + 5},
		Gap:          params.Interval{Value: gap, Low: 0.001, High: 0.016},
		ChannelDelay: params.Interval{Value: math.NaN(), Low: math.NaN(), High: math.NaN()},
	}
}

// TestSplitGap: the response is silent for the estimated gap, or for the
// shortest one that synth takes, at any sample rate.
func TestSplitGap(t *testing.T) {
	t.Parallel()

	for _, rate := range []int{8000, 11025, 16000, 22050, 44100, 48000, 96000} {
		for _, gap := range []float64{0.001, 0.0025, 0.012} {
			res, err := SplitRoom([][]float64{drySound(1, 1)}, rate, estimate(rate, 0.5, 5, gap), Options{})
			if err != nil {
				t.Fatalf("%d Hz, gap %g s: %v", rate, gap, err)
			}

			first := 1
			for res.IR[0][first] == 0 {
				first++
			}

			least := max(int(math.Round(gap*float64(rate))), int(math.Round(mir.DefaultDRRWindowMs*1e-3*float64(rate)))+1)
			if first < least {
				t.Errorf("%d Hz, gap %g s: first reflection at sample %d, want %d or later", rate, gap, first, least)
			}
		}
	}
}

func TestSplitErrors(t *testing.T) {
	t.Parallel()

	x := drySound(1, 1)
	bad := slices.Clone(x)
	bad[7] = math.NaN()
	two := 2.0
	room := estimate(testRate, 0.5, 0, 0.005)
	pair := estimate(testRate, 0.5, 0, 0.005)
	pair.T60 = append(pair.T60, pair.T60[0])

	for name, tc := range map[string]struct {
		y    [][]float64
		rate int
		o    Options
		want error
	}{
		"no channel":     {nil, testRate, Options{}, params.ErrChannels},
		"three channels": {[][]float64{x, x, x}, testRate, Options{}, params.ErrChannels},
		"unequal":        {[][]float64{x, x[1:]}, testRate, Options{}, params.ErrChannels},
		"empty":          {[][]float64{{}}, testRate, Options{}, params.ErrEmpty},
		"NaN":            {[][]float64{x, bad}, testRate, Options{}, params.ErrNonFinite},
		"rate":           {[][]float64{x}, 0, Options{}, params.ErrSampleRate},
		"short":          {[][]float64{x[:100]}, testRate, Options{}, params.ErrTooShort},
		"amount":         {[][]float64{x}, testRate, Options{Dereverb: dereverb.Options{Amount: &two}}, dereverb.ErrOption},
	} {
		_, err := Split(tc.y, tc.rate, tc.o)
		if !errors.Is(err, tc.want) {
			t.Errorf("Split, %s: %v, want %v", name, err, tc.want)
		}
	}

	for name, tc := range map[string]struct {
		y    [][]float64
		room *params.RoomEstimate
		want error
	}{
		"nil room":         {[][]float64{x}, nil, ErrRoom},
		"another rate":     {[][]float64{x}, estimate(48000, 0.5, 0, 0.005), ErrRoom},
		"channels":         {[][]float64{x, x}, room, ErrRoom},
		"NaN":              {[][]float64{x, bad}, pair, params.ErrNonFinite},
		"NaN in 0":         {[][]float64{bad, x}, pair, dereverb.ErrNonFinite},
		"silent channel":   {[][]float64{make([]float64, len(x)), x}, pair, ErrSilentReference},
		"constant channel": {[][]float64{slices.Repeat([]float64{0.1}, len(x)), x}, pair, ErrSilentReference},
		"both silent":      {[][]float64{make([]float64, len(x)), make([]float64, len(x))}, pair, ErrSilentReference},
		"empty":            {[][]float64{{}}, room, dereverb.ErrEmpty},
	} {
		_, err := SplitRoom(tc.y, testRate, tc.room, Options{})
		if !errors.Is(err, tc.want) {
			t.Errorf("SplitRoom, %s: %v, want %v", name, err, tc.want)
		}
	}
}
