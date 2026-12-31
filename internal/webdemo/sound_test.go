package webdemo

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

func listen(t *testing.T, rec Recording, res *deconvolve.Result) *Sound {
	t.Helper()

	s, err := Listen(rec, res)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// sum returns x * h by the sum that defines it.
func sum(x, h []float64) []float64 {
	out := make([]float64, len(x)+len(h)-1)
	for i, v := range x {
		for k, w := range h {
			out[i+k] += v * w
		}
	}

	return out
}

// farthest returns the largest distance of two signals of equal length, sample by
// sample.
func farthest(t *testing.T, a, b []float64) float64 {
	t.Helper()

	if len(a) != len(b) {
		t.Fatalf("%d samples for %d", len(a), len(b))
	}

	d := 0.0
	for i := range a {
		d = max(d, math.Abs(a[i]-b[i]))
	}

	return d
}

func peakOf(signals ...[]float64) float64 {
	peak := 0.0
	for _, x := range signals {
		for _, v := range x {
			peak = max(peak, math.Abs(v))
		}
	}

	return peak
}

func level(x []float64) float64 {
	e := 0.0
	for _, v := range x {
		e += v * v
	}

	return 10 * math.Log10(e)
}

// TestConvolve compares convolve with the sum that defines a convolution, at lengths
// around the block of 8192 samples.
//
// Measured: at most 1.3e-15 off.
func TestConvolve(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ x, h, skip int }{
		{1, 1, 0},
		{1, 5, 0},
		{5, 1, 0},
		{3, 20, 9},
		{8192, 2, 0},
		{8191, 2, 1},
		{8193, 40, 40},
		{700, 8192, 0},
		{700, 8193, 7},
		{300, 30001, 41},
	} {
		x, err := noise(int64(tc.x), 1, tc.x)
		if err != nil {
			t.Fatal(err)
		}

		h, err := noise(int64(tc.h)+1, 1, tc.h)
		if err != nil {
			t.Fatal(err)
		}

		beforeX, beforeH := slices.Clone(x), slices.Clone(h)

		got, err := convolve(x, h, tc.skip)
		if err != nil {
			t.Fatal(err)
		}

		if d := farthest(t, got, sum(x, h)[tc.skip:]); !(d <= 1e-12) {
			t.Errorf("%+v: a sample is off by %g", tc, d)
		}

		if !sameBits(x, beforeX) || !sameBits(h, beforeH) {
			t.Errorf("%+v: an argument was changed", tc)
		}
	}
}

// TestListen compares what the page plays with the split: the direct sound in the room
// with the convolution of dsp/conv, and what was removed with the difference.
func TestListen(t *testing.T) {
	t.Parallel()

	// The delays of 9 samples are 0.4 ms, within the 1.7 ms that are searched.
	for name, tc := range map[string]struct {
		rec  Recording
		skip int
	}{
		"one channel":     {example(t, 1), 0},
		"two channels":    {example(t, 2), 0},
		"channel 1 later": {later(example(t, 2), 9), 0},
		"channel 0 later": {later(example(t, 2), -9), 9},
	} {
		res := split(t, tc.rec).Split
		s := listen(t, tc.rec, res)

		if len(s.InRoom) != len(tc.rec.Channels) || s.Gain != 1 {
			t.Fatalf("%s: %d channels, gain %g", name, len(s.InRoom), s.Gain)
		}

		for c, x := range s.InRoom {
			want, err := conv.Convolve(res.Direct, res.IR[c])
			if err != nil {
				t.Fatal(err)
			}

			// The whole tail is there, and holds something beyond the recording.
			if d := farthest(t, x, want[tc.skip:]); !(d <= 1e-12) {
				t.Errorf("%s: a sample of channel %d is off by %g", name, c, d)
			}

			n := len(tc.rec.Channels[c])
			if peakOf(x[n:]) == 0 {
				t.Errorf("%s: channel %d has no tail", name, c)
			}

			// On the time axis of its channel of the recording: the two are most alike
			// without a delay.
			if lag := bestLag(tc.rec.Channels[c], x[:n], 20); lag != 0 {
				t.Errorf("%s: channel %d is %d samples late", name, c, lag)
			}
		}

		if len(s.Removed) != len(res.Direct) {
			t.Fatalf("%s: %d samples were removed", name, len(s.Removed))
		}

		for i, v := range s.Removed {
			if v != tc.rec.Channels[0][i]-res.Direct[i] {
				t.Fatalf("%s: sample %d of what was removed is %g", name, i, v)
			}
		}

		// Measured for two channels: -9.8 dB.
		t.Logf("%s: removed %.1f dB", name, level(s.Removed)-level(tc.rec.Channels[0]))
	}
}

