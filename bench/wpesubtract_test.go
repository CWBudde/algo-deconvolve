package bench

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// This file scores wpe.Subtract (docs/decisions.md item 4.2) on Grid, on the SI-SDR of channel 0 as
// metrics.Score reports it, blind and with default options. The scenarios that count are
// the 85 of docs/decisions.md item 2.5 (splitCell.counts).
//
// The criterion, decided on 2026-12-31 before the first run: the median gain over the
// recording is above 0 dB (a) for the 45 tails and (b) for the 40 rooms with channel 0
// alone, and (c) for the counted rooms that have two channels, 10 of them, with both.
//
// It is held, with +0.39, +0.25 and +0.55 dB. With one channel that is less than wpe.Suppress
// and Split reach, and 70 of the 85 improve, not 81 or 82: one channel has no
// inverse of a room, and what the filter cannot predict stays. Two channels gain more than
// three times as much in the same rooms as one of them, +0.16 dB. All else is pinned without
// a target.
//
// The settings were chosen on the development set (TestWPESubtractDevelopment). This test
// ran once after that, and nothing was changed since.

// subtractCell is one scenario of Grid as wpe.Subtract leaves it.
type subtractCell struct {
	// Mono has the gain of channel 0 alone in Gain, that of Split in Told and that
	// of wpe.Suppress in ToldBand. Both is the same with every channel, and has no
	// name for a scenario with one.
	Mono, Both splitCell
	// Sustain is set for the sustained chords: that of wpe.Suppress, then that of
	// wpe.Subtract for each of sustainShapes, with one channel and, if there are two,
	// with both.
	Sustain []Sustain
}

// sustainShapes are the shapes that the sustain loss is measured for: the two ends of
// the family and the default.
var sustainShapes = []float64{0, wpe.DefaultShape, 1}

// sustain returns the measure for a shape, by its place in sustainShapes, and one
// channel or both.
func (c subtractCell) sustain(shape int, both bool) Sustain {
	switch {
	case both:
		return c.Sustain[2+2*shape]
	case c.Both.Name != "":
		return c.Sustain[1+2*shape]
	default:
		return c.Sustain[1+shape]
	}
}

var (
	subtractOnce  sync.Once
	subtractCells []subtractCell
	errSubtract   error
)

// subtractGrid returns the cells of Grid, computed once per test binary.
func subtractGrid(t *testing.T) []subtractCell {
	t.Helper()

	grid, before := gridCases(t), wpeGrid(t)

	subtractOnce.Do(func() {
		subtractCells = make([]subtractCell, len(grid))
		errSubtract = drrParallel(len(grid), func(i int) error {
			cell, err := subtractCellOf(grid[i].Case, before[i])
			if err != nil {
				return fmt.Errorf("%s: %w", grid[i].Scenario.Name, err)
			}

			subtractCells[i] = cell

			return nil
		})
	})

	if errSubtract != nil {
		t.Fatal(errSubtract)
	}

	for i := range grid {
		grid[i].checkUnchanged(t)
	}

	return subtractCells
}

func subtractCellOf(c *Case, before splitCell) (subtractCell, error) {
	var out subtractCell

	for more := range c.Y {
		s, err := wpe.Subtract(c.Y[:more+1], c.SampleRate, wpe.SubtractOptions{})
		if err != nil {
			return out, err
		}

		after, err := siSDROf(c, s[0])
		if err != nil {
			return out, err
		}

		cell := before
		cell.Gain, cell.ToldBand = after-before.Trivial, before.Gain

		if more == 0 {
			out.Mono = cell
		} else {
			out.Both = cell
		}
	}

	if before.Kind != DrySustained {
		return out, nil
	}

	suppressed, err := wpe.Suppress(c.Y[0], c.SampleRate, wpe.Options{})
	if err != nil {
		return out, err
	}

	estimates := [][]float64{suppressed}

	for _, shape := range sustainShapes {
		for more := range c.Y {
			s, err := wpe.Subtract(c.Y[:more+1], c.SampleRate, wpe.SubtractOptions{Shape: &shape})
			if err != nil {
				return out, err
			}

			estimates = append(estimates, s[0])
		}
	}

	out.Sustain, err = MeasureSustain(c, estimates...)

	return out, err
}

