package bench

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// This file scores the check of params.EstimateRoom against dry voices
// (docs/decisions.md item 2.6) by the criterion decided for it (2026-12-26):
//
//	(a) no dry synthetic voice of the test set gets an estimate or falls in
//	    SI-SDR under Split with default options;
//	(b) the same for the dry speech of EARS, which is skipped without the corpus;
//	(c) of the reverberant synthetic voices of the test set that have an estimate
//	    without the check, at most 5 % lose it;
//	(d) TestSplitCriterion and (e) TestParamsDRRCriterion hold what they held.
//
// All hold. Of 96 dry voices 7 had an estimate without the check, and none has
// one with it; of the 63 recordings of dry speech 4 had one, and none has. Those 4
// are of p001 and p003, whose recordings the development set holds with other
// noises; the 30 of p002 and p004, which it does not hold, had none. Of the
// 108 reverberant voices 1 loses its estimate, in the tail of +2.5 dB at 30 dB
// SNR. Every limit was chosen on the development set (TestVoiceDevelopment)
// before the first run of this file. Afterwards the prediction behind
// RoomEstimate.Rest was made stable for a short T60 with a low ratio
// (TestRestStable of params), because it was wrong there and not for a figure of
// this file. No limit moved, and the counts stayed the same.

// voiceTestDry returns the dry recordings of the test set: 48 voices, each with
// one and with two channels, at 30, 40 and 60 dB SNR in turn.
func voiceTestDry() []voiceSource {
	var out []voiceSource

	for i := range 48 {
		for ch := 1; ch <= 2; ch++ {
			snr := []float64{30, 40, 60}[i%3]
			out = append(out, voiceSource{
				Set: "dry", Name: fmt.Sprintf("voice%d_%dch_snr%g", i, ch, snr),
				Dry: synthetic(int64(1100000 + i)), Channels: ch, SNR: snr, Seed: int64(1110000 + 2*i + ch),
			})
		}
	}

	return out
}

// voiceTestReverberant returns the reverberant recordings of the test set: three
// voices, one at 30, 40 and 60 dB SNR each, in every response of drrSweep
// (responses holds them in order).
func voiceTestReverberant(responses []*IR) []voiceSource {
	var out []voiceSource

	for i, c := range drrSweep() {
		for k, snr := range []float64{30, 40, 60} {
			out = append(out, voiceSource{
				Set: c.Class, Name: fmt.Sprintf("%s_snr%g", c.Name, snr),
				Dry: synthetic(int64(1120000 + 3*i + k)), H: responses[i], SNR: snr, Seed: int64(1130000 + 3*i + k),
			})
		}
	}

	return out
}

// pinTally checks the counts against those measured: the number of recordings
// exactly, the others within 3, since the rounding of another platform can move
// a chance decay of a dry voice across a threshold.
func pinTally(t *testing.T, name string, got, want voiceTally) {
	t.Helper()

	near := func(a, b int) bool { return a-b <= 3 && b-a <= 3 }
	if got.all != want.all || !near(got.fitted, want.fitted) || !near(got.refused, want.refused) {
		t.Errorf("%s: %v; measured: %v", name, got, want)
	}
}

// checkDryVoices fails for every dry recording with an estimate or a loss.
func checkDryVoices(t *testing.T, cells []voiceCell) {
	t.Helper()

	for _, c := range cells {
		if c.fitted() {
			logVoice(t, "has a ratio", c)
		}

		if c.kept() || !(c.Gain >= 0) {
			t.Errorf("dry %s: %v, Split changes it by %+.2f dB", c.Name, c.Estimate.Status, c.Gain)
		}
	}
}

var (
	voiceSweepOnce  sync.Once
	voiceSweepCells []voiceCell
)

// voiceSweepRun returns the cells of voiceTestReverberant with the gain of Split,
// computed once per test binary.
func voiceSweepRun(t *testing.T) []voiceCell {
	t.Helper()

	voiceSweepOnce.Do(func() { voiceSweepCells = voiceCells(t, voiceTestReverberant(sweepIRs(t)), true) })

	if voiceSweepCells == nil {
		t.Fatal("the reverberant voices could not be rendered")
	}

	return voiceSweepCells
}

