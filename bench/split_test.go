package bench

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

// This file scores deconvolve.Split (docs/decisions.md item 2.5) on Grid by the criterion
// decided for its "Done when" (2026-12-25), on the SI-SDR of ŝ as metrics.Score
// reports it, blind and with default options. The scenarios that count have a
// whole-band DRR below 5 dB in channel 0, one of the five sparse dry kinds and
// an SNR of 30 dB or more: 45 tails and 40 rooms, halls included.
//
//	(a) ŝ is better than that of TrivialSplit in each of the 85. MISSED: 82.
//	(b) For tails and for rooms, the median gain is at least half that of the
//	    same suppression told the true T60 per band and the true DRR. Held.
//	(c) No dry control falls. Held.
//	(d) No sustained chord falls by more than 0.5 dB. Held.
//
// The three that miss (a) are splitMissed. In the hall of 1.2 s the recordings
// of the two kinds of notes hardly correlate with the source (−36.6 and
// −26.8 dB), and the suppression that is told the room makes them worse as
// well. The third gets no room estimate and comes back unchanged.
//
// Every setting was chosen on the development set (TestSplitDevelopment) before
// the first run of this test, and none was changed after it.

// splitMissed names the scenarios that miss part (a) of the criterion.
var splitMissed = []string{
	"tail_t60-0.3s_drr+0dB_snr40dB_notes-soft",
	"room-t60-1.2s_far-mono_snr40dB_notes-hard",
	"room-t60-1.2s_far-mono_snr40dB_notes-soft",
}

// splitCell is one scenario with the SI-SDR in dB of its recording and what the
// suppression changes it by.
type splitCell struct {
	Name, Class, Condition string
	Kind                   DryKind
	SNR                    float64
	// DRR is the true whole-band DRR of channel 0 in dB.
	DRR float64
	// Status is that of the room estimate.
	Status params.Status
	// Trivial is the SI-SDR of the recording, Gain that of Split less Trivial.
	Trivial, Gain float64
	// Told is the gain of the same suppression with the true T60 per band and
	// the true whole-band DRR (metrics.Measure of h in channel 0), and ToldBand
	// that with the DRR in the band that s excites (ChannelReport.DRRBand) in
	// its place. NaN on the dry control.
	Told, ToldBand float64
	// Report is the score of Split.
	Report *metrics.Report
}

// counts reports whether the scenario counts for the criterion. The tail made
// for a DRR of +5 dB measures 5 dB up to rounding and does not count.
func (c splitCell) counts() bool {
	return c.Class != "control" && c.Kind != DrySustained && c.SNR >= 30 && c.DRR < 5-0.01
}

// room reports whether the response is that of a room or a hall.
func (c splitCell) room() bool { return c.Class == "rooms" || c.Class == "halls" }

// siSDROf returns the SI-SDR of s as metrics.Score reports it, on the time axis
// of channel 0 of the recording. The responses it hands over are unit impulses,
// so that the scores of ĥ, which are not read, cost nothing.
func siSDROf(c *Case, s []float64) (float64, error) {
	h := make([]float64, c.H.PreDelay[0]+1)
	h[c.H.PreDelay[0]] = 1

	report, err := metrics.Score(
		&metrics.Truth{SampleRate: c.SampleRate, S: c.S, H: [][]float64{h}, PreDelay: []int{c.H.PreDelay[0]}, Y: [][]float64{{1}}},
		&metrics.Estimate{S: s, H: [][]float64{{1}}, PreDelay: []int{0}}, metrics.Options{})
	if err != nil {
		return 0, err
	}

	return report.SISDR, nil
}

var (
	splitOnce  sync.Once
	splitCells []splitCell
	errSplit   error
)