// bestLag returns the delay of b against a, up to reach samples, at which the two
// correlate most.
func bestLag(a, b []float64, reach int) int {
	best, at := math.Inf(-1), 0

	for lag := -reach; lag <= reach; lag++ {
		r := 0.0
		for i := reach; i < len(a)-reach; i++ {
			r += a[i] * b[i+lag]
		}

		if r > best {
			best, at = r, lag
		}
	}

	return at
}

func TestListenWithoutRoom(t *testing.T) {
	t.Parallel()

	rec := example(t, 2)

	loud := Recording{exampleRate, [][]float64{{0.5, 0}, {0, -4}}}
	for name, tc := range map[string]struct {
		rec  Recording
		gain float64
	}{"below full scale": {rec, 1}, "above it in channel 1": {loud, 0.25}} {
		s := listen(t, tc.rec, dry(tc.rec))
		if s.InRoom != nil || s.Removed != nil || s.Gain != tc.gain {
			t.Errorf("%s: %d channels in a room, %d samples removed, gain %g",
				name, len(s.InRoom), len(s.Removed), s.Gain)
		}
	}
}

// TestCommonGain shows that one gain holds for all signals and channels, whichever of
// them is the loudest.
func TestCommonGain(t *testing.T) {
	t.Parallel()

	rec := example(t, 2)
	res := split(t, rec).Split
	quiet := listen(t, rec, res)

	// The largest sample of each signal, one of which decides.
	loudest := peakOf(append(append([][]float64{res.Direct, quiet.Removed}, rec.Channels...), quiet.InRoom...)...)
	t.Logf("peaks: recording %.3f and %.3f, direct %.3f, in the room %.3f and %.3f, removed %.3f",
		peakOf(rec.Channels[0]), peakOf(rec.Channels[1]), peakOf(res.Direct),
		peakOf(quiet.InRoom[0]), peakOf(quiet.InRoom[1]), peakOf(quiet.Removed))

	for _, peak := range []float64{0.999, 1.001, 1.4, 3, 1e6} {
		k := peak / loudest
		scaled := Recording{rec.SampleRate, nil}

		for _, x := range rec.Channels {
			scaled.Channels = append(scaled.Channels, times(x, k))
		}

		louder := *res
		louder.Direct = times(res.Direct, k)

		s := listen(t, scaled, &louder)
		if peak < 1 && s.Gain != 1 {
			t.Errorf("a peak of %g gives the gain %g", peak, s.Gain)
		}

		if peak > 1 && !(math.Abs(s.Gain*peak-1) < 1e-6) {
			t.Errorf("a peak of %g gives the gain %g", peak, s.Gain)
		}

		// The signals themselves are not scaled.
		if d := farthest(t, s.InRoom[1], times(quiet.InRoom[1], k)); !(d <= 1e-9*peak) {
			t.Errorf("a peak of %g: a signal is off by %g", peak, d)
		}
	}

	// Each signal by itself decides, in either channel.
	for name, tc := range map[string]struct {
		y      [][]float64
		direct []float64
		ir     [][]float64
	}{
		"recording, channel 1": {[][]float64{{0, 4}, {0, 1}}, []float64{0, 2}, [][]float64{{1, 0}, {1, 0}}},
		"recording, channel 2": {[][]float64{{0, 1}, {0, -4}}, []float64{0, 1}, [][]float64{{1, 0}, {1, 0}}},
		"direct":               {[][]float64{{0, 1}, {0, 1}}, []float64{0, 4}, [][]float64{{0.1, 0}, {0.1, 0}}},
		"in the room, 1":       {[][]float64{{1, 1}, {1, 1}}, []float64{1, 1}, [][]float64{{1, 3}, {1, 0}}},
		"in the room, 2":       {[][]float64{{1, 1}, {1, 1}}, []float64{1, 1}, [][]float64{{1, 0}, {1, 3}}},
		"removed":              {[][]float64{{0, -2}, {0, 1}}, []float64{0, 2}, [][]float64{{1, 0}, {1, 0}}},
	} {
		s := listen(t, Recording{8000, tc.y}, &deconvolve.Result{SampleRate: 8000, Direct: tc.direct, IR: tc.ir, PreDelay: []int{0, 0}})
		if !(math.Abs(s.Gain-0.25) < 1e-7) {
			t.Errorf("%s is the loudest with 4: gain %g", name, s.Gain)
		}
	}

	// The product is never above 1, as float32 either.
	for v := float32(1); v < 1.01; v = math.Nextafter32(v, 2) + 1e-6 {
		g, err := commonGain([][]float64{{float64(v)}})
		if err != nil || float32(g)*v > 1 || g*float64(v) > 1 || g != float64(float32(g)) || g < 1/float64(v)-2e-7 {
			t.Fatalf("a peak of %g gives the gain %g, %v", v, g, err)
		}
	}

	for _, v := range []float64{math.NaN(), math.Inf(-1), 1e39} {
		if _, err := commonGain([][]float64{{0, v, 1}}); !errors.Is(err, ErrSample) {
			t.Errorf("%g: %v", v, err)
		}
	}
}

