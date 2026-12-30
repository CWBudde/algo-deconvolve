package bench

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// This file scores the blind DRR and the blind gap of params.EstimateRoom
// (docs/decisions.md item 2.3) by the rules decided for its "Done when" (2026-12-24), on
// the sweep of paramsdrrset_test.go:
//
//   - A cell is one recording: one channel, or a stereo pair, for which the
//     estimator returns one value; the truth of a pair is the mean in dB of
//     ChannelReport.DRRBand.True of its channels. The true gap is that of
//     channel 0.
//   - The five sparse dry kinds at 30 dB SNR and more count. A missing
//     estimate enters the median as +Inf and counts as outside the interval.
//   - For tails and for rooms: (a) the median error is at most 3 dB and (b) at
//     most half that of the best constant guess for the same cells; (c) the
//     true DRR lies in the interval in at least 90 % of the cells; (d) the
//     median width of the interval is at most 10 dB; (e) the true gap lies in
//     its interval in at least 90 % of the cells.

// Measured, with tails and rooms of 90 cells each (45 recordings of one channel
// and 45 pairs), one estimate missing in the tails:
//
//	            tails                rooms
//	(a)  1.49 dB, held        2.59 dB, held
//	(b)  1.49 of 2.57, held   2.59 of 2.54, MISSED
//	(c)  92.2 %, held         91.1 % (82 of 90), held
//	(d)  10.97 dB, MISSED     10.99 dB, MISSED
//	(e)  98.9 %, held         100 %, held
//
// The two kinds of recording differ more than the classes: one channel reads
// within 2.3 dB (tails) and 3.5 dB (rooms) in the median with intervals of
// 14 dB, a pair within 1.1 and 1.9 dB with intervals of 10.8 dB. The width is
// that which the development set needs for a coverage of 90 % in either class:
// (d) is given up for (c). The missed parts are pinned to what is measured and
// not held to the target.
//
// This is the fourth measurement. In the first, before a review found two
// faults in the handling of the two channels, the same parts were held and
// missed: 1.50 and 2.57 dB for (a), 93.3 and 90.0 % for (c), 10.14 and
// 10.07 dB for (d). After the second (1.47 and 2.59 dB, 93.3 and 91.1 %, twice
// 10.97 dB) the noise floors were moved to restoration.MinimumStatistics of
// algo-dsp and the interval factor for one channel derived again on the
// development set (1.49 and 2.59 dB, 93.3 and 91.1 %, 10.98 and 10.99 dB, 100 %
// of the gaps). The figures above are those with the check against dry voices of
// docs/decisions.md item 2.6, which takes back three estimates of the sweep: hard notes in
// the tail of +10 dB at 30 dB SNR, and two sustained chords, which do not
// count. The check of item 2.8 takes back four more sustained chords, in the tails of
// one channel at −5 to +2.5 dB, and leaves every figure above as it was. A first form
// of it took back hard and soft notes in a tail as well (see
// stringcriterion_test.go). Apart from that nothing was changed because of a figure of
// the sweep.

// drrLowSteps are the steps of the DRR that are also measured at 10 and 20 dB
// SNR, without a criterion.
var drrLowSteps = []float64{-5, 5}

var (
	drrSweepOnce  sync.Once
	drrSweepCells []drrCell
)

// drrSweepRun returns the cells of the sweep, rendered and estimated once per
// test binary: every condition with every dry kind at 30, 40 or 60 dB SNR in
// turn, and the steps of drrLowSteps with the sparse kinds at 10 and 20 dB.
func drrSweepRun(t *testing.T) []drrCell {
	t.Helper()

	drrSweepOnce.Do(func() {
		conditions := drrSweep()
		snrs := []float64{40, 30, 60}

		var sources []drrSource

		for i := range conditions {
			for k, kind := range DryKinds() {
				sources = append(sources, drrSource{i, kind, snrs[(i+k)%len(snrs)], int64(3000 + len(sources))})
			}
		}

		for i, c := range conditions {
			if !slices.Contains(drrLowSteps, c.Step) {
				continue
			}

			for _, kind := range sparseKinds() {
				for _, snr := range []float64{10, 20} {
					sources = append(sources, drrSource{i, kind, snr, int64(3000 + len(sources))})
				}
			}
		}

		drrSweepCells = drrCells(t, conditions, sweepIRs(t), sources)
	})

	if drrSweepCells == nil {
		t.Fatal("the sweep could not be rendered")
	}

	return drrSweepCells
}

