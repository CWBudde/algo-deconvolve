package bench

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// This file scores the package wpe (PLAN.md item 4.1) on Grid, on the SI-SDR of
// ŝ as metrics.Score reports it, blind and with default options. The scenarios
// that count are the 85 of docs/decisions.md item 2.5 (splitCell.counts).
//
// The criterion, decided on 2026-12-31 before the first run: the median gain over
// the recording is above 0 dB for the 45 tails and for the 40 rooms.
//
// It is held, with +0.33 and +0.59 dB. All else is pinned without a target. The
// method does not find out whether there is a room, so the dry controls and the
// sustained chords fall, which was expected (see the package comment of wpe). The
// two kinds of notes and the plucked tones fall in the median as well; what holds
// the medians up are the impulses and the chirps, all of which improve. On every
// kind but those two, Split is better.
//
// The least gains belong to recordings that hardly correlate with the source: that
// of −41.4 dB starts at an SI-SDR of −36.6 dB, in the hall of 1.2 s that docs/decisions.md
// item 2.5 misses as well.
//
// Every setting was chosen on the development set (TestWPEDevelopment) before the
// first run of this test.

var (
	wpeOnce  sync.Once
	wpeCells []splitCell
	errWPE   error
)

// wpeGrid returns the cells of splitGrid with Gain that of package wpe and Told
// that of Split, computed once per test binary.
func wpeGrid(t *testing.T) []splitCell {
	t.Helper()

	grid, split := gridCases(t), splitGrid(t)

	wpeOnce.Do(func() {
		wpeCells = slices.Clone(split)
		errWPE = drrParallel(len(grid), func(i int) error {
			c := grid[i].Case

			s, err := wpe.Suppress(c.Y[0], c.SampleRate, wpe.Options{})
			if err != nil {
				return fmt.Errorf("%s: %w", grid[i].Scenario.Name, err)
			}

			after, err := siSDROf(c, s)
			if err != nil {
				return fmt.Errorf("%s: %w", grid[i].Scenario.Name, err)
			}

			wpeCells[i].Told, wpeCells[i].Gain = split[i].Gain, after-split[i].Trivial

			return nil
		})
	})

	if errWPE != nil {
		t.Fatal(errWPE)
	}

	for i := range grid {
		grid[i].checkUnchanged(t)
	}

	return wpeCells
}

// wpePins holds the rows measured when the test was written. Told is the median
// gain of Split on the same scenarios.
var wpePins = map[string]splitStats{
	"counted":                      {N: 85, Improved: 52, Median: 0.54, Told: 1.09, Lowest: -41.37},
	"counted tails":                {N: 45, Improved: 27, Median: 0.33, Told: 0.91, Lowest: -1.07},
	"counted rooms":                {N: 40, Improved: 25, Median: 0.59, Told: 1.11, Lowest: -41.37},
	"dry control":                  {N: 6, Improved: 0, Median: -32.43, Told: 0.00, Lowest: -38.11},
	"dry control, impulses":        {N: 1, Improved: 0, Median: -1.06, Told: 0.00, Lowest: -1.06},
	"dry control, chirps":          {N: 1, Improved: 0, Median: -8.93, Told: 0.00, Lowest: -8.93},
	"dry control, notes-hard":      {N: 1, Improved: 0, Median: -33.02, Told: 0.00, Lowest: -33.02},
	"dry control, notes-soft":      {N: 1, Improved: 0, Median: -36.75, Told: 0.00, Lowest: -36.75},
	"dry control, plucked":         {N: 1, Improved: 0, Median: -38.11, Told: 0.00, Lowest: -38.11},
	"dry control, sustained":       {N: 1, Improved: 0, Median: -31.83, Told: 0.00, Lowest: -31.83},
	"sustained chords":             {N: 22, Improved: 2, Median: -0.62, Told: 0.00, Lowest: -4.66},
	"counted impulses":             {N: 17, Improved: 17, Median: 2.71, Told: 1.80, Lowest: 0.83},
	"counted chirps":               {N: 17, Improved: 17, Median: 3.19, Told: 2.88, Lowest: 1.80},
	"counted notes-hard":           {N: 17, Improved: 4, Median: -0.36, Told: 0.42, Lowest: -41.37},
	"counted notes-soft":           {N: 17, Improved: 6, Median: -0.36, Told: 0.39, Lowest: -3.66},
	"counted plucked":              {N: 17, Improved: 8, Median: -0.15, Told: 1.04, Lowest: -1.77},
	"sparse, 10 dB SNR":            {N: 5, Improved: 2, Median: -1.73, Told: 0.91, Lowest: -2.33},
	"sparse, 20 dB SNR":            {N: 5, Improved: 2, Median: -0.23, Told: 0.91, Lowest: -0.74},
	"sparse, DRR of 5 dB and more": {N: 15, Improved: 6, Median: -1.32, Told: 0.51, Lowest: -6.23},
}

