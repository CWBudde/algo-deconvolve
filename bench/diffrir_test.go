package bench

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
	algofft "github.com/cwbudde/algo-fft"
	"github.com/cwbudde/wav"
)

// This file scores deconvolve.Split with and without wpe.Subtract on real recordings: the 40
// binaural recordings of music in four rooms of DIFFRIR (testdata/README.md), five songs at two
// places in each (docs/decisions.md item 4.2, PLAN.md item 8.2 a). They only score; no setting
// is chosen on them.

const (
	// diffrirSet is the directory of the set inside the corpus.
	diffrirSet = "diffrir"
	// diffrirEarly is the end of the part of the measured response that the direct sound
	// is taken from, in seconds after its peak.
	diffrirEarly = 0.005
)

// diffrirRecording is a recording with what it is scored against.
type diffrirRecording struct {
	Name string
	// Case holds the recording and, as its source, the dry signal through the measured
	// response of channel 0 up to diffrirEarly after its peak. Its response is a unit
	// impulse: that source is on the time axis of the recording.
	Case *Case
	// Early and Late are the dry signal through the response of channel 0 up to sustainLate
	// after its peak, and through the rest of it.
	Early, Late []float64
}

// diffrirNames returns the recordings as paths without the ending _wet.wav.
func diffrirNames(t *testing.T) []string {
	t.Helper()

	wet, err := filepath.Glob(filepath.Join(corpusRoot, diffrirSet, "*", "bin*_song*_wet.wav"))
	if err != nil {
		t.Fatal(err)
	}

	if len(wet) == 0 {
		t.Skip(ErrNoCorpus)
	}

	for i, name := range wet {
		wet[i] = name[:len(name)-len("_wet.wav")]
	}

	return wet
}

// readChannels returns the channels of a WAV file at the sample rate of Grid, unscaled.
func readChannels(path string) ([][]float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	buf, err := wav.NewDecoder(f).FullPCMBuffer()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	if buf.Format.SampleRate != GridSampleRate || buf.Format.NumChannels < 1 {
		return nil, fmt.Errorf("%s: %d channels at %d Hz", path, buf.Format.NumChannels, buf.Format.SampleRate)
	}

	out := make([][]float64, buf.Format.NumChannels)
	for c := range out {
		out[c] = make([]float64, 0, len(buf.Data)/len(out))
	}

	for i, v := range buf.Data {
		out[i%len(out)] = append(out[i%len(out)], float64(v))
	}

	return out, nil
}

// readDiffrir reads a recording by its name from diffrirNames.
func readDiffrir(name string) (*diffrirRecording, error) {
	wet, err := readChannels(name + "_wet.wav")
	if err != nil {
		return nil, err
	}

	dry, err := readChannels(name + "_dry.wav")
	if err != nil {
		return nil, err
	}

	dir, base := filepath.Split(name)

	h, err := readChannels(dir + base[:len("bin0")] + "_ir.wav")
	if err != nil {
		return nil, err
	}

	if len(wet) != 2 || len(h) != 2 {
		return nil, fmt.Errorf("%s: %d channels and a response of %d, want 2", name, len(wet), len(h))
	}

	n := min(len(wet[0]), len(dry[0]))
	peak := peakIndex(h[0], 0, len(h[0]))

	through := func(from, to int) ([]float64, error) {
		taps, out := make([]float64, len(h[0])), make([]float64, n+len(h[0])-1)
		copy(taps[from:to], h[0][from:to])

		err := algofft.ConvolveReal64(out, dry[0][:n], taps)

		return out[:n], err
	}

	at := func(seconds float64) int { return peak + int(math.Round(seconds*GridSampleRate)) }

	direct, err := through(0, at(diffrirEarly))
	if err != nil {
		return nil, err
	}

	out := &diffrirRecording{Name: filepath.Base(filepath.Dir(name)) + "/" + base}

	out.Early, err = through(0, at(sustainLate))
	if err != nil {
		return nil, err
	}

	out.Late, err = through(at(sustainLate), len(h[0]))
	out.Case = &Case{
		SampleRate: GridSampleRate, S: direct, Y: [][]float64{wet[0][:n], wet[1][:n]},
		H: &IR{SampleRate: GridSampleRate, Channels: [][]float64{{1}}, PreDelay: []int{0}},
	}

	return out, err
}

// diffrirCell is a recording with what every arm does to it.
type diffrirCell struct {
	armCell

	// Early and Late are the changes of the level of the early and of the late part in dB,
	// without Step.
	Early, Late [arms]float64
}

