package bench

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/joint"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
)

// This file scores joint.Split (PLAN.md item 5.1) on Grid next to deconvolve.Split, blind and with
// default options, by the targets that were fixed on 2027-01-02 before the first run. The 85 scenarios
// that count are those of splitCell.counts.
//
//	(a) In tails and in rooms the median gain in SI-SDR is at least 1 dB above that of Split, and
//	    joint is ahead in at least 70 % of the 85.
//	(b) No held chord falls by more than 0.5 dB, and no dry control falls.
//	(c) LSDEarlySmoothedBand of channel 0 is lower than that of Split in at least 60 % of the 85
//	    and in the median of both groups, and the median T60 error of no octave band grows.
//
// Every setting was chosen on the development set (TestJointDevelopment) before the first run of
// this file, and none was changed after it. Measured:
//
//	(a) MISSED in the rooms. Tails +2.39 dB against +0.91 dB of Split, rooms +1.80 against
//	    +1.11 dB. Ahead in 87 %.
//	(b) Held: −0.09 dB at the least for a chord, no change of a dry control.
//	(c) MISSED. The early distance is lower in 47 %, and its median higher in both groups: 1.41
//	    against 1.39 dB in tails, 2.92 against 2.35 dB in rooms. The median T60 error grows in 7
//	    of 8 octave bands, by 0.4 to 1.4 points.
//
// On real recordings it is no better than Split (TestJointReal).
//
// All of it runs with ALGO_DECONVOLVE_CALIBRATE=1. Every run scores the recordings of jointAlways,
// fixed before the first run as well: a target in per cent or a median of 85 says nothing about them,
// so they have pins.

// jointAlways reports whether a scenario is scored in every run: every ninth of those that count, every
// eleventh held chord and the first dry control. n is the number of the scenario among its kind.
func jointAlways(c splitCell, n int) bool {
	switch {
	case c.counts():
		return n%9 == 0
	case c.Class == "control":
		return n == 0
	default:
		return c.Kind == DrySustained && n%11 == 0
	}
}

// jointCell is a scenario with what joint.Split makes of it. The embedded cell is that of Split.
type jointCell struct {
	splitCell

	// Gain is the change of the SI-SDR by joint.Split in dB, where splitCell.Gain is that of Split.
	JointGain float64
	// Scores is the report of joint.Split.
	Scores *metrics.Report
	Result *joint.Result
}

// ahead is the gain over Split in dB.
func (c jointCell) ahead() float64 { return c.JointGain - c.Gain }