// subtractPins holds the rows measured when the test was written. On the same scenarios Told
// is the median gain of Split and ToldBand that of wpe.Suppress.
var subtractPins = map[string]splitStats{
	"counted tails": {N: 45, Improved: 39, Median: 0.39, ToldBand: 0.58, Told: 0.91, Lowest: -0.42},
	"counted rooms": {N: 40, Improved: 31, Median: 0.25, ToldBand: 0.76, Told: 1.11, Lowest: -1.06},
	"counted rooms with two channels, one used":  {N: 10, Improved: 8, Median: 0.16, ToldBand: 0.48, Told: 0.79, Lowest: -0.40},
	"counted rooms with two channels, both used": {N: 10, Improved: 9, Median: 0.55, ToldBand: 0.48, Told: 0.79, Lowest: -0.29},
	"counted impulses":                           {N: 17, Improved: 17, Median: 0.35, ToldBand: 0.56, Told: 1.80, Lowest: 0.03},
	"counted impulses, two channels":             {N: 2, Improved: 2, Median: 0.48, ToldBand: 0.25, Told: 1.73, Lowest: 0.12},
	"counted chirps":                             {N: 17, Improved: 17, Median: 0.28, ToldBand: 0.77, Told: 2.88, Lowest: 0.05},
	"counted chirps, two channels":               {N: 2, Improved: 2, Median: 0.95, ToldBand: 0.57, Told: 1.98, Lowest: 0.27},
	"counted notes-hard":                         {N: 17, Improved: 14, Median: 0.48, ToldBand: 0.56, Told: 0.42, Lowest: -0.42},
	"counted notes-hard, two channels":           {N: 2, Improved: 2, Median: 1.69, ToldBand: 0.95, Told: 0.29, Lowest: 0.21},
	"counted notes-soft":                         {N: 17, Improved: 9, Median: 0.06, ToldBand: 0.75, Told: 0.39, Lowest: -1.06},
	"counted notes-soft, two channels":           {N: 2, Improved: 1, Median: 1.41, ToldBand: 0.88, Told: 0.40, Lowest: -0.29},
	"counted plucked":                            {N: 17, Improved: 13, Median: 0.38, ToldBand: 0.97, Told: 1.04, Lowest: -0.86},
	"counted plucked, two channels":              {N: 2, Improved: 2, Median: 0.71, ToldBand: 0.55, Told: 0.52, Lowest: 0.10},
	"sparse, 10 dB SNR":                          {N: 5, Improved: 4, Median: 0.28, ToldBand: 0.42, Told: 0.91, Lowest: -0.04},
	"sparse, 20 dB SNR":                          {N: 5, Improved: 3, Median: 0.30, ToldBand: 0.42, Told: 0.91, Lowest: -0.03},
	"sparse, DRR of 5 dB and more":               {N: 15, Improved: 15, Median: 0.41, ToldBand: 0.35, Told: 0.51, Lowest: 0.05},
	"dry control, impulses":                      {N: 1, Improved: 1, Median: 0.05, ToldBand: -5.63, Told: 0.00, Lowest: 0.05},
	"dry control, chirps":                        {N: 1, Improved: 1, Median: 0.24, ToldBand: 0.77, Told: 0.00, Lowest: 0.24},
	"dry control, notes-hard":                    {N: 1, Improved: 1, Median: 0.17, ToldBand: -24.66, Told: 0.00, Lowest: 0.17},
	"dry control, notes-soft":                    {N: 1, Improved: 0, Median: -9.94, ToldBand: -28.89, Told: 0.00, Lowest: -9.94},
	"dry control, plucked":                       {N: 1, Improved: 0, Median: -5.56, ToldBand: -27.33, Told: 0.00, Lowest: -5.56},
	"dry control, sustained":                     {N: 1, Improved: 0, Median: -20.27, ToldBand: -29.88, Told: 0.00, Lowest: -20.27},
	"sustained chords":                           {N: 22, Improved: 5, Median: -0.33, ToldBand: -0.38, Told: 0.00, Lowest: -1.35},
	"sustained chords, two channels":             {N: 2, Improved: 1, Median: -0.09, ToldBand: 0.04, Told: 0.00, Lowest: -1.03},
}