func diffrirCellOf(name string) (diffrirCell, error) {
	var out diffrirCell

	r, err := readDiffrir(name)
	if err != nil {
		return out, err
	}

	cell := splitCell{Name: r.Name, Class: "real"}

	cell.Trivial, err = siSDROf(r.Case, r.Case.Y[0])
	if err != nil {
		return out, err
	}

	var estimates [][]float64

	room, err := params.EstimateRoom(r.Case.Y, GridSampleRate, params.T60Options{})
	if err != nil {
		return out, err
	}

	out.armCell, estimates, err = armCellOf(r.Case, cell, room, allArms())
	if err != nil {
		return out, err
	}

	// Both parts are fitted to an estimate together.
	fit, err := leastSquares([][]float64{r.Early, r.Late})
	if err != nil {
		return out, err
	}

	before, gains := make([]float64, 2), make([]float64, 2)

	err = fit.Solve(before, r.Case.Y[0])
	if err != nil {
		return out, err
	}

	for i, a := range allArms() {
		err = fit.Solve(gains, estimates[i])
		if err != nil {
			return out, err
		}

		out.Early[a] = 20*math.Log10(math.Abs(gains[0]/before[0])) - out.Step[a]
		out.Late[a] = 20*math.Log10(math.Abs(gains[1]/before[1])) - out.Step[a]
	}

	return out, nil
}

var (
	diffrirPins = map[string]armStats{
		"with an estimate, Split":                     {N: 28, Improved: 24, Median: 0.78, Lowest: -0.39, Level: 0, Resynthesis: 0.21},
		"with an estimate, with Subtract":             {N: 28, Improved: 26, Ahead: 28, Median: 1.75, Lowest: -0.28, Level: 0, Quiet: 1, Resynthesis: 0.61},
		"with an estimate, with Subtract, 341 ms":     {N: 28, Improved: 26, Ahead: 28, Median: 1.19, Lowest: -0.37, Level: 0, Resynthesis: 0.47},
		"with an estimate, Subtract alone":            {N: 28, Improved: 28, Ahead: 23, Median: 1.21, Lowest: 0.12, Level: math.NaN(), Resynthesis: math.NaN()},
		"with an estimate, Subtract alone, 341 ms":    {N: 28, Improved: 28, Ahead: 15, Median: 0.38, Lowest: 0.03, Level: math.NaN(), Resynthesis: math.NaN()},
		"without an estimate, Split":                  {N: 12, Improved: 0, Missing: 12, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
		"without an estimate, with Subtract":          {N: 12, Improved: 0, Missing: 12, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
		"without an estimate, with Subtract, 341 ms":  {N: 12, Improved: 0, Missing: 12, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
		"without an estimate, Subtract alone":         {N: 12, Improved: 0, Missing: 12, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
		"without an estimate, Subtract alone, 341 ms": {N: 12, Improved: 0, Missing: 12, Median: 0, Lowest: 0, Level: math.NaN(), Resynthesis: math.NaN()},
	}
	// diffrirLevelPins holds the medians of Early, Late and Step of a diffrirCell.
	diffrirLevelPins = map[string][3]float64{
		"with an estimate, Split":                     {-3.22, -5.12, -3.69},
		"with an estimate, with Subtract":             {-4.45, -14.24, -2.30},
		"with an estimate, with Subtract, 341 ms":     {-3.68, -9.19, -3.10},
		"with an estimate, Subtract alone":            {-1.01, -9.16, 0},
		"with an estimate, Subtract alone, 341 ms":    {-0.19, -3.59, 0},
		"without an estimate, Split":                  {0, 0, 0},
		"without an estimate, with Subtract":          {0, 0, 0},
		"without an estimate, with Subtract, 341 ms":  {0, 0, 0},
		"without an estimate, Subtract alone":         {0, 0, 0},
		"without an estimate, Subtract alone, 341 ms": {0, 0, 0},
	}
)

// TestSplitSubtractReal runs the arms on the 40 recordings.
func TestSplitSubtractReal(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to run the arms on the recordings of DIFFRIR")
	}

	names := diffrirNames(t)
	cells := make([]diffrirCell, len(names))

	err := drrParallel(len(names), func(i int) error {
		var err error

		cells[i], err = diffrirCellOf(names[i])

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	scored := make([]armCell, len(cells))
	for i, c := range cells {
		scored[i] = c.armCell
	}

	for _, estimated := range []bool{true, false} {
		group := "without an estimate"
		if estimated {
			group = "with an estimate"
		}

		for _, a := range allArms() {
			armRow(t, diffrirPins, group, scored, a, func(c armCell) bool { return c.estimated() == estimated })

			var early, late, step []float64

			for _, c := range cells {
				if c.estimated() == estimated {
					early, late, step = append(early, c.Early[a]), append(late, c.Late[a]), append(step, c.Step[a])
				}
			}

			name := group + ", " + a.String()
			got, want := [3]float64{t60MedianOf(early), t60MedianOf(late), t60MedianOf(step)}, diffrirLevelPins[name]
			t.Logf("%-52s up to 128 ms %+.2f dB (%+.2f to %+.2f), after it %+.2f dB; step of the level %+.2f dB",
				name, got[0], slices.Min(early), slices.Max(early), got[1], got[2])

			_, ok := diffrirLevelPins[name]
			for i := range got {
				ok = ok && math.Abs(got[i]-want[i]) <= 0.1
			}

			if !ok {
				t.Errorf("%s: early part, late part and level change by %+.2f dB, measured %+.2f", name, got, want)
			}
		}
	}
}
