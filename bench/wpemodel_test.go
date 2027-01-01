package bench

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// This file scores the source model of wpe.Subtract (SubtractOptions.Components, PLAN.md item
// 4.3) by what it keeps of sustained chords at an equal reduction of the late reverberation.
//
// The target, decided on 2026-12-31 before the first run: the median advantage
// (sustainCurve.advantage) is above 0 dB (a) with channel 0 alone over the 22 sustained
// chords of Grid that have a room or a tail, and (b) with both channels over the chords in
// stereoRooms. The curve to compare with is that of wpe.Subtract without a model, with its
// default options and every shape.
//
// It is held, with +0.38 dB, 13 of 22 better, and +1.48 dB, 17 of 19 better. No recording
// lies beyond its curve. Part (a) holds because of the rooms: there it is +1.22 dB and 8 of 9,
// while the 13 synthetic tails lose 0.24 dB in the median, 8 of them, and up to 3.1 dB at an
// SNR of 20 dB.
//
// The advantage is not that of the model alone. Its default frame is twice as long as that
// without a model, and the frame alone keeps more of held chords: +0.14 dB in (a) and
// +0.48 dB in (b) at shape 0.25, where it also reduces less. Against the curve at that same
// frame the model has +0.16 dB in (a), 13 of 22 better, and +0.48 dB in (b), 18 of 19
// (TestWPEModelReport).
//
// The settings were chosen on the development set (TestWPEModelDevelopment). These
// recordings were run once with the model after that, and nothing was changed since.

// modelOptions are the options that switch the source model on, with the number of components
// that TestWPEModelDevelopment chooses, and frameOptions those of its frame and shape without
// the model.
func modelOptions() wpe.SubtractOptions { return wpe.SubtractOptions{Components: 60} }

func frameOptions() wpe.SubtractOptions {
	shape := wpe.DefaultModelShape

	return wpe.SubtractOptions{FrameSeconds: wpe.DefaultModelFrameSeconds, Shape: &shape}
}

// sustainCurve holds the points that wpe.Subtract reaches on one recording without a source
// model, from the recording as it is over ever larger shares of shape 0 to ever larger
// shapes. Neighbours are neighbours on the curve, which need not fall steadily in Late.
type sustainCurve []Sustain

// curveShapes are the shapes of a sustainCurve, and curveAmounts the amounts of the first of
// them that come before it.
func curveShapes() []float64  { return []float64{0, 0.125, 0.25, 0.375, 0.5, 0.75, 1, 1.5, 2} }
func curveAmounts() []float64 { return []float64{0.25, 0.5, 0.75} }

// advantage returns by how many dB the Loss of s is above that of the curve at the same
// Late, by linear interpolation between neighbours on the curve. Where the curve passes that
// Late more than once, its smallest loss counts. beyond is set if s reduces more than
// every point of the curve: the point of the largest reduction then takes the place, and the
// advantage is a lower bound if it is positive and says nothing if it is negative. If s
// reduces less than every point, the point of the least reduction takes the place.
func (c sustainCurve) advantage(s Sustain) (gain float64, beyond bool) {
	best := math.Inf(-1)

	for i := 1; i < len(c); i++ {
		p, q := c[i-1], c[i]

		switch {
		case (s.Late-p.Late)*(s.Late-q.Late) > 0:
		case p.Late == q.Late:
			best = max(best, p.Loss, q.Loss)
		default:
			best = max(best, p.Loss+(q.Loss-p.Loss)*(s.Late-p.Late)/(q.Late-p.Late))
		}
	}

	if !math.IsInf(best, -1) {
		return s.Loss - best, false
	}

	byLate := func(a, b Sustain) int {
		switch {
		case a.Late < b.Late:
			return -1
		case a.Late > b.Late:
			return 1
		default:
			return 0
		}
	}

	if least := slices.MinFunc(c, byLate); s.Late < least.Late {
		return s.Loss - least.Loss, true
	}

	return s.Loss - slices.MaxFunc(c, byLate).Loss, false
}

