package bench

import (
	"fmt"
	"math"
	"testing"

	"github.com/cwbudde/algo-deconvolve/informed"
	algofft "github.com/cwbudde/algo-fft"
)

// This file scores the correction of a drift between the clocks of the two files by
// informed.Estimate (docs/decisions.md item 4.7) on the recordings of informedGrid, channel 0, by
// targets that were fixed before its first run there:
//
//	(a) With a drift of 10, 30 and 100 ppm, the sign alternating with the index of the recording,
//	    the median of NPMBand is at most 1 dB above that of the same recordings without a drift.
//	(b) Without a drift, as they are and with the bursts of TestInformedBursts at both levels, the median
//	    of NPMBand does not rise against informed.Options.NoDrift, which is the package as it was
//	    before, and no recording loses more than 0.5 dB.
//
// A run on all 100 takes more than an hour of processor time, and with the bursts more than three.
// The recordings that every run scores were fixed before the first one as well: the seven that
// TestInformedBursts always scores, against pins. To save time a run takes them without a drift and
// at 100 ppm only, and leaves it to TestEstimateNoDrift of the package to compare with NoDrift.
// With ALGO_DECONVOLVE_CALIBRATE=1 the tests score all of it.

// driftedHalf is half the number of samples that a sample of drifted is made of.
const driftedHalf = 128

// drifted returns x as a clock that runs faster by drift records it: sample n is x at n/(1+drift).
// It is a sum by a sinc under a Blackman-Harris window, slow and accurate, and shares nothing with
// the conversion of package informed, whose errors it would hide if it did.
func drifted(x []float64, drift float64) []float64 {
	// The window over the distance, in steps of 1/density samples and linear between them.
	const density = 512

	window := make([]float64, driftedHalf*density+2)
	for i := range window {
		a := math.Pi * float64(i) / (driftedHalf * density)
		window[i] = 0.35875 + 0.48829*math.Cos(a) + 0.14128*math.Cos(2*a) + 0.01168*math.Cos(3*a)
	}

	out := make([]float64, int(math.Round(float64(len(x))*(1+drift))))

	for n := range out {
		at := float64(n) / (1 + drift)
		whole := int(math.Floor(at))
		part := at - float64(whole)

		if part == 0 {
			if whole < len(x) {
				out[n] = x[whole]
			}

			continue
		}

		// sin(π(part−j)) is ±sin(π·part).
		sin, sum := math.Sin(math.Pi*part)/math.Pi, 0.0

		for j := 1 - driftedHalf; j <= driftedHalf; j++ {
			k := whole + j
			if k < 0 || k >= len(x) {
				continue
			}

			u := part - float64(j)
			place := math.Abs(u) * density
			i := int(place)
			v := x[k] * (window[i] + (place-float64(i))*(window[i+1]-window[i])) / u

			if j%2 == 0 {
				sum += v
			} else {
				sum -= v
			}
		}

		out[n] = sum * sin
	}

	return out
}

// TestDrifted checks drifted against sines up to 23 kHz.
func TestDrifted(t *testing.T) {
	t.Parallel()

	const samples = 30000

	for _, hz := range []float64{100, 1000, 20000, 22000, 23000} {
		step := 2 * math.Pi * hz / GridSampleRate

		x := make([]float64, samples)
		for i := range x {
			x[i] = math.Sin(step * float64(i))
		}

		for _, drift := range []float64{1e-4, -1e-4, 1e-5, 0} {
			y := drifted(x, drift)
			rest, whole := 0.0, 0.0

			for n := driftedHalf; n < len(y)-driftedHalf-1; n++ {
				want := math.Sin(step * float64(n) / (1 + drift))
				rest += (y[n] - want) * (y[n] - want)
				whole += want * want
			}

			// Measured: −112 dB at the worst, at 23 kHz.
			if e := 10 * math.Log10(rest/whole); !(e < -100) || len(y) != int(math.Round(samples*(1+drift))) {
				t.Errorf("%g Hz at %g ppm: an error of %.1f dB, %d samples", hz, 1e6*drift, e, len(y))
			}
		}
	}
}