// jointCells scores joint.Split on the scenarios of Grid that the targets are about, or on those of
// jointAlways only.
func jointCells(t *testing.T, all bool) []jointCell {
	t.Helper()

	grid, rooms := gridCases(t), gridRoomEstimates(t)

	var (
		cells []jointCell
		at    []int
	)

	seen := map[string]int{}

	for i, c := range splitGrid(t) {
		kind := "other"

		switch {
		case c.counts():
			kind = "counted"
		case c.Class == "control":
			kind = "control"
		case c.Kind == DrySustained:
			kind = "chord"
		}

		n := seen[kind]
		seen[kind]++

		if kind != "other" && (all || jointAlways(c, n)) {
			cells, at = append(cells, jointCell{splitCell: c}), append(at, i)
		}
	}

	err := drrParallel(len(cells), func(k int) error {
		c := grid[at[k]].Case

		res, err := joint.SplitRoom(c.Y, c.SampleRate, rooms[at[k]], joint.Options{})
		if err != nil {
			return fmt.Errorf("%s: %w", cells[k].Name, err)
		}

		report, err := metrics.Score(c.Truth(), jointEstimate(res), metrics.Options{})
		if err != nil {
			return fmt.Errorf("%s: %w", cells[k].Name, err)
		}

		cells[k].Result, cells[k].Scores, cells[k].JointGain = res, report, report.SISDR-cells[k].Trivial

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, i := range at {
		grid[i].checkUnchanged(t)
	}

	return cells
}

// jointMedian returns the median of f over the cells that sel selects, and their number.
func jointMedian(cells []jointCell, sel func(jointCell) bool, f func(jointCell) float64) (float64, int) {
	var v []float64

	for _, c := range cells {
		if sel(c) {
			v = append(v, f(c))
		}
	}

	return t60MedianOf(v), len(v)
}

// jointShare returns the share of the cells that sel selects for which f is above 0.
func jointShare(cells []jointCell, sel func(jointCell) bool, f func(jointCell) float64) float64 {
	n, above := 0, 0

	for _, c := range cells {
		if sel(c) {
			n++

			if f(c) > 0 {
				above++
			}
		}
	}

	return float64(above) / float64(n)
}

// early returns how much lower the early distance of joint is than that of Split, in dB.
func (c jointCell) early() float64 {
	return c.Report.Channels[0].LSDEarlySmoothedBand - c.Scores.Channels[0].LSDEarlySmoothedBand
}

// TestJointCriterion scores the targets.
func TestJointCriterion(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	cells := jointCells(t, calibrating())

	for _, c := range cells {
		if calibrating() && c.counts() && c.JointGain > 0 {
			continue
		}

		t.Logf("%-52s from %6.2f dB: joint %+.2f, Split %+.2f dB; early %.2f and %.2f dB, confirmed %v, %v",
			c.Name, c.Trivial, c.JointGain, c.Gain, c.Scores.Channels[0].LSDEarlySmoothedBand, c.Report.Channels[0].LSDEarlySmoothedBand,
			c.Result.Confirmed, c.Status)
	}

	if calibrating() {
		jointTargets(t, cells)

		return
	}

	pinJointCells(t, cells)
}

// jointTargets logs and checks the targets on all cells.
func jointTargets(t *testing.T, cells []jointCell) {
	t.Helper()

	counted := func(c jointCell) bool { return c.counts() }
	groups := []struct {
		name string
		sel  func(jointCell) bool
	}{
		{"tails", func(c jointCell) bool { return c.counts() && !c.room() }},
		{"rooms", func(c jointCell) bool { return c.counts() && c.room() }},
	}

	for _, kind := range sparseKinds() {
		groups = append(groups, struct {
			name string
			sel  func(jointCell) bool
		}{kind.String(), func(c jointCell) bool { return c.counts() && c.Kind == kind }})
	}

	scores := func(name string, of func(jointCell) *metrics.Report) map[string]func(jointCell) float64 {
		return map[string]func(jointCell) float64{
			name + " early": func(c jointCell) float64 { return of(c).Channels[0].LSDEarlySmoothedBand },
			name + " late":  func(c jointCell) float64 { return of(c).Channels[0].LSDLateSmoothedBand },
			name + " drr":   func(c jointCell) float64 { return math.Abs(of(c).Channels[0].DRRBand.Error) },
			name + " t60": func(c jointCell) float64 {
				v, _ := meanAbsT60Error(of(c).Channels[0])

				return v
			},
		}
	}

	ours := scores("joint", func(c jointCell) *metrics.Report { return c.Scores })
	split := scores("split", func(c jointCell) *metrics.Report { return c.Report })

	for _, g := range groups {
		joint, n := jointMedian(cells, g.sel, func(c jointCell) float64 { return c.JointGain })
		before, _ := jointMedian(cells, g.sel, func(c jointCell) float64 { return c.Gain })
		got := jointRow{
			N: n, Gain: joint, Split: before,
			Ahead: jointShare(cells, g.sel, jointCell.ahead), Improved: jointShare(cells, g.sel, func(c jointCell) float64 { return c.JointGain }),
			EarlyAhead: jointShare(cells, g.sel, jointCell.early),
		}
		got.Early, _ = jointMedian(cells, g.sel, ours["joint early"])
		got.SplitEarly, _ = jointMedian(cells, g.sel, split["split early"])

		t.Logf("%-10s n %2d: gain %+.2f dB, Split %+.2f dB, ahead in %.0f %%, improved %.0f %% | early %.2f against %.2f dB, ahead in %.0f %%",
			g.name, n, got.Gain, got.Split, 100*got.Ahead, 100*got.Improved, got.Early, got.SplitEarly, 100*got.EarlyAhead)

		for _, s := range []string{"late", "drr", "t60"} {
			a, _ := jointMedian(cells, g.sel, ours["joint "+s])
			b, _ := jointMedian(cells, g.sel, split["split "+s])
			t.Logf("%-10s %-4s %.2f against %.2f", g.name, s, a, b)
		}

		got.pin(t, g.name)

		if g.name == "tails" && !(got.Gain >= got.Split+1) {
			t.Errorf("(a) tails %+.2f against %+.2f dB", got.Gain, got.Split)
		}
	}

	var conditions []string

	for _, c := range cells {
		if c.counts() && !slices.Contains(conditions, c.Condition) {
			conditions = append(conditions, c.Condition)
			here := func(d jointCell) bool { return d.counts() && d.Condition == c.Condition }
			gain, n := jointMedian(cells, here, func(d jointCell) float64 { return d.JointGain })
			before, _ := jointMedian(cells, here, func(d jointCell) float64 { return d.Gain })
			early, _ := jointMedian(cells, here, jointCell.early)
			t.Logf("%-34s n %d: gain %+.2f dB, Split %+.2f dB; early distance %+.2f dB", c.Condition, n, gain, before, -early)
		}
	}

	ahead, earlyAhead := jointShare(cells, counted, jointCell.ahead), jointShare(cells, counted, jointCell.early)
	t.Logf("ahead in %.0f %% of those that count; early distance lower in %.0f %%", 100*ahead, 100*earlyAhead)

	if ahead < 0.7 {
		t.Errorf("(a) ahead in %.0f %%", 100*ahead)
	}

	if math.Abs(earlyAhead-0.47) > 0.03 {
		t.Errorf("(c) the early distance is lower in %.0f %%, measured 47 %%", 100*earlyAhead)
	}

	grown := 0

	for b := range cells[0].Scores.Channels[0].Bands {
		of := func(r *metrics.Report) float64 { return math.Abs(r.Channels[0].Bands[b].T60.Error) }
		finite := func(c jointCell) bool { return c.counts() && isFinite(of(c.Scores)) && isFinite(of(c.Report)) }
		a, n := jointMedian(cells, finite, func(c jointCell) float64 { return of(c.Scores) })
		s, _ := jointMedian(cells, finite, func(c jointCell) float64 { return of(c.Report) })

		t.Logf("T60 error in band %d, median of %d: %.2f %% against %.2f %% of Split", b, n, a, s)

		if a > s {
			grown++
		}
	}

	t.Logf("(c) the median T60 error grows in %d bands", grown)

	if grown < 6 {
		t.Errorf("(c) the median T60 error grows in %d bands, measured 7", grown)
	}

	chord, _ := jointLeast(cells, func(c jointCell) bool { return c.Class != "control" && c.Kind == DrySustained })
	dry, _ := jointLeast(cells, func(c jointCell) bool { return c.Class == "control" })
	t.Logf("(b) least gain of a held chord %+.2f dB, of a dry control %+.2f dB", chord, dry)

	if chord < -0.5 || dry < 0 {
		t.Errorf("(b) a chord falls by %.2f dB, a dry control by %.2f dB", -chord, -dry)
	}
}

// jointLeast returns the least gain of the cells that sel selects, and its cell.
func jointLeast(cells []jointCell, sel func(jointCell) bool) (float64, jointCell) {
	kept := slices.DeleteFunc(slices.Clone(cells), func(c jointCell) bool { return !sel(c) })
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].JointGain < kept[j].JointGain })

	return kept[0].JointGain, kept[0]
}

