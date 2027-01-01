package bench

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cwbudde/algo-deconvolve/informed"
	"github.com/cwbudde/algo-deconvolve/metrics"
)

// This file scores informed.Estimate on the 40 binaural recordings of music of DIFFRIR (see
// diffrir_test.go) against the measured response of the same path (docs/decisions.md item 4.5). Its
// target was fixed before the first run: (d) a median LSDEarlySmoothedBand of at most 1 dB in
// channel 0. No setting is chosen on them.
//
// (d) is MISSED, with 4.49 dB. What is off is the level: at the level at which each response fits best
// the median is 0.62 dB, and the dry signal through the response explains more of the recording than
// through the measured one. Both responses have 1.0 at their direct path, but the package takes the
// direct path to be flat where the music excites nothing, and with the loudspeaker in the chain it is
// not. Of the same kind is the place of the direct path: the pulse of the loudspeaker has more than
// one peak, and the package takes the first that reaches half of the largest, mostly 6 samples
// before it, and in the hallway one 90 to 345 samples before it. On the time axis of the recording
// NPMBand reads −15.2 dB. The late distances of the dampened room, 13 dB, compare noise with noise:
// 100 ms after the peak the measured response has reached its own.
//
// All 40 take 20 minutes of processor time. Without ALGO_DECONVOLVE_CALIBRATE=1 the test scores the
// first song at each of the eight places.

// informedReal is one recording with its scores.
type informedReal struct {
	Name           string
	Robust, Wiener informedScore
	// Explained is that of the robust solver in channel 0, and Ceiling the share of the recording
	// that the dry signal through the measured response explains.
	Explained, Ceiling float64
	// Shape is LSDEarlySmoothedBand at the level at which it is least, and Gain that level in dB.
	Shape, Gain float64
	// Placed is NPMBand with the response on the time axis of the recording, instead of with the
	// sample that was taken for the direct path on the peak of the measured response.
	Placed float64
	// Delay is the delay of channel 1 in samples and Ratio its level in dB, both relative to
	// channel 0, less those of the peaks of the measured response.
	Delay int
	Ratio float64
}

func informedRealOf(name string) (informedReal, error) {
	out := informedReal{Name: filepath.Base(filepath.Dir(name)) + "/" + filepath.Base(name)}

	dir, base := filepath.Split(name)

	var signals [3][][]float64

	for i, path := range []string{name + "_wet.wav", name + "_dry.wav", dir + base[:len("bin0")] + "_ir.wav"} {
		var err error

		signals[i], err = readChannels(path)
		if err != nil {
			return out, err
		}
	}

	wet, dry, h := signals[0], signals[1][0], signals[2]
	if len(wet) != 2 || len(h) != 2 {
		return out, fmt.Errorf("%s: %d channels and a response of %d, want 2", name, len(wet), len(h))
	}

	n := min(len(wet[0]), len(dry))
	peak := [2]int{peakIndex(h[0], 0, len(h[0])), peakIndex(h[1], 0, len(h[1]))}
	c := &Case{
		SampleRate: GridSampleRate, S: dry[:n], Y: [][]float64{wet[0][:n], wet[1][:n]},
		H: &IR{SampleRate: GridSampleRate, Channels: [][]float64{make([]float64, len(h[0]))}, PreDelay: []int{peak[0]}},
	}

	for i, v := range h[0] {
		c.H.Channels[0][i] = v / h[0][peak[0]]
	}

	_, rest, err := resynthesis(c.Y[0], &metrics.Estimate{S: c.S, H: h[:1]})
	if err != nil {
		return out, err
	}

	out.Ceiling = 1 - math.Pow(10, rest/10)

	var res *informed.Result

	out.Robust, res, err = informedRun(c, c.Y, informed.Options{})
	if err != nil {
		return out, err
	}

	out.Explained = res.Explained[0]
	out.Delay = res.PreDelay[1] - res.PreDelay[0] - (peak[1] - peak[0])
	out.Ratio = 20 * math.Log10(math.Abs(res.IR[1][res.PreDelay[1]]/(h[1][peak[1]]/h[0][peak[0]])))

	est := informedEstimate(res, c.S)

	out.Shape, out.Gain, err = bestLevel(c, est)
	if err != nil {
		return out, err
	}

	report, err := metrics.Score(
		&metrics.Truth{SampleRate: c.SampleRate, S: c.S, H: c.H.Channels, PreDelay: c.H.PreDelay, Y: [][]float64{{1}}},
		&metrics.Estimate{S: []float64{1}, H: est.H[:1], PreDelay: c.H.PreDelay}, metrics.Options{})
	if err != nil {
		return out, err
	}

	out.Placed = report.Channels[0].NPMBand

	out.Wiener, _, err = informedRun(c, c.Y[:1], informed.Options{Solver: informed.SolverWiener, WienerShare: wienerClean})

	return out, err
}

