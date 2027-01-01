package bench

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/cwbudde/algo-deconvolve/informed"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
)

// This file scores informed.Estimate (docs/decisions.md item 4.5) on Grid by targets that were
// fixed before its first run there, on channel 0 of the 100 recordings of a sparse dry kind in a
// tail or a room at an SNR of 30 dB or more (informedGrid):
//
//	(a) LSDEarlySmoothedBand is lower than that of Split in at least 80 % of the recordings, and
//	    in the median; the median of the mean |T60 error| over the bands is at most 5 %.
//	(b) With bursts of something else 10 dB and 0 dB below the recording (informedburst_test.go),
//	    NPMBand is lower than that of SolverWiener in at least 80 %, with the constant that is the
//	    best for these bursts on the development set.
//	(c) Without bursts the median of NPMBand is at most 1 dB above that of SolverWiener, with the
//	    constant that is the best there.
//
// The bands of the T60 are those that count for docs/decisions.md item 2.1: the dry signal excites
// at least half of them, and the truth is not at the limit of the octave filter. A band without a
// T60 is an infinite error.
//
// All three hold: (a) in 100 of 100 recordings, (b) in 95 and 82 of 100, and (c) by 4.8 dB. Where (b)
// does not, the source is mostly notes near the microphone: what a very large constant leaves of the
// response there is little more than the direct path, which is most of it. No setting was changed after
// the first run, which read 95 and 82. A review later found that the solver took silent frames for
// loud ones and the whole of a long recording for its noise. A first repair of that read 85 and
// 76 and was replaced, by a comparison on the development set. At 0 dB single recordings of notes
// are so close that half a sample in the place of the window decides them, and seven recordings cannot
// tell 80 %. So (b) is checked on all recordings only, and the part that every run scores against its
// pin.
//
// A run on all of them takes an hour of processor time. What every run scores was fixed before
// the first one as well: every seventh recording (informedAlways) for (a) and (c), and every other
// one of these for (b). With ALGO_DECONVOLVE_CALIBRATE=1 the tests score all.

// informedScore holds the scores of one channel of an estimate.
type informedScore struct {
	NPM, Early, Late, DRR float64
	// T60 is the mean magnitude of the error over the bands that count in %, and T60All over all
	// that have a true T60.
	T60, T60All float64
	// Delay is the error of the pre-delay in samples.
	Delay int
}

func (s informedScore) String() string {
	return fmt.Sprintf("NPMBand %6.2f LSDEarly %5.2f LSDLate %5.2f T60 %5.1f%% (all %5.1f%%) DRRBand %+5.2f delay %+d",
		s.NPM, s.Early, s.Late, s.T60, s.T60All, s.DRR, s.Delay)
}

// informedScoreOf scores channel ch of an estimate of a case. y stands in for c.Y, which the
// scores do not read.
func informedScoreOf(report *metrics.Report, ch int) informedScore {
	r := report.Channels[ch]
	s := informedScore{
		NPM: r.NPMBand, Early: r.LSDEarlySmoothedBand, Late: r.LSDLateSmoothedBand, DRR: r.DRRBand.Error,
		Delay: r.PreDelayError,
	}

	var counted, all []float64

	for _, b := range r.Bands {
		if math.IsNaN(b.T60.True) || b.T60FilterLimited.True {
			continue
		}

		e := math.Abs(b.T60.Error)
		if math.IsNaN(e) {
			e = math.Inf(1)
		}

		all = append(all, e)

		if bandCover(report.Band, b.CenterFreq) >= t60Threshold {
			counted = append(counted, e)
		}
	}

	s.T60, s.T60All = meanOf(counted), meanOf(all)

	return s
}

// bandCover returns the share of the octave band around centre that the excited band covers.
func bandCover(band metrics.Band, centre float64) float64 {
	half := math.Pow(10, 0.15)
	lo, hi := centre/half, centre*half
	covered := 0.0

	for _, iv := range band.Intervals {
		covered += math.Max(0, math.Min(hi, iv.HighHz)-math.Max(lo, iv.LowHz))
	}

	return covered / (hi - lo)
}