// TestVoiceCriterion scores the parts (a) and (c).
func TestVoiceCriterion(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and estimates 204 recordings")
	}

	every := func(voiceCell) bool { return true }
	dry := voiceCells(t, voiceTestDry(), true)
	n := tally(dry, every)
	t.Logf("(a) dry: %v", n)
	pinTally(t, "dry voices", n, voiceTally{96, 7, 7})
	checkDryVoices(t, dry)

	wet := voiceSweepRun(t)
	all := tally(wet, every)
	t.Logf("(c) reverberant: %v", all)
	pinTally(t, "reverberant voices", all, voiceTally{108, 108, 1})

	for _, class := range []string{"tails", "rooms"} {
		var gains []float64

		fell := 0

		for _, c := range wet {
			if c.Set != class {
				continue
			}

			gains = append(gains, c.Gain)

			if c.Gain < 0 {
				fell++
			}
		}

		t.Logf("%s: %v; median gain of Split %+.2f dB, %d fall",
			class, tally(wet, func(c voiceCell) bool { return c.Set == class }), t60MedianOf(gains), fell)
	}

	for _, c := range wet {
		if c.fitted() && !c.kept() {
			logVoice(t, "refused", c)
		}
	}

	if !(float64(all.refused) <= 0.05*float64(all.fitted)) {
		t.Errorf("(c) %d of %d reverberant voices lose their estimate, want at most 5 %%", all.refused, all.fitted)
	}
}

// speechDry returns the segments as dry recordings of one channel.
func speechDry(segments []segment, snrs []float64, seed int64) []voiceSource {
	var out []voiceSource

	for _, s := range segments {
		for _, snr := range snrs {
			out = append(out, voiceSource{
				Set: "dry speech", Name: fmt.Sprintf("%s_snr%g", s.Name, snr),
				Dry: given(s.X), Channels: 1, SNR: snr, Seed: seed + int64(len(out)),
			})
		}
	}

	return out
}

// heldOut reports whether the development set holds no recording of the speaker.
func heldOut(c voiceCell) bool {
	return strings.HasPrefix(c.Name, "p002") || strings.HasPrefix(c.Name, "p004")
}

// TestVoiceSpeech scores part (b): the four speakers of EARS, cut into segments
// of 10 s, the last one of a file down to 5 s, at 30, 40 and 60 dB SNR. The
// limits were chosen on two of the speakers, so the others are also reported
// alone.
func TestVoiceSpeech(t *testing.T) {
	t.Parallel()

	segments := cut(speechFiles(t, "p001", "p002", "p003", "p004"), gridDuration, 5)
	cells := voiceCells(t, speechDry(segments, []float64{30, 40, 60}, 1140000), true)

	n := tally(cells, func(voiceCell) bool { return true })
	t.Logf("(b) %d segments: %v", len(segments), n)
	t.Logf("(b) p002 and p004 alone: %v", tally(cells, heldOut))
	pinTally(t, "dry speech", n, voiceTally{63, 4, 4})
	checkDryVoices(t, cells)
}

// TestVoiceSpeechReverberant reports, without a limit, the speakers of EARS that
// the development set does not hold: dry, cut every 2.5 s with nine noises each
// at 25 to 60 dB SNR as in the development set, and in the responses of the sweep:
// how many lose the estimate they have without the check, and the gain of Split.
// The dry part has no limit but is a finding: 13 of its 135 recordings have an
// estimate without the check and 2 keep it, which Split lowers by 19 and
// 21 dB (3 before the check of docs/decisions.md item 2.8). In the sweep 1 of 105 loses its estimate. It runs only with ALGO_DECONVOLVE_CALIBRATE=1.
func TestVoiceSpeechReverberant(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to report on reverberant speech")
	}

	files := speechFiles(t, "p002", "p004")

	var windows []voiceSource

	for _, src := range voiceDevelopment(cut(files, 2.5, gridDuration)) {
		if src.Set == "dry speech" {
			src.Seed += 1000000
			windows = append(windows, src)
		}
	}

	dry := voiceCells(t, windows, true)
	t.Logf("dry: %v: %s", tally(dry, func(voiceCell) bool { return true }), refusedNames(dry))

	for _, c := range dry {
		if c.kept() {
			logVoice(t, "dry, but has an estimate", c)
		}
	}

	segments := cut(files, gridDuration, 5)
	responses := sweepIRs(t)

	var sources []voiceSource

	for i, c := range drrSweep() {
		for k := range 3 {
			s := segments[(3*i+k)%len(segments)]
			snr := []float64{30, 40, 60}[k]
			sources = append(sources, voiceSource{
				Set: c.Class, Name: fmt.Sprintf("%s_%s_snr%g", c.Name, s.Name, snr),
				Dry: given(s.X), H: responses[i], SNR: snr, Seed: int64(1150000 + 3*i + k),
			})
		}
	}

	cells := voiceCells(t, sources, true)

	for _, class := range []string{"tails", "rooms"} {
		var gains []float64

		least := math.Inf(1)

		for _, c := range cells {
			if c.Set == class {
				gains, least = append(gains, c.Gain), math.Min(least, c.Gain)
			}
		}

		t.Logf("%s: %v; gain of Split: median %+.2f dB, least %+.2f dB",
			class, tally(cells, func(c voiceCell) bool { return c.Set == class }), t60MedianOf(gains), least)
	}

	for _, c := range cells {
		if c.Estimate.Status == params.StatusSourceDecay {
			logVoice(t, "refused", c)
		}
	}
}