// bestLevel returns the least LSDEarlySmoothedBand in channel 0 over all levels of an estimate, and
// that level in dB. The square of the distance is a parabola of the level in dB, and three points
// give it.
func bestLevel(c *Case, est *metrics.Estimate) (distance, gain float64, err error) {
	const step = 3.0

	var squares [3]float64

	for i := range squares {
		x := make([]float64, len(est.H[0]))
		for k, v := range est.H[0] {
			x[k] = v * math.Pow(10, step*float64(i-1)/20)
		}

		report, err := metrics.Score(
			&metrics.Truth{SampleRate: c.SampleRate, S: c.S, H: c.H.Channels[:1], PreDelay: c.H.PreDelay[:1], Y: [][]float64{{1}}},
			&metrics.Estimate{S: []float64{1}, H: [][]float64{x}, PreDelay: est.PreDelay[:1]}, metrics.Options{})
		if err != nil {
			return 0, 0, err
		}

		v := report.Channels[0].LSDEarlySmoothedBand
		squares[i] = v * v
	}

	curvature, slope := (squares[0]+squares[2]-2*squares[1])/(step*step), (squares[2]-squares[0])/(2*step)
	gain = -slope / curvature

	return math.Sqrt(math.Max(0, squares[1]-slope*slope/(2*curvature))), gain, nil
}

// informedRealPin holds the number of a group of recordings and medians of their scores: Early,
// Late, T60, NPM and DRR are those of informedScore, the others those of informedReal.
type informedRealPin struct {
	N                                               int
	Early, Shape, Gain, Late, NPM, Placed, DRR, T60 float64
}

// near reports whether the numbers of a run are those of the pin.
func (p informedRealPin) near(want informedRealPin) bool {
	ok := p.N == want.N && math.Abs(p.T60-want.T60) <= 2

	for _, v := range [][2]float64{
		{p.Early, want.Early},
		{p.Shape, want.Shape},
		{p.Gain, want.Gain},
		{p.Late, want.Late},
		{p.NPM, want.NPM},
		{p.Placed, want.Placed},
		{p.DRR, want.DRR},
	} {
		ok = ok && math.Abs(v[0]-v[1]) <= 0.3
	}

	return ok
}

var informedRealPins = map[string]informedRealPin{
	"the first song": {N: 8, Early: 4.61, Shape: 0.75, Gain: 4.48, Late: 5.38, NPM: -0.62, Placed: -16.06, DRR: 0.69, T60: 7.5},
	"all":            {N: 40, Early: 4.49, Shape: 0.62, Gain: 4.35, Late: 5.37, NPM: -0.62, Placed: -15.21, DRR: 0.69, T60: 12.6},
}

func TestInformedReal(t *testing.T) {
	names := diffrirNames(t)
	if !calibrating() {
		names = slices.DeleteFunc(names, func(name string) bool { return !strings.HasSuffix(name, "_song0") })
	}

	cells := make([]informedReal, len(names))

	err := drrParallel(len(names), func(i int) error {
		var err error

		cells[i], err = informedRealOf(names[i])

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var first []informedReal

	for _, c := range cells {
		t.Logf("%-22s robust %s | wiener %s | explained %.3f, by the measured response %.3f | at %+.2f dB LSDEarly %.2f | channel 1 %+d samples, %+.2f dB | placed NPMBand %.2f",
			c.Name, c.Robust, c.Wiener, c.Explained, c.Ceiling, c.Gain, c.Shape, c.Delay, c.Ratio, c.Placed)

		if !(c.Explained > c.Ceiling-0.01) {
			t.Errorf("%s: %.3f of the recording explained, %.3f by the measured response", c.Name, c.Explained, c.Ceiling)
		}

		if strings.HasSuffix(c.Name, "_song0") {
			first = append(first, c)
		}
	}

	informedRealRow(t, "the first song", first)

	if calibrating() {
		informedRealRow(t, "all", cells)
	}
}

// informedRealRow checks the medians of a group of recordings against its pin. Target (d), an Early
// of at most 1 dB for all 40, is missed.
func informedRealRow(t *testing.T, name string, cells []informedReal) {
	t.Helper()

	median := func(f func(c informedReal) float64) float64 {
		var v []float64
		for _, c := range cells {
			v = append(v, f(c))
		}

		return t60MedianOf(v)
	}

	got := informedRealPin{
		N:      len(cells),
		Early:  median(func(c informedReal) float64 { return c.Robust.Early }),
		Shape:  median(func(c informedReal) float64 { return c.Shape }),
		Gain:   median(func(c informedReal) float64 { return c.Gain }),
		Late:   median(func(c informedReal) float64 { return c.Robust.Late }),
		NPM:    median(func(c informedReal) float64 { return c.Robust.NPM }),
		Placed: median(func(c informedReal) float64 { return c.Placed }),
		DRR:    median(func(c informedReal) float64 { return c.Robust.DRR }),
		T60:    median(func(c informedReal) float64 { return c.Robust.T60 }),
	}
	t.Logf("%s: medians %+v", name, got)

	if want := informedRealPins[name]; !got.near(want) {
		t.Errorf("%s: %+v, measured %+v", name, got, want)
	}
}