// measureCurve returns the curve of wpe.Subtract with the given options, whose Shape and
// Amount it sets, on the channels of c, and the measure of further estimates.
func measureCurve(c *Case, channels int, opts wpe.SubtractOptions, estimates ...[]float64) (sustainCurve, []Sustain, error) {
	var outputs [][]float64

	for _, shape := range curveShapes() {
		opts.Shape = &shape

		out, err := wpe.Subtract(c.Y[:channels], c.SampleRate, opts)
		if err != nil {
			return nil, nil, err
		}

		outputs = append(outputs, out[0])
	}

	// An amount scales what is subtracted, so that the output lies between the recording
	// and that of the amount 1.
	points := make([][]float64, 0, len(outputs)+len(curveAmounts())+len(estimates))

	for _, amount := range curveAmounts() {
		part := make([]float64, len(c.Y[0]))
		for i, y := range c.Y[0] {
			part[i] = y + amount*(outputs[0][i]-y)
		}

		points = append(points, part)
	}

	points = append(points, outputs...)
	curve := len(points)

	measured, err := MeasureSustain(c, append(points, estimates...)...)
	if err != nil {
		return nil, nil, err
	}

	return append(sustainCurve{{}}, measured[:curve]...), measured[curve:], nil
}

// TestSustainAdvantage checks the advantage on curves worked out by hand.
func TestSustainAdvantage(t *testing.T) {
	t.Parallel()

	// It turns back after −6 dB and passes Late −5 three times, at a Loss of −2.5, −4 and −5.
	curve := sustainCurve{{}, {Loss: -1, Late: -2}, {Loss: -3, Late: -6}, {Loss: -5, Late: -4}, {Loss: -5, Late: -5}, {Loss: -8, Late: -10}}

	for name, tc := range map[string]struct {
		curve      sustainCurve
		loss, late float64
		want       float64
		beyond     bool
	}{
		"on a point":                    {curve, -1, -2, 0, false},
		"between two points":            {curve, -1, -1, -0.5, false},
		"the smallest loss counts":      {curve, -2, -5, 0.5, false},
		"after the turn":                {curve, -6, -8, 0.8, false},
		"at the largest reduction":      {curve, -9, -10, -1, false},
		"beyond the curve, better":      {curve, -7, -12, 1, true},
		"beyond the curve, worse":       {curve, -9, -12, -1, true},
		"more reverberation than none":  {curve, -0.5, 1, -0.5, false},
		"two points of one late":        {sustainCurve{{}, {Loss: -2, Late: -3}, {Loss: -1, Late: -3}}, -3, -3, -2, false},
		"the curve adds to late itself": {sustainCurve{{}, {Loss: -1, Late: 2}, {Loss: -2, Late: -4}}, -1, 3, 0, false},
	} {
		got, beyond := tc.curve.advantage(Sustain{Loss: tc.loss, Late: tc.late})
		if math.Abs(got-tc.want) > 1e-12 || beyond != tc.beyond {
			t.Errorf("%s: %+g, %t, want %+g, %t", name, got, beyond, tc.want, tc.beyond)
		}
	}
}

// modelCell is one recording of chords as wpe.Subtract leaves it, with a number of channels.
type modelCell struct {
	Name, Class string
	Channels    int
	// Curve is the one to compare with, and Plain its point of the shape DefaultShape.
	Curve sustainCurve
	Plain Sustain
	// Variants are the measures of the settings that were asked for.
	Variants []Sustain
}

// modelCellOf measures the settings on the channels of c, and the curve of wpe.Subtract with
// the options curve, whose Shape and Amount do not matter.
func modelCellOf(c *Case, name, class string, channels int, curve wpe.SubtractOptions, settings ...wpe.SubtractOptions) (modelCell, error) {
	out, estimates := modelCell{Name: name, Class: class, Channels: channels}, make([][]float64, 0, len(settings))

	for _, opts := range settings {
		s, err := wpe.Subtract(c.Y[:channels], c.SampleRate, opts)
		if err != nil {
			return out, fmt.Errorf("%s: %w", name, err)
		}

		estimates = append(estimates, s[0])
	}

	var err error

	out.Curve, out.Variants, err = measureCurve(c, channels, curve, estimates...)
	if err != nil {
		return out, fmt.Errorf("%s: %w", name, err)
	}

	out.Plain = out.Curve[1+len(curveAmounts())+slices.Index(curveShapes(), wpe.DefaultShape)]

	return out, nil
}

