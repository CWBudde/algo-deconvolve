package bench

import (
	"fmt"
	"math"
	"slices"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/joint"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/wpe"
)

// jointVariant is a setting of package joint.
type jointVariant struct {
	name string
	opts joint.Options
}

// jointVariants returns the default and settings that differ from it in one point.
func jointVariants() []jointVariant {
	return []jointVariant{
		{name: "default"},
		{"source free", joint.Options{Components: joint.FreeSource}},
		{"weighted, 0.2", joint.Options{Weight: 0.2}},
		{"weighted, 0.5", joint.Options{Weight: 0.5}},
		{"weighted, 0.8", joint.Options{Weight: 0.8}},
		{"6 components", joint.Options{Components: 6}},
		{"20 components", joint.Options{Components: 20}},
		{"attenuation 20 dB", joint.Options{MaxAttenuationDB: 20}},
		{"attenuation without limit", joint.Options{MaxAttenuationDB: math.Inf(1)}},
	}
}

// jointDevelopmentRow is a variant on the development set.
type jointDevelopmentRow struct {
	tails, rooms, chords, control splitStats
}

// runJointDevelopment returns a row per function: each returns Direct for a recording and its estimate.
func runJointDevelopment(t *testing.T, sel func(drrSource) bool, fs []func(*Case, *params.RoomEstimate) ([]float64, error)) []jointDevelopmentRow {
	t.Helper()

	set := splitDevelopmentSet(t)
	set.sources = slices.DeleteFunc(set.sources, func(s drrSource) bool { return !sel(s) })
	cells := make([][]splitCell, len(fs))

	for v := range cells {
		cells[v] = make([]splitCell, len(set.sources))
	}

	err := drrParallel(len(set.sources), func(i int) error {
		c, cell, err := set.recording(i, 1)
		if err != nil {
			return err
		}

		room, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil {
			return err
		}

		cell.Status = room.Status

		for v, f := range fs {
			cells[v][i] = cell

			if _, ok := dereverb.FromEstimate(room); !ok || !cell.counts() && cell.Kind != DrySustained && cell.Class != "control" {
				continue
			}

			direct, err := f(c, room)
			if err != nil {
				return err
			}

			after, err := siSDROf(c, direct)
			if err != nil {
				return err
			}

			cells[v][i].Gain = after - cell.Trivial
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	rows := make([]jointDevelopmentRow, len(fs))

	for v := range rows {
		estimated := func(c splitCell) bool { return c.counts() && c.Status == params.StatusOK }
		rows[v] = jointDevelopmentRow{
			tails:   summariseSplit(cells[v], func(c splitCell) bool { return estimated(c) && !c.room() }),
			rooms:   summariseSplit(cells[v], func(c splitCell) bool { return estimated(c) && c.room() }),
			chords:  summariseSplit(cells[v], func(c splitCell) bool { return c.Kind == DrySustained && c.Class != "control" }),
			control: summariseSplit(cells[v], func(c splitCell) bool { return c.Class == "control" }),
		}
	}

	return rows
}

func (r jointDevelopmentRow) String() string {
	return fmt.Sprintf("tails %+.2f dB, %d of %d, least %+.2f | rooms %+.2f dB, %d of %d, least %+.2f | chords least %+.2f | dry least %+.2f",
		r.tails.Median, r.tails.Improved, r.tails.N, r.tails.Lowest, r.rooms.Median, r.rooms.Improved, r.rooms.N, r.rooms.Lowest, r.chords.Lowest, r.control.Lowest)
}

// TestJointDevelopment compares the settings of package joint on the development set of TestSplitDevelopment,
// by the rule of that test, on the recordings with a room estimate: no chord falls by more than 0.5 dB and
// no dry recording falls, the number that improve is within one of the most, and among those the sum of the
// medians is the largest. By the last part 6 components would be ahead of the default by 0.08 dB; the
// settings were chosen on a prototype with another start of the NMF, where they were level, and were not
// changed after the first run on Grid. It takes 9 minutes and asserts the other parts for the default, so it runs
// only with ALGO_DECONVOLVE_CALIBRATE=1.
func TestJointDevelopment(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to compare the settings of package joint")
	}

	variants := jointVariants()
	fs := []func(*Case, *params.RoomEstimate) ([]float64, error){splitDirect}

	for _, v := range variants {
		fs = append(fs, func(c *Case, room *params.RoomEstimate) ([]float64, error) {
			return jointDirect(c.Y, c.SampleRate, room, v.opts)
		})
	}

	rows := runJointDevelopment(t, func(drrSource) bool { return true }, fs)
	t.Logf("%-28s %v", "Split", rows[0])

	most := 0

	for v, r := range rows[1:] {
		t.Logf("%-28s %v", variants[v].name, r)

		if r.chords.Lowest >= -0.5 && r.control.Lowest >= 0 {
			most = max(most, r.tails.Improved+r.rooms.Improved)
		}
	}

	d := rows[1]
	if d.chords.Lowest < -0.5 || d.control.Lowest < 0 {
		t.Errorf("the default lowers a chord by %.2f dB and a dry recording by %.2f dB", -d.chords.Lowest, -d.control.Lowest)
	}

	if n := d.tails.Improved + d.rooms.Improved; n < most-1 {
		t.Errorf("the default improves %d recordings, another setting %d", n, most)
	}

	if s := rows[0]; d.tails.Median < s.tails.Median+0.5 || d.rooms.Median < s.rooms.Median+0.5 {
		t.Errorf("the default gains %.2f and %.2f dB, Split %.2f and %.2f dB", d.tails.Median, d.rooms.Median, s.tails.Median, s.rooms.Median)
	}
}

// TestJointSubtractDevelopment reports, without a limit, joint.SplitRoom after wpe.Subtract next to each alone and to
// deconvolve.Split with Options.Subtract, on the recordings of the development set with two channels
// (docs/decisions.md item 4.6).
func TestJointSubtractDevelopment(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run joint after wpe.Subtract")
	}

	conditions := drrDevelopment()
	two := func(s drrSource) bool {
		if s.condition < 0 {
			return false
		}

		c := conditions[s.condition]

		return len(c.Tails) == 2 || c.Room != nil && len(c.Room.Receivers) == 2
	}

	names := []string{"Split", "Split with Subtract", "joint", "joint after Subtract"}
	rows := runJointDevelopment(t, two, []func(*Case, *params.RoomEstimate) ([]float64, error){
		splitDirect,
		func(c *Case, room *params.RoomEstimate) ([]float64, error) {
			res, err := deconvolve.SplitRoom(c.Y, c.SampleRate, room, deconvolve.Options{Subtract: &wpe.SubtractOptions{}})
			if err != nil {
				return nil, err
			}

			return res.Direct, nil
		},
		func(c *Case, room *params.RoomEstimate) ([]float64, error) {
			return jointDirect(c.Y, c.SampleRate, room, joint.Options{})
		},
		func(c *Case, room *params.RoomEstimate) ([]float64, error) {
			y, err := wpe.Subtract(c.Y, c.SampleRate, wpe.SubtractOptions{})
			if err != nil {
				return nil, err
			}

			return jointDirect(y, c.SampleRate, room, joint.Options{})
		},
	})

	for i, r := range rows {
		t.Logf("%-22s %v", names[i], r)
	}
}

func splitDirect(c *Case, room *params.RoomEstimate) ([]float64, error) {
	res, err := deconvolve.SplitRoom(c.Y, c.SampleRate, room, deconvolve.Options{})
	if err != nil {
		return nil, err
	}

	return res.Direct, nil
}

func jointDirect(y [][]float64, sampleRate int, room *params.RoomEstimate, opts joint.Options) ([]float64, error) {
	res, err := joint.SplitRoom(y, sampleRate, room, opts)
	if err != nil {
		return nil, err
	}

	return res.Direct, nil
}

// TestJointDry reports what joint.Split does to dry recordings that read as a room: the synthetic
// voices, the speakers of EARS that no limit of package params was chosen on and the string
// instruments of docs/decisions.md items 2.6 and 2.8. A recording without an estimate comes back as it
// is. It needs the corpus.
func TestJointDry(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run joint on dry voices and strings")
	}

	viols, guitars, wind := stringTestSegments(t)
	sources := slices.Concat(
		voiceTestDry(),
		speechDry(cut(speechFiles(t, "p002", "p004"), 2.5, 2.5), []float64{25, 30, 40, 50, 60}, 1150000),
		stringTestDry(viols, guitars, wind),
	)
	lines := make([]string, len(sources))

	err := drrParallel(len(sources), func(i int) error {
		c, err := sources[i].mix()
		if err != nil {
			return err
		}

		room, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil || room.Status != params.StatusOK {
			return err
		}

		split, err := splitGain(c, room)
		if err != nil {
			return err
		}

		before, err := siSDROf(c, c.Y[0])
		if err != nil {
			return err
		}

		res, err := joint.SplitRoom(c.Y, c.SampleRate, room, joint.Options{})
		if err != nil {
			return err
		}

		after, err := siSDROf(c, res.Direct)
		lines[i] = fmt.Sprintf("%s %s from %.1f dB: joint %+.1f dB, Split %+.1f dB, confirmed %v",
			sources[i].Set, sources[i].Name, before, after-before, split, res.Confirmed)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	kept := slices.DeleteFunc(slices.Clone(lines), func(s string) bool { return s == "" })
	t.Logf("%d of %d dry recordings have an estimate", len(kept), len(lines))

	for _, s := range kept {
		t.Log(s)
	}
}

// TestJointReal scores joint.Split on the 40 real recordings of DIFFRIR next to Split, as
// TestSplitSubtractReal does. No setting is chosen on them.
func TestJointReal(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run joint on the recordings of DIFFRIR")
	}

	names := diffrirNames(t)
	cells := make([]jointCell, len(names))

	err := drrParallel(len(names), func(i int) error {
		r, err := readDiffrir(names[i])
		if err != nil {
			return err
		}

		room, err := params.EstimateRoom(r.Case.Y, GridSampleRate, params.T60Options{})
		if err != nil {
			return err
		}

		c := jointCell{splitCell: splitCell{Name: r.Name, Class: "real", Status: room.Status}}

		c.Trivial, err = siSDROf(r.Case, r.Case.Y[0])
		if err != nil {
			return err
		}

		c.Gain, err = splitGain(r.Case, room)
		if err != nil {
			return err
		}

		c.Result, err = joint.SplitRoom(r.Case.Y, GridSampleRate, room, joint.Options{})
		if err != nil {
			return err
		}

		after, err := siSDROf(r.Case, c.Result.Direct)
		c.JointGain = after - c.Trivial
		cells[i] = c

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range cells {
		t.Logf("%-28s from %6.2f dB: joint %+.2f, Split %+.2f dB, confirmed %v, %v", c.Name, c.Trivial, c.JointGain, c.Gain, c.Result.Confirmed, c.Status)
	}

	estimated := func(c jointCell) bool { return c.Status == params.StatusOK }
	gain, n := jointMedian(cells, estimated, func(c jointCell) float64 { return c.JointGain })
	split, _ := jointMedian(cells, estimated, func(c jointCell) float64 { return c.Gain })
	least, _ := jointLeast(cells, estimated)
	ahead := jointShare(cells, estimated, jointCell.ahead) * float64(n)
	improved := jointShare(cells, estimated, func(c jointCell) float64 { return c.JointGain }) * float64(n)

	t.Logf("%d with an estimate: joint %+.2f dB, least %+.2f, %.0f improve, %.0f ahead of Split with %+.2f dB", n, gain, least, improved, ahead, split)
}