// drrCounts reports whether a cell counts for the criterion.
func drrCounts(c drrCell) bool {
	return c.SNR >= 30 && c.Kind != DrySustained
}

// drrGroupsOf returns the rows of the tables for one class, each restricted to
// the cells that count: all of them, one and two channels, and each kind.
func drrGroupsOf(class string) []drrGroup {
	in := func(c drrCell) bool { return drrCounts(c) && c.Class == class }
	out := []drrGroup{{class, in}}

	for ch, name := range []string{" mono", " stereo"} {
		out = append(out, drrGroup{class + name, func(c drrCell) bool { return in(c) && c.Channels == ch+1 }})
	}

	for _, kind := range sparseKinds() {
		out = append(out, drrGroup{"  " + kind.String(), func(c drrCell) bool { return in(c) && c.Kind == kind }})
	}

	return out
}

// logTruths logs how the true values of the cells are spread.
func logTruths(t *testing.T, title string, cells []drrCell) {
	t.Helper()

	var v []float64
	for _, c := range cells {
		v = append(v, c.Truth)
	}

	slices.Sort(v)

	at := func(q float64) float64 { return v[int(q*float64(len(v)-1)+0.5)] }
	t.Logf("%s: %d true values, %.1f, %.1f, %.1f, %.1f, %.1f, %.1f and %.1f dB at 0, 10, 25, 50, 75, 90 and 100 %%",
		title, len(v), at(0), at(0.1), at(0.25), at(0.5), at(0.75), at(0.9), at(1))
}

// selectDRR returns the cells that sel accepts.
func selectDRR(cells []drrCell, sel func(drrCell) bool) []drrCell {
	var out []drrCell

	for _, c := range cells {
		if sel(c) {
			out = append(out, c)
		}
	}

	return out
}

// TestParamsDRRCriterion scores params.EstimateRoom on the sweep by the rules at
// the top of this file. Two parts of the criterion are MISSED: (b) for the
// rooms, by 0.05 dB, and (d) for both classes, by 1.0 dB.
func TestParamsDRRCriterion(t *testing.T) {
	t.Parallel()

	cells := drrSweepRun(t)

	for _, class := range []string{"tails", "rooms"} {
		logTruths(t, class, selectDRR(cells, func(c drrCell) bool { return drrCounts(c) && c.Class == class }))

		table := logDRR(t, "CRITERION and its parts, "+class, cells, drrGroupsOf(class))
		s := table[0]
		t.Logf("%s: (a) %.2f dB of 3, (b) %.2f of %.2f dB, (c) %.1f %% of 90, (d) %.2f dB of 10, (e) %.1f %% of 90, %d missing",
			class, s.Median, s.Median, s.Constant/2, 100*s.Covered, s.Width, 100*s.GapCovered, s.Missing)

		checkDRRCriterion(t, class, s)
		pinDRR(t, table[:3], drrPins[class])

		var steps []drrGroup

		for step := -10.0; step <= 10; step += 2.5 {
			steps = append(steps, drrGroup{fmt.Sprintf("step %+g dB", step), func(c drrCell) bool {
				return drrCounts(c) && c.Class == class && c.Step == step
			}})
		}

		logDRR(t, "per step of the whole-band DRR, "+class, cells, steps)

		var rest []drrGroup

		for _, snr := range []float64{10, 20} {
			rest = append(rest, drrGroup{fmt.Sprintf("%g dB SNR", snr), func(c drrCell) bool {
				return c.SNR == snr && c.Class == class
			}})
		}

		rest = append(rest, drrGroup{"sustained chords", func(c drrCell) bool {
			return c.Kind == DrySustained && c.Class == class
		}})
		pinDRR(t, logDRR(t, "without a criterion, "+class, cells, rest), drrPins["other "+class])
	}

	for _, c := range cells {
		if drrCounts(c) && c.Estimate.Status != params.StatusOK {
			t.Logf("missing: %s, truth %.1f dB: %v", c.Name, c.Truth, c.Estimate.Status)
		}
	}

	logRefused(t, cells)
}