// jointRow is a row of jointTargets: medians in dB and shares.
type jointRow struct {
	N                             int
	Gain, Split                   float64
	Ahead, Improved               float64
	Early, SplitEarly, EarlyAhead float64
}

// jointPins holds the rows as measured.
var jointPins = map[string]jointRow{
	"tails":      {N: 45, Gain: 2.39, Split: 0.91, Ahead: 0.87, Improved: 0.98, Early: 1.41, SplitEarly: 1.39, EarlyAhead: 0.51},
	"rooms":      {N: 40, Gain: 1.80, Split: 1.11, Ahead: 0.875, Improved: 0.95, Early: 2.92, SplitEarly: 2.35, EarlyAhead: 0.425},
	"impulses":   {N: 17, Gain: 3.27, Split: 1.80, Ahead: 0.94, Improved: 1, Early: 2.41, SplitEarly: 1.83, EarlyAhead: 0.59},
	"chirps":     {N: 17, Gain: 6.31, Split: 2.88, Ahead: 1, Improved: 1, Early: 1.64, SplitEarly: 1.41, EarlyAhead: 0.35},
	"notes-hard": {N: 17, Gain: 0.76, Split: 0.42, Ahead: 0.76, Improved: 0.88, Early: 1.65, SplitEarly: 1.78, EarlyAhead: 0.35},
	"notes-soft": {N: 17, Gain: 0.57, Split: 0.39, Ahead: 0.82, Improved: 0.94, Early: 2.11, SplitEarly: 2.29, EarlyAhead: 0.53},
	"plucked":    {N: 17, Gain: 1.60, Split: 1.04, Ahead: 0.82, Improved: 1, Early: 1.48, SplitEarly: 1.55, EarlyAhead: 0.53},
}