// TestWPECriterion scores package wpe by the criterion at the top of this file
// and pins the report.
func TestWPECriterion(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	cells := wpeGrid(t)

	row := func(name string, sel func(splitCell) bool) splitStats {
		s := summariseSplit(cells, sel)
		t.Logf("%-34s n %3d, improved %3d | median %+.2f dB, that of Split %+.2f dB | least %+.2f dB", name, s.N, s.Improved, s.Median, s.Told, s.Lowest)
		pinStats(t, wpePins, name, s)

		if _, ok := wpePins[name]; !ok {
			t.Errorf("%s is not pinned", name)
		}

		return s
	}

	row("counted", splitCell.counts)
	tails := row("counted tails", func(c splitCell) bool { return c.counts() && !c.room() })
	rooms := row("counted rooms", func(c splitCell) bool { return c.counts() && c.room() })

	row("dry control", func(c splitCell) bool { return c.Class == "control" })

	for _, kind := range DryKinds() {
		row("dry control, "+kind.String(), func(c splitCell) bool { return c.Class == "control" && c.Kind == kind })
	}

	row("sustained chords", func(c splitCell) bool { return c.Class != "control" && c.Kind == DrySustained })

	for _, kind := range sparseKinds() {
		row("counted "+kind.String(), func(c splitCell) bool { return c.counts() && c.Kind == kind })
	}

	for _, snr := range []float64{10, 20} {
		row(fmt.Sprintf("sparse, %g dB SNR", snr), func(c splitCell) bool { return c.SNR == snr && c.Kind != DrySustained })
	}

	row("sparse, DRR of 5 dB and more", func(c splitCell) bool {
		return c.Class != "control" && c.Kind != DrySustained && c.SNR >= 30 && !c.counts()
	})

	least := slices.Clone(cells)
	sort.SliceStable(least, func(i, j int) bool { return least[i].Gain < least[j].Gain })

	least = slices.DeleteFunc(least, func(c splitCell) bool { return !c.counts() })
	for _, c := range least[:5] {
		t.Logf("least counted gains: %-46s %+.2f dB from %.1f dB (Split %+.2f)", c.Name, c.Gain, c.Trivial, c.Told)
	}

	if tails.N != 45 || rooms.N != 40 {
		t.Errorf("%d tails and %d rooms count, want 45 and 40", tails.N, rooms.N)
	}

	if !(tails.Median > 0 && rooms.Median > 0) {
		t.Errorf("a median gain is not above 0 dB: tails %+.2f, rooms %+.2f", tails.Median, rooms.Median)
	}
}

// TestWPEEstimator checks that the estimator reads the recording and the sample
// rate only, gives the suppressed channel 0 and unit impulses, and passes its
// options on.
func TestWPEEstimator(t *testing.T) {
	t.Parallel()

	c := splitScenario(t, "room-live_far-stereo_snr40dB_impulses")

	est, err := WPE{Options: wpe.Options{MaxAttenuationDB: 6}}.Estimate(&Case{SampleRate: c.SampleRate, Y: c.Y})
	if err != nil {
		t.Fatal(err)
	}

	want, err := wpe.Suppress(c.Y[0], c.SampleRate, wpe.Options{MaxAttenuationDB: 6})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(est.S, want) || slices.Equal(est.S, c.Y[0]) {
		t.Error("ŝ is not the suppressed channel 0")
	}

	if len(est.H) != 2 || est.H[1][0] != 1 || math.Abs(energy(est.H[1])-1) > 0 || !slices.Equal(est.PreDelay, []int{0, 0}) {
		t.Error("ĥ is not a unit impulse per channel")
	}

	_, err = WPE{}.Estimate(nil)
	if err == nil {
		t.Error("no error for a nil case")
	}

	_, err = WPE{Options: wpe.Options{Loading: -1}}.Estimate(c)
	if err == nil {
		t.Error("no error for a negative loading")
	}
}
