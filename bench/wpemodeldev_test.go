package bench

import (
	"fmt"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// This file holds the two long runs on the source model of wpe.Subtract: the choice of its
// settings on the development set, and what it does beyond its target.

// modelVariants returns the chosen setting and the neighbours of it that an option can
// reach. The number of updates and the start of the dictionary are no options.
func modelVariants() []subtractVariant {
	with := func(components int, frame, shape float64) subtractVariant {
		opts := wpe.SubtractOptions{Components: components, FrameSeconds: frame, Shape: &shape}

		return subtractVariant{name: fmt.Sprintf("%d components, frame %.0f ms, shape %g", components, 1000*frame, shape), opts: opts}
	}

	const long, short = wpe.DefaultModelFrameSeconds, wpe.DefaultSubtractFrameSeconds

	chosen := with(modelOptions().Components, long, wpe.DefaultModelShape)
	twice := chosen
	twice.name, twice.opts.Iterations = "the same, 2 iterations", 2

	return []subtractVariant{
		chosen, twice,
		with(30, long, 0.25), with(100, long, 0.25), with(60, long, 0.5), with(60, short, 0.25),
		with(0, long, 0.25), with(0, long, 0.75),
	}
}

// TestWPEModelDevelopment compares settings of the source model of wpe.Subtract on the
// recordings of TestWPESubtractDevelopment, at both tempos, with one channel and with two.
// It takes about half an hour, so it runs only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 120m -run TestWPEModelDevelopment -v .
//
// The rule of the choice was fixed before the first comparison:
//
//  1. Barred is a delay at which white noise is predicted from the samples that two frames
//     share, and a setting with which more than 4 fewer of the counted recordings improve
//     than with the default without a model.
//  2. Among the rest the sum of the two median advantages on the sustained chords (see
//     sustainCurve.advantage), with one channel and with two, is the largest. Settings
//     within 0.1 dB of it count as equal. A median is over the recordings of both tempos.
//  3. Among those the fastest one wins.
//
// The loss of the chords without a room is shown and decides nothing.
//
// Compared were 133 settings on all chords of the set, in a scratch copy that could also set
// the updates and the start of the model: 15 to 150 components, 10 to 200 updates, frames of
// 171 and 341 ms, shapes 0 to 1, and dictionaries that start at random or from frames of the
// recording. Before that every fifth recording ruled out frames of 85 and 683 ms, a second and
// a third fit of the filters, a delay of four hops, and a dictionary from every second frame;
// filters of 0.6 and 1.5 s and loadings of 1e-4 and 1e-6 made no difference.
//
// What came out: 60 components with 15 updates from frames of the recording, a frame of 341 ms
// and shape 0.25. The sum of its advantages is 1.33 dB, and 466 recordings improve, which
// is the limit: the default without a model improves 470. One recording less, and the rule
// would have taken 100 components with 20 updates, at twice the time. Settings next to each
// other differ by 0.1 dB and by 3 recordings for no reason that could be named, so the
// choice says little about the values around it.
//
// The frame alone makes much of the advantage: without a model, at 341 ms and shape 0.75, the
// sum is 1.05 dB. Against the curve at that frame the chosen model has a median
// advantage of 0.26 dB with one channel and of 0.30 dB with two, on the set that it was
// chosen on. Few updates win because they
// reduce more reverberation, not because the model is better: it stops before it
// describes the recording, and takes 6.3 dB of chords without a room.
func TestWPEModelDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to compare the settings of the source model")
	}

	set, variants := splitDevelopmentSet(t), modelVariants()

	settings := []wpe.SubtractOptions{{}}
	for _, v := range variants {
		settings = append(settings, v.opts)
	}

	const tempos = 2

	// One entry per tempo, recording and number of channels, empty where there is no
	// second one.
	cells := make([]modelCell, tempos*2*len(set.sources))
	improved := make([][]int, len(cells))

	err := drrParallel(tempos*len(set.sources), func(i int) error {
		c, cell, err := set.recording(i/tempos, float64(1+i%tempos))
		if err != nil {
			return err
		}

		for more := range c.Y {
			switch {
			case cell.Kind == DrySustained:
				cells[2*i+more], err = modelCellOf(c, cell.Name, cell.Class, more+1, wpe.SubtractOptions{}, settings...)
			case cell.counts():
				improved[2*i+more], err = improvedBy(c, cell.Trivial, more+1, settings)
			}

			if err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	sums, counts := make([]float64, len(settings)), make([]int, len(settings))

	for v := range settings {
		for _, row := range improved {
			if row != nil {
				counts[v] += row[v]
			}
		}

		name := "default without a model"
		if v > 0 {
			name = variants[v-1].name
		}

		one := summariseModel(cells, v, func(c modelCell) bool { return c.Channels == 1 && c.Class != "control" })
		two := summariseModel(cells, v, func(c modelCell) bool { return c.Channels == 2 })
		dry := summariseModel(cells, v, func(c modelCell) bool { return c.Class == "control" })
		sums[v] = one.Advantage + two.Advantage

		t.Logf("%-46s improves %d | sum %+.3f dB | one channel %+.2f dB, %d of %d, source %+.2f, late %+.2f | two %+.2f dB, %d of %d, source %+.2f, late %+.2f | dry source %+.2f dB",
			name, counts[v], sums[v], one.Advantage, one.Better, one.N, one.Loss, one.Late, two.Advantage, two.Better, two.N, two.Loss, two.Late, dry.Loss)
	}

	allowed := func(v int) bool { return counts[v] >= counts[0]-4 }
	largest := math.Inf(-1)

	for v, opts := range settings {
		if opts.Components > 0 && allowed(v) {
			largest = max(largest, sums[v])
		}
	}

	if !allowed(1) || sums[1] < largest-0.1 {
		t.Errorf("the chosen setting improves %d recordings, the default without a model %d; its sum is %+.3f dB, the largest %+.3f", counts[1], counts[0], sums[1], largest)
	}

	// The model is the slower, the more components it has.
	for v, opts := range settings {
		if opts.Components > 0 && opts.Components < settings[1].Components && allowed(v) && sums[v] >= largest-0.1 {
			t.Errorf("the rule prefers %s to the chosen setting", variants[v-1].name)
		}
	}
}

// improvedBy returns 1 for each of the settings that raises the SI-SDR of the recording above
// trivial, and 0 for the others.
func improvedBy(c *Case, trivial float64, channels int, settings []wpe.SubtractOptions) ([]int, error) {
	out := make([]int, len(settings))

	for v, opts := range settings {
		s, err := wpe.Subtract(c.Y[:channels], c.SampleRate, opts)
		if err != nil {
			return nil, err
		}

		after, err := siSDROf(c, s[0])
		if err != nil {
			return nil, err
		}

		if after > trivial {
			out[v] = 1
		}
	}

	return out, nil
}

// modelReportPins holds the rows of chords in TestWPEModelReport.
var modelReportPins = map[string]modelStats{
	"Grid, one channel, against the same frame":          {N: 22, Better: 13, Beyond: 0, Advantage: 0.16, Least: -2.42, Loss: -2.18, Late: -4.41, PlainLoss: -0.68, PlainLate: -1.48},
	"stereo rooms, one channel":                          {N: 19, Better: 18, Beyond: 0, Advantage: 0.68, Least: -0.30, Loss: -3.00, Late: -4.28, PlainLoss: -2.98, PlainLate: -3.69},
	"stereo rooms, one channel, against the same frame":  {N: 19, Better: 17, Beyond: 0, Advantage: 0.24, Least: -0.84, Loss: -3.00, Late: -4.28, PlainLoss: -1.00, PlainLate: -1.30},
	"stereo rooms, two channels, against the same frame": {N: 19, Better: 18, Beyond: 0, Advantage: 0.48, Least: -0.04, Loss: -3.43, Late: -8.93, PlainLoss: -2.43, PlainLate: -5.54},
}

// modelSparsePins holds the rows of the sparse scenarios in TestWPEModelReport. Told is the
// median gain of the default without a model on the same recordings, and ToldBand that of the
// frame of the model alone.
var modelSparsePins = map[string]splitStats{
	"counted tails":               {N: 45, Improved: 43, Median: 0.18, Told: 0.39, ToldBand: 0.11, Lowest: -0.10},
	"counted rooms":               {N: 40, Improved: 32, Median: 0.18, Told: 0.25, ToldBand: 0.15, Lowest: -0.33},
	"counted rooms, two channels": {N: 10, Improved: 9, Median: 0.34, Told: 0.55, ToldBand: 0.24, Lowest: -0.04},
	"dry control, impulses":       {N: 1, Improved: 0, Median: -6.49, Told: 0.05, ToldBand: -5.61, Lowest: -6.49},
	"dry control, chirps":         {N: 1, Improved: 1, Median: 0.35, Told: 0.24, ToldBand: 0.22, Lowest: 0.35},
	"dry control, notes-hard":     {N: 1, Improved: 0, Median: -4.53, Told: 0.17, ToldBand: -2.96, Lowest: -4.53},
	"dry control, notes-soft":     {N: 1, Improved: 0, Median: -13.87, Told: -9.94, ToldBand: -4.90, Lowest: -13.87},
	"dry control, plucked":        {N: 1, Improved: 0, Median: -23.89, Told: -5.56, ToldBand: -6.27, Lowest: -23.89},
	"dry control, sustained":      {N: 1, Improved: 0, Median: -39.03, Told: -20.27, ToldBand: -12.38, Lowest: -39.03},
}

// TestWPEModelReport pins what has no target: the advantage over the curve that wpe.Subtract
// reaches without a model with the frame of the model, one channel of the stereo rooms, the
// sparse scenarios of Grid, and the recordings without a room. It takes some minutes, so it
// runs only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 60m -run TestWPEModelReport -v .
func TestWPEModelReport(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to score the source model beyond its target")
	}

	room := func(c modelCell) bool { return c.Class != "control" }
	row := func(name string, cells []modelCell) {
		modelRow(t, modelReportPins, name, summariseModel(cells, 0, room))
	}
	same := wpe.SubtractOptions{FrameSeconds: wpe.DefaultModelFrameSeconds}

	row("Grid, one channel, against the same frame", modelGridCells(t, same, modelOptions()))
	row("stereo rooms, one channel", modelStereoCells(t, 1, wpe.SubtractOptions{}, modelOptions()))
	row("stereo rooms, one channel, against the same frame", modelStereoCells(t, 1, same, modelOptions()))
	row("stereo rooms, two channels, against the same frame", modelStereoCells(t, 2, same, modelOptions()))

	modelSparse(t)
}

// modelSparse pins the gain in SI-SDR on the scenarios of Grid that TestWPESubtractCriterion
// scores.
func modelSparse(t *testing.T) {
	t.Helper()

	grid, before := gridCases(t), subtractGrid(t)
	cells := [2][]splitCell{make([]splitCell, len(grid)), make([]splitCell, len(grid))}

	err := drrParallel(len(grid), func(i int) error {
		c := grid[i].Case

		for more := range c.Y {
			cell := before[i].Mono
			if more == 1 {
				cell = before[i].Both
			}

			cell.Told = cell.Gain

			for _, opts := range []wpe.SubtractOptions{frameOptions(), modelOptions()} {
				s, err := wpe.Subtract(c.Y[:more+1], c.SampleRate, opts)
				if err != nil {
					return err
				}

				after, err := siSDROf(c, s[0])
				if err != nil {
					return err
				}

				cell.ToldBand, cell.Gain = cell.Gain, after-cell.Trivial
			}

			cells[more][i] = cell
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	row := func(channels int, name string, sel func(splitCell) bool) {
		s := summariseSplit(cells[channels-1], func(c splitCell) bool { return c.Name != "" && sel(c) })
		t.Logf("%-32s n %3d, improved %3d | median %+.2f dB, default without a model %+.2f dB, frame alone %+.2f dB | least %+.2f dB",
			name, s.N, s.Improved, s.Median, s.Told, s.ToldBand, s.Lowest)
		pinStats(t, modelSparsePins, name, s)

		if want, ok := modelSparsePins[name]; !ok || math.Abs(s.ToldBand-want.ToldBand) > 0.1 {
			t.Errorf("%s is not pinned, or the frame alone gains %+.2f dB", name, s.ToldBand)
		}
	}

	row(1, "counted tails", func(c splitCell) bool { return c.counts() && !c.room() })
	row(1, "counted rooms", func(c splitCell) bool { return c.counts() && c.room() })
	row(2, "counted rooms, two channels", func(c splitCell) bool { return c.counts() && c.room() })

	for _, kind := range slices.Concat(sparseKinds(), []DryKind{DrySustained}) {
		row(1, "dry control, "+kind.String(), func(c splitCell) bool { return c.Class == "control" && c.Kind == kind })
	}
}