func times(x []float64, k float64) []float64 {
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = k * v
	}

	return out
}

// TestAudition compares an audition with the convolution of dsp/conv.
func TestAudition(t *testing.T) {
	t.Parallel()

	res := split(t, later(example(t, 2), -9)).Split
	room := Recording{res.SampleRate, res.IR}

	x, err := noise(7, 0.5, 30000)
	if err != nil {
		t.Fatal(err)
	}

	other := times(x, 0.5)

	for name, file := range map[string]Recording{
		"at the rate of the room": {exampleRate, [][]float64{x}},
		"with a second channel":   {exampleRate, [][]float64{x, other}},
		"at another rate":         {44100, [][]float64{x}},
	} {
		out, err := Audition(file, room)
		if err != nil {
			t.Fatal(err)
		}

		if file.SampleRate == exampleRate && !sameBits(out.Dry, x) {
			t.Errorf("%s: the dry file was changed", name)
		}

		if want := int(math.Round(30000 * exampleRate / float64(file.SampleRate))); len(out.Dry) != want {
			t.Errorf("%s: %d samples, want %d", name, len(out.Dry), want)
		}

		if len(out.InRoom) != 2 {
			t.Fatalf("%s: %d channels", name, len(out.InRoom))
		}

		for c, got := range out.InRoom {
			want, err := conv.Convolve(out.Dry, res.IR[c])
			if err != nil {
				t.Fatal(err)
			}

			if d := farthest(t, got, want); !(d <= 1e-12) {
				t.Errorf("%s: a sample of channel %d is off by %g", name, c, d)
			}
		}

		peak := peakOf(out.Dry, out.InRoom[0], out.InRoom[1])
		if want := min(1, 1/peak); !(math.Abs(out.Gain-want) < 1e-6) {
			t.Errorf("%s: gain %g for a peak of %g", name, out.Gain, peak)
		}
	}
}

// TestAuditionLevels shows that one gain holds for the dry file and both channels of
// the room, whichever is the loudest.
func TestAuditionLevels(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		dry, first, second, gain float64
	}{{0.5, 1, 2, 1}, {0.5, 1, 4, 0.5}, {0.5, 8, 1, 0.25}, {2, 0.1, 0.1, 0.5}} {
		out, err := Audition(
			Recording{8000, [][]float64{{0, tc.dry}, {99, 99}}},
			Recording{8000, [][]float64{{tc.first, 0}, {0, tc.second}}})
		if err != nil {
			t.Fatal(err)
		}

		if out.Gain != tc.gain {
			t.Errorf("%+v: gain %g", tc, out.Gain)
		}
	}
}

func TestAuditionOfLittle(t *testing.T) {
	t.Parallel()

	h := []float64{1, 0, 0.5}
	room := Recording{8000, [][]float64{h}}

	out, err := Audition(Recording{8000, [][]float64{make([]float64, 100)}}, room)
	if err != nil || out.Gain != 1 || peakOf(out.Dry, out.InRoom[0]) != 0 || len(out.InRoom[0]) != 102 {
		t.Errorf("silence: %+v, %v", out, err)
	}

	out, err = Audition(Recording{8000, [][]float64{{0.5}}}, room)
	if err != nil || len(out.Dry) != 1 || farthest(t, out.InRoom[0], []float64{0.5, 0, 0.25}) > 1e-15 {
		t.Errorf("one sample: %+v, %v", out, err)
	}

	// One sample is less than half a sample of 3 kHz.
	for name, tc := range map[string]struct {
		file, room Recording
		want       error
	}{
		"no samples":     {Recording{8000, [][]float64{{}}}, room, ErrNothingLeft},
		"nothing left":   {Recording{768000, [][]float64{{0.5}}}, Recording{3000, room.Channels}, ErrNothingLeft},
		"no channel":     {Recording{8000, nil}, room, ErrRoom},
		"no room":        {Recording{8000, [][]float64{{1}}}, Recording{8000, nil}, ErrRoom},
		"no rate":        {Recording{0, [][]float64{{1}}}, room, ErrRoom},
		"no rate either": {Recording{8000, [][]float64{{1}}}, Recording{0, room.Channels}, ErrRoom},
		"NaN":            {Recording{44100, [][]float64{{1, math.NaN()}}}, room, ErrSample},
		"infinite":       {Recording{8000, [][]float64{{1, math.Inf(1)}}}, room, ErrSample},
		"too loud":       {Recording{8000, [][]float64{{3e38}}}, Recording{8000, [][]float64{{2}}}, ErrSample},
	} {
		out, err := Audition(tc.file, tc.room)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, %v", name, out, err)
		}
	}

	_, err = Audition(Recording{8000, [][]float64{{1}}}, Recording{8000, [][]float64{{}}})
	if err == nil {
		t.Error("an empty impulse response")
	}
}

