package webdemo

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/params"
)

func example(t *testing.T, channels int) Recording {
	t.Helper()

	rec, err := Example(channels)
	if err != nil {
		t.Fatal(err)
	}

	return *rec
}

func split(t *testing.T, rec Recording) *Output {
	t.Helper()

	out, err := Split(rec, deconvolve.Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// amount returns the options with this amount of suppression.
func amount(v float64) deconvolve.Options {
	return deconvolve.Options{Dereverb: dereverb.Options{Amount: &v}}
}

// sameBits reports whether a and b hold the same bits, so that NaN equals NaN.
func sameBits(a, b []float64) bool {
	return slices.EqualFunc(a, b, func(x, y float64) bool {
		return math.Float64bits(x) == math.Float64bits(y)
	})
}

func sameChannels(a, b [][]float64) bool { return slices.EqualFunc(a, b, sameBits) }

// room returns every number of est as text, in which NaN equals NaN and other
// values are equal only if they are the same.
func room(est *params.RoomEstimate) string {
	flat := *est
	flat.T60 = nil
	text := fmt.Sprintf("%+v", flat)

	for _, channel := range est.T60 {
		text += fmt.Sprintf("%+v", *channel)
	}

	return text
}

func checkSameSplit(t *testing.T, got, want *deconvolve.Result) {
	t.Helper()

	if got.SampleRate != want.SampleRate || !sameBits(got.Direct, want.Direct) ||
		!sameChannels(got.IR, want.IR) || !slices.Equal(got.PreDelay, want.PreDelay) ||
		!sameBits([]float64{got.DRR}, []float64{want.DRR}) {
		t.Error("the engine returns another split than deconvolve.Split")
	}

	if room(got.Room) != room(want.Room) {
		t.Error("the engine returns another room estimate than deconvolve.Split")
	}
}

func TestExample(t *testing.T) {
	t.Parallel()

	one, two, again := example(t, 1), example(t, 2), example(t, 2)

	if len(one.Channels) != 1 || len(two.Channels) != 2 || !sameChannels(two.Channels, again.Channels) {
		t.Fatal("the recording has another number of channels or changes between calls")
	}

	if !sameBits(one.Channels[0], two.Channels[0]) || sameBits(two.Channels[0], two.Channels[1]) {
		t.Error("channel 0 depends on the number of channels, or both channels are the same")
	}

	for c, x := range two.Channels {
		if len(x) != exampleSeconds*exampleRate {
			t.Errorf("channel %d holds %d samples", c, len(x))
		}

		peak := 0.0

		for i, v := range x {
			peak = max(peak, math.Abs(v))

			if v != float64(float32(v)) {
				t.Fatalf("channel %d: sample %d is no float32", c, i)
			}
		}

		// Measured: 0.55 and 0.58.
		t.Logf("channel %d: peak %.2f", c, peak)

		if !(peak > 0.1 && peak < 1) {
			t.Errorf("channel %d has a peak of %.2f", c, peak)
		}
	}

	_, err := Example(3)
	if err == nil {
		t.Error("a recording with three channels")
	}
}

// TestSplitIsDeconvolveSplit is the first half of "Done when" of docs/decisions.md item 3.1.
func TestSplitIsDeconvolveSplit(t *testing.T) {
	t.Parallel()

	for channels := 1; channels <= 2; channels++ {
		rec := example(t, channels)

		want, err := deconvolve.Split(rec.Channels, rec.SampleRate, deconvolve.Options{})
		if err != nil {
			t.Fatal(err)
		}

		out := split(t, rec)
		checkSameSplit(t, out.Split, want)
		checkSameSplit(t, split(t, rec).Split, out.Split)

		if !sameChannels(rec.Channels, example(t, channels).Channels) {
			t.Errorf("%d channels: the recording was changed", channels)
		}
	}
}

// TestStagedSplitIsDeconvolveSplit is the same for the options that the page
// offers. The page always gives an amount, so that of 1 is compared with the
// options of the zero value.
func TestStagedSplitIsDeconvolveSplit(t *testing.T) {
	t.Parallel()

	rec := example(t, 2)

	for name, tc := range map[string]struct{ page, library deconvolve.Options }{
		"defaults of the page": {amount(1), deconvolve.Options{}},
		"amount 0.5":           {amount(0.5), amount(0.5)},
		"amount 0":             {amount(0), amount(0)},
		"dry":                  {deconvolve.Options{Dry: true}, deconvolve.Options{Dry: true}},
	} {
		want, err := deconvolve.Split(rec.Channels, rec.SampleRate, tc.library)
		if err != nil {
			t.Fatal(err)
		}

		var stages []Stage

		got, err := Split(rec, tc.page, func(s Stage) { stages = append(stages, s) })
		if err != nil {
			t.Fatal(err)
		}

		checkSameSplit(t, got.Split, want)

		if !slices.Equal(stages, []Stage{StageRoom, StageSplit, StageFiles}) {
			t.Errorf("%s: the stages are %q", name, stages)
		}

		if name == "amount 0.5" && sameBits(want.Direct, split(t, rec).Split.Direct) {
			t.Error("an amount of 0.5 is without effect, so that this test shows nothing")
		}
	}
}

// TestOptionErrors shows that an option out of range is an error, with Dry too.
func TestOptionErrors(t *testing.T) {
	t.Parallel()

	rec := example(t, 1)

	for _, v := range []float64{-0.01, 1.01, math.NaN(), math.Inf(1)} {
		for _, dry := range []bool{false, true} {
			opts := amount(v)
			opts.Dry = dry

			out, err := Split(rec, opts, nil)
			if out != nil || !errors.Is(err, dereverb.ErrOption) {
				t.Errorf("amount %g, dry %t: %v, %v", v, dry, out, err)
			}
		}
	}
}

// TestSummaryNearTruth compares what the page shows with the room that the
// recording was made with.
//
// Measured: the T60 lie within 4.5 % (one channel) and 6.3 % (two), the DRR
// 1.36 dB below and 0.22 dB above the true 0 dB. The page splits the recording with
// two channels, because the DRR of one channel depends on the noise: over
// recordings like this one with other seeds, sample rates and lengths it was up to
// 8 dB too low, that of two channels within 1 dB.
func TestSummaryNearTruth(t *testing.T) {
	t.Parallel()

	const nearT60 = 10 // %

	for channels, nearDRR := range map[int]float64{1: 2, 2: 0.5} {
		rec := example(t, channels)
		start := time.Now()
		out := split(t, rec)
		s := out.Summary

		t.Logf("%d channels: Split takes %v, DRR %.12g dB of %g", channels, time.Since(start), s.DRR, exampleDRR)

		if !s.Found || s.Status != "ok" {
			t.Fatalf("%d channels: no room: %s", channels, s.Status)
		}

		if s.DRR != out.Split.DRR || !(math.Abs(s.DRR-exampleDRR) <= nearDRR) {
			t.Errorf("DRR %g dB, Split says %g dB, the room has %g dB", s.DRR, out.Split.DRR, exampleDRR)
		}

		if len(s.Bands) != len(exampleT60()) {
			t.Fatalf("%d bands", len(s.Bands))
		}

		for i, b := range s.Bands {
			if want := []int{63, 125, 250, 500, 1000, 2000, 4000, 8000}[i]; b.Hz != want {
				t.Errorf("band %d is named %d Hz, want %d", i, b.Hz, want)
			}

			if len(b.T60) != channels || len(b.Status) != channels {
				t.Fatalf("%d Hz: %d values and %d statuses for %d channels", b.Hz, len(b.T60), len(b.Status), channels)
			}

			for c, v := range b.T60 {
				if v != out.Split.Room.T60[c].Bands[i].T60 || b.Status[c] != "ok" {
					t.Errorf("%d Hz: T60 %g s (%s) is not the one of channel %d", b.Hz, v, b.Status[c], c)
				}

				off := 100 * (v/exampleT60()[i] - 1)
				t.Logf("%d Hz, channel %d: %.12g s, %+.1f %%", b.Hz, c, v, off)

				if !(math.Abs(off) <= nearT60) {
					t.Errorf("%d Hz: T60 of %.2f s, %+.1f %% off", b.Hz, v, off)
				}
			}
		}
	}
}

// TestNoRoom pins how the regular results without a number leave the engine.
func TestNoRoom(t *testing.T) {
	t.Parallel()

	// Two clicks per second and nothing between them.
	clicks := make([]float64, 2*exampleRate)
	for i := exampleRate / 4; i < len(clicks); i += exampleRate / 2 {
		clicks[i] = 0.5
	}

	out := split(t, Recording{SampleRate: exampleRate, Channels: [][]float64{clicks}})
	s := out.Summary

	if s.Found || s.Status != params.StatusNoDecay.String() || !math.IsInf(s.DRR, 1) {
		t.Errorf("a dry recording reads %+v", s)
	}

	missing := 0

	for _, b := range s.Bands {
		if math.IsNaN(b.T60[0]) {
			missing++

			if b.Status[0] == "ok" || b.Status[0] == "" {
				t.Errorf("%d Hz has no T60 and the status %q", b.Hz, b.Status[0])
			}
		}
	}

	if len(s.Bands) != 8 || missing == 0 {
		t.Errorf("%d of %d bands without a T60", missing, len(s.Bands))
	}

	if !sameBits(out.Split.Direct, clicks) || !sameChannels(out.Split.IR, [][]float64{{1}}) {
		t.Error("the split of a dry recording is not the recording and a unit impulse")
	}
}

func TestSplitErrors(t *testing.T) {
	t.Parallel()

	long := make([]float64, exampleRate)

	for name, tc := range map[string]struct {
		rec  Recording
		want error
	}{
		"no channel":      {Recording{SampleRate: exampleRate}, params.ErrChannels},
		"unequal lengths": {Recording{exampleRate, [][]float64{long, long[1:]}}, params.ErrChannels},
		"NaN":             {Recording{exampleRate, [][]float64{append([]float64{math.NaN()}, long...)}}, params.ErrNonFinite},
	} {
		out, err := Split(tc.rec, deconvolve.Options{}, nil)
		if out != nil || !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, %v", name, out, err)
		}
	}

	for name, rec := range map[string]Recording{
		"too short":      {exampleRate, [][]float64{long[:10]}},
		"no sample rate": {0, [][]float64{long}},
	} {
		out, err := Split(rec, deconvolve.Options{}, nil)
		if out != nil || err == nil {
			t.Errorf("%s: %v, %v", name, out, err)
		}
	}
}

func TestGuard(t *testing.T) {
	t.Parallel()

	var none []int

	// A panic of the runtime and one of a caller's own.
	for want, f := range map[string]func() (int, error){
		"index out of range": func() (int, error) { return none[len(none)], nil },
		"own":                func() (int, error) { panic("own") },
	} {
		out, err := Guard(f)
		if out != 0 || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %d, %v", want, out, err)
		}
	}

	own := errors.New("own")

	out, err := Guard(func() (int, error) { return 3, own })
	if out != 3 || !errors.Is(err, own) {
		t.Errorf("Guard returns %d, %v for 3, %v", out, err, own)
	}

	rec := example(t, 1)

	kept, err := Guard(func() (*Output, error) { return Split(rec, deconvolve.Options{}, nil) })
	if err != nil || !kept.Summary.Found {
		t.Errorf("a split after a panic: %v", err)
	}
}

func TestSamples(t *testing.T) {
	t.Parallel()

	// 1.0 is 0x3f800000, little-endian in a Float32Array.
	if b := EncodeSamples([]float64{1}); !slices.Equal(b, []byte{0, 0, 0x80, 0x3f}) {
		t.Errorf("1.0 is encoded as % x", b)
	}

	x := []float64{0, -1, 0.5, math.Inf(1), math.MaxFloat32, math.SmallestNonzeroFloat32}
	if got := DecodeSamples(EncodeSamples(x)); !sameBits(got, x) {
		t.Errorf("%v comes back as %v", x, got)
	}

	if got := DecodeSamples(EncodeSamples([]float64{math.NaN()})); !math.IsNaN(got[0]) {
		t.Errorf("NaN comes back as %v", got)
	}

	if got := EncodeSamples([]float64{0.1}); !sameBits(DecodeSamples(got), []float64{float64(float32(0.1))}) {
		t.Error("0.1 is not rounded to a float32")
	}

	if len(EncodeSamples(nil)) != 0 || len(DecodeSamples(nil)) != 0 || len(DecodeSamples([]byte{1, 2, 3})) != 0 {
		t.Error("samples out of nothing")
	}
}