// modelStats summarises a setting over a group of cells.
type modelStats struct {
	N, Better, Beyond int
	// Advantage, Loss and Late are medians in dB, PlainLoss and PlainLate those of the default
	// without a model. Least is the smallest advantage.
	Advantage, Loss, Late, PlainLoss, PlainLate, Least float64
}

func summariseModel(cells []modelCell, variant int, sel func(modelCell) bool) modelStats {
	var advantages, loss, late, plainLoss, plainLate []float64

	s := modelStats{Least: math.Inf(1)}

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		v := c.Variants[variant]
		gain, beyond := c.Curve.advantage(v)
		advantages, s.Least = append(advantages, gain), min(s.Least, gain)
		loss, late = append(loss, v.Loss), append(late, v.Late)
		plainLoss, plainLate = append(plainLoss, c.Plain.Loss), append(plainLate, c.Plain.Late)
		s.N++

		if gain > 0 {
			s.Better++
		}

		if beyond {
			s.Beyond++
		}
	}

	s.Advantage, s.Loss, s.Late = t60MedianOf(advantages), t60MedianOf(loss), t60MedianOf(late)
	s.PlainLoss, s.PlainLate = t60MedianOf(plainLoss), t60MedianOf(plainLate)

	return s
}

// modelRow logs a row and compares it with its pin.
func modelRow(t *testing.T, pins map[string]modelStats, name string, s modelStats) modelStats {
	t.Helper()
	t.Logf("%-46s n %2d, better %2d, beyond the curve %d | advantage %+.2f dB, least %+.2f | source %+.2f dB, late %+.2f dB | default without a model: source %+.2f dB, late %+.2f dB",
		name, s.N, s.Better, s.Beyond, s.Advantage, s.Least, s.Loss, s.Late, s.PlainLoss, s.PlainLate)

	want, ok := pins[name]
	near := func(a, b float64) bool { return math.Abs(a-b) <= 0.1 || math.IsNaN(a) && math.IsNaN(b) }

	if !ok || s.N != want.N || s.Better != want.Better || s.Beyond != want.Beyond || !near(s.Advantage, want.Advantage) ||
		!near(s.Loss, want.Loss) || !near(s.Late, want.Late) || !near(s.PlainLoss, want.PlainLoss) || !near(s.PlainLate, want.PlainLate) ||
		math.Abs(s.Least-want.Least) > 0.1*max(1, math.Abs(want.Least)) {
		t.Errorf("%s: %+v, measured %+v", name, s, want)
	}

	return s
}

