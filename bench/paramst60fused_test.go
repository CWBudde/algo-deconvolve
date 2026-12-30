package bench

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"
)

// This file scores the second blind T60 estimator of package params,
// EstimateT60Distribution, and the fusion of the two, FuseT60 (docs/decisions.md item 2.2),
// next to EstimateT60 alone, on the cells of paramst60_test.go. The rules
// decided for its "Done when" (2026-12-22):
//
//   - The cells that count are those of the criterion of item 2.1: the five
//     sparse dry kinds, 30 dB SNR and more, bands that the source excites over
//     half their width, a truth that is finite and not filter-limited.
//   - Each class (tails, rooms, halls) has one median of |estimate −
//     truth|/truth over its counted cells of all bands. A missing estimate
//     enters it as +Inf.
//   - In each class the fused median is at most 1 percentage point above the
//     smaller of the medians of the two single estimates.
//   - The target of item 2.1, a median of at most 10 % per octave band, is
//     measured on the fused estimate as a result of its own.

// t60Estimators names the three estimates of a cell in the order of the
// tables, and picks each as t60Cell.Estimate, which the helpers of
// paramst60_test.go read.
var t60Estimators = []struct {
	name string
	pick func(t60Cell) float64
}{
	{"decays (2.1)", func(c t60Cell) float64 { return c.Estimate }},
	{"distribution (2.2)", func(c t60Cell) float64 { return c.Distribution }},
	{"fused", func(c t60Cell) float64 { return c.Fused }},
}

// t60Classes are the classes of the criterion of item 2.2.
var t60Classes = []string{"tails", "rooms", "halls"}

// t60Counted reports whether a cell counts for the criterion.
func t60Counted(c t60Cell) bool {
	return c.sparse() && c.SNR >= 30 && c.counts(t60Threshold)
}

// t60Side returns the statistics of the cells that sel accepts for each of
// t60Estimators.
func t60Side(cells []t60Cell, sel func(t60Cell) bool) []t60Stats {
	out := make([]t60Stats, len(t60Estimators))

	for i, e := range t60Estimators {
		var in []t60Cell

		for _, c := range cells {
			if sel(c) {
				c.Estimate = e.pick(c)
				in = append(in, c)
			}
		}

		out[i] = summariseT60(in)
	}

	return out
}

// t60Group is a named selection of cells, one row of a table.
type t60Group struct {
	name string
	sel  func(t60Cell) bool
}

// logT60Sides logs one row per group with the three estimates side by side
// and returns the statistics by row.
func logT60Sides(t *testing.T, title string, cells []t60Cell, groups []t60Group) [][]t60Stats {
	t.Helper()

	var b strings.Builder

	fmt.Fprintf(&b, "%s: median |error|, signed median, largest, missing\n  %-12s %5s", title, "", "cells")

	for _, e := range t60Estimators {
		fmt.Fprintf(&b, " | %-31s", e.name)
	}

	out := make([][]t60Stats, len(groups))

	for g, group := range groups {
		out[g] = t60Side(cells, group.sel)

		fmt.Fprintf(&b, "\n  %-12s %5d", group.name, out[g][0].N)

		for _, s := range out[g] {
			fmt.Fprintf(&b, " | %6.2f%% %+6.1f%% %7.1f%% %6d", 100*s.Median, 100*s.Signed, 100*s.Largest, s.Misses)
		}
	}

	t.Log(b.String())

	return out
}

// t60ByClass, t60ByBand and t60ByKind return the groups of the tables, each
// restricted to the cells that sel accepts.
func t60ByClass(sel func(t60Cell) bool) []t60Group {
	var out []t60Group
	for _, class := range t60Classes {
		out = append(out, t60Group{class, func(c t60Cell) bool { return sel(c) && c.Class == class }})
	}

	return out
}

func t60ByBand(centres []float64, sel func(t60Cell) bool) []t60Group {
	var out []t60Group
	for k, f := range centres {
		out = append(out, t60Group{fmt.Sprintf("%.0f Hz", f), func(c t60Cell) bool { return sel(c) && c.Band == k }})
	}

	return out
}

func t60ByKind(sel func(t60Cell) bool) []t60Group {
	var out []t60Group
	for _, kind := range DryKinds() {
		out = append(out, t60Group{kind.String(), func(c t60Cell) bool { return sel(c) && c.Kind == kind }})
	}

	return out
}

// t60Column returns column i of a table of logT60Sides.
func t60Column(table [][]t60Stats, i int) []t60Stats {
	out := make([]t60Stats, len(table))
	for g := range table {
		out[g] = table[g][i]
	}

	return out
}

