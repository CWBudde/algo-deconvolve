package bench

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// The limits of package params for a source that rings: maxResidualDB and
// minUndershoot, and maxScatterOctaves for an estimate that no band confirms.
const (
	stringResidual   = -15.0
	stringUndershoot = 0.07
	stringScatter    = 0.55
)

// ringsAt repeats the decision of package params on an estimate that Agreement and
// Rest bear out, with other limits for the residual and the undershoot, and
// another limit in octaves for the scatter of the T60 where no band is read twice and
// more than one octave band has none. Pairs whose coherence decides are left out: they have no
// readings. Of two copies, which params reads as one channel, both are asked here.
func ringsAt(e *params.RoomEstimate, residual, undershoot, scatter float64) bool {
	if e.ModeResidual < residual && e.Undershoot > undershoot {
		return true
	}

	if !math.IsNaN(e.Agreement) {
		return false
	}

	for _, ch := range e.T60 {
		var octave []float64

		for _, b := range ch.Bands {
			if b.Status == params.StatusOK {
				octave = append(octave, math.Log2(b.T60))
			}
		}

		if len(octave) >= len(ch.Bands)-1 || (2*len(octave) > len(ch.Bands) && deviation(octave) <= scatter) {
			return false
		}
	}

	return true
}

// deviation returns the standard deviation of v.
func deviation(v []float64) float64 {
	mean, square := 0.0, 0.0
	for _, x := range v {
		mean += x / float64(len(v))
	}

	for _, x := range v {
		square += (x - mean) * (x - mean) / float64(len(v))
	}

	return math.Sqrt(square)
}

// longConditions returns responses that decay for 2.2 to 3.8 s, longer than all but two of
// drrDevelopment: six tails and two microphones in a hall. They share no seed, no flat
// T60 and no geometry with Grid or drrSweep.
func longConditions() []drrCondition {
	var out []drrCondition

	for i, c := range []struct {
		drr float64
		t60 []float64
	}{
		{-8.4, []float64{2.2}},
		{-3.6, []float64{2.7}},
		{-1.2, []float64{3.4}},
		{3.8, []float64{2.7}},
		{-6.2, []float64{3.8}},
		{1.4, []float64{3.3, 3.2, 3, 2.8, 2.5, 2.1, 1.7, 1.2}},
	} {
		out = append(out, drrCondition{
			Name: fmt.Sprintf("long%d_drr%+g", i, c.drr), Class: "tails", Step: c.drr,
			Tails: []TailConfig{{SampleRate: GridSampleRate, T60: c.t60, DRR: c.drr, PreDelay: 200, Gap: 0.006, Seed: int64(22000 + i)}},
		})
	}

	for i, receiver := range [][3]float64{{13, 8, 1.7}, {7, 6, 1.7}} {
		out = append(out, drrCondition{
			Name: []string{"hall_far", "hall_near"}[i], Class: "rooms", Step: math.NaN(),
			Room: &RoomConfig{
				SampleRate: GridSampleRate, Size: [3]float64{24, 14, 9}, Absorption: []float64{0.09}, Scattering: 0.4,
				Source: [3]float64{5, 5, 1.7}, Receivers: [][3]float64{receiver}, Seed: int64(22100 + i),
			},
		})
	}

	return out
}

// playedNotes returns every sparse kind of Dry twice, and hard notes four more times, in
// every response.
func playedNotes(conditions []drrCondition, responses []*IR, seed int64) []voiceSource {
	var out []voiceSource

	kinds := slices.Concat(sparseKinds(), sparseKinds(), slices.Repeat([]DryKind{DryNotesHard}, 4))

	for i, c := range conditions {
		for k, kind := range kinds {
			own, snr := seed+int64(100*i+k), []float64{40, 30, 60}[(i+k)%3]
			out = append(out, voiceSource{
				Set: "long " + kind.String(), Name: fmt.Sprintf("%s_%d_snr%g", c.Name, k, snr), H: responses[i], SNR: snr, Seed: own + 5000,
				Dry: func() ([]float64, error) {
					return Dry(DryConfig{Kind: kind, SampleRate: GridSampleRate, Duration: gridDuration, Seed: own})
				},
			})
		}
	}

	return out
}

