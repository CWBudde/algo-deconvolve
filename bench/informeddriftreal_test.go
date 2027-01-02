package bench

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cwbudde/algo-deconvolve/informed"
	"github.com/cwbudde/algo-deconvolve/metrics"
)

// driftReal is a recording of DIFFRIR as it is and with a dry file that is stretched by
// driftRealPPM.
type driftReal struct {
	Name string
	// AsIs and Stretched are the drifts that were found in ppm.
	AsIs, Stretched float64
	// Before, With and Off are NPMBand on the time axis of the recording and LSDEarlySmoothedBand
	// against the measured response, in dB: with the file as it is, with the stretched one, and
	// with that and NoDrift. Same is NPMBand of With against the response of Before.
	Before, With, Off [2]float64
	Explained         [3]float64
	Same              float64
}

// driftRealPPM is the drift of the dry files. The dry signal is then shorter in the recording than
// in its file.
const driftRealPPM = 50.0

// TestInformedDriftReal checks the drift on the real recordings of DIFFRIR, which one device played
// and recorded: as they are, and with dry files stretched by 50 ppm. Without
// ALGO_DECONVOLVE_CALIBRATE=1 it takes the first song at each of the eight places. No setting is
// chosen on them.
func TestInformedDriftReal(t *testing.T) {
	names := diffrirNames(t)
	if !calibrating() {
		names = slices.DeleteFunc(names, func(name string) bool { return !strings.HasSuffix(name, "_song0") })
	}

	cells := make([]driftReal, len(names))

	err := drrParallel(len(names), func(i int) error {
		var err error

		cells[i], err = driftRealOf(names[i])

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var npm, early [3][]float64

	for _, c := range cells {
		t.Logf("%-22s drift %+.4f ppm as it is, %+.4f ppm stretched | NPMBand, early: %.2f, as it is, %.2f stretched, %.2f and NoDrift | explained %.4f | against the response as it is %.1f dB",
			c.Name, c.AsIs, c.Stretched, c.Before, c.With, c.Off, c.Explained, c.Same)

		for i, v := range [][2]float64{c.Before, c.With, c.Off} {
			npm[i], early[i] = append(npm[i], v[0]), append(early[i], v[1])
		}

		if !(math.Abs(c.AsIs) <= driftRealAsIs) || !(math.Abs(c.Stretched+driftRealPPM) <= driftRealOff) {
			t.Errorf("%s: %g ppm as it is, %g ppm stretched", c.Name, c.AsIs, c.Stretched)
		}
	}

	t.Logf("medians of %d: NPMBand %.2f, stretched %.2f, and NoDrift %.2f dB; early %.2f, %.2f, %.2f dB", len(cells),
		t60MedianOf(npm[0]), t60MedianOf(npm[1]), t60MedianOf(npm[2]), t60MedianOf(early[0]), t60MedianOf(early[1]), t60MedianOf(early[2]))

	if !(math.Abs(t60MedianOf(npm[1])-t60MedianOf(npm[0])) <= 0.5) || !(math.Abs(t60MedianOf(early[1])-t60MedianOf(early[0])) <= 0.2) {
		t.Error("the stretched dry file gives another response")
	}
}

// driftRealAsIs is the largest drift that is found in a recording as it is, and driftRealOff the
// largest error with a stretched dry file, in ppm. Measured on all 40: no drift in 36 and at most
// 0.14 ppm in the others, and an error of 0.13 ppm in the median and 0.87 ppm at most, in the
// dampened room and the hallway. 1 ppm is 0.6 samples from start to end here.
const driftRealAsIs, driftRealOff = 0.2, 1.0

func driftRealOf(name string) (driftReal, error) {
	out := driftReal{Name: filepath.Base(filepath.Dir(name)) + "/" + filepath.Base(name)}
	dir, base := filepath.Split(name)

	var signals [3][][]float64

	for i, path := range []string{name + "_wet.wav", name + "_dry.wav", dir + base[:len("bin0")] + "_ir.wav"} {
		var err error

		signals[i], err = readChannels(path)
		if err != nil {
			return out, err
		}
	}

	wet, dry, h := signals[0], signals[1][0], signals[2][0]
	n, peak := min(len(wet[0]), len(dry)), peakIndex(h, 0, len(h))
	dry = dry[:n]

	truth := make([]float64, len(h))
	for i, v := range h {
		truth[i] = v / h[peak]
	}

	// Both on the time axis of the recording.
	against := func(truth []float64, peak int, est *metrics.Estimate) (*metrics.ChannelReport, error) {
		report, err := metrics.Score(
			&metrics.Truth{SampleRate: GridSampleRate, S: dry, H: [][]float64{truth}, PreDelay: []int{peak}, Y: [][]float64{{1}}},
			&metrics.Estimate{S: []float64{1}, H: est.H[:1], PreDelay: []int{peak}}, metrics.Options{})
		if err != nil {
			return nil, err
		}

		return &report.Channels[0], nil
	}

	var first *metrics.Estimate

	for i, run := range []struct {
		dry   []float64
		opts  informed.Options
		drift *float64
		score *[2]float64
	}{
		{dry, informed.Options{}, &out.AsIs, &out.Before},
		{drifted(dry, driftRealPPM*1e-6), informed.Options{}, &out.Stretched, &out.With},
		{drifted(dry, driftRealPPM*1e-6), informed.Options{NoDrift: true}, new(float64), &out.Off},
	} {
		res, err := informed.Estimate([][]float64{wet[0][:n], wet[1][:n]}, run.dry, GridSampleRate, run.opts)
		if err != nil {
			return out, err
		}

		est := informedEstimate(res, run.dry)

		r, err := against(truth, peak, est)
		if err != nil {
			return out, err
		}

		*run.drift, *run.score, out.Explained[i] = res.Drift, [2]float64{r.NPMBand, r.LSDEarlySmoothedBand}, res.Explained[0]

		switch i {
		case 0:
			first = est
		case 1:
			r, err = against(first.H[0], first.PreDelay[0], est)
			if err != nil {
				return out, err
			}

			out.Same = r.NPMBand
		}
	}

	return out, nil
}