// splitGrid returns the cells of Grid, computed once per test binary from the
// shared rendering and the shared room estimates.
func splitGrid(t *testing.T) []splitCell {
	t.Helper()

	grid, rooms, base := gridCases(t), gridRoomEstimates(t), baselineRows(t)

	splitOnce.Do(func() {
		splitCells = make([]splitCell, len(grid))
		errSplit = drrParallel(len(grid), func(i int) error {
			cell, err := splitCellOf(grid[i].Case, rooms[i])
			if err != nil {
				return fmt.Errorf("%s: %w", grid[i].Scenario.Name, err)
			}

			splitCells[i] = cell

			return nil
		})
	})

	if errSplit != nil {
		t.Fatal(errSplit)
	}

	for i, c := range splitCells {
		grid[i].checkUnchanged(t)

		if trivial := base.report(t, TrivialSplit{}.Name(), c.Name).SISDR; trivial != c.Trivial {
			t.Fatalf("%s: the recording reads %g dB here and %g dB as TrivialSplit", c.Name, c.Trivial, trivial)
		}
	}

	return splitCells
}

func splitCellOf(c *Case, room *params.RoomEstimate) (splitCell, error) {
	sc := c.Scenario
	cell := splitCell{
		Name: sc.Name, Class: conditionClass(sc), Condition: condition(sc), Kind: sc.Dry.Kind, SNR: sc.SNR,
		Status: room.Status, Told: math.NaN(), ToldBand: math.NaN(),
	}

	res, err := deconvolve.SplitRoom(c.Y, c.SampleRate, room, deconvolve.Options{})
	if err != nil {
		return cell, err
	}

	cell.Report, err = metrics.Score(c.Truth(), splitEstimate(res), metrics.Options{})
	if err != nil {
		return cell, err
	}

	cell.Trivial, err = siSDROf(c, c.Y[0])
	if err != nil {
		return cell, err
	}

	cell.Gain = cell.Report.SISDR - cell.Trivial
	cell.DRR = cell.Report.Channels[0].DRR.True

	if cell.Class == "control" {
		return cell, nil
	}

	m, err := metrics.Measure(c.H.Channels[0], c.H.PreDelay[0], c.SampleRate, metrics.Options{})
	if err != nil {
		return cell, err
	}

	t60, ok := oracleT60(m)
	if !ok {
		return cell, errors.New("the response has no T60")
	}

	told := func(drr float64, band metrics.Band) (float64, error) {
		s, err := dereverb.Suppress(c.Y[0], dereverb.Room{SampleRate: c.SampleRate, T60: t60, DRR: drr, Band: band}, dereverb.Options{})
		if err != nil {
			return 0, err
		}

		v, err := siSDROf(c, s)

		return v - cell.Trivial, err
	}

	cell.Told, err = told(m.DRR, metrics.Band{})
	if err != nil {
		return cell, err
	}

	cell.ToldBand, err = told(cell.Report.Channels[0].DRRBand.True, cell.Report.Band)

	return cell, err
}

// splitStats are the median gains in dB over a group of cells, the number that
// improve and the least gain.
type splitStats struct {
	N, Improved, Missing           int
	Median, Told, ToldBand, Lowest float64
}

func summariseSplit(cells []splitCell, sel func(splitCell) bool) splitStats {
	var gain, told, band []float64

	s := splitStats{Lowest: math.Inf(1)}

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		s.N++
		s.Lowest = math.Min(s.Lowest, c.Gain)
		gain, told, band = append(gain, c.Gain), append(told, c.Told), append(band, c.ToldBand)

		if c.Gain > 0 {
			s.Improved++
		}

		if c.Status != params.StatusOK {
			s.Missing++
		}
	}

	s.Median, s.Told, s.ToldBand = t60MedianOf(gain), t60MedianOf(told), t60MedianOf(band)

	return s
}