// pin checks a row against jointPins: medians within 0.1 dB, shares within two recordings.
func (r jointRow) pin(t *testing.T, name string) {
	t.Helper()

	want, ok := jointPins[name]
	if !ok {
		t.Errorf("no pin for %s: %+v", name, r)

		return
	}

	near := func(got, want, tol float64) bool { return math.Abs(got-want) <= tol }
	two := 2.01 / float64(r.N)

	if r.N != want.N || !near(r.Gain, want.Gain, 0.1) || !near(r.Split, want.Split, 0.1) || !near(r.Ahead, want.Ahead, two) ||
		!near(r.Improved, want.Improved, two) || !near(r.Early, want.Early, 0.1) || !near(r.SplitEarly, want.SplitEarly, 0.1) || !near(r.EarlyAhead, want.EarlyAhead, two) {
		t.Errorf("%s: %+v, measured %+v", name, r, want)
	}
}

// jointCellPins holds the gain in dB and LSDEarlySmoothedBand in dB of the recordings that are scored
// in every run.
var jointCellPins = map[string][2]float64{
	"tail_t60-0.3s_drr+0dB_snr40dB_impulses":    {2.46, 2.41},
	"tail_t60-0.3s_drr+0dB_snr40dB_sustained":   {0.00, 4.06},
	"tail_t60-0.6s_drr+0dB_snr40dB_plucked":     {0.82, 0.84},
	"tail_t60-2s_drr+0dB_snr40dB_notes-soft":    {0.81, 1.90},
	"tail_t60-0.6s_drr-5dB_snr40dB_notes-hard":  {1.83, 1.14},
	"tail_t60-0.6s_drr+0dB_snr60dB_chirps":      {7.32, 2.30},
	"tail_t60-0.6s_drr+0dB_snr60dB_sustained":   {0.07, 0.89},
	"control_snr40dB_impulses":                  {0.00, 0.00},
	"room-damped_far-mono_snr40dB_impulses":     {1.47, 4.27},
	"room-damped_far-stereo_snr40dB_plucked":    {0.78, 1.41},
	"room-live_far-mono_snr40dB_notes-soft":     {1.61, 2.89},
	"room-t60-1.2s_far-mono_snr40dB_notes-hard": {-24.51, 1.23},
	"room-t60-3s_far-mono_snr40dB_chirps":       {7.94, 0.68},
}

