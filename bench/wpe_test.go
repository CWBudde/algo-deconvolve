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

// This file scores the package wpe (docs/decisions.md item 4.1) on Grid, on the SI-SDR of
// ŝ as metrics.Score reports it, blind and with default options. The scenarios
// that count are the 85 of docs/decisions.md item 2.5 (splitCell.counts).
//
// The criterion, decided on 2026-12-31 before the first run: the median gain over
// the recording is above 0 dB for the 45 tails and for the 40 rooms.
//
// It is held, with +0.58 and +0.76 dB, and 81 of the 85 improve. All else is pinned
// without a target. The method does not find out whether there is a room, so the dry
// controls and the sustained chords fall, which was expected (see the package comment
// of wpe). Next to Split it does more for the two kinds of notes, about as much for the
// plucked tones, and much less for impulses and chirps.
//
// The least gain, −12.3 dB, belongs to a recording that hardly correlates with the
// source: it starts at an SI-SDR of −36.6 dB, in the hall of 1.2 s that
// docs/decisions.md item 2.5 misses as well.
//
// The settings were chosen on the development set (TestWPEDevelopment), twice. The
// first choice, by the medians alone, was a frame of 5.3 ms; it scored +0.33 and
// +0.59 dB here with 52 of 85 improving, and lowered real recordings of instruments.
// The rule was then changed to that of docs/decisions.md item 2.5, which counts first, and
// the choice made again on the development set. This test ran once after it, and
// nothing was changed since.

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
	"counted":                      {N: 85, Improved: 81, Median: 0.61, Told: 1.09, Lowest: -12.32},
	"counted tails":                {N: 45, Improved: 45, Median: 0.58, Told: 0.91, Lowest: 0.02},
	"counted rooms":                {N: 40, Improved: 36, Median: 0.76, Told: 1.11, Lowest: -12.32},
	"dry control":                  {N: 6, Improved: 1, Median: -25.99, Told: 0.00, Lowest: -29.88},
	"dry control, impulses":        {N: 1, Improved: 0, Median: -5.63, Told: 0.00, Lowest: -5.63},
	"dry control, chirps":          {N: 1, Improved: 1, Median: 0.77, Told: 0.00, Lowest: 0.77},
	"dry control, notes-hard":      {N: 1, Improved: 0, Median: -24.66, Told: 0.00, Lowest: -24.66},
	"dry control, notes-soft":      {N: 1, Improved: 0, Median: -28.89, Told: 0.00, Lowest: -28.89},
	"dry control, plucked":         {N: 1, Improved: 0, Median: -27.33, Told: 0.00, Lowest: -27.33},
	"dry control, sustained":       {N: 1, Improved: 0, Median: -29.88, Told: 0.00, Lowest: -29.88},
	"sustained chords":             {N: 22, Improved: 7, Median: -0.38, Told: 0.00, Lowest: -1.64},
	"counted impulses":             {N: 17, Improved: 17, Median: 0.56, Told: 1.80, Lowest: 0.10},
	"counted chirps":               {N: 17, Improved: 17, Median: 0.77, Told: 2.88, Lowest: 0.16},
	"counted notes-hard":           {N: 17, Improved: 16, Median: 0.56, Told: 0.42, Lowest: -12.32},
	"counted notes-soft":           {N: 17, Improved: 15, Median: 0.75, Told: 0.39, Lowest: -0.17},
	"counted plucked":              {N: 17, Improved: 16, Median: 0.97, Told: 1.04, Lowest: -0.15},
	"sparse, 10 dB SNR":            {N: 5, Improved: 5, Median: 0.42, Told: 0.91, Lowest: 0.33},
	"sparse, 20 dB SNR":            {N: 5, Improved: 5, Median: 0.42, Told: 0.91, Lowest: 0.17},
	"sparse, DRR of 5 dB and more": {N: 15, Improved: 11, Median: 0.35, Told: 0.51, Lowest: -0.89},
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