// t60Thirds sorts the cells by confidence, cuts them into three equal parts
// and returns the statistics of the fused estimate in each, the least
// confident first.
func t60Thirds(t *testing.T, title string, cells []t60Cell) [3]t60Stats {
	t.Helper()

	var in []t60Cell

	for _, c := range cells {
		if t60Counted(c) {
			c.Estimate = c.Fused
			in = append(in, c)
		}
	}

	// Stable, so that equal values keep the order of the cells.
	sort.SliceStable(in, func(i, j int) bool { return in[i].Confidence < in[j].Confidence })

	var out [3]t60Stats

	for i := range out {
		part := in[i*len(in)/3 : (i+1)*len(in)/3]
		out[i] = summariseT60(part)
		t.Logf("%s, confidence %.3f to %.3f: %d cells, median error %.1f %%, largest %.1f %%, %d missing",
			title, part[0].Confidence, part[len(part)-1].Confidence, out[i].N, 100*out[i].Median, 100*out[i].Largest, out[i].Misses)
	}

	return out
}

// TestParamsT60Fused scores the two estimators and their fusion on Grid by
// the rules at the top of this file and pins what it measures.
func TestParamsT60Fused(t *testing.T) {
	t.Parallel()

	cells := t60Grid(t).Cells
	centres := t60Centres(cells)

	classes := logT60Sides(t, "CRITERION, per class", cells, t60ByClass(t60Counted))
	bands := logT60Sides(t, "per band", cells, t60ByBand(centres, t60Counted))

	logT60Sides(t, "per dry kind, SNR ≥ 30 dB", cells, t60ByKind(func(c t60Cell) bool {
		return c.SNR >= 30 && c.counts(t60Threshold)
	}))

	for _, snr := range []float64{10, 20} {
		logT60Sides(t, fmt.Sprintf("per band at %g dB SNR (no criterion)", snr), cells,
			t60ByBand(centres, func(c t60Cell) bool { return c.sparse() && c.SNR == snr && c.counts(t60Threshold) }))
	}

	for _, c := range cells {
		if c.Class == "control" {
			t.Logf("dry control %s %.0f Hz: decays %.3f s, distribution %.3f s, fused %.3f s, confidence %.2f",
				c.Scenario, c.Center, c.Estimate, c.Distribution, c.Fused, c.Confidence)
		}
	}

	thirds := t60Thirds(t, "Grid", cells)

	// The criterion of item 2.2, HELD in every class. Measured medians
	// (2.1, 2.2, fused): tails 4.21, 5.19 and 3.45 %, rooms 10.88, 15.04
	// and 10.57 %, halls 21.32, 9.15 and 8.67 %.
	for i, class := range t60Classes {
		best := math.Min(classes[i][0].Median, classes[i][1].Median)
		if !(classes[i][2].Median <= best+0.01) {
			t.Errorf("criterion, %s: fused median %.2f %%, want at most 1 point above %.2f %%", class, 100*classes[i][2].Median, 100*best)
		}
	}

	pinT60Sides(t, "class", t60Classes, classes, [][]float64{
		{0.0421, 0.1088, 0.2132}, {0.0519, 0.1504, 0.0915}, {0.0345, 0.1057, 0.0867},
	}, [][]int{{43, 24, 41}, {9, 10, 14}, {7, 4, 7}})

	// The 10 % target of item 2.1 on the fused estimate: MISSED at 250 Hz
	// (11.8 %) and held in the seven other bands. At 125 Hz it is held by
	// 0.2 points only, which the rounding of another platform can take, so
	// that band is pinned and not held to 10 % here.
	for k, s := range t60Column(bands, 2) {
		if k != 1 && k != 2 && !(s.Median <= 0.10) {
			t.Errorf("fused, %.0f Hz: median error %.1f %%, want at most 10 %%", centres[k], 100*s.Median)
		}
	}

	pinT60Sides(t, "band", t60BandNames(centres), bands, [][]float64{
		{0.1509, 0.1353, 0.1090, 0.0769, 0.0497, 0.0417, 0.0409, 0.0338},
		{0.0721, 0.1180, 0.1143, 0.1106, 0.1244, 0.1141, 0.0459, 0.0059},
		{0.0624, 0.0981, 0.1180, 0.0780, 0.0538, 0.0638, 0.0364, 0.0070},
	}, [][]int{
		{21, 21, 16, 14, 10, 10, 15, 1},
		{0, 1, 8, 11, 10, 2, 1, 0},
		{0, 0, 7, 6, 4, 1, 0, 0},
	})

	// The confidence value orders the errors: measured 17.9, 8.4 and 1.3 %
	// from the least to the most confident third. Single cells of the most
	// confident third are still far off (up to 311 %): there the source
	// itself decays, and both estimators read it.
	if !(thirds[2].Median <= 0.03 && thirds[1].Median <= 0.12 && thirds[0].Median >= 0.14) {
		t.Errorf("median error by confidence, least to most: %.1f, %.1f and %.1f %%, measured 17.9, 8.4 and 1.3 %%",
			100*thirds[0].Median, 100*thirds[1].Median, 100*thirds[2].Median)
	}
}