// TestWPESubtractCriterion scores wpe.Subtract by the criterion at the top of this file
// and pins the report.
func TestWPESubtractCriterion(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	cells := subtractGrid(t)
	mono, both := make([]splitCell, 0, len(cells)), make([]splitCell, 0, len(cells))

	for _, c := range cells {
		mono = append(mono, c.Mono)

		if c.Both.Name != "" {
			both = append(both, c.Both)
		}
	}

	row := func(cells []splitCell, name string, sel func(splitCell) bool) splitStats {
		s := summariseSplit(cells, sel)
		t.Logf("%-40s n %3d, improved %3d | median %+.2f dB, that of Suppress %+.2f dB, of Split %+.2f dB | least %+.2f dB",
			name, s.N, s.Improved, s.Median, s.ToldBand, s.Told, s.Lowest)
		pinStats(t, subtractPins, name, s)

		if want := subtractPins[name].ToldBand; math.Abs(s.ToldBand-want) > 0.1 {
			t.Errorf("%s: Suppress gains %+.2f dB, measured %+.2f", name, s.ToldBand, want)
		}

		if _, ok := subtractPins[name]; !ok {
			t.Errorf("%s is not pinned", name)
		}

		return s
	}

	tails := row(mono, "counted tails", func(c splitCell) bool { return c.counts() && !c.room() })
	rooms := row(mono, "counted rooms", func(c splitCell) bool { return c.counts() && c.room() })
	alone := row(mono, "counted rooms with two channels, one used", func(c splitCell) bool {
		return c.counts() && c.room() && slices.ContainsFunc(both, func(b splitCell) bool { return b.Name == c.Name })
	})
	stereo := row(both, "counted rooms with two channels, both used", func(c splitCell) bool { return c.counts() && c.room() })

	for _, kind := range sparseKinds() {
		row(mono, "counted "+kind.String(), func(c splitCell) bool { return c.counts() && c.Kind == kind })
		row(both, "counted "+kind.String()+", two channels", func(c splitCell) bool { return c.counts() && c.Kind == kind })
	}

	for _, snr := range []float64{10, 20} {
		row(mono, fmt.Sprintf("sparse, %g dB SNR", snr), func(c splitCell) bool { return c.SNR == snr && c.Kind != DrySustained })
	}

	row(mono, "sparse, DRR of 5 dB and more", func(c splitCell) bool {
		return c.Class != "control" && c.Kind != DrySustained && c.SNR >= 30 && !c.counts()
	})

	for _, kind := range DryKinds() {
		row(mono, "dry control, "+kind.String(), func(c splitCell) bool { return c.Class == "control" && c.Kind == kind })
	}

	row(mono, "sustained chords", func(c splitCell) bool { return c.Class != "control" && c.Kind == DrySustained })
	row(both, "sustained chords, two channels", func(c splitCell) bool { return c.Kind == DrySustained })

	least := slices.DeleteFunc(slices.Concat(mono, both), func(c splitCell) bool { return !c.counts() })
	slices.SortStableFunc(least, func(a, b splitCell) int { return cmp.Compare(a.Gain, b.Gain) })

	for _, c := range least[:6] {
		t.Logf("least counted gains: %-46s %+.2f dB from %.1f dB (Suppress %+.2f, Split %+.2f)", c.Name, c.Gain, c.Trivial, c.ToldBand, c.Told)
	}

	if tails.N != 45 || rooms.N != 40 || alone.N != stereo.N {
		t.Errorf("%d tails and %d rooms count, want 45 and 40; %d and %d rooms with two channels", tails.N, rooms.N, alone.N, stereo.N)
	}

	if !(tails.Median > 0 && rooms.Median > 0 && stereo.Median > 0) {
		t.Errorf("a median gain is not above 0 dB: tails %+.2f, rooms %+.2f, rooms with two channels %+.2f", tails.Median, rooms.Median, stereo.Median)
	}
}

// sustainPins holds the medians of TestWPESustain in dB.
var sustainPins = map[string]Sustain{
	"tails, Suppress":                     {Loss: -5.25, Late: -6.18, Rest: -5.02},
	"tails, shape 0":                      {Loss: -1.04, Late: -2.80, Rest: -0.92},
	"tails, shape 0.25":                   {Loss: -2.31, Late: -4.83, Rest: -1.83},
	"tails, shape 1":                      {Loss: -8.93, Late: -13.83, Rest: -6.01},
	"rooms, Suppress":                     {Loss: -5.30, Late: -5.89, Rest: -5.42},
	"rooms, shape 0":                      {Loss: -1.28, Late: -1.86, Rest: -1.40},
	"rooms, shape 0.25":                   {Loss: -2.96, Late: -3.44, Rest: -2.83},
	"rooms, shape 1":                      {Loss: -7.66, Late: -12.08, Rest: -8.06},
	"dry control, Suppress":               {Loss: -5.37, Late: math.NaN(), Rest: 24.51},
	"dry control, shape 0":                {Loss: -0.10, Late: math.NaN(), Rest: 12.15},
	"dry control, shape 0.25":             {Loss: -0.30, Late: math.NaN(), Rest: 19.97},
	"dry control, shape 1":                {Loss: -3.33, Late: math.NaN(), Rest: 29.73},
	"two channels, one used, shape 0":     {Loss: -1.37, Late: -2.04, Rest: -1.00},
	"two channels, both used, shape 0":    {Loss: -2.31, Late: -7.30, Rest: -2.97},
	"two channels, one used, shape 0.25":  {Loss: -2.58, Late: -3.77, Rest: -2.00},
	"two channels, both used, shape 0.25": {Loss: -3.63, Late: -12.73, Rest: -4.86},
	"two channels, one used, shape 1":     {Loss: -7.37, Late: -12.01, Rest: -7.01},
	"two channels, both used, shape 1":    {Loss: -8.35, Late: -21.75, Rest: -9.93},
}