// splitPins holds the rows measured when the test was written: number of
// scenarios, number that improve, median gain, median gain told the room, and
// least gain, in dB.
var splitPins = map[string]splitStats{
	"counted":       {N: 85, Improved: 82, Median: 1.09, Told: 1.16, Lowest: -15.23},
	"counted tails": {N: 45, Improved: 44, Median: 0.91, Told: 1.10, Lowest: 0.00},
	"counted rooms": {N: 40, Improved: 38, Median: 1.11, Told: 1.24, Lowest: -15.23},
	"dry control":   {N: 6, Improved: 0, Median: 0.00, Told: math.NaN(), Lowest: 0.00},
	// 6 before the check of docs/decisions.md item 2.8, which refuses the chords in the tilted tail.
	"sustained chords":             {N: 22, Improved: 5, Median: 0.00, Told: 0.08, Lowest: -0.04},
	"counted impulses":             {N: 17, Improved: 17, Median: 1.80, Told: 1.97, Lowest: 0.82},
	"counted chirps":               {N: 17, Improved: 17, Median: 2.88, Told: 2.51, Lowest: 1.23},
	"counted notes-hard":           {N: 17, Improved: 16, Median: 0.42, Told: 0.53, Lowest: -15.23},
	"counted notes-soft":           {N: 17, Improved: 15, Median: 0.39, Told: 0.39, Lowest: -0.79},
	"counted plucked":              {N: 17, Improved: 17, Median: 1.04, Told: 0.94, Lowest: 0.12},
	"sparse, 10 dB SNR":            {N: 5, Improved: 5, Median: 0.91, Told: 0.54, Lowest: 0.43},
	"sparse, 20 dB SNR":            {N: 5, Improved: 5, Median: 0.91, Told: 0.47, Lowest: 0.17},
	"sparse, DRR of 5 dB and more": {N: 15, Improved: 12, Median: 0.51, Told: 0.44, Lowest: -1.75},
}

// pinSplit checks a row against splitPins: the counts exactly, the medians
// within 0.1 dB and the least gain within 0.1 dB or 20 %, since the SI-SDR of a
// recording that hardly correlates with its source is sensitive to rounding.
func pinSplit(t *testing.T, name string, s splitStats) {
	t.Helper()

	pinStats(t, splitPins, name, s)
}

// pinStats is pinSplit for any table of pins.
func pinStats(t *testing.T, pins map[string]splitStats, name string, s splitStats) {
	t.Helper()

	want, ok := pins[name]
	if !ok {
		return
	}

	near := func(got, want, tol float64) bool {
		return math.Abs(got-want) <= tol || (math.IsNaN(got) && math.IsNaN(want))
	}

	if s.N != want.N || s.Improved != want.Improved || !near(s.Median, want.Median, 0.1) || !near(s.Told, want.Told, 0.1) ||
		!near(s.Lowest, want.Lowest, math.Max(0.1, 0.2*math.Abs(want.Lowest))) {
		t.Errorf("%s: %+v, measured %+v", name, s, want)
	}
}

