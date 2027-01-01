package bench

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// This file compares settings of wpe.Subtract by what they keep of sustained chords at an equal
// reduction of the late reverberation (sustainCurve.advantage). Loss and Late of
// MeasureSustain alone do not say which of two settings is better, because every
// setting that reduces more also takes more of the chord.
//
// It was made for docs/decisions.md item 4.3, a source model for the weights that was not
// merged. What stays is that a frame of twice the default length keeps more of the chords than
// the default frame does at any shape: on Grid by little and not in every recording, in the 14
// rooms of stereoRooms with both channels in all 19 (TestWPELongFrame). The frame was found
// on the development set, together with the model.

// longFrame is the setting of TestWPELongFrame: twice the default frame, and with it
// twice the default delay.
func longFrame() wpe.SubtractOptions {
	return wpe.SubtractOptions{FrameSeconds: 2 * wpe.DefaultSubtractFrameSeconds}
}

// sustainCurve holds the points that wpe.Subtract reaches on one recording with its default
// options but the shape, from the recording as it is over ever larger shares of shape 0 to
// ever larger shapes. Neighbours are neighbours on the curve, which need not fall steadily in
// Late.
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

// measureCurve returns the curve of wpe.Subtract on the channels of c, and the measure of
// further estimates.
func measureCurve(c *Case, channels int, estimates ...[]float64) (sustainCurve, []Sustain, error) {
	var outputs [][]float64

	for _, shape := range curveShapes() {
		out, err := wpe.Subtract(c.Y[:channels], c.SampleRate, wpe.SubtractOptions{Shape: &shape})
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

// curveCell is one recording of chords as wpe.Subtract leaves it, with a number of channels.
type curveCell struct {
	Name, Class string
	Channels    int
	// Curve is the one to compare with, and Plain its point of the shape DefaultShape.
	Curve sustainCurve
	Plain Sustain
	// Variants are the measures of the settings that were asked for.
	Variants []Sustain
}

// curveCellOf measures the settings on the channels of c, and the curve of wpe.Subtract.
func curveCellOf(c *Case, name, class string, channels int, settings ...wpe.SubtractOptions) (curveCell, error) {
	out, estimates := curveCell{Name: name, Class: class, Channels: channels}, make([][]float64, 0, len(settings))

	for _, opts := range settings {
		s, err := wpe.Subtract(c.Y[:channels], c.SampleRate, opts)
		if err != nil {
			return out, fmt.Errorf("%s: %w", name, err)
		}

		estimates = append(estimates, s[0])
	}

	var err error

	out.Curve, out.Variants, err = measureCurve(c, channels, estimates...)
	if err != nil {
		return out, fmt.Errorf("%s: %w", name, err)
	}

	out.Plain = out.Curve[1+len(curveAmounts())+slices.Index(curveShapes(), wpe.DefaultShape)]

	return out, nil
}

// curveStats summarises a setting over a group of cells.
type curveStats struct {
	N, Better, Beyond int
	// Advantage, Loss and Late are medians in dB, PlainLoss and PlainLate those of
	// curveCell.Plain. Least is the smallest advantage.
	Advantage, Loss, Late, PlainLoss, PlainLate, Least float64
}

func summariseCurves(cells []curveCell, variant int, sel func(curveCell) bool) curveStats {
	var advantages, loss, late, plainLoss, plainLate []float64

	s := curveStats{Least: math.Inf(1)}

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

// curveRow logs a row and compares it with its pin.
func curveRow(t *testing.T, pins map[string]curveStats, name string, s curveStats) {
	t.Helper()
	t.Logf("%-46s n %2d, better %2d, beyond the curve %d | advantage %+.2f dB, least %+.2f | source %+.2f dB, late %+.2f dB | shape 0.25 on the curve: source %+.2f dB, late %+.2f dB",
		name, s.N, s.Better, s.Beyond, s.Advantage, s.Least, s.Loss, s.Late, s.PlainLoss, s.PlainLate)

	want, ok := pins[name]
	near := func(a, b float64) bool { return math.Abs(a-b) <= 0.1 || math.IsNaN(a) && math.IsNaN(b) }

	if !ok || s.N != want.N || s.Better != want.Better || s.Beyond != want.Beyond || !near(s.Advantage, want.Advantage) ||
		!near(s.Loss, want.Loss) || !near(s.Late, want.Late) || !near(s.PlainLoss, want.PlainLoss) || !near(s.PlainLate, want.PlainLate) ||
		math.Abs(s.Least-want.Least) > 0.1*max(1, math.Abs(want.Least)) {
		t.Errorf("%s: %+v, measured %+v", name, s, want)
	}
}

// gridCurves returns the cells of the sustained chords of Grid, the dry control among
// them, with channel 0 alone.
func gridCurves(t *testing.T, settings ...wpe.SubtractOptions) []curveCell {
	t.Helper()

	var chords []gridCase

	for _, g := range gridCases(t) {
		if g.Scenario.Dry.Kind == DrySustained {
			chords = append(chords, g)
		}
	}

	cells := make([]curveCell, len(chords))

	err := drrParallel(len(chords), func(i int) error {
		class := "tails"

		switch sc := chords[i].Scenario; {
		case sc.Room != nil:
			class = "rooms"
		case sc.Tail == nil:
			class = "control"
		}

		var err error

		cells[i], err = curveCellOf(chords[i].Case, chords[i].Scenario.Name, class, 1, settings...)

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

// stereoCurves returns the cells of the chords in stereoRooms with the given number of
// channels.
func stereoCurves(t *testing.T, channels int, settings ...wpe.SubtractOptions) []curveCell {
	t.Helper()

	set := stereoChords(t)
	cells := make([]curveCell, len(set.sources))

	err := drrParallel(len(cells), func(i int) error {
		src := set.sources[i]

		c, err := src.mix(set.responses[src.condition])
		if err != nil {
			return err
		}

		name := fmt.Sprintf("%s_snr%gdB", set.conditions[src.condition].Name, src.snr)
		cells[i], err = curveCellOf(c, name, "stereo rooms", channels, settings...)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return cells
}

// longFramePins holds the rows of TestWPELongFrame.
var longFramePins = map[string]curveStats{
	"tails, one channel":         {N: 13, Better: 10, Beyond: 0, Advantage: 0.12, Least: -0.05, Loss: -0.65, Late: -2.16, PlainLoss: -2.31, PlainLate: -4.83},
	"rooms, one channel":         {N: 9, Better: 6, Beyond: 0, Advantage: 0.41, Least: -0.10, Loss: -0.70, Late: -1.37, PlainLoss: -2.96, PlainLate: -3.44},
	"stereo rooms, two channels": {N: 19, Better: 19, Beyond: 0, Advantage: 0.48, Least: 0.04, Loss: -2.43, Late: -5.54, PlainLoss: -5.67, PlainLate: -10.68},
}

// TestWPELongFrame pins what a frame of 341 ms keeps of sustained chords, against the curve of
// the default frame at the same reduction: of those of Grid with channel 0 alone, and of
// those in stereoRooms with both channels. It also reduces less, about half as much in dB, so
// it is no better default by itself (docs/decisions.md item 4.3).
func TestWPELongFrame(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders the whole grid")
	}

	grid, stereo := gridCurves(t, longFrame()), stereoCurves(t, 2, longFrame())

	for _, class := range []string{"tails", "rooms"} {
		curveRow(t, longFramePins, class+", one channel", summariseCurves(grid, 0, func(c curveCell) bool { return c.Class == class }))
	}

	curveRow(t, longFramePins, "stereo rooms, two channels", summariseCurves(stereo, 0, func(curveCell) bool { return true }))
}