// TestWPESustain pins what is lost of the sustained chords of Grid, as MeasureSustain
// takes it apart: the 13 in tails, the 9 in rooms and halls and the one without a room. No
// published value exists (docs/research.md §5.2).
//
// In rooms the default lowers the chord itself by 3.0 dB and its late reverberation by
// 3.4 dB, so it hardly tells one from the other. Shape 0 does less of both, shape 1 more
// of both: 7.7 and 12 dB. Suppress takes 5.3 and 5.9 dB. A second channel is what makes a
// difference: in the two rooms that have one, the loss grows from 2.6 to 3.6 dB and the
// reduction of the late reverberation from 3.8 to 12.7 dB. TestWPELongFrame compares
// settings at an equal reduction.
func TestWPESustain(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	cells := subtractGrid(t)

	row := func(name string, sel func(subtractCell) bool, of func(subtractCell) Sustain) {
		var loss, late, rest []float64

		for _, c := range cells {
			if c.Mono.Kind == DrySustained && sel(c) {
				s := of(c)
				loss, late, rest = append(loss, s.Loss), append(late, s.Late), append(rest, s.Rest)
			}
		}

		got, want := Sustain{Loss: t60MedianOf(loss), Late: t60MedianOf(late), Rest: t60MedianOf(rest)}, sustainPins[name]
		t.Logf("%-42s n %2d | source %+.2f dB (%+.2f to %+.2f) | late reverberation %+.2f dB (%+.2f to %+.2f) | all but the source %+.2f dB",
			name, len(loss), got.Loss, slices.Min(loss), slices.Max(loss), got.Late, slices.Min(late), slices.Max(late), got.Rest)

		near := func(got, want float64) bool {
			return math.Abs(got-want) <= 0.1 || math.IsNaN(got) && math.IsNaN(want)
		}
		if _, ok := sustainPins[name]; !ok || !near(got.Loss, want.Loss) || !near(got.Late, want.Late) || !near(got.Rest, want.Rest) {
			t.Errorf("%s: %+.2f, measured %+.2f", name, got, want)
		}
	}

	for _, class := range []struct {
		name string
		sel  func(subtractCell) bool
	}{
		{"tails", func(c subtractCell) bool { return c.Mono.Class != "control" && !c.Mono.room() }},
		{"rooms", func(c subtractCell) bool { return c.Mono.room() }},
		{"dry control", func(c subtractCell) bool { return c.Mono.Class == "control" }},
	} {
		row(class.name+", Suppress", class.sel, func(c subtractCell) Sustain { return c.Sustain[0] })

		for i, shape := range sustainShapes {
			row(fmt.Sprintf("%s, shape %g", class.name, shape), class.sel, func(c subtractCell) Sustain { return c.sustain(i, false) })
		}
	}

	for i, shape := range sustainShapes {
		for _, both := range []bool{false, true} {
			name := fmt.Sprintf("two channels, one used, shape %g", shape)
			if both {
				name = fmt.Sprintf("two channels, both used, shape %g", shape)
			}

			row(name, func(c subtractCell) bool { return c.Both.Name != "" }, func(c subtractCell) Sustain { return c.sustain(i, both) })
		}
	}
}

// TestWPESubtractEstimator checks that the estimator reads the recording and the sample
// rate only, gives channel 0 of the output and unit impulses, uses the channels it is
// told to and passes its options on.
func TestWPESubtractEstimator(t *testing.T) {
	t.Parallel()

	c := splitScenario(t, "room-live_far-stereo_snr40dB_impulses")
	opts := wpe.SubtractOptions{FilterSeconds: 0.3}

	for _, e := range []WPESubtract{{Options: opts}, {Options: opts, Mono: true}} {
		channels := c.Y
		if e.Mono {
			channels = c.Y[:1]
		}

		est, err := e.Estimate(&Case{SampleRate: c.SampleRate, Y: c.Y})
		if err != nil {
			t.Fatal(err)
		}

		want, err := wpe.Subtract(channels, c.SampleRate, opts)
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(est.S, want[0]) || slices.Equal(est.S, c.Y[0]) {
			t.Errorf("%s: ŝ is not channel 0 of the output", e.Name())
		}

		if len(est.H) != 2 || est.H[1][0] != 1 || math.Abs(energy(est.H[1])-1) > 0 || !slices.Equal(est.PreDelay, []int{0, 0}) {
			t.Errorf("%s: ĥ is not a unit impulse per channel", e.Name())
		}
	}

	if (WPESubtract{}).Name() == (WPESubtract{Mono: true}).Name() {
		t.Error("one and two channels have the same name")
	}

	_, err := WPESubtract{}.Estimate(nil)
	if err == nil {
		t.Error("no error for a nil case")
	}

	_, err = WPESubtract{Options: wpe.SubtractOptions{Loading: -1}}.Estimate(c)
	if err == nil {
		t.Error("no error for a negative loading")
	}
}