// TestSplitCriterion scores Split by the criterion at the top of this file. Part
// (a) is MISSED by the three scenarios of splitMissed, which are pinned.
func TestSplitCriterion(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	cells := splitGrid(t)

	row := func(name string, sel func(splitCell) bool) splitStats {
		s := summariseSplit(cells, sel)
		t.Logf("%-34s n %3d, improved %3d, no estimate %2d | median %+.2f dB, told %+.2f dB, told in the band %+.2f dB | least %+.2f dB",
			name, s.N, s.Improved, s.Missing, s.Median, s.Told, s.ToldBand, s.Lowest)
		pinSplit(t, name, s)

		return s
	}

	all := row("counted", splitCell.counts)
	tails := row("counted tails", func(c splitCell) bool { return c.counts() && !c.room() })
	rooms := row("counted rooms", func(c splitCell) bool { return c.counts() && c.room() })
	control := row("dry control", func(c splitCell) bool { return c.Class == "control" })
	chords := row("sustained chords", func(c splitCell) bool { return c.Class != "control" && c.Kind == DrySustained })

	for _, kind := range sparseKinds() {
		row("counted "+kind.String(), func(c splitCell) bool { return c.counts() && c.Kind == kind })
	}

	for _, snr := range []float64{10, 20} {
		row(fmt.Sprintf("sparse, %g dB SNR", snr), func(c splitCell) bool { return c.SNR == snr && c.Kind != DrySustained })
	}

	row("sparse, DRR of 5 dB and more", func(c splitCell) bool {
		return c.Class != "control" && c.Kind != DrySustained && c.SNR >= 30 && !c.counts()
	})

	var names []string

	for _, c := range cells {
		if !slices.Contains(names, c.Condition) {
			names = append(names, c.Condition)
			row(c.Condition, func(d splitCell) bool { return d.Condition == c.Condition && d.Kind != DrySustained })
		}
	}

	least := slices.Clone(cells)
	sort.SliceStable(least, func(i, j int) bool { return least[i].Gain < least[j].Gain })

	for _, c := range least[:5] {
		t.Logf("least gains: %-46s %+.2f dB from %.1f dB (told %+.2f), counted %v", c.Name, c.Gain, c.Trivial, c.Told, c.counts())
	}

	var missed []string

	for _, c := range cells {
		if c.counts() && !(c.Gain > 0) {
			missed = append(missed, c.Name)
			t.Logf("(a) MISSED by %s: %+.2f dB, %v", c.Name, c.Gain, c.Status)
		}
	}

	t.Logf("(a) %d of %d improve; (b) tails %.2f dB of at least %.2f, rooms %.2f of %.2f; (c) least %+.2f dB; (d) least %+.2f dB",
		all.Improved, all.N, tails.Median, tails.Told/2, rooms.Median, rooms.Told/2, control.Lowest, chords.Lowest)

	if tails.N != 45 || rooms.N != 40 {
		t.Errorf("%d tails and %d rooms count, want 45 and 40", tails.N, rooms.N)
	}

	if !slices.Equal(missed, splitMissed) {
		t.Errorf("(a) missed by %q, measured %q", missed, splitMissed)
	}

	if !(tails.Median >= tails.Told/2 && rooms.Median >= rooms.Told/2) {
		t.Error("(b) a median gain is below half of that with the true parameters")
	}

	if control.Lowest < 0 {
		t.Errorf("(c) a dry control falls by %.2f dB", -control.Lowest)
	}

	if chords.Lowest < -0.5 {
		t.Errorf("(d) a sustained chord falls by %.2f dB", -chords.Lowest)
	}
}

// TestSplitScores reports the scores of ĥ of Split and the re-synthesis error
// next to those of the baselines, on the sparse kinds at 30 dB SNR and more.
// They have no target; the T60 and the DRR of Split are pinned within a tenth of
// their value or 0.3.
func TestSplitScores(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	cells := splitGrid(t)
	base := baselineRows(t)

	// Per class the median T60 error in % and the median error of the DRR in
	// the excited band in dB.
	pins := map[string][2]float64{"tails": {6.7, 1.55}, "rooms": {13.8, 3.43}, "halls": {12.8, 3.86}}

	for _, class := range []string{"tails", "rooms", "halls"} {
		for _, name := range []string{Split{}.Name(), TrivialSplit{}.Name(), OracleSource{}.Name(), OracleParams{}.Name()} {
			var t60, drr, drrBand, edc, resynthesis []float64

			for _, c := range cells {
				if c.Class != class || c.Kind == DrySustained || c.SNR < 30 {
					continue
				}

				report := c.Report
				if name != (Split{}).Name() {
					report = base.report(t, name, c.Name)
				}

				for _, ch := range report.Channels {
					v, _ := meanAbsT60Error(ch)
					if math.IsNaN(v) {
						v = math.Inf(1)
					}

					t60 = append(t60, v)
					drr, drrBand = append(drr, math.Abs(ch.DRR.Error)), append(drrBand, math.Abs(ch.DRRBand.Error))
					edc, resynthesis = append(edc, ch.EDCDistance), append(resynthesis, ch.Resynthesis)
				}
			}

			t.Logf("%-6s %-14s medians of %3d channels: |T60| %.1f %%, |DRR| %.2f dB, |DRRBand| %.2f dB, EDC %.2f dB, re-synthesis %.2f dB",
				class, name, len(t60), t60MedianOf(t60), t60MedianOf(drr), t60MedianOf(drrBand), t60MedianOf(edc), t60MedianOf(resynthesis))

			if name != (Split{}).Name() {
				continue
			}

			for i, got := range []float64{t60MedianOf(t60), t60MedianOf(drrBand)} {
				if want := pins[class][i]; !(math.Abs(got-want) <= math.Max(0.3, 0.1*want)) {
					t.Errorf("%s: median error %.2f (score %d), measured %.2f", class, got, i, want)
				}
			}
		}
	}
}