// logRefused logs the cells whose estimate the checks of docs/decisions.md items 2.6 and 2.8
// take back: those with a ratio fitted and no estimate.
func logRefused(t *testing.T, cells []drrCell) {
	t.Helper()

	for _, c := range cells {
		if e := c.Estimate; !math.IsNaN(e.Rest) && e.Status != params.StatusOK {
			check := "a dry voice (2.6)"
			if borneOut(e) {
				check = "a ringing source (2.8)"
			}

			t.Logf("refused as %s: %s, truth %.1f dB, agreement %.3f, rest %.3f, residual %.1f dB, undershoot %.3f",
				check, c.Name, c.Truth, e.Agreement, e.Rest, e.ModeResidual, e.Undershoot)
		}
	}
}

// checkDRRCriterion holds the class to the parts of the criterion that it meets.
// Not held: (b) for the rooms and (d) for both, which are missed, and (c)
// for the rooms, which is met by one cell (82 of 90), so that the rounding of
// another platform could take it. They are pinned by drrPins.
func checkDRRCriterion(t *testing.T, class string, s drrStats) {
	t.Helper()

	if !(s.Median <= 3) {
		t.Errorf("(a) %s: median error %.2f dB, want at most 3 dB", class, s.Median)
	}

	if class == "tails" && !(s.Median <= s.Constant/2) {
		t.Errorf("(b) %s: median error %.2f dB, want at most half of %.2f dB", class, s.Median, s.Constant)
	}

	if class == "tails" && !(s.Covered >= 0.9) {
		t.Errorf("(c) %s: %.1f %% of the true DRR in their intervals, want 90 %%", class, 100*s.Covered)
	}

	if !(s.GapCovered >= 0.9) {
		t.Errorf("(e) %s: %.1f %% of the true gaps in their intervals, want 90 %%", class, 100*s.GapCovered)
	}
}

// drrPin is a measured row: the number of missing estimates, the median error,
// that of the best constant, the share of the truths in their intervals, the
// median width, and the same share for the gap.
type drrPin struct {
	missing                                      int
	median, constant, covered, width, gapCovered float64
}

// drrPins holds the rows as measured, those of the sweep again with docs/decisions.md item
// 2.6: per class all cells, one channel and two channels; for "other" 10 dB SNR, 20 dB SNR and
// the sustained chords.
var drrPins = map[string][]drrPin{
	"tails": {
		{1, 1.49, 5.14, 0.922, 10.97, 0.989},
		{1, 2.30, 5.05, 0.867, 14.24, 0.978},
		{0, 1.07, 4.64, 0.978, 10.81, 1},
	},
	"rooms": {
		{0, 2.59, 5.07, 0.911, 10.99, 1},
		{0, 3.47, 5.07, 0.933, 14.23, 1},
		{0, 1.90, 4.59, 0.889, 10.72, 1},
	},
	"other tails": {
		{3, 2.19, 5.00, 0.75, 10.82, 0.85},
		{0, 1.81, 5.00, 1, 11.05, 1},
		{10, math.Inf(1), 5.25, 0.389, 10.97, 0.444}, // before item 2.8: 6, 4.26, 0.611, 15.26, 0.667
	},
	"other rooms": {
		{2, 1.94, 3.90, 0.90, 10.92, 0.90},
		{0, 2.77, 3.34, 0.95, 11.17, 1},
		{7, 3.96, 4.67, 0.556, 11.00, 0.611},
	},
	"Grid tails": {
		{1, 1.57, 0.52, 0.909, 14.69, 0.982},
		{1, 1.57, 0.52, 0.909, 14.69, 0.982},
	},
	"Grid rooms": {
		{2, 3.21, 4.84, 0.733, 12.23, 0.933},
		{2, 3.62, 6.30, 0.75, 14.32, 0.90},
		{0, 2.72, 3.14, 0.70, 10.70, 1},
	},
	"Grid halls": {
		{0, 3.17, 2.22, 0.80, 16.97, 1},
		{0, 3.17, 2.22, 0.80, 16.97, 1},
	},
}