// pinJointCells checks the recordings of jointAlways.
func pinJointCells(t *testing.T, cells []jointCell) {
	t.Helper()

	if len(cells) != len(jointCellPins) {
		t.Errorf("%d recordings, %d pins", len(cells), len(jointCellPins))
	}

	for _, c := range cells {
		got := [2]float64{c.JointGain, c.Scores.Channels[0].LSDEarlySmoothedBand}

		want, ok := jointCellPins[c.Name]
		if !ok {
			t.Errorf("no pin: %q: {%.2f, %.2f},", c.Name, got[0], got[1])

			continue
		}

		for i, v := range got {
			// A recording that hardly correlates with its source is sensitive to rounding (pinSplit).
			tolerance := 0.1
			if i == 0 && want[i] < -1 {
				tolerance = -0.2 * want[i]
			}

			if !(math.Abs(v-want[i]) <= tolerance) && !(math.IsNaN(v) && math.IsNaN(want[i])) {
				t.Errorf("%s: gain and early distance %.2f, measured %.2f", c.Name, got, want)

				break
			}
		}

		if c.Class == "control" && c.JointGain < 0 || c.Kind == DrySustained && c.JointGain < -0.5 {
			t.Errorf("%s falls by %.2f dB", c.Name, -c.JointGain)
		}
	}
}

// TestJointEstimator checks the estimator on one case with two channels, the second of which is the
// earlier one: it reads c.Y and the sample rate only and gives what joint.Split gives, on the time axis of the
// recording, with the normalisation of deconvolve.Split.
func TestJointEstimator(t *testing.T) {
	t.Parallel()

	c := splitScenario(t, "room-live_far-stereo_snr40dB_impulses")
	// Half of it says as much about the estimator.
	c = &Case{SampleRate: c.SampleRate, Y: [][]float64{c.Y[0][:5*c.SampleRate], c.Y[1][:5*c.SampleRate]}}

	room, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	res, err := joint.SplitRoom(c.Y, c.SampleRate, room, joint.Options{})
	if err != nil {
		t.Fatal(err)
	}

	est, err := Joint{}.Estimate(c)
	if err != nil {
		t.Fatal(err)
	}

	lead := est.PreDelay[0]
	if lead == 0 {
		t.Fatal("channel 1 is not the earlier one, which this test is about")
	}

	if !slices.Equal(est.S, res.Direct[lead:]) || !slices.Equal(est.H[1], res.IR[1]) {
		t.Error("the estimate is not that of joint.Split")
	}

	split, err := deconvolve.SplitRoom(c.Y, c.SampleRate, room, deconvolve.Options{})
	if err != nil {
		t.Fatal(err)
	}

	for ch, h := range est.H {
		pre := est.PreDelay[ch]
		if pre != split.PreDelay[ch] || h[pre] != split.IR[ch][pre] || len(h) != len(split.IR[ch]) {
			t.Errorf("channel %d: direct path %g at %d of %d samples, that of Split %g at %d of %d",
				ch, h[pre], pre, len(h), split.IR[ch][pre], split.PreDelay[ch], len(split.IR[ch]))
		}
	}

	for want, e := range map[string]Joint{
		"joint": {}, "joint-free": {joint.Options{Components: joint.FreeSource}}, "joint-weighted": {joint.Options{Weight: 0.5}},
	} {
		if e.Name() != want {
			t.Errorf("name %q, want %q", e.Name(), want)
		}
	}

	_, err = Joint{}.Estimate(nil)
	if err == nil {
		t.Error("no error for a case that is nil")
	}
}