// splitScenario returns a rendered scenario of Grid.
func splitScenario(tb testing.TB, name string) *Case {
	tb.Helper()

	for _, sc := range Grid() {
		if sc.Name == name {
			c, err := sc.Generate()
			if err != nil {
				tb.Fatal(err)
			}

			return c
		}
	}

	tb.Fatalf("no scenario %s", name)

	return nil
}

// TestSplitEstimator checks the estimator on one case with two channels, the
// second of which is the earlier one: it reads c.Y and the sample rate only,
// gives what SplitRoom gives with the same estimate, and stands on the time axis
// and on the level of the recording.
func TestSplitEstimator(t *testing.T) {
	t.Parallel()

	c := splitScenario(t, "room-live_far-stereo_snr40dB_impulses")

	est, err := Split{}.Estimate(&Case{SampleRate: c.SampleRate, Y: c.Y})
	if err != nil {
		t.Fatal(err)
	}

	room, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	res, err := deconvolve.SplitRoom(c.Y, c.SampleRate, room, deconvolve.Options{})
	if err != nil {
		t.Fatal(err)
	}

	lead := est.PreDelay[0]
	if !slices.Equal(est.S, res.Direct[lead:]) || !slices.Equal(est.H[1], res.IR[1]) {
		t.Error("Split and SplitRoom differ")
	}

	want := c.H.PreDelay[1] - c.H.PreDelay[0]
	if got := est.PreDelay[1] - lead; want >= 0 || got < want-2 || got > want+2 || est.PreDelay[1] != 0 {
		t.Errorf("pre-delays %v, want a difference of %d samples", est.PreDelay, want)
	}

	// Channel 0 stands on the level of y by construction. The other one follows
	// from the ratio of the levels of the recording; its tail is another noise.
	for ch, limit := range []float64{0.1, 1} {
		z, err := conv.Convolve(est.S, est.H[ch])
		if err != nil {
			t.Fatal(err)
		}

		d := 10 * math.Log10(energy(z)/energy(c.Y[ch]))
		t.Logf("channel %d: ŝ * ĥ stands %+.2f dB from y", ch, d)

		if math.Abs(d) > limit {
			t.Errorf("channel %d: ŝ * ĥ stands %+.2f dB from y", ch, d)
		}
	}

	_, err = Split{}.Estimate(nil)
	if err == nil {
		t.Error("no error for a nil case")
	}
}

// BenchmarkSplit measures the split of 10 s at 48 kHz, as a whole and by parts:
// the room estimate, the suppression, and the rest of SplitRoom (synthesis and
// level).
func BenchmarkSplit(b *testing.B) {
	for name, scenario := range map[string]string{
		"mono":   "room-live_far-mono_snr40dB_plucked",
		"stereo": "room-live_far-stereo_snr40dB_plucked",
	} {
		c := splitScenario(b, scenario)

		est, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil {
			b.Fatal(err)
		}

		room, ok := dereverb.FromEstimate(est)
		if !ok {
			b.Fatalf("no room estimate: %v", est.Status)
		}

		for _, part := range []struct {
			name string
			run  func() error
		}{
			{"estimate", func() error { _, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{}); return err }},
			{"suppress", func() error { _, err := dereverb.Suppress(c.Y[0], room, dereverb.Options{}); return err }},
			{"split-room", func() error { _, err := deconvolve.SplitRoom(c.Y, c.SampleRate, est, deconvolve.Options{}); return err }},
			{"split", func() error { _, err := deconvolve.Split(c.Y, c.SampleRate, deconvolve.Options{}); return err }},
		} {
			b.Run(name+"/"+part.name, func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					err := part.run()
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
