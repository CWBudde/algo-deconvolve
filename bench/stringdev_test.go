package bench

import (
	"cmp"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// The limits of package params for a source that rings: maxResidualDB and
// minUndershoot.
const (
	stringResidual   = -15.0
	stringUndershoot = 0.07
)

// ringsAt repeats the decision of package params on an estimate that Agreement and
// Rest bear out, with other limits for the residual and the undershoot, and with
// or without the rule that an estimate without a band read twice needs a T60 in every
// octave band but one. Pairs whose coherence decides are left out: they have no
// readings.
func ringsAt(e *params.RoomEstimate, residual, undershoot float64, bands bool) bool {
	if e.ModeResidual < residual && e.Undershoot > undershoot {
		return true
	}

	if !bands || !math.IsNaN(e.Agreement) {
		return false
	}

	for _, ch := range e.T60 {
		found := 0

		for _, b := range ch.Bands {
			if b.Status == params.StatusOK {
				found++
			}
		}

		if found >= len(ch.Bands)-1 {
			return false
		}
	}

	return true
}

// TestStringDevelopment shows the choice of the limits against ringing sources
// (PLAN item 2.8) on the development set of stringset_test.go: 225 dry recordings,
// 240 of strings and 40 of winds in the responses of drrDevelopment. The other kinds
// are those of TestVoiceDevelopment, which logs what this check takes from them. It
// needs the corpus and runs only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 60m -run TestStringDevelopment -v .
func TestStringDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to show the choice of the limits against ringing sources")
	}

	viols, guitars, wind := stringDevelopmentSegments(t, gridDuration/2)
	responses := renderConditions(t, drrDevelopment())
	cells := voiceCells(t, slices.Concat(
		dryStrings("dry viol", viols, 2000000), dryStrings("dry guitar", guitars, 2010000), dryStrings("dry wind", wind, 2020000),
		playedStrings("viol", viols, drrDevelopment(), responses, 3, 2030000),
		playedStrings("guitar", guitars, drrDevelopment(), responses, 3, 2040000),
		playedStrings("wind", wind, drrDevelopment(), responses, 1, 2050000)), false)

	sets := []string{"dry guitar", "dry viol", "dry wind", "viol", "guitar", "wind"}
	in := func(set string, ch int) func(voiceCell) bool {
		return func(c voiceCell) bool { return c.Set == set && (ch == 0 || len(c.Estimate.T60) == ch) }
	}

	for _, set := range sets {
		for ch := range 3 {
			n := tallyOf(cells, in(set, ch), voiceCell.borneOut)
			t.Logf("%-10s %-8s %3d recordings, %3d had an estimate, %3d of them lose it",
				set, []string{"", "1 ch", "2 ch"}[ch], n.all, n.fitted, n.refused)
		}
	}

	// The recordings on which the readings decide: those with one channel, and pairs
	// whose coherence proves neither a room nor a dry source.
	read := slices.DeleteFunc(slices.Clone(cells), func(c voiceCell) bool { return math.IsNaN(c.Estimate.Undershoot) })

	for _, alt := range []struct {
		name                 string
		residual, undershoot float64
		bands                bool
	}{
		{"as chosen", stringResidual, stringUndershoot, true},
		{"residual -13 dB", -13, stringUndershoot, true},
		{"residual -17 dB", -17, stringUndershoot, true},
		{"undershoot 0.05", stringResidual, 0.05, true},
		{"undershoot 0.10", stringResidual, 0.10, true},
		{"residual alone", stringResidual, -1, true},
		{"undershoot alone", 1, stringUndershoot, true},
		{"without the rule of the bands", stringResidual, stringUndershoot, false},
	} {
		counts := map[string][2]int{}

		for _, c := range read {
			n := counts[c.Set]
			n[1]++

			if ringsAt(c.Estimate, alt.residual, alt.undershoot, alt.bands) {
				n[0]++
			}

			counts[c.Set] = n
		}

		t.Logf("%-30s refused of those with readings: %v", alt.name, counts)
	}

	for _, c := range read {
		if ringsAt(c.Estimate, stringResidual, stringUndershoot, true) == c.kept() {
			t.Errorf("%s %s: %v; the limits named here are not those of package params", c.Set, c.Name, c.Estimate.Status)
		}
	}

	nearest := func(note string, dry bool, value func(*params.RoomEstimate) float64) {
		var side []voiceCell

		for _, c := range read {
			if (c.H == nil) == dry && (c.Set == "dry guitar" || !dry) && c.Estimate.ModeResidual < stringResidual && (dry || c.kept()) {
				side = append(side, c)
			}
		}

		slices.SortFunc(side, func(a, b voiceCell) int { return cmp.Compare(value(a.Estimate), value(b.Estimate)) })

		for _, c := range side[:min(3, len(side))] {
			logVoice(t, note, c)
		}
	}

	nearest("nearest dry guitar by the undershoot", true, func(e *params.RoomEstimate) float64 { return e.Undershoot })
	nearest("nearest dry guitar by the residual", true, func(e *params.RoomEstimate) float64 { return -e.ModeResidual })
	nearest("nearest reverberant recording by the undershoot", false, func(e *params.RoomEstimate) float64 { return -e.Undershoot })

	for _, c := range cells {
		if c.H == nil && c.kept() {
			logVoice(t, "dry, but has an estimate", c)
		}
	}

	guitar := tallyOf(cells, in("dry guitar", 0), voiceCell.borneOut)
	viol := tallyOf(cells, in("dry viol", 0), voiceCell.borneOut)
	strung := tallyOf(cells, in("viol", 0), voiceCell.borneOut).plus(tallyOf(cells, in("guitar", 0), voiceCell.borneOut))

	if 20*(guitar.fitted-guitar.refused) > guitar.all || 2*viol.refused < viol.fitted || 4*strung.refused > strung.fitted {
		t.Errorf("dry guitar %v, dry viol %v, reverberant strings %v: the criterion fails on the development set", guitar, viol, strung)
	}
}

// TestStringStability reports how often the decision on a string of the development
// set changes with its level and its length, as TestVoiceStability does for voices. It
// asserts nothing and runs only with ALGO_DECONVOLVE_CALIBRATE=1.
func TestStringStability(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to measure the stability of the decision")
	}

	viols, guitars, _ := stringDevelopmentSegments(t, gridDuration)
	responses := renderConditions(t, drrDevelopment())

	logStability(t, []string{"dry viol", "dry guitar", "viol", "guitar"}, map[string][]voiceSource{
		"dry viol":   dryStrings("dry viol", viols, 2000000),
		"dry guitar": dryStrings("dry guitar", guitars[:16], 2010000),
		"viol":       playedStrings("viol", viols, drrDevelopment(), responses, 1, 2030000),
		"guitar":     playedStrings("guitar", guitars, drrDevelopment(), responses, 1, 2040000),
	}, voiceCell.borneOut)
}