// tone returns n samples of a sine of amplitude 1.
func tone(hz, rate float64, n int) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = math.Sin(2 * math.Pi * hz * float64(i) / rate)
	}

	return x
}

// fitSine returns the level in dB and the delay in samples of the sine of this frequency
// in the middle half of x, and the level of the rest: another frequency, for one.
func fitSine(x []float64, hz, rate float64) (gain, delay, rest float64) {
	x = x[len(x)/4 : 3*len(x)/4]
	first := float64(len(x) / 2)
	w := 2 * math.Pi * hz / rate

	// Least squares, because the part is no whole number of periods.
	var ss, cc, sc, xs, xc float64

	for i, v := range x {
		s, c := math.Sincos(w * (float64(i) + first))
		ss += s * s
		cc += c * c
		sc += s * c
		xs += v * s
		xc += v * c
	}

	det := ss*cc - sc*sc
	a, b := (xs*cc-xc*sc)/det, (xc*ss-xs*sc)/det

	e := 0.0

	for i, v := range x {
		s, c := math.Sincos(w * (float64(i) + first))
		e += (v - a*s - b*c) * (v - a*s - b*c)
	}

	return 20 * math.Log10(math.Hypot(a, b)), -math.Atan2(b, a) / w, 10 * math.Log10(2*e/float64(len(x))+1e-30)
}

// TestToRate converts sines between usual and unusual pairs of rates.
//
// Measured up to 0.9 of half the lower rate: the level is at most 0.001 dB off, and
// what is not the sine at least 101 dB below it where the ratio is exact. Above half the
// new rate at most -101 dB are left. ResampleAligned of the same package reads -2.0 dB
// at half of the band from 48 to 24 kHz, and leaves -1 dB above it from 768 to 3 kHz.
func TestToRate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		from, to int
		// exact says that the ratio is, so that the frequency is too.
		exact bool
	}{
		{44100, 48000, true},
		{48000, 44100, true},
		{24000, 48000, true},
		{48000, 24000, true},
		{44100, 24000, true},
		{96000, 8000, true},
		{768000, 3000, true},
		{3000, 768000, true},
		{11025, 768000, true},
		{44100, 44101, false},
		{3001, 767999, false},
		{767999, 3001, false},
	} {
		t.Run(fmt.Sprintf("%d to %d", tc.from, tc.to), func(t *testing.T) {
			t.Parallel()

			in, out := float64(tc.from), float64(tc.to)
			lower := min(in, out) / 2
			// 600 samples at the lower rate, more than the filter is long.
			n := int(600 * max(1, in/out))

			for _, part := range []float64{0.05, 0.5, 0.9} {
				hz := part * lower

				y, err := toRate(tone(hz, in, n), tc.from, tc.to)
				if err != nil {
					t.Fatal(err)
				}

				if want := float64(n) * out / in; math.Abs(float64(len(y))-want) > 0.5+1e-4*want {
					t.Errorf("%d samples, want %.0f", len(y), want)
				}

				gain, delay, rest := fitSine(y, hz, out)
				t.Logf("%.0f Hz: %+.4f dB, %+.2f samples late, the rest %.1f dB", hz, gain, delay, rest)

				if !(math.Abs(gain) <= 0.01) {
					t.Errorf("%.0f Hz: the level changes by %.3f dB", hz, gain)
				}

				// A frequency that is off by 1e-4 leaves up to -34 dB at 0.9 of the band.
				if limit := map[bool]float64{true: -80, false: -30}[tc.exact]; !(rest <= limit) {
					t.Errorf("%.0f Hz: %.1f dB are something else", hz, rest)
				}

				if tc.exact && !(math.Abs(delay) <= 0.51) {
					t.Errorf("%.0f Hz: %.2f samples late", hz, delay)
				}
			}

			for _, part := range []float64{1.001, 1.1, 1.7, 3} {
				hz := part * out / 2
				if hz >= in/2 {
					continue
				}

				y, err := toRate(tone(hz, in, n), tc.from, tc.to)
				if err != nil {
					t.Fatal(err)
				}

				left := level(y[len(y)/4:3*len(y)/4]) - 10*math.Log10(float64(len(y)/2)/2)
				t.Logf("%.0f Hz: %.1f dB left", hz, left)

				if !(left <= -80) {
					t.Errorf("%.0f Hz is above half the new rate, and %.1f dB are left", hz, left)
				}
			}
		})
	}
}
