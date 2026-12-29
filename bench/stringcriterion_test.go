package bench

import (
	"slices"
	"testing"
)

// This file scores the check of params.EstimateRoom against dry string instruments
// (PLAN item 2.8) by the criterion decided for it (2026-12-29), on the test set of
// stringset_test.go with default options at 30, 40 and 60 dB SNR. "Had" means an
// estimate before the check, which Agreement and Rest still tell.
//
//	(a) at most 5 % of the dry guitar phrases have an estimate;
//	(b) of the dry viol segments that had one, at least half lose it;
//	(c) of the reverberant strings that had one, at most 25 % lose it;
//	(d) of all other reverberant recordings that had one (the sparse kinds of Dry, the
//	    voice, the winds), at most 5 % lose it;
//	(e) TestParamsDRRCriterion, TestSplitCriterion, TestVoiceCriterion and
//	    TestVoiceSpeech hold what they held.

// stringTestDry returns the dry recordings of the test set.
func stringTestDry(viols, guitars, wind []segment) []voiceSource {
	return slices.Concat(
		dryStrings("dry viol", viols, 2100000), dryStrings("dry guitar", guitars, 2110000), dryStrings("dry wind", wind, 2120000))
}

// stringTestReverberant returns the reverberant recordings of the test set: in every
// response of drrSweep (responses holds them in order) three strings and a wind
// instrument. Of the strings, two viols and a guitar take turns with a viol and
// two guitars.
func stringTestReverberant(viols, guitars, wind []segment, responses []*IR) []voiceSource {
	var strings []voiceSource

	viol := playedStrings("viol", viols, drrSweep(), responses, 2, 2130000)
	guitar := playedStrings("guitar", guitars, drrSweep(), responses, 2, 2140000)

	for i := range drrSweep() {
		first, second := viol, guitar
		if i%2 == 1 {
			first, second = guitar, viol
		}

		strings = append(strings, first[2*i], first[2*i+1], second[2*i])
	}

	return append(strings, playedStrings("wind", wind, drrSweep(), responses, 1, 2150000)...)
}

// TestStringCriterion scores the parts (a) to (d).
func TestStringCriterion(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and estimates 280 recordings")
	}

	viols, guitars, wind := stringTestSegments(t)
	cells := voiceCells(t, slices.Concat(
		stringTestDry(viols, guitars, wind), stringTestReverberant(viols, guitars, wind, sweepIRs(t))), true)

	row := func(name string, sel func(voiceCell) bool) voiceTally {
		n := tallyOf(cells, sel, voiceCell.borneOut)

		var gains []float64

		fell := 0

		for _, c := range cells {
			if sel(c) {
				gains = append(gains, c.Gain)

				if c.Gain < 0 {
					fell++
				}
			}
		}

		mean := 0.0
		for _, g := range gains {
			mean += g / float64(len(gains))
		}

		t.Logf("%-20s %3d recordings, %3d had an estimate, %3d of them lose it, %3d keep it | Split: mean %+.2f dB, least %+.2f dB, %d fall",
			name, n.all, n.fitted, n.refused, n.fitted-n.refused, mean, slices.Min(gains), fell)

		return n
	}
	set := func(names ...string) func(voiceCell) bool {
		return func(c voiceCell) bool { return slices.Contains(names, c.Set) }
	}

	dryGuitar, dryViol := row("dry guitar", set("dry guitar")), row("dry viol", set("dry viol"))
	strung, blown := row("reverberant strings", set("viol", "guitar")), row("wind", set("wind"))

	for _, name := range []string{"dry guitar", "dry viol", "dry wind"} {
		for ch := 1; ch <= 2; ch++ {
			row(name+[]string{", 1 ch", ", 2 ch"}[ch-1], func(c voiceCell) bool { return c.Set == name && c.Channels == ch })
		}
	}

	row("viol", set("viol"))
	row("guitar", set("guitar"))

	for _, c := range cells {
		switch dry := c.H == nil; {
		case dry && c.kept():
			logVoice(t, "dry, but has an estimate", c)
		case !dry && c.borneOut() && !c.kept():
			logVoice(t, "refused", c)
		}
	}

	others := blown

	for _, kind := range sparseKinds() {
		n := voiceTally{}

		for _, c := range drrSweepRun(t) {
			if drrCounts(c) && c.Kind == kind {
				cell := voiceCell{Estimate: c.Estimate}
				n = n.plus(tallyOf([]voiceCell{cell}, func(voiceCell) bool { return true }, voiceCell.borneOut))
			}
		}

		t.Logf("%-20s %3d recordings, %3d had an estimate, %3d of them lose it", kind, n.all, n.fitted, n.refused)
		others = others.plus(n)
	}

	voices := tallyOf(voiceSweepRun(t), func(voiceCell) bool { return true }, voiceCell.borneOut)
	t.Logf("%-20s %3d recordings, %3d had an estimate, %3d of them lose it", "voice", voices.all, voices.fitted, voices.refused)
	others = others.plus(voices)

	percent := func(a, b int) float64 { return 100 * float64(a) / float64(b) }
	kept := dryGuitar.fitted - dryGuitar.refused
	t.Logf("(a) %d of %d dry guitar phrases have an estimate, %.1f %% of at most 5", kept, dryGuitar.all, percent(kept, dryGuitar.all))
	t.Logf("(b) %d of %d dry viol segments lose their estimate, %.1f %% of at least 50", dryViol.refused, dryViol.fitted, percent(dryViol.refused, dryViol.fitted))
	t.Logf("(c) %d of %d reverberant strings lose their estimate, %.1f %% of at most 25", strung.refused, strung.fitted, percent(strung.refused, strung.fitted))
	t.Logf("(d) %d of %d other reverberant recordings lose their estimate, %.1f %% of at most 5", others.refused, others.fitted, percent(others.refused, others.fitted))
}
