package bench

import (
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// This file scores the check of params.EstimateRoom against dry voices (PLAN
// item 2.6) by the criterion decided for it (2026-12-26):
//
//	(a) no dry synthetic voice of the test set gets an estimate or falls in
//	    SI-SDR under Split with default options;
//	(b) the same for the dry speech of EARS, which is skipped without the corpus;
//	(c) of the reverberant synthetic voices of the test set that have an estimate
//	    without the check, at most 5 % lose it;
//	(d) TestSplitCriterion and (e) TestParamsDRRCriterion hold what they held.
//
// Everything was chosen on the development set (TestVoiceDevelopment) before the
// first run of this file.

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
	checkDryVoices(t, dry)

	wet := voiceCells(t, voiceTestReverberant(sweepIRs(t)), true)
	all := tally(wet, every)
	t.Logf("(c) reverberant: %v", all)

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

// TestVoiceSpeech scores part (b): the four speakers of EARS, cut into segments
// of 10 s, the last one of a file down to 5 s, at 30, 40 and 60 dB SNR.
func TestVoiceSpeech(t *testing.T) {
	t.Parallel()

	segments := cut(speechFiles(t, "p001", "p002", "p003", "p004"), gridDuration, 5)
	cells := voiceCells(t, speechDry(segments, []float64{30, 40, 60}, 1140000), true)

	t.Logf("(b) %d segments: %v", len(segments), tally(cells, func(voiceCell) bool { return true }))
	checkDryVoices(t, cells)
}

// TestVoiceSpeechReverberant reports, without a limit, the speakers of EARS that
// the development set does not hold in the responses of the sweep: how many
// lose the estimate they have without the check, and the gain of Split. It runs
// only with ALGO_DECONVOLVE_CALIBRATE=1.
func TestVoiceSpeechReverberant(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to report on reverberant speech")
	}

	segments := cut(speechFiles(t, "p002", "p004"), gridDuration, 5)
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