// withDrift returns channel ch of the recording of c as it is if the dry signal takes longer by
// drift in it, with the same noise and of the same length.
func withDrift(c *Case, ch int, drift float64) ([]float64, error) {
	s, h := drifted(c.S, drift), c.H.Channels[ch]
	z := make([]float64, len(s)+len(h)-1)

	err := algofft.ConvolveReal64(z, s, h)
	if err != nil {
		return nil, err
	}

	y := make([]float64, len(c.Y[ch]))
	copy(y, z)

	for i, v := range c.Noise[ch] {
		y[i] += v
	}

	return y, nil
}

// driftSizes are the drifts of target (a) in ppm.
func driftSizes() []float64 { return []float64{10, 30, 100} }

// driftScored reports whether a run scores entry i of driftSizes.
func driftScored(i int) bool { return calibrating() || i == len(driftSizes())-1 }

// driftCell is one recording of informedGrid, and with Level one of TestInformedBursts.
type driftCell struct {
	Name   string
	Kind   DryKind
	Room   bool
	Always bool
	// Seconds is the length of the recording.
	Seconds float64
	// Without is the score without a drift with the default options, and Before with NoDrift.
	// Corrected is the drift in ppm that was found all the same.
	Without, Before informedScore
	Corrected       float64
	// Found and With are the drift and the score at each of driftSizes, whose signs are those of
	// Sign.
	Sign  float64
	Found [3]float64
	With  [3]informedScore
}

// driftAlways reports whether every run scores recording n of informedGrid.
func driftAlways(n int) bool { return n%(2*informedEvery) == informedFirst }

// driftCells returns the recordings that a run scores, without their scores, and the index in Grid
// of each.
func driftCells() ([]driftCell, []int) {
	var (
		cells  []driftCell
		picked []int
	)

	scenarios := Grid()

	for n, i := range informedGrid() {
		if driftAlways(n) || calibrating() {
			cells = append(cells, driftCell{
				Name: scenarios[i].Name, Kind: scenarios[i].Dry.Kind, Room: scenarios[i].Room != nil,
				Always: driftAlways(n), Sign: 1 - 2*float64(n%2),
			})
			picked = append(picked, i)
		}
	}

	return cells, picked
}

// driftPin holds the number of recordings of a row and medians of NPMBand in dB: without a drift,
// and at each of driftSizes.
type driftPin struct {
	N       int
	Without float64
	With    [3]float64
}

func (p driftPin) near(want driftPin) bool {
	ok := p.N == want.N && math.Abs(p.Without-want.Without) <= 1
	for i, v := range p.With {
		ok = ok && (!driftScored(i) || math.Abs(v-want.With[i]) <= 1)
	}

	return ok
}

// driftPins holds the rows of TestInformedDrift.
var driftPins = map[string]driftPin{
	"every run": {N: 7, Without: -24.90, With: [3]float64{-24.89, -24.85, -24.70}},
	"all":       {N: 100, Without: -28.64, With: [3]float64{-28.60, -28.59, -28.65}},
}

