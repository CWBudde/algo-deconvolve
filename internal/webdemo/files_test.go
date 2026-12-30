package webdemo

import (
	"bytes"
	"math"
	"slices"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/internal/wavfile"
)

// later returns rec with channel 1 delayed by n samples against channel 0, or
// channel 0 against channel 1 if n is negative.
func later(rec Recording, n int) Recording {
	a, b := rec.Channels[0], rec.Channels[1]
	length := len(a) - max(n, -n)

	return Recording{rec.SampleRate, [][]float64{a[max(0, n):][:length], b[max(0, -n):][:length]}}
}

// checkWet compares wet with the impulse responses of res: all but the direct path
// is the same, and the direct path is one sample with silence around it.
func checkWet(t *testing.T, res *deconvolve.Result, wet [][]float64) {
	t.Helper()

	if len(wet) != len(res.IR) {
		t.Fatalf("%d channels for %d", len(wet), len(res.IR))
	}

	// The reverberation starts beyond the 2.5 ms window of the direct sound.
	window := int(0.0025 * float64(res.SampleRate))

	for c, h := range res.IR {
		at := res.PreDelay[c]

		if h[at] == 0 || slices.ContainsFunc(h[at+1:at+1+window], func(v float64) bool { return v != 0 }) ||
			slices.ContainsFunc(h[:at], func(v float64) bool { return v != 0 }) {
			t.Errorf("channel %d: the direct path is not the one sample %d", c, at)
		}

		if len(wet[c]) != len(h) || wet[c][at] != 0 || !sameBits(wet[c][:at], h[:at]) || !sameBits(wet[c][at+1:], h[at+1:]) {
			t.Errorf("channel %d: more or less than the direct path is taken out", c)
		}

		if !slices.ContainsFunc(wet[c], func(v float64) bool { return v != 0 }) {
			t.Errorf("channel %d is silent", c)
		}
	}
}

func TestWet(t *testing.T) {
	t.Parallel()

	// The delays of 9 samples are 0.4 ms, within the 1.7 ms that are searched.
	for name, tc := range map[string]struct {
		rec      Recording
		preDelay []int
	}{
		"one channel":     {example(t, 1), []int{0}},
		"two channels":    {example(t, 2), []int{0, 0}},
		"channel 1 later": {later(example(t, 2), 9), []int{0, 9}},
		"channel 0 later": {later(example(t, 2), -9), []int{9, 0}},
	} {
		res := split(t, tc.rec).Split
		if !slices.Equal(res.PreDelay, tc.preDelay) {
			t.Errorf("%s: the direct paths are at %d, want %d", name, res.PreDelay, tc.preDelay)
		}

		before := slices.Clone(res.IR[0])
		checkWet(t, res, Wet(res))

		if !sameBits(before, res.IR[0]) {
			t.Errorf("%s: Wet changes the result", name)
		}
	}
}

// TestFiles shows that the files hold the split. That a file holds the samples that
// it is given is tested in package wavfile.
func TestFiles(t *testing.T) {
	t.Parallel()

	file := func(channels ...[]float64) []byte {
		b, err := wavfile.Encode(exampleRate, channels)
		if err != nil {
			t.Fatal(err)
		}

		return b
	}

	out := split(t, example(t, 2))
	wet := Wet(out.Split)

	if !bytes.Equal(out.Files.Direct, file(out.Split.Direct)) ||
		!bytes.Equal(out.Files.IR, file(out.Split.IR...)) ||
		!bytes.Equal(out.Files.IRWet, file(wet...)) {
		t.Error("a file holds something else than the split")
	}

	if len(out.Files.IRWet) != len(out.Files.IR) {
		t.Errorf("ir-wet has %d bytes, ir %d", len(out.Files.IRWet), len(out.Files.IR))
	}
}

// TestFilesWithoutRoom covers a recording that is dry and one that is said to be.
func TestFilesWithoutRoom(t *testing.T) {
	t.Parallel()

	silence := Recording{exampleRate, [][]float64{make([]float64, exampleRate)}}

	for name, tc := range map[string]struct {
		rec   Recording
		opts  deconvolve.Options
		found bool
	}{
		"silence": {silence, deconvolve.Options{}, false},
		"dry":     {example(t, 1), deconvolve.Options{Dry: true}, true},
	} {
		out, err := Split(tc.rec, tc.opts, nil)
		if err != nil {
			t.Fatal(err)
		}

		if out.Files.IRWet != nil || Wet(out.Split) != nil {
			t.Errorf("%s: there is reverberation without a room", name)
		}

		if out.Summary.Found != tc.found || !math.IsInf(out.Summary.DRR, 1) {
			t.Errorf("%s: %+v", name, out.Summary)
		}

		if len(out.Files.Direct) == 0 || len(out.Files.IR) == 0 {
			t.Errorf("%s: a file is missing", name)
		}
	}
}