// modelGridCells returns the cells of the sustained chords of Grid, the dry control among
// them, with channel 0 alone.
func modelGridCells(t *testing.T, curve wpe.SubtractOptions, settings ...wpe.SubtractOptions) []modelCell {
	t.Helper()

	var chords []gridCase

	for _, g := range gridCases(t) {
		if g.Scenario.Dry.Kind == DrySustained {
			chords = append(chords, g)
		}
	}

	cells := make([]modelCell, len(chords))

	err := drrParallel(len(chords), func(i int) error {
		class := "tails"

		switch sc := chords[i].Scenario; {
		case sc.Room != nil:
			class = "rooms"
		case sc.Tail == nil:
			class = "control"
		}

		var err error

		cells[i], err = modelCellOf(chords[i].Case, chords[i].Scenario.Name, class, 1, curve, settings...)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, g := range chords {
		g.checkUnchanged(t)
	}

	return cells
}

// modelStereoCells returns the cells of the chords in stereoRooms with the given number of
// channels.
func modelStereoCells(t *testing.T, channels int, curve wpe.SubtractOptions, settings ...wpe.SubtractOptions) []modelCell {
	t.Helper()

	set := stereoChords(t)
	cells := make([]modelCell, len(set.sources))

	err := drrParallel(len(cells), func(i int) error {
		src := set.sources[i]

		c, err := src.mix(set.responses[src.condition])
		if err != nil {
			return err
		}

		name := fmt.Sprintf("%s_snr%gdB", set.conditions[src.condition].Name, src.snr)
		cells[i], err = modelCellOf(c, name, "stereo rooms", channels, curve, settings...)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return cells
}

// modelTargetPins holds the rows of TestWPEModelTarget.
var modelTargetPins = map[string]modelStats{
	"tails, one channel, model":                   {N: 13, Better: 5, Beyond: 0, Advantage: -0.24, Least: -3.11, Loss: -2.87, Late: -6.10, PlainLoss: -2.31, PlainLate: -4.83},
	"rooms, one channel, model":                   {N: 9, Better: 8, Beyond: 0, Advantage: 1.22, Least: -0.70, Loss: -1.92, Late: -3.66, PlainLoss: -2.96, PlainLate: -3.44},
	"(a) Grid, one channel, model":                {N: 22, Better: 13, Beyond: 0, Advantage: 0.38, Least: -3.11, Loss: -2.18, Late: -4.41, PlainLoss: -2.39, PlainLate: -4.08},
	"(b) stereo rooms, two channels, model":       {N: 19, Better: 17, Beyond: 0, Advantage: 1.48, Least: -0.21, Loss: -3.43, Late: -8.93, PlainLoss: -5.67, PlainLate: -10.68},
	"tails, one channel, frame alone":             {N: 13, Better: 10, Beyond: 0, Advantage: 0.12, Least: -0.05, Loss: -0.65, Late: -2.16, PlainLoss: -2.31, PlainLate: -4.83},
	"rooms, one channel, frame alone":             {N: 9, Better: 6, Beyond: 0, Advantage: 0.41, Least: -0.10, Loss: -0.70, Late: -1.37, PlainLoss: -2.96, PlainLate: -3.44},
	"(a) Grid, one channel, frame alone":          {N: 22, Better: 16, Beyond: 0, Advantage: 0.14, Least: -0.10, Loss: -0.68, Late: -1.48, PlainLoss: -2.39, PlainLate: -4.08},
	"(b) stereo rooms, two channels, frame alone": {N: 19, Better: 19, Beyond: 0, Advantage: 0.48, Least: 0.04, Loss: -2.43, Late: -5.54, PlainLoss: -5.67, PlainLate: -10.68},
}

// TestWPEModelTarget scores the source model by the target at the top of this file and pins
// the report, next to what the frame of the model does without it.
func TestWPEModelTarget(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders the whole grid")
	}

	grid := modelGridCells(t, wpe.SubtractOptions{}, modelOptions(), frameOptions())
	stereo := modelStereoCells(t, 2, wpe.SubtractOptions{}, modelOptions(), frameOptions())
	room := func(c modelCell) bool { return c.Class != "control" }

	for _, c := range slices.Concat(grid, stereo) {
		gain, beyond := c.Curve.advantage(c.Variants[0])
		alone, _ := c.Curve.advantage(c.Variants[1])
		t.Logf("%-44s %d ch | model %+.2f dB (beyond the curve %t): source %+.2f, late %+.2f | frame alone %+.2f dB: source %+.2f, late %+.2f",
			c.Name, c.Channels, gain, beyond, c.Variants[0].Loss, c.Variants[0].Late, alone, c.Variants[1].Loss, c.Variants[1].Late)

		if c.Class == "control" && math.Abs(c.Variants[0].Loss-modelDryLoss) > 0.1*-modelDryLoss {
			t.Errorf("%s: the source is at %+.2f dB, measured %+.2f", c.Name, c.Variants[0].Loss, modelDryLoss)
		}
	}

	for v, name := range []string{"model", "frame alone"} {
		for _, class := range []string{"tails", "rooms"} {
			modelRow(t, modelTargetPins, class+", one channel, "+name, summariseModel(grid, v, func(c modelCell) bool { return c.Class == class }))
		}

		one := modelRow(t, modelTargetPins, "(a) Grid, one channel, "+name, summariseModel(grid, v, room))
		two := modelRow(t, modelTargetPins, "(b) stereo rooms, two channels, "+name, summariseModel(stereo, v, room))

		if one.N != 22 || two.N != 19 {
			t.Errorf("%d and %d recordings, want 22 and 19", one.N, two.N)
		}
	}
}

// modelDryLoss is the level of the chords without a room after the model, in dB.
const modelDryLoss = -8.2