func TestInformedDrift(t *testing.T) {
	if testing.Short() {
		t.Skip("deconvolves recordings of Grid")
	}

	grid := gridCases(t)
	cells, picked := driftCells()

	err := drrParallel(len(cells), func(j int) error {
		c, cell := grid[picked[j]].Case, &cells[j]
		cell.Seconds = float64(len(c.Y[0])) / GridSampleRate

		with, res, err := informedRun(c, c.Y[:1], informed.Options{})
		if err != nil {
			return err
		}

		cell.Without, cell.Before, cell.Corrected = with, with, res.Drift

		if calibrating() {
			var old *informed.Result

			cell.Before, old, err = informedRun(c, c.Y[:1], informed.Options{NoDrift: true})
			if err != nil {
				return err
			}

			if res.Drift == 0 && !sameResponse(res, old) {
				return fmt.Errorf("%s: no drift was corrected, and the result is another one", cell.Name)
			}
		}

		for i, ppm := range driftSizes() {
			if !driftScored(i) {
				cell.Found[i], cell.With[i].NPM = math.NaN(), math.NaN()

				continue
			}

			y, err := withDrift(c, 0, cell.Sign*ppm*1e-6)
			if err != nil {
				return err
			}

			cell.With[i], res, err = informedRun(c, [][]float64{y}, informed.Options{})
			if err != nil {
				return err
			}

			cell.Found[i] = res.Drift
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for j, c := range cells {
		grid[picked[j]].checkUnchanged(t)

		line := fmt.Sprintf("%-46s NPMBand %6.2f (before %6.2f, corrected %+.4f ppm)", c.Name, c.Without.NPM, c.Before.NPM, c.Corrected)

		for i, ppm := range driftSizes() {
			off := c.Found[i] - c.Sign*ppm
			line += fmt.Sprintf(" | %+g ppm: %6.2f, off %+.4f ppm, %+.4f samples", c.Sign*ppm, c.With[i].NPM, off, off*1e-6*c.Seconds*GridSampleRate)

			if c.With[i].Delay != 0 {
				t.Errorf("%s at %g ppm: the direct path is off by %d samples", c.Name, c.Sign*ppm, c.With[i].Delay)
			}
		}

		t.Log(line)
	}

	driftRow(t, "every run", cells, func(c driftCell) bool { return c.Always })

	if calibrating() {
		driftRow(t, "all", cells, func(driftCell) bool { return true })
		driftErrors(t, cells)
	}
}

// sameResponse reports whether two results hold the same response, level and place, bit for bit.
func sameResponse(a, b *informed.Result) bool {
	if a.Level != b.Level || a.Offset != b.Offset || len(a.IR) != len(b.IR) {
		return false
	}

	for c := range a.IR {
		if a.PreDelay[c] != b.PreDelay[c] || len(a.IR[c]) != len(b.IR[c]) {
			return false
		}

		for i, v := range a.IR[c] {
			if v != b.IR[c][i] {
				return false
			}
		}
	}

	return true
}

// driftRow checks a group of cells against its pin, and all of them against target (a) and the part
// of (b) without bursts.
func driftRow(t *testing.T, name string, cells []driftCell, sel func(driftCell) bool) {
	t.Helper()

	var (
		got             driftPin
		without, before []float64
		with            [3][]float64
		equal           int
		loss, most      float64
	)

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		got.N++

		without, before = append(without, c.Without.NPM), append(before, c.Before.NPM)
		loss, most = math.Max(loss, c.Without.NPM-c.Before.NPM), math.Max(most, math.Abs(c.Corrected))

		if c.Corrected == 0 {
			equal++
		}

		for i, s := range c.With {
			with[i] = append(with[i], s.NPM)
		}
	}

	got.Without = t60MedianOf(without)
	for i, v := range with {
		got.With[i] = t60MedianOf(v)
	}

	t.Logf("%s: NPMBand %.2f dB without a drift, %.2f dB at %v ppm | before %.2f dB, %d of %d the same, a loss of at most %.2f dB, at most %.4f ppm corrected",
		name, got.Without, got.With, driftSizes(), t60MedianOf(before), equal, got.N, loss, most)

	if got.N == 100 {
		for i, v := range got.With {
			if !(v <= got.Without+1) {
				t.Errorf("%s at %g ppm: target (a) is missed", name, driftSizes()[i])
			}
		}
	}

	if !(got.Without <= t60MedianOf(before)) || !(loss <= 0.5) {
		t.Errorf("%s: target (b) is missed", name)
	}

	if want := driftPins[name]; !got.near(want) {
		t.Errorf("%s: %+v, measured %+v", name, got, want)
	}
}

// driftErrors logs the error of the drift by the kind of the source and by the response.
func driftErrors(t *testing.T, cells []driftCell) {
	t.Helper()

	log := func(name string, sel func(driftCell) bool) {
		line := fmt.Sprintf("%-12s", name)

		for i, ppm := range driftSizes() {
			var off, samples, loss []float64

			for _, c := range cells {
				if sel(c) {
					e := math.Abs(c.Found[i] - c.Sign*ppm)
					off, samples = append(off, e), append(samples, e*1e-6*c.Seconds*GridSampleRate)
					loss = append(loss, c.With[i].NPM-c.Without.NPM)
				}
			}

			line += fmt.Sprintf(" | %3g ppm (%d): off %.4f, at most %.4f ppm; %.4f, at most %.4f samples; loss %+.2f, at most %+.2f dB",
				ppm, len(off), t60MedianOf(off), maxOf(off), t60MedianOf(samples), maxOf(samples), t60MedianOf(loss), maxOf(loss))
		}

		t.Log(line)
	}

	for _, kind := range sparseKinds() {
		log(kind.String(), func(c driftCell) bool { return c.Kind == kind })
	}

	log("tails", func(c driftCell) bool { return !c.Room })
	log("rooms", func(c driftCell) bool { return c.Room })
}

// maxOf returns the largest value of v.
func maxOf(v []float64) float64 {
	most := math.Inf(-1)
	for _, x := range v {
		most = math.Max(most, x)
	}

	return most
}

// TestInformedDriftBursts checks target (b) with the bursts of TestInformedBursts, and logs what a
// drift of 100 ppm does with them. It takes half an hour of processor time, so it runs only with
// ALGO_DECONVOLVE_CALIBRATE=1. Without it TestInformedBursts pins seven recordings, with the drift
// estimated.
func TestInformedDriftBursts(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to score the drift with bursts")
	}

	grid := gridCases(t)
	bursts, picked := informedBursts()
	cells := make([]driftCell, len(bursts))

	err := drrParallel(len(cells), func(j int) error {
		c, cell, b := grid[picked[j]].Case, &cells[j], bursts[j]
		*cell = driftCell{Name: b.Name, Seconds: float64(len(c.Y[0])) / GridSampleRate, Sign: 1 - 2*float64(j/2%2)}

		run := func(x []float64, opts informed.Options) (informedScore, *informed.Result, error) {
			y, err := withBursts(x, b.Kind, b.Level, burstTestSeed+int64(picked[j]))
			if err != nil {
				return informedScore{}, nil, err
			}

			return informedRun(c, [][]float64{y}, opts)
		}

		with, res, err := run(c.Y[0], informed.Options{})
		if err != nil {
			return err
		}

		before, old, err := run(c.Y[0], informed.Options{NoDrift: true})
		if err != nil {
			return err
		}

		if res.Drift == 0 && !sameResponse(res, old) {
			return fmt.Errorf("%s: no drift was corrected, and the result is another one", cell.Name)
		}

		cell.Without, cell.Before, cell.Corrected = with, before, res.Drift

		y, err := withDrift(c, 0, cell.Sign*100e-6)
		if err != nil {
			return err
		}

		cell.With[0], res, err = run(y, informed.Options{})
		if err != nil {
			return err
		}

		cell.Found[0] = res.Drift

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for l, level := range burstLevels() {
		var (
			without, before, with, off []float64
			equal, missed              int
			loss, most                 float64
		)

		for j, c := range cells {
			if bursts[j].Level != level {
				continue
			}

			e := (c.Found[0] - c.Sign*100) * 1e-6 * c.Seconds * GridSampleRate
			t.Logf("%-46s %g dB: NPMBand %6.2f (before %6.2f, corrected %+.4f ppm), %6.2f at %+g ppm, off %+.3f samples",
				c.Name, level, c.Without.NPM, c.Before.NPM, c.Corrected, c.With[0].NPM, c.Sign*100, e)

			without, before, with = append(without, c.Without.NPM), append(before, c.Before.NPM), append(with, c.With[0].NPM)
			loss, most = math.Max(loss, c.Without.NPM-c.Before.NPM), math.Max(most, math.Abs(c.Corrected))

			if c.Corrected == 0 {
				equal++
			}

			if c.Found[0] == 0 {
				missed++
			} else {
				off = append(off, math.Abs(e))
			}
		}

		t.Logf("%g dB: NPMBand %.2f dB, before %.2f dB, %d of %d the same, a loss of at most %.2f dB, at most %.4f ppm corrected | at 100 ppm %.2f dB, not found in %d, off by %.3f, at most %.3f samples",
			level, t60MedianOf(without), t60MedianOf(before), equal, len(without), loss, most, t60MedianOf(with), missed, t60MedianOf(off), maxOf(off))

		if !(t60MedianOf(without) <= t60MedianOf(before)) || !(loss <= 0.5) {
			t.Errorf("%g dB: target (b) is missed", level)
		}

		if want := driftBurstPins[l]; !(math.Abs(t60MedianOf(with)-want) <= 1) {
			t.Errorf("%g dB: %.2f dB at 100 ppm, measured %.2f dB", level, t60MedianOf(with), want)
		}
	}
}

// driftBurstPins holds the medians of NPMBand in dB with bursts at each of burstLevels and a drift
// of 100 ppm.
var driftBurstPins = [2]float64{-11.01, -5.73}