// TestStringDevelopment shows the choice of the limits against ringing sources
// (docs/decisions.md item 2.8) on the development set of stringset_test.go: 225 dry recordings,
// 240 of strings and 40 of winds in the responses of drrDevelopment, and 136 of notes,
// clicks and viols in longConditions. The other kinds
// are those of TestVoiceDevelopment, which logs what this check takes from them. It
// needs the corpus and runs only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 60m -run TestStringDevelopment -v .
//
// All 94 dry guitar phrases, 24 of 29 dry viol segments and 1 of 2 dry winds that had an
// estimate lose it, of the reverberant recordings 17 of 114 guitars, 7 of 83 viols,
// 0 of 30 winds, 3 of 17 viols and 1 of 106 notes and clicks in the long responses. The
// residual alone refuses 14 of 14 soft notes there, and the rule of the bands without the
// scatter 13 of 44 hard ones.
func TestStringDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to show the choice of the limits against ringing sources")
	}

	viols, guitars, wind := stringDevelopmentSegments(t, gridDuration/2)
	responses := renderConditions(t, drrDevelopment())
	long := longConditions()
	hall := renderConditions(t, long)
	cells := voiceCells(t, slices.Concat(
		dryStrings("dry viol", viols, 2000000), dryStrings("dry guitar", guitars, 2010000), dryStrings("dry wind", wind, 2020000),
		playedStrings("viol", viols, drrDevelopment(), responses, 3, 2030000),
		playedStrings("guitar", guitars, drrDevelopment(), responses, 3, 2040000),
		playedStrings("wind", wind, drrDevelopment(), responses, 1, 2050000),
		playedNotes(long, hall, 2060000), playedStrings("long viol", viols, long, hall, 3, 2070000)), false)

	sets := []string{"dry guitar", "dry viol", "dry wind", "viol", "guitar", "wind", "long viol"}
	for _, kind := range sparseKinds() {
		sets = append(sets, "long "+kind.String())
	}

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
		name                          string
		residual, undershoot, scatter float64
	}{
		{"as chosen", stringResidual, stringUndershoot, stringScatter},
		{"residual -13 dB", -13, stringUndershoot, stringScatter},
		{"residual -17 dB", -17, stringUndershoot, stringScatter},
		{"undershoot 0.05", stringResidual, 0.05, stringScatter},
		{"undershoot 0.10", stringResidual, 0.10, stringScatter},
		{"residual alone", stringResidual, -1, stringScatter},
		{"undershoot alone", 1, stringUndershoot, stringScatter},
		{"scatter 0.45", stringResidual, stringUndershoot, 0.45},
		{"scatter 0.65", stringResidual, stringUndershoot, 0.65},
		{"bands alone, any scatter", stringResidual, stringUndershoot, -1},
		{"without the rule of the bands", stringResidual, stringUndershoot, math.Inf(1)},
	} {
		counts := map[string][2]int{}

		for _, c := range read {
			n := counts[c.Set]
			n[1]++

			if ringsAt(c.Estimate, alt.residual, alt.undershoot, alt.scatter) {
				n[0]++
			}

			counts[c.Set] = n
		}

		t.Logf("%-30s refused of those with readings: %v", alt.name, counts)
	}

	for _, c := range read {
		if ringsAt(c.Estimate, stringResidual, stringUndershoot, stringScatter) == c.kept() {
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
// asserts nothing and runs only with ALGO_DECONVOLVE_CALIBRATE=1. Of 90 dry strings at
// most 2 change with the check, 8 viols and 5 guitars without it; of 80 reverberant ones
// at most 7, with it and without it.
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