// meanOf returns the mean of v, NaN without a value.
func meanOf(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x
	}

	return sum / float64(len(v))
}

// informedRun estimates a recording y of c and scores channel 0.
func informedRun(c *Case, y [][]float64, opts informed.Options) (informedScore, *informed.Result, error) {
	res, err := informed.Estimate(y, c.S, c.SampleRate, opts)
	if err != nil {
		return informedScore{}, nil, err
	}

	est := informedEstimate(res, c.S)

	// The scores of ŝ and of the re-synthesis are not read and cost nothing this way.
	report, err := metrics.Score(
		&metrics.Truth{SampleRate: c.SampleRate, S: c.S, H: c.H.Channels[:1], PreDelay: c.H.PreDelay[:1], Y: [][]float64{{1}}},
		&metrics.Estimate{S: []float64{1}, H: est.H[:1], PreDelay: est.PreDelay[:1]}, metrics.Options{})
	if err != nil {
		return informedScore{}, nil, err
	}

	return informedScoreOf(report, 0), res, nil
}

const (
	// informedEvery and informedFirst name the recordings that every run scores.
	informedEvery, informedFirst = 7, 3

	// wienerClean is the constant of SolverWiener that is the best on the development set
	// (TestInformedDevelopment), and wienerBursts returns those with bursts.
	wienerClean = informed.DefaultWienerShare
)

// wienerBursts returns the constant of SolverWiener that is the best on the development set with
// bursts at a level of burstLevels.
func wienerBursts(level float64) float64 {
	if level == 0 {
		return 1
	}

	return 0.1
}

// informedGrid returns the indices in Grid of the recordings that count for the targets.
func informedGrid() []int {
	var out []int

	for i, sc := range Grid() {
		if class := conditionClass(sc); class != "control" && sc.Dry.Kind != DrySustained && sc.SNR >= 30 {
			out = append(out, i)
		}
	}

	return out
}

// informedAlways reports whether every run scores recording n of informedGrid.
func informedAlways(n int) bool { return n%informedEvery == informedFirst }

// informedCell is one recording of informedGrid.
type informedCell struct {
	Name string
	// Always is informedAlways.
	Always                bool
	Robust, Wiener, Split informedScore
	// NoRoom says that Split has no room estimate and returns a unit impulse.
	NoRoom bool
	// SecondDelay and SecondLevel are the errors of the delay in samples and of the level in dB of
	// channel 1 relative to channel 0, 0 for one channel.
	SecondDelay int
	SecondLevel float64
}

// informedBurstCell is one recording of informedGrid with bursts.
type informedBurstCell struct {
	Name           string
	Always         bool
	Kind           burstKind
	Level          float64
	Robust, Wiener informedScore
	Explained      float64
}

// informedPin holds what was measured of a group of recordings when the tests were written: their
// number, in how many the robust solver is ahead, and medians.
type informedPin struct {
	N, Ahead int
	// Robust and Other are medians of LSDEarlySmoothedBand, the latter of what the robust solver
	// is compared with, and RobustNPM and WienerNPM of NPMBand, in dB. T60 is the median of
	// informedScore.T60 in %.
	Robust, Other, RobustNPM, WienerNPM, T60 float64
}

// near reports whether the numbers of a run are those of the pin. The last bits of the rendering
// and of the transforms differ between platforms, and the search for the response goes on from them.
func (p informedPin) near(want informedPin) bool {
	return p.N == want.N && max(p.Ahead-want.Ahead, want.Ahead-p.Ahead) <= (want.N+49)/50 &&
		math.Abs(p.Robust-want.Robust) <= 0.1 && math.Abs(p.Other-want.Other) <= 0.1 &&
		math.Abs(p.RobustNPM-want.RobustNPM) <= 1 && math.Abs(p.WienerNPM-want.WienerNPM) <= 1 &&
		math.Abs(p.T60-want.T60) <= 0.5
}