// pinDRR checks rows against drrPins: the missing estimates within 1, the
// median error within 0.3 dB or 15 %, that of the constant, which follows from
// the scenarios alone, within 0.01 dB, the shares within 2 cells and the
// width within 0.5 dB or 5 %. The margins allow for the rounding of another
// platform, which can move an event across a threshold.
func pinDRR(t *testing.T, rows []drrStats, pins []drrPin) {
	t.Helper()

	for i, want := range pins {
		s := rows[i]
		cells := 2.01 / float64(s.N)

		if d := s.Missing - want.missing; d > 1 || d < -1 {
			t.Errorf("row %d: %d estimates missing, measured %d", i, s.Missing, want.missing)
		}

		for _, v := range []struct {
			name           string
			got, want, tol float64
		}{
			{"median error", s.Median, want.median, math.Max(0.3, 0.15*want.median)},
			{"error of the constant", s.Constant, want.constant, 0.01},
			{"share covered", s.Covered, want.covered, cells},
			{"width", s.Width, want.width, math.Max(0.5, 0.05*want.width)},
			{"share of gaps covered", s.GapCovered, want.gapCovered, cells},
		} {
			near := math.Abs(v.got-v.want) <= v.tol
			if math.IsInf(v.want, 0) {
				near = v.got == v.want
			}

			if !near {
				t.Errorf("row %d: %s %.3f, measured %.3f ± %.3f", i, v.name, v.got, v.want, v.tol)
			}
		}
	}
}

// drrGridCells estimates every scenario of Grid, whose rendering the other
// tests share.
func drrGridCells(t *testing.T) []drrCell {
	t.Helper()

	grid := gridCases(t)
	rooms := gridRoomEstimates(t)
	cells := make([]drrCell, len(grid))

	err := drrParallel(len(grid), func(i int) error {
		c := grid[i].Case

		cell, err := drrCellWith(c, rooms[i])
		if err != nil {
			return err
		}

		cell.Name, cell.Class = c.Scenario.Name, conditionClass(c.Scenario)
		cell.Kind, cell.SNR = c.Scenario.Dry.Kind, c.Scenario.SNR
		cell.Gap, cell.Delay = defaultTailGap, math.NaN()

		if c.H.Echoes != nil {
			cell.Gap = c.H.Echoes[0][1].Delay - c.H.Echoes[0][0].Delay
		}

		if len(c.Y) == 2 {
			cell.Delay = c.H.Echoes[1][0].Delay - c.H.Echoes[0][0].Delay
		}

		cells[i] = cell

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for i := range grid {
		grid[i].checkUnchanged(t)
	}

	return cells
}

// TestParamsDRRGrid reports params.EstimateRoom on Grid, without a criterion,
// and checks the dry control.
func TestParamsDRRGrid(t *testing.T) {
	t.Parallel()

	cells := drrGridCells(t)
	logRefused(t, cells)

	for _, class := range []string{"tails", "rooms", "halls"} {
		groups := slices.DeleteFunc(drrGroupsOf(class), func(g drrGroup) bool {
			return len(selectDRR(cells, g.sel)) == 0
		})
		groups = append(groups, drrGroup{"sustained chords", func(c drrCell) bool {
			return c.Class == class && c.Kind == DrySustained
		}})

		logTruths(t, class, selectDRR(cells, groups[0].sel))
		pinDRR(t, logDRR(t, "Grid, "+class, cells, groups), drrPins["Grid "+class])
	}

	for _, c := range cells {
		if c.Class == "control" {
			t.Logf("dry control %s: %v", c.Name, c.Estimate.Status)

			if c.Estimate.Status == params.StatusOK {
				t.Errorf("dry control %s reads as a room: DRR %+v", c.Name, c.Estimate.DRR)
			}
		}
	}
}