// t60BandNames names the bands of a table.
func t60BandNames(centres []float64) []string {
	out := make([]string, len(centres))
	for k, f := range centres {
		out[k] = fmt.Sprintf("%.0f Hz", f)
	}

	return out
}

// pinT60Sides checks a table of logT60Sides against the medians and the
// missing estimates measured when the test was written, given per estimator
// and row, with the margins of pinT60.
func pinT60Sides(t *testing.T, label string, rows []string, table [][]t60Stats, medians [][]float64, misses [][]int) {
	t.Helper()

	for i, e := range t60Estimators {
		for g, s := range t60Column(table, i) {
			pinT60Row(t, fmt.Sprintf("%s, %s, %s", e.name, label, rows[g]), s, medians[i][g], misses[i][g])
		}
	}
}

// TestParamsT60FusedGuard scores the same on the guard set of item 2.1
// (t60GuardScenarios), which was run only after every parameter of the second
// estimator and of the fusion was fixed, next to the tails of Grid, and
// compares the gap between the two with the scatter between the seed groups.
func TestParamsT60FusedGuard(t *testing.T) {
	t.Parallel()

	groups := t60Guard(t)

	var pooled []t60Cell
	for _, run := range groups {
		pooled = append(pooled, run.Cells...)
	}

	centres := t60Centres(groups[0].Cells)
	all := logT60Sides(t, "guard set, all bands", pooled, []t60Group{{"tails", t60Counted}})
	bands := logT60Sides(t, "guard set, per band", pooled, t60ByBand(centres, t60Counted))

	logT60Sides(t, "guard set, per dry kind", pooled, t60ByKind(func(c t60Cell) bool {
		return c.SNR >= 30 && c.counts(t60Threshold)
	}))
	thirds := t60Thirds(t, "guard set", pooled)

	tails := func(c t60Cell) bool { return t60Counted(c) && c.Class == "tails" }
	grid := t60Grid(t).Cells

	for _, row := range append([]t60Group{{"all bands", t60Counted}}, t60ByBand(centres, t60Counted)...) {
		guard := t60Side(pooled, row.sel)
		onGrid := t60Side(grid, func(c t60Cell) bool { return row.sel(c) && tails(c) })

		for i, e := range t60Estimators {
			lo, hi := math.Inf(1), math.Inf(-1)

			for _, run := range groups {
				m := t60Side(run.Cells, row.sel)[i].Median
				lo, hi = math.Min(lo, m), math.Max(hi, m)
			}

			gap, flag := math.Abs(guard[i].Median-onGrid[i].Median), ""
			if !(gap <= hi-lo) {
				flag = ": MORE than the scatter"
			}

			t.Logf("%-9s %-18s guard %6.2f %%, Grid tails %6.2f %%, gap %5.2f, seed groups %5.2f to %5.2f (scatter %5.2f)%s",
				row.name, e.name, 100*guard[i].Median, 100*onGrid[i].Median, 100*gap, 100*lo, 100*hi, 100*(hi-lo), flag)
		}
	}

	// Measured over 404 cells in all bands: 5.59 % (2.1), 5.53 % (2.2) and
	// 4.82 % (fused). The fused medians are below 10 % in every band. The
	// fused median lies 1.37 points above that of the tails of Grid, more
	// than the scatter of 1.22 points between the seed groups (4.40 to
	// 5.62 %); per band the fused gap exceeds the scatter only at 8 kHz, by
	// 0.04 points.
	pinT60Sides(t, "guard", []string{"all bands"}, all,
		[][]float64{{0.0559}, {0.0553}, {0.0482}}, [][]int{{35}, {7}, {0}})
	pinT60Sides(t, "guard", t60BandNames(centres), bands, [][]float64{
		{0.1165, 0.1129, 0.0603, 0.1163, 0.0346, 0.0237, 0.0379, 0.0024},
		{0.0513, 0.0654, 0.1084, 0.0533, 0.0817, 0.0554, 0.0372, 0.0015},
		{0.0726, 0.0664, 0.0600, 0.0490, 0.0498, 0.0372, 0.0423, 0.0020},
	}, [][]int{
		{8, 10, 5, 4, 1, 3, 4, 0},
		{0, 0, 2, 3, 2, 0, 0, 0},
		{0, 0, 0, 0, 0, 0, 0, 0},
	})

	// Measured: 15.9, 7.3 and 0.4 %.
	if !(thirds[2].Median <= 0.02 && thirds[0].Median >= 0.12) {
		t.Errorf("guard, median error by confidence: %.1f %% in the least and %.1f %% in the most confident third, measured 15.9 and 0.4 %%",
			100*thirds[0].Median, 100*thirds[2].Median)
	}
}