// informedGridPins holds the rows of TestInformedGrid, in which Other is Split. Without a room
// estimate Split returns a unit impulse.
var informedGridPins = map[string]informedPin{
	"every run":                       {N: 14, Ahead: 14, Robust: 0.02, Other: 1.37, RobustNPM: -25.50, WienerNPM: -22.32, T60: 1.1},
	"every run, with a room estimate": {N: 12, Ahead: 12, Robust: 0.01, Other: 1.37, RobustNPM: -26.65, WienerNPM: -23.31, T60: 0.9},
	"all":                             {N: 100, Ahead: 100, Robust: 0.02, Other: 1.52, RobustNPM: -28.64, WienerNPM: -23.87, T60: 0.8},
	"all, with a room estimate":       {N: 97, Ahead: 97, Robust: 0.02, Other: 1.52, RobustNPM: -28.95, WienerNPM: -24.03, T60: 0.7},
}

func TestInformedGrid(t *testing.T) {
	if testing.Short() {
		t.Skip("deconvolves recordings of Grid")
	}

	grid, split, which := gridCases(t), splitGrid(t), informedGrid()
	if len(which) != 100 {
		t.Fatalf("%d recordings count, want 100", len(which))
	}

	var (
		cells  []informedCell
		picked []int
	)

	for n, i := range which {
		if informedAlways(n) || calibrating() {
			picked = append(picked, i)
			cells = append(cells, informedCell{
				Name: split[i].Name, Always: informedAlways(n),
				Split: informedScoreOf(split[i].Report, 0), NoRoom: split[i].Status != params.StatusOK,
			})
		}
	}

	err := drrParallel(len(cells), func(j int) error {
		c := grid[picked[j]].Case

		var (
			res *informed.Result
			err error
		)

		cells[j].Robust, res, err = informedRun(c, c.Y, informed.Options{})
		if err != nil {
			return err
		}

		if len(c.Y) == 2 {
			h, pre := c.H.Channels, c.H.PreDelay
			cells[j].SecondDelay = res.PreDelay[1] - res.PreDelay[0] - (pre[1] - pre[0])
			cells[j].SecondLevel = 20 * math.Log10(res.IR[1][res.PreDelay[1]]/h[1][pre[1]])
		}

		cells[j].Wiener, _, err = informedRun(c, c.Y[:1], informed.Options{Solver: informed.SolverWiener, WienerShare: wienerClean})

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for j, c := range cells {
		grid[picked[j]].checkUnchanged(t)
		t.Logf("%-46s robust %s | wiener %s | split %s no room %v | channel 1 %+d samples, %+.3f dB",
			c.Name, c.Robust, c.Wiener, c.Split, c.NoRoom, c.SecondDelay, c.SecondLevel)

		// The place of the direct path is right in all of them, in both channels.
		if c.Robust.Delay != 0 || c.SecondDelay != 0 || math.Abs(c.SecondLevel) > 0.5 {
			t.Errorf("%s: the direct path is off by %d samples, that of channel 1 by %d more and %.2f dB",
				c.Name, c.Robust.Delay, c.SecondDelay, c.SecondLevel)
		}
	}

	informedGridRow(t, "every run", cells, func(c informedCell) bool { return c.Always })
	informedGridRow(t, "every run, with a room estimate", cells, func(c informedCell) bool { return c.Always && !c.NoRoom })

	if calibrating() {
		informedGridRow(t, "all", cells, func(informedCell) bool { return true })
		informedGridRow(t, "all, with a room estimate", cells, func(c informedCell) bool { return !c.NoRoom })
	}
}

// informedGridRow checks a group of cells against the targets (a) and (c) and against its pin.
func informedGridRow(t *testing.T, name string, cells []informedCell, sel func(informedCell) bool) {
	t.Helper()

	var (
		got                                       informedPin
		early, other, npm, wiener, t60, splitsT60 []float64
	)

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		got.N++
		if c.Robust.Early < c.Split.Early {
			got.Ahead++
		}

		early, other = append(early, c.Robust.Early), append(other, c.Split.Early)
		npm, wiener = append(npm, c.Robust.NPM), append(wiener, c.Wiener.NPM)
		t60, splitsT60 = append(t60, c.Robust.T60), append(splitsT60, c.Split.T60)
	}

	got.Robust, got.Other, got.T60 = t60MedianOf(early), t60MedianOf(other), t60MedianOf(t60)
	got.RobustNPM, got.WienerNPM = t60MedianOf(npm), t60MedianOf(wiener)

	t.Logf("%s: ahead of Split in %d of %d, LSDEarly %.3f dB against %.3f dB, T60 %.2f%% against %.1f%%; NPMBand %.2f dB, Wiener %.2f dB",
		name, got.Ahead, got.N, got.Robust, got.Other, got.T60, t60MedianOf(splitsT60), got.RobustNPM, got.WienerNPM)

	if !(5*got.Ahead >= 4*got.N && got.Robust < got.Other && got.T60 <= 5) {
		t.Errorf("%s: target (a) is missed", name)
	}

	if !(got.RobustNPM <= got.WienerNPM+1) {
		t.Errorf("%s: target (c) is missed", name)
	}

	if want := informedGridPins[name]; !got.near(want) {
		t.Errorf("%s: %+v, measured %+v", name, got, want)
	}
}

// informedBursts returns the recordings of TestInformedBursts without their scores, and the index
// in Grid of each.
func informedBursts() ([]informedBurstCell, []int) {
	var (
		cells  []informedBurstCell
		picked []int
	)

	scenarios := Grid()

	for n, i := range informedGrid() {
		always := n%(2*informedEvery) == informedFirst
		if !always && !calibrating() {
			continue
		}

		for _, level := range burstLevels() {
			cells = append(cells, informedBurstCell{
				Name: scenarios[i].Name, Always: always, Kind: burstKind((n + n/len(sparseKinds())) % int(burstKinds)), Level: level,
			})
			picked = append(picked, i)
		}
	}

	return cells, picked
}

// informedBurstPins holds the rows of TestInformedBursts, in which Other is SolverWiener.
var informedBurstPins = map[string]informedPin{
	"every run, 10 dB": {N: 7, Ahead: 7, Robust: 0.12, Other: 1.06, RobustNPM: -9.91, WienerNPM: -4.06},
	"every run, 0 dB":  {N: 7, Ahead: 5, Robust: 0.22, Other: 1.54, RobustNPM: -5.04, WienerNPM: -2.38},
	"all, 10 dB":       {N: 100, Ahead: 95, Robust: 0.07, Other: 1.51, RobustNPM: -10.81, WienerNPM: -5.16},
	"all, 0 dB":        {N: 100, Ahead: 82, Robust: 0.13, Other: 2.91, RobustNPM: -5.53, WienerNPM: -3.02},
}

func TestInformedBursts(t *testing.T) {
	if testing.Short() {
		t.Skip("deconvolves recordings of Grid")
	}

	grid := gridCases(t)
	cells, picked := informedBursts()

	err := drrParallel(len(cells), func(j int) error {
		c, cell := grid[picked[j]].Case, &cells[j]

		y, err := withBursts(c.Y[0], cell.Kind, cell.Level, burstTestSeed+int64(picked[j]))
		if err != nil {
			return err
		}

		var res *informed.Result

		cell.Robust, res, err = informedRun(c, [][]float64{y}, informed.Options{})
		if err != nil {
			return err
		}

		cell.Explained = res.Explained[0]
		cell.Wiener, _, err = informedRun(c, [][]float64{y}, informed.Options{Solver: informed.SolverWiener, WienerShare: wienerBursts(cell.Level)})

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for j, c := range cells {
		grid[picked[j]].checkUnchanged(t)
		t.Logf("%-46s %v %g dB: explained %.3f robust %s | wiener %s", c.Name, c.Kind, c.Level, c.Explained, c.Robust, c.Wiener)

		if c.Robust.Delay != 0 || !(c.Explained > 0.4) {
			t.Errorf("%s, %v at %g dB: the direct path is off by %d samples, %.2f of the recording explained",
				c.Name, c.Kind, c.Level, c.Robust.Delay, c.Explained)
		}
	}

	for _, level := range burstLevels() {
		informedBurstRow(t, fmt.Sprintf("every run, %g dB", level), cells, func(c informedBurstCell) bool { return c.Always && c.Level == level })

		if calibrating() {
			informedBurstRow(t, fmt.Sprintf("all, %g dB", level), cells, func(c informedBurstCell) bool { return c.Level == level })
		}
	}
}

// informedBurstRow checks a group of cells against its pin, and all of them against target (b).
func informedBurstRow(t *testing.T, name string, cells []informedBurstCell, sel func(informedBurstCell) bool) {
	t.Helper()

	var (
		got                       informedPin
		npm, wiener, early, other []float64
	)

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		got.N++
		if c.Robust.NPM < c.Wiener.NPM {
			got.Ahead++
		}

		npm, wiener = append(npm, c.Robust.NPM), append(wiener, c.Wiener.NPM)
		early, other = append(early, c.Robust.Early), append(other, c.Wiener.Early)
	}

	got.RobustNPM, got.WienerNPM = t60MedianOf(npm), t60MedianOf(wiener)
	got.Robust, got.Other = t60MedianOf(early), t60MedianOf(other)

	t.Logf("%s: ahead of Wiener in %d of %d, NPMBand %.2f dB against %.2f dB, LSDEarly %.3f dB against %.3f dB",
		name, got.Ahead, got.N, got.RobustNPM, got.WienerNPM, got.Robust, got.Other)

	if strings.HasPrefix(name, "all") && 5*got.Ahead < 4*got.N {
		t.Errorf("%s: target (b) is missed", name)
	}

	if want := informedBurstPins[name]; !got.near(want) {
		t.Errorf("%s: %+v, measured %+v", name, got, want)
	}
}

// TestInformedEstimator checks the estimator that is told c.S: it gets along without c.H and c.Noise,
// and ŝ * ĥ stands on the recording, also if that starts before or after the dry signal.
func TestInformedEstimator(t *testing.T) {
	t.Parallel()

	sc := Scenario{
		Dry:  DryConfig{Kind: DryImpulses, SampleRate: 16000, Duration: 3, Seed: 5},
		Tail: &TailConfig{SampleRate: 16000, T60: []float64{0.3}, PreDelay: 50, Seed: 5},
		SNR:  40, Seed: 5,
	}

	full, err := sc.Generate()
	if err != nil {
		t.Fatal(err)
	}

	y := full.Y[0]

	for _, tc := range []struct {
		name string
		y    []float64
		// shift is what the recording starts after the dry signal, and rest the limit of the
		// re-synthesis error in dB. The noise is 40 dB below the recording. If it starts late, it
		// holds the reverberation of sounds that ŝ has lost.
		shift int
		rest  float64
	}{
		{"together", y, 0, -35},
		{"recording early", append(make([]float64, 800), y...), -800, -35},
		{"recording late", y[2000:], 2000, -5},
	} {
		for _, solver := range []informed.Solver{informed.SolverRobust, informed.SolverWiener} {
			e := Informed{Options: informed.Options{Solver: solver, LengthSeconds: 0.6, NoTail: true}}

			est, err := e.Estimate(&Case{SampleRate: full.SampleRate, S: full.S, Y: [][]float64{tc.y}})
			if err != nil {
				t.Fatalf("%s, %s: %v", e.Name(), tc.name, err)
			}

			_, rest, err := resynthesis(tc.y, est)
			if err != nil {
				t.Fatal(err)
			}

			lost := len(full.S) - len(est.S)
			t.Logf("%s, %s: re-synthesis %.1f dB, pre-delay %d, %d samples of the dry signal left out",
				e.Name(), tc.name, rest, est.PreDelay[0], lost)

			if !(rest < tc.rest) || est.PreDelay[0]-lost != 50-tc.shift || est.H[0][est.PreDelay[0]] != 1 {
				t.Errorf("%s, %s: re-synthesis %.1f dB, pre-delay %d with %d samples left out, direct path %g",
					e.Name(), tc.name, rest, est.PreDelay[0], lost, est.H[0][est.PreDelay[0]])
			}
		}
	}

	if _, err := (Informed{}).Estimate(nil); err == nil {
		t.Error("no error for a case that is nil")
	}

	if _, err := (Informed{}).Estimate(&Case{SampleRate: 16000, Y: full.Y}); err == nil {
		t.Error("no error for a case without a dry signal")
	}
}
