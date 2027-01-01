package bench

import (
	"fmt"
	"math"
	"os"
	"slices"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/wpe"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

// This file scores wpe.Subtract as an option of deconvolve.Split (docs/decisions.md item 4.6), on the
// SI-SDR of Direct as metrics.Score reports it, blind and with the default options.
//
// The criterion, decided on 2027-01-01 before the first run: on the 95 recordings of sparse
// sources in the 14 rooms of stereoRooms, the median gain over the recording is higher with
// the option than without it (TestSplitSubtractCriterion). No setting is chosen in this file.

// arm is a way to take the late reverberation out of a recording of two channels.
type arm int

const (
	armSplit     arm = iota // deconvolve.Split
	armBoth                 // the same with Options.Subtract
	armBothLong             // the same with the frame of longFrame
	armAlone                // wpe.Subtract alone, if there is a room estimate
	armAloneLong            // the same with the frame of longFrame
	arms
)

// String returns the name of the arm in the logs and the pins.
func (a arm) String() string {
	return [...]string{"Split", "with Subtract", "with Subtract, 341 ms", "Subtract alone", "Subtract alone, 341 ms"}[a]
}

// options returns the options of wpe.Subtract of the arm, nil for none.
func (a arm) options() *wpe.SubtractOptions {
	long := longFrame()

	switch a {
	case armBoth, armAlone:
		return &wpe.SubtractOptions{}
	case armBothLong, armAloneLong:
		return &long
	default:
		return nil
	}
}

// allArms returns every arm in order.
func allArms() []arm { return []arm{armSplit, armBoth, armBothLong, armAlone, armAloneLong} }

// armRun is what an arm makes of a recording.
type armRun struct {
	// Direct is the estimate of the dry signal on the time axis of channel 0.
	Direct []float64
	// Result is that of SplitRoom, nil for the arms without it.
	Result *deconvolve.Result
}

// runArm runs an arm on a recording with its room estimate.
func runArm(y [][]float64, sampleRate int, room *params.RoomEstimate, a arm) (armRun, error) {
	if a == armAlone || a == armAloneLong {
		if _, ok := dereverb.FromEstimate(room); !ok {
			return armRun{Direct: y[0]}, nil
		}

		out, err := wpe.Subtract(y, sampleRate, *a.options())
		if err != nil {
			return armRun{}, err
		}

		return armRun{Direct: out[0]}, nil
	}

	res, err := deconvolve.SplitRoom(y, sampleRate, room, deconvolve.Options{Subtract: a.options()})
	if err != nil {
		return armRun{}, err
	}

	return armRun{res.Direct, res}, nil
}

// armCell is one recording with what each arm does to it. What is not measured is NaN.
type armCell struct {
	splitCell

	// Gains are the changes of the SI-SDR in dB.
	Gains [arms]float64
	// Sustain is set for the sustained chords in a room. It holds for Direct as it is
	// returned, so Step is part of it.
	Sustain [arms]Sustain
	// Step is the gain in dB by which SplitRoom lowers Direct as a whole at last, 0 for the
	// arms without that. It is NaN unless every arm was run.
	Step [arms]float64
	// Level is the energy of Direct * IR[0] over that of channel 0 of the recording in dB, and
	// Resynthesis the error of metrics.ChannelReport.Resynthesis for that channel. Both are
	// worked out only with ALGO_DECONVOLVE_CALIBRATE=1.
	Level, Resynthesis [arms]float64
}

// estimated reports whether there is a room estimate.
func (c armCell) estimated() bool { return c.Status == params.StatusOK }

// armCellOf runs the given arms on a recording. It also returns what they leave, one signal
// per arm.
func armCellOf(c *Case, cell splitCell, room *params.RoomEstimate, which []arm) (armCell, [][]float64, error) {
	out := armCell{splitCell: cell}
	out.Status = room.Status

	for a := range arms {
		out.Gains[a], out.Level[a], out.Resynthesis[a], out.Step[a] = math.NaN(), math.NaN(), math.NaN(), math.NaN()
		out.Sustain[a] = Sustain{Loss: math.NaN(), Late: math.NaN(), Rest: math.NaN()}
	}

	estimates := make([][]float64, 0, len(which))

	for _, a := range which {
		run, err := runArm(c.Y, c.SampleRate, room, a)
		if err != nil {
			return out, nil, fmt.Errorf("%s, %v: %w", cell.Name, a, err)
		}

		after, err := siSDROf(c, run.Direct)
		if err != nil {
			return out, nil, err
		}

		out.Gains[a] = after - cell.Trivial
		estimates = append(estimates, run.Direct)

		if run.Result != nil && calibrating() {
			out.Level[a], out.Resynthesis[a], err = resynthesis(c.Y[0], splitEstimate(run.Result))
			if err != nil {
				return out, nil, err
			}
		}
	}

	if len(which) == int(arms) {
		var err error

		out.Step, err = levelSteps(c.Y[0], estimates, room)
		if err != nil {
			return out, nil, err
		}
	}

	if cell.Kind != DrySustained || cell.Class == "control" {
		return out, estimates, nil
	}

	measured, err := MeasureSustain(c, estimates...)
	if err != nil {
		return out, nil, err
	}

	for i, a := range which {
		out.Sustain[a] = measured[i]
	}

	return out, estimates, nil
}

// levelSteps returns armCell.Step from channel 0 of a recording and the outputs of every arm:
// the energy of an output of SplitRoom over that of dereverb.Suppress by itself.
func levelSteps(y []float64, outputs [][]float64, room *params.RoomEstimate) ([arms]float64, error) {
	var steps [arms]float64

	parameters, ok := dereverb.FromEstimate(room)
	if !ok {
		return steps, nil
	}

	for a, x := range map[arm][]float64{armSplit: y, armBoth: outputs[armAlone], armBothLong: outputs[armAloneLong]} {
		s, err := dereverb.Suppress(x, parameters, dereverb.Options{})
		if err != nil {
			return steps, err
		}

		steps[a] = 10 * math.Log10(energy(outputs[a])/energy(s))
	}

	return steps, nil
}

// resynthesis returns the energy of ŝ * ĥ in channel 0 over that of y, and the
// re-synthesis error as metrics.Score defines it, both in dB
// (TestResynthesisIsThatOfMetrics).
func resynthesis(y []float64, est *metrics.Estimate) (level, errorDB float64, err error) {
	z, err := conv.Convolve(est.S, est.H[0])
	if err != nil {
		return 0, 0, err
	}

	rest := 0.0

	for i := range max(len(y), len(z)) {
		d := 0.0
		if i < len(y) {
			d = y[i]
		}

		if i < len(z) {
			d -= z[i]
		}

		rest += d * d
	}

	return 10 * math.Log10(energy(z)/energy(y)), 10 * math.Log10(rest/energy(y)), nil
}

// armCells runs the arms on every recording of a set.
func armCells(t *testing.T, set developmentSet, tempo float64, which ...arm) []armCell {
	t.Helper()

	cells := make([]armCell, len(set.sources))

	err := drrParallel(len(cells), func(i int) error {
		c, cell, err := set.recording(i, tempo)
		if err != nil {
			return err
		}

		room, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil {
			return err
		}

		cells[i], _, err = armCellOf(c, cell, room, which)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return cells
}

// armStats summarises an arm over a group of recordings: medians in dB, the number that
// improve over the recording as it is, that are ahead of Split, and that have no estimate.
type armStats struct {
	N, Improved, Ahead, Missing int
	Median, Lowest              float64
	// Level and Resynthesis are medians over the recordings with an estimate, and Quiet is
	// the number of these whose Level is below −1 dB.
	Level, Resynthesis float64
	Quiet              int
}

func summariseArm(cells []armCell, a arm, sel func(armCell) bool) armStats {
	var gain, level, resynthesis []float64

	s := armStats{Lowest: math.Inf(1)}

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		s.N++
		s.Lowest = min(s.Lowest, c.Gains[a])
		gain = append(gain, c.Gains[a])

		if c.Gains[a] > 0 {
			s.Improved++
		}

		if c.Gains[a] > c.Gains[armSplit] {
			s.Ahead++
		}

		if !c.estimated() {
			s.Missing++

			continue
		}

		level, resynthesis = append(level, c.Level[a]), append(resynthesis, c.Resynthesis[a])

		if c.Level[a] < -1 {
			s.Quiet++
		}
	}

	s.Median, s.Level, s.Resynthesis = t60MedianOf(gain), t60MedianOf(level), t60MedianOf(resynthesis)

	return s
}

// armRow logs an arm over a group and compares it with its pin: the counts exactly, the
// medians within 0.1 dB and the lowest gain as pinStats does, and those of the re-synthesis only
// where it is worked out.
func armRow(t *testing.T, pins map[string]armStats, group string, cells []armCell, a arm, sel func(armCell) bool) armStats {
	t.Helper()

	s, name := summariseArm(cells, a, sel), group+", "+a.String()
	t.Logf("%-52s n %2d, improved %2d, ahead of Split %2d, no estimate %2d | median %+.2f dB, least %+.2f dB | ŝ * ĥ: level %+.2f dB, %d below -1 dB, error %+.2f dB",
		name, s.N, s.Improved, s.Ahead, s.Missing, s.Median, s.Lowest, s.Level, s.Quiet, s.Resynthesis)

	want, ok := pins[name]
	near := func(a, b, tol float64) bool { return math.Abs(a-b) <= tol || math.IsNaN(a) && math.IsNaN(b) }

	if !ok || s.N != want.N || s.Improved != want.Improved || s.Ahead != want.Ahead || s.Missing != want.Missing ||
		!near(s.Median, want.Median, 0.1) || !near(s.Lowest, want.Lowest, max(0.1, 0.2*math.Abs(want.Lowest))) ||
		calibrating() && (s.Quiet != want.Quiet || !near(s.Level, want.Level, 0.1) || !near(s.Resynthesis, want.Resynthesis, 0.1)) {
		t.Errorf("%s: %+v, measured %+v", name, s, want)
	}

	return s
}

// stereoSparseSet returns the recordings of the five sparse kinds in stereoRooms, 95 in all,
// with the rendering of the rooms that stereoChords shares.
func stereoSparseSet(t *testing.T) developmentSet {
	t.Helper()

	set := stereoChords(t)
	set.sources = nil

	for _, kind := range sparseKinds() {
		set.sources = append(set.sources, stereoRoomSources(kind)...)
	}

	return set
}

// stereoArmPins holds the rows of TestSplitSubtractCriterion.
var stereoArmPins = map[string]armStats{
	"sparse, Split":                      {N: 95, Improved: 88, Median: 1.22, Lowest: -6.06, Level: 0, Quiet: 1, Resynthesis: 0.30},
	"impulses, Split":                    {N: 19, Improved: 19, Median: 2.10, Lowest: 1.07, Level: 0, Resynthesis: -1.39},
	"chirps, Split":                      {N: 19, Improved: 19, Median: 2.59, Lowest: 1.37, Level: 0, Resynthesis: -0.28},
	"notes-hard, Split":                  {N: 19, Improved: 16, Median: 0.65, Lowest: -3.24, Level: 0, Resynthesis: 0.96},
	"notes-soft, Split":                  {N: 19, Improved: 16, Median: 0.57, Lowest: -6.06, Level: 0, Quiet: 1, Resynthesis: 0.48},
	"plucked, Split":                     {N: 19, Improved: 18, Median: 1.03, Lowest: -0.08, Level: 0, Resynthesis: 1.13},
	"sparse, with Subtract":              {N: 95, Improved: 91, Ahead: 91, Median: 3.21, Lowest: -23.80, Level: 0, Quiet: 26, Resynthesis: 0.44},
	"impulses, with Subtract":            {N: 19, Improved: 19, Ahead: 19, Median: 2.83, Lowest: 1.17, Level: 0, Resynthesis: -1.11},
	"chirps, with Subtract":              {N: 19, Improved: 19, Ahead: 19, Median: 4.88, Lowest: 1.83, Level: 0, Quiet: 1, Resynthesis: 0.22},
	"notes-hard, with Subtract":          {N: 19, Improved: 18, Ahead: 18, Median: 3.30, Lowest: -4.96, Level: -0.53, Quiet: 8, Resynthesis: 0.57},
	"notes-soft, with Subtract":          {N: 19, Improved: 17, Ahead: 17, Median: 2.64, Lowest: -23.80, Level: -1.49, Quiet: 11, Resynthesis: 0.83},
	"plucked, with Subtract":             {N: 19, Improved: 18, Ahead: 18, Median: 3.18, Lowest: -0.39, Level: -0.39, Quiet: 6, Resynthesis: 1.25},
	"sparse, with Subtract, 341 ms":      {N: 95, Improved: 91, Ahead: 89, Median: 2.19, Lowest: -3.42, Level: 0, Quiet: 6, Resynthesis: 0.50},
	"impulses, with Subtract, 341 ms":    {N: 19, Improved: 19, Ahead: 19, Median: 2.47, Lowest: 1.09, Level: 0, Resynthesis: -1.29},
	"chirps, with Subtract, 341 ms":      {N: 19, Improved: 19, Ahead: 19, Median: 3.24, Lowest: 1.40, Level: 0, Resynthesis: -0.10},
	"notes-hard, with Subtract, 341 ms":  {N: 19, Improved: 18, Ahead: 18, Median: 1.37, Lowest: -3.42, Level: 0, Quiet: 2, Resynthesis: 0.95},
	"notes-soft, with Subtract, 341 ms":  {N: 19, Improved: 17, Ahead: 16, Median: 1.35, Lowest: -1.98, Level: 0, Quiet: 2, Resynthesis: 0.74},
	"plucked, with Subtract, 341 ms":     {N: 19, Improved: 18, Ahead: 17, Median: 2.19, Lowest: -0.02, Level: 0, Quiet: 2, Resynthesis: 1.26},
	"sparse, Subtract alone":             {N: 95, Improved: 92, Ahead: 56, Median: 1.93, Lowest: -8.26, Level: math.NaN(), Resynthesis: math.NaN()},
	"impulses, Subtract alone":           {N: 19, Improved: 19, Ahead: 1, Median: 0.88, Lowest: 0.09, Level: math.NaN(), Resynthesis: math.NaN()},
	"chirps, Subtract alone":             {N: 19, Improved: 19, Ahead: 3, Median: 2.24, Lowest: 0.41, Level: math.NaN(), Resynthesis: math.NaN()},
	"notes-hard, Subtract alone":         {N: 19, Improved: 18, Ahead: 17, Median: 2.92, Lowest: -0.29, Level: math.NaN(), Resynthesis: math.NaN()},
	"notes-soft, Subtract alone":         {N: 19, Improved: 18, Ahead: 17, Median: 2.09, Lowest: -8.26, Level: math.NaN(), Resynthesis: math.NaN()},
	"plucked, Subtract alone":            {N: 19, Improved: 18, Ahead: 18, Median: 3.18, Lowest: -0.58, Level: math.NaN(), Resynthesis: math.NaN()},
	"sparse, Subtract alone, 341 ms":     {N: 95, Improved: 90, Ahead: 39, Median: 0.87, Lowest: -1.14, Level: math.NaN(), Resynthesis: math.NaN()},
	"impulses, Subtract alone, 341 ms":   {N: 19, Improved: 19, Median: 0.35, Lowest: 0.02, Level: math.NaN(), Resynthesis: math.NaN()},
	"chirps, Subtract alone, 341 ms":     {N: 19, Improved: 19, Median: 0.60, Lowest: 0.03, Level: math.NaN(), Resynthesis: math.NaN()},
	"notes-hard, Subtract alone, 341 ms": {N: 19, Improved: 18, Ahead: 13, Median: 1.00, Lowest: -1.14, Level: math.NaN(), Resynthesis: math.NaN()},
	"notes-soft, Subtract alone, 341 ms": {N: 19, Improved: 18, Ahead: 16, Median: 0.95, Lowest: -0.69, Level: math.NaN(), Resynthesis: math.NaN()},
	"plucked, Subtract alone, 341 ms":    {N: 19, Improved: 16, Ahead: 10, Median: 1.19, Lowest: -0.96, Level: math.NaN(), Resynthesis: math.NaN()},
}

// TestSplitSubtractCriterion scores the option by the criterion at the top of this file. With
// ALGO_DECONVOLVE_CALIBRATE=1 it runs the other arms as well.
//
// It is not parallel, because it uses every processor by itself.
func TestSplitSubtractCriterion(t *testing.T) {
	if testing.Short() {
		t.Skip("renders 14 rooms and splits 95 recordings")
	}

	which := []arm{armSplit, armBoth}
	if calibrating() {
		which = allArms()
	}

	cells := armCells(t, stereoSparseSet(t), 1, which...)
	all := make([]armStats, arms)

	for _, a := range which {
		all[a] = armRow(t, stereoArmPins, "sparse", cells, a, func(armCell) bool { return true })

		for _, kind := range sparseKinds() {
			armRow(t, stereoArmPins, kind.String(), cells, a, func(c armCell) bool { return c.Kind == kind })
		}
	}

	for _, c := range cells {
		if !c.counts() {
			t.Errorf("%s with %v at %g dB SNR does not count, so the rows below 5 dB would differ", c.Name, c.Kind, c.SNR)
		}

		if c.Gains[armBoth] <= c.Gains[armSplit] || c.Gains[armBoth] < 0 {
			t.Logf("not ahead or below 0: %-20s %-10v SNR %g dB, %v: %.1f dB, by arm %+.2f dB", c.Name, c.Kind, c.SNR, c.Status, c.Trivial, c.Gains)
		}
	}

	if n := all[armBoth].N; n != 95 {
		t.Errorf("%d recordings, want 95", n)
	}

	if !(all[armBoth].Median > all[armSplit].Median) {
		t.Errorf("the median gain is %+.2f dB with the option and %+.2f dB without", all[armBoth].Median, all[armSplit].Median)
	}
}

var (
	chordArmPins = map[string]armStats{
		"chords, Split":                  {N: 19, Improved: 11, Missing: 7, Median: 0.09, Lowest: -0.61, Level: 0, Resynthesis: 0.20},
		"chords, with Subtract":          {N: 19, Improved: 5, Ahead: 5, Missing: 7, Median: 0, Lowest: -3.53, Level: -5.88, Quiet: 11, Resynthesis: -0.61},
		"chords, with Subtract, 341 ms":  {N: 19, Improved: 8, Ahead: 4, Missing: 7, Median: 0, Lowest: -2.68, Level: -2.35, Quiet: 8, Resynthesis: -0.32},
		"chords, Subtract alone":         {N: 19, Improved: 7, Ahead: 6, Missing: 7, Median: 0, Lowest: -2.96, Level: math.NaN(), Resynthesis: math.NaN()},
		"chords, Subtract alone, 341 ms": {N: 19, Improved: 6, Ahead: 3, Missing: 7, Median: 0, Lowest: -6.00, Level: math.NaN(), Resynthesis: math.NaN()},
	}
	// chordSustainPins holds the medians of Sustain over the chords with an estimate.
	chordSustainPins = map[string]Sustain{
		"Split":                  {Loss: -4.36, Late: -5.43, Rest: -4.95},
		"with Subtract":          {Loss: -9.36, Late: -15.61, Rest: -11.00},
		"with Subtract, 341 ms":  {Loss: -6.04, Late: -9.28, Rest: -7.76},
		"Subtract alone":         {Loss: -6.23, Late: -11.05, Rest: -7.29},
		"Subtract alone, 341 ms": {Loss: -2.82, Late: -5.74, Rest: -3.87},
	}
)

// TestSplitSubtractChords runs the arms on the sustained chords in stereoRooms, and takes
// apart what is lost of the chord and of its late reverberation where there is an estimate.
func TestSplitSubtractChords(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run the arms on the chords in the stereo rooms")
	}

	cells := armCells(t, stereoChords(t), 1, allArms()...)

	for _, a := range allArms() {
		armRow(t, chordArmPins, "chords", cells, a, func(armCell) bool { return true })

		var loss, late, rest, step []float64

		for _, c := range cells {
			if c.estimated() {
				loss, late, rest = append(loss, c.Sustain[a].Loss), append(late, c.Sustain[a].Late), append(rest, c.Sustain[a].Rest)
				step = append(step, c.Step[a])
			}
		}

		got, want := Sustain{Loss: t60MedianOf(loss), Late: t60MedianOf(late), Rest: t60MedianOf(rest)}, chordSustainPins[a.String()]
		t.Logf("%-24s n %d | source %+.2f dB (%+.2f to %+.2f) | late reverberation %+.2f dB | all but the source %+.2f dB | step of the level, part of these, %+.2f dB",
			a, len(loss), got.Loss, slices.Min(loss), slices.Max(loss), got.Late, got.Rest, t60MedianOf(step))

		if !(math.Abs(got.Loss-want.Loss) <= 0.1 && math.Abs(got.Late-want.Late) <= 0.1 && math.Abs(got.Rest-want.Rest) <= 0.1) {
			t.Errorf("%v: %+.2f, measured %+.2f", a, got, want)
		}
	}
}

// calibrating reports whether the tests run that take too long for every run.
func calibrating() bool { return os.Getenv("ALGO_DECONVOLVE_CALIBRATE") != "" }

// TestResynthesisIsThatOfMetrics checks resynthesis against metrics.Score.
func TestResynthesisIsThatOfMetrics(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to check the re-synthesis that only those tests work out")
	}

	c := splitScenario(t, "room-live_far-stereo_snr40dB_impulses")

	est, err := Split{Options: deconvolve.Options{Subtract: &wpe.SubtractOptions{}}}.Estimate(c)
	if err != nil {
		t.Fatal(err)
	}

	report, err := metrics.Score(c.Truth(), est, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	_, got, err := resynthesis(c.Y[0], est)
	if err != nil {
		t.Fatal(err)
	}

	if want := report.Channels[0].Resynthesis; math.Abs(got-want) > 1e-6 {
		t.Errorf("a re-synthesis error of %g dB, metrics has %g dB", got, want)
	}
}

var developmentArmPins = map[string]armStats{
	"tempo 1, tails, Split":                   {N: 42, Improved: 42, Median: 1.06, Lowest: 0.15, Level: 0, Resynthesis: 0.30},
	"tempo 1, rooms, Split":                   {N: 42, Improved: 38, Missing: 1, Median: 1.06, Lowest: -2.87, Level: 0, Resynthesis: -0.01},
	"tempo 1, chords, Split":                  {N: 20, Improved: 7, Missing: 8, Median: 0, Lowest: -0.39, Level: 0, Resynthesis: -2.58},
	"tempo 1, tails, with Subtract":           {N: 42, Improved: 39, Ahead: 39, Median: 2.47, Lowest: -0.34, Level: 0, Quiet: 10, Resynthesis: 0.53},
	"tempo 1, rooms, with Subtract":           {N: 42, Improved: 38, Ahead: 37, Missing: 1, Median: 2.63, Lowest: -7.67, Level: 0, Quiet: 8, Resynthesis: -0.10},
	"tempo 1, chords, with Subtract":          {N: 20, Improved: 4, Ahead: 3, Missing: 8, Median: 0, Lowest: -8.04, Level: -4.82, Quiet: 10, Resynthesis: -1.48},
	"tempo 1, tails, with Subtract, 341 ms":   {N: 42, Improved: 42, Ahead: 42, Median: 1.82, Lowest: 0.21, Level: 0, Quiet: 5, Resynthesis: 0.51},
	"tempo 1, rooms, with Subtract, 341 ms":   {N: 42, Improved: 38, Ahead: 37, Missing: 1, Median: 1.81, Lowest: -3.48, Level: 0, Quiet: 3, Resynthesis: 0.04},
	"tempo 1, chords, with Subtract, 341 ms":  {N: 20, Improved: 9, Ahead: 10, Missing: 8, Median: 0, Lowest: -0.38, Level: -1.40, Quiet: 8, Resynthesis: -2.57},
	"tempo 1, tails, Subtract alone":          {N: 42, Improved: 39, Ahead: 24, Median: 1.38, Lowest: -2.79, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 1, rooms, Subtract alone":          {N: 42, Improved: 37, Ahead: 20, Missing: 1, Median: 1.57, Lowest: -3.39, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 1, chords, Subtract alone":         {N: 20, Improved: 3, Ahead: 4, Missing: 8, Median: 0, Lowest: -8.18, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 1, tails, Subtract alone, 341 ms":  {N: 42, Improved: 41, Ahead: 9, Median: 0.46, Lowest: -0.11, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 1, rooms, Subtract alone, 341 ms":  {N: 42, Improved: 37, Ahead: 10, Missing: 1, Median: 0.54, Lowest: -1.06, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 1, chords, Subtract alone, 341 ms": {N: 20, Improved: 10, Ahead: 9, Missing: 8, Median: 0.01, Lowest: -0.64, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 2, tails, Split":                   {N: 42, Improved: 40, Missing: 2, Median: 1.02, Lowest: 0, Level: 0, Quiet: 2, Resynthesis: 0.41},
	"tempo 2, rooms, Split":                   {N: 42, Improved: 39, Missing: 1, Median: 1.14, Lowest: -5.04, Level: 0, Quiet: 1, Resynthesis: 0.22},
	"tempo 2, chords, Split":                  {N: 20, Improved: 9, Missing: 10, Median: 0, Lowest: -0.06, Level: 0, Quiet: 1, Resynthesis: -3.84},
	"tempo 2, tails, with Subtract":           {N: 42, Improved: 40, Ahead: 40, Missing: 2, Median: 2.87, Lowest: 0, Level: 0, Quiet: 6, Resynthesis: 0.69},
	"tempo 2, rooms, with Subtract":           {N: 42, Improved: 39, Ahead: 39, Missing: 1, Median: 3.15, Lowest: -13.57, Level: 0, Quiet: 8, Resynthesis: 0.11},
	"tempo 2, chords, with Subtract":          {N: 20, Improved: 6, Ahead: 6, Missing: 10, Median: 0, Lowest: -12.65, Level: -3.84, Quiet: 10, Resynthesis: -2.10},
	"tempo 2, tails, with Subtract, 341 ms":   {N: 42, Improved: 40, Ahead: 40, Missing: 2, Median: 1.89, Lowest: 0, Level: 0, Quiet: 2, Resynthesis: 0.57},
	"tempo 2, rooms, with Subtract, 341 ms":   {N: 42, Improved: 38, Ahead: 36, Missing: 1, Median: 2.11, Lowest: -8.54, Level: 0, Quiet: 2, Resynthesis: 0.31},
	"tempo 2, chords, with Subtract, 341 ms":  {N: 20, Improved: 8, Ahead: 7, Missing: 10, Median: 0, Lowest: -5.44, Level: -1.24, Quiet: 6, Resynthesis: -3.04},
	"tempo 2, tails, Subtract alone":          {N: 42, Improved: 39, Ahead: 27, Missing: 2, Median: 1.85, Lowest: -5.32, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 2, rooms, Subtract alone":          {N: 42, Improved: 39, Ahead: 25, Missing: 1, Median: 1.91, Lowest: -11.23, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 2, chords, Subtract alone":         {N: 20, Improved: 6, Ahead: 6, Missing: 10, Median: 0, Lowest: -11.45, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 2, tails, Subtract alone, 341 ms":  {N: 42, Improved: 40, Ahead: 10, Missing: 2, Median: 0.55, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 2, rooms, Subtract alone, 341 ms":  {N: 42, Improved: 36, Ahead: 12, Missing: 1, Median: 0.55, Lowest: -3.08, Level: math.NaN(), Resynthesis: math.NaN()},
	"tempo 2, chords, Subtract alone, 341 ms": {N: 20, Improved: 7, Ahead: 7, Missing: 10, Median: 0, Lowest: -4.80, Level: math.NaN(), Resynthesis: math.NaN()},
}

// TestSplitSubtractDevelopment runs the arms on the recordings of the development set with
// two channels, at the default number of events per second and at twice that.
func TestSplitSubtractDevelopment(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run the arms on the development set")
	}

	set := splitDevelopmentSet(t)
	set.sources = slices.DeleteFunc(set.sources, func(s drrSource) bool {
		return s.condition < 0 || len(set.responses[s.condition].Channels) < 2
	})

	for _, tempo := range []float64{1, 2} {
		cells := armCells(t, set, tempo, allArms()...)

		for _, a := range allArms() {
			group := fmt.Sprintf("tempo %g, ", tempo)
			armRow(t, developmentArmPins, group+"tails", cells, a, func(c armCell) bool { return c.counts() && !c.room() })
			armRow(t, developmentArmPins, group+"rooms", cells, a, func(c armCell) bool { return c.counts() && c.room() })
			armRow(t, developmentArmPins, group+"chords", cells, a, func(c armCell) bool { return c.Kind == DrySustained })
		}
	}
}

var gridArmPins = map[string]armStats{
	"sparse, Split":                  {N: 10, Improved: 10, Median: 0.79, Lowest: 0.12, Level: 0, Quiet: 1, Resynthesis: 1.73},
	"chords, Split":                  {N: 2, Improved: 0, Missing: 2, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
	"sparse, with Subtract":          {N: 10, Improved: 8, Ahead: 8, Median: 1.57, Lowest: -0.25, Level: 0, Quiet: 3, Resynthesis: 1.57},
	"chords, with Subtract":          {N: 2, Improved: 0, Missing: 2, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
	"sparse, with Subtract, 341 ms":  {N: 10, Improved: 10, Ahead: 9, Median: 1.40, Lowest: 0.09, Level: 0, Quiet: 1, Resynthesis: 1.73},
	"chords, with Subtract, 341 ms":  {N: 2, Improved: 0, Missing: 2, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
	"sparse, Subtract alone":         {N: 10, Improved: 9, Ahead: 3, Median: 0.55, Lowest: -0.29, Level: math.NaN(), Resynthesis: math.NaN()},
	"chords, Subtract alone":         {N: 2, Improved: 0, Missing: 2, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
	"sparse, Subtract alone, 341 ms": {N: 10, Improved: 9, Ahead: 3, Median: 0.24, Lowest: -0.04, Level: math.NaN(), Resynthesis: math.NaN()},
	"chords, Subtract alone, 341 ms": {N: 2, Improved: 0, Missing: 2, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
}

// gridArms returns the cells of the recordings of Grid that have two channels, from the
// shared rendering and estimates.
func gridArms(t *testing.T) []armCell {
	t.Helper()

	grid, rooms, split := gridCases(t), gridRoomEstimates(t), splitGrid(t)

	var stereo []int

	for i, g := range grid {
		if len(g.Case.Y) == 2 {
			stereo = append(stereo, i)
		}
	}

	cells := make([]armCell, len(stereo))

	err := drrParallel(len(stereo), func(k int) error {
		i := stereo[k]

		var err error

		cells[k], _, err = armCellOf(grid[i].Case, split[i], rooms[i], allArms())
		// bench.Split leaves out the samples of Direct before the recording begins in channel 0.
		if err == nil && math.Abs(cells[k].Gains[armSplit]-split[i].Gain) > 1e-6 {
			err = fmt.Errorf("%s: gain of Split %g, %g in TestSplitCriterion", split[i].Name, cells[k].Gains[armSplit], split[i].Gain)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, i := range stereo {
		grid[i].checkUnchanged(t)
	}

	return cells
}

// TestSplitSubtractGrid runs the arms on the ten sparse recordings of Grid with two channels
// that docs/decisions.md item 4.2 scores, and on the two chords.
func TestSplitSubtractGrid(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run the arms on the recordings of Grid with two channels")
	}

	cells := gridArms(t)

	for _, a := range allArms() {
		armRow(t, gridArmPins, "sparse", cells, a, func(c armCell) bool { return c.counts() })
		armRow(t, gridArmPins, "chords", cells, a, func(c armCell) bool { return c.Kind == DrySustained })
	}
}

var dryArmPins = map[string]armStats{
	"dry, Split":                  {N: 56, Improved: 0, Missing: 54, Median: 0, Lowest: -20.58, Level: -0.18, Resynthesis: -1.51},
	"dry, with Subtract":          {N: 56, Improved: 0, Missing: 54, Median: 0, Lowest: -21.81, Level: -0.30, Resynthesis: -1.51},
	"dry, with Subtract, 341 ms":  {N: 56, Improved: 0, Missing: 54, Median: 0, Lowest: -21.03, Level: -0.20, Resynthesis: -1.51},
	"dry, Subtract alone":         {N: 56, Improved: 0, Ahead: 2, Missing: 54, Median: 0, Lowest: -10.73, Level: math.NaN(), Resynthesis: math.NaN()},
	"dry, Subtract alone, 341 ms": {N: 56, Improved: 0, Ahead: 2, Missing: 54, Median: 0, Lowest: -5.72, Level: math.NaN(), Resynthesis: math.NaN()},
}

// TestSplitSubtractDry plays the sources of the development set that have no room on two
// channels with separate noise, at two tempos.
func TestSplitSubtractDry(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run the arms on dry recordings")
	}

	sources := splitDevelopmentSources().sources
	sources = slices.DeleteFunc(sources, func(s drrSource) bool { return s.condition >= 0 })
	cells := make([]armCell, 2*len(sources))

	err := drrParallel(len(cells), func(i int) error {
		src, tempo := sources[i/2], float64(1+i%2)

		c, err := src.mixAt(&IR{SampleRate: GridSampleRate, Channels: [][]float64{{1}, {1}}, PreDelay: []int{0, 0}}, tempo)
		if err != nil {
			return err
		}

		cell := splitCell{Name: fmt.Sprintf("%v, %g dB SNR, tempo %g", src.kind, src.snr, tempo), Class: "control", Kind: src.kind, SNR: src.snr}

		cell.Trivial, err = siSDROf(c, c.Y[0])
		if err != nil {
			return err
		}

		room, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil {
			return err
		}

		var outputs [][]float64

		cells[i], outputs, err = armCellOf(c, cell, room, allArms())
		if err != nil || cells[i].estimated() {
			return err
		}

		for k, x := range outputs {
			if !slices.Equal(x, c.Y[0]) {
				t.Errorf("%s: %v changes a recording without an estimate", cell.Name, allArms()[k])
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range cells {
		if c.estimated() {
			t.Logf("%s has an estimate: %.1f dB and %+.1f dB by arm", c.Name, c.Trivial, c.Gains)
		}
	}

	for _, a := range allArms() {
		armRow(t, dryArmPins, "dry", cells, a, func(armCell) bool { return true })
	}
}
