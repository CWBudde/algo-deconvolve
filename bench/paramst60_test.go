package bench

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
)

// This file scores the blind T60 estimator of package params (docs/decisions.md item 2.1)
// on the bench, by the rules decided for its "Done when" (2026-12-21):
//
//   - Sparse are the five dry kinds other than DrySustained; the sustained
//     chords are reported separately and carry no criterion.
//   - A cell (scenario, channel, octave band) counts when the intervals of
//     metrics.ExcitedBand of the true s, with the default options, cover at
//     least half of the octave band between its edges, measured in Hz. A
//     quarter and three quarters are logged next to it.
//   - The criterion holds for the conditions at 30 dB SNR and above; 10 and
//     20 dB are logged and pinned.
//   - The truth of a cell is Bands[k].T60 of metrics.Measure of the true
//     response of that channel; a truth that is NaN or marked
//     T60FilterLimited does not count. The dry control has no truth.
//   - Per band, the median of |estimate − truth|/truth over the counted cells
//     of the sparse kinds is at most 10 %. An estimate that is NaN in a
//     counted cell is a miss and enters the median as +Inf.

// t60Threshold is the share of an octave band that the excited band of s
// must cover for a cell to count, and t60Thresholds the shares logged.
const t60Threshold = 0.5

var t60Thresholds = []float64{0.25, 0.5, 0.75}

// t60Cell is one channel and octave band of one scenario with the estimate
// of params.EstimateT60 and the truth.
type t60Cell struct {
	Scenario string
	Kind     DryKind
	// Class is "tails", "rooms" (the six shoebox rooms of 1.1), "halls" or
	// "control".
	Class   string
	SNR     float64
	Channel int
	Band    int
	Center  float64
	// Cover is the share of the octave band, in Hz, that the excited band
	// of the true s covers.
	Cover float64
	// Truth is the T60 of metrics.Measure of the true response, NaN for the
	// dry control; Limited marks a truth at the limit of the octave filter.
	Truth   float64
	Limited bool
	// Estimate and Status are those of params.EstimateT60 on y.
	Estimate float64
	Status   params.Status
	// Distribution is the T60 of params.EstimateT60Distribution on y, and
	// Fused and Confidence those of params.FuseT60 on the two estimates (see
	// paramst60fused_test.go).
	Distribution, Fused, Confidence float64
}

// sparse reports whether the cell belongs to a sparse dry kind and is not
// the dry control (whether it has a truth is the business of counts).
func (c t60Cell) sparse() bool {
	return c.Class != "control" && c.Kind != DrySustained
}

// counts reports whether the cell counts for the criterion at the given
// coverage threshold, regardless of its SNR and dry kind.
func (c t60Cell) counts(threshold float64) bool {
	return c.Class != "control" && c.Cover >= threshold && !math.IsNaN(c.Truth) && !c.Limited
}

// relErr returns (estimate − truth)/truth, NaN for a miss.
func (c t60Cell) relErr() float64 {
	return (c.Estimate - c.Truth) / c.Truth
}

// conditionClass returns the class of a scenario for the tables.
func conditionClass(sc Scenario) string {
	switch {
	case sc.Tail != nil:
		return "tails"
	case sc.Room != nil && strings.HasPrefix(sc.Name, "room-t60-"):
		return "halls"
	case sc.Room != nil:
		return "rooms"
	default:
		return "control"
	}
}

// t60Run is the result of estimating every channel of a set of cases.
type t60Run struct {
	Cells []t60Cell
	// Busy is the wall time of the calls of params.EstimateT60, summed
	// over the calls, which run concurrently; Channels is their number and
	// Samples the summed number of samples they read.
	Busy     time.Duration
	Channels int
	Samples  int
}

// estimateT60Cells runs params.EstimateT60 with the default options on every
// channel of every case, as many cases at a time as there are processors,
// and returns one cell per channel and octave band.
func estimateT60Cells(t *testing.T, cases []*Case) t60Run {
	t.Helper()

	var (
		mu    sync.Mutex
		run   t60Run
		wg    sync.WaitGroup
		errs  []error
		slots = make(chan struct{}, runtime.GOMAXPROCS(0))
	)

	for _, c := range cases {
		slots <- struct{}{}

		wg.Go(func() {
			defer func() { <-slots }()

			cells, busy, err := t60CellsOf(c)

			mu.Lock()
			defer mu.Unlock()

			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.Scenario.Name, err))

				return
			}

			run.Cells = append(run.Cells, cells...)
			run.Busy += busy
			run.Channels += len(c.Y)
			run.Samples += len(c.Y) * len(c.Y[0])
		})
	}

	wg.Wait()

	for _, err := range errs {
		t.Error(err)
	}

	sort.Slice(run.Cells, func(i, j int) bool {
		a, b := run.Cells[i], run.Cells[j]
		if a.Scenario != b.Scenario {
			return a.Scenario < b.Scenario
		}

		if a.Channel != b.Channel {
			return a.Channel < b.Channel
		}

		return a.Band < b.Band
	})

	return run
}

// t60CellsOf estimates every channel of one case. The time it returns is that
// of params.EstimateT60 alone.
func t60CellsOf(c *Case) ([]t60Cell, time.Duration, error) {
	band, err := metrics.ExcitedBand(c.S, c.SampleRate, metrics.Options{})
	if err != nil {
		return nil, 0, err
	}

	octaves := bank.Octave(1, float64(c.SampleRate), bank.WithFrequencyRange(63, 8000)).Bands()
	class := conditionClass(c.Scenario)

	var (
		cells []t60Cell
		cpu   time.Duration
	)

	for ch, y := range c.Y {
		start := time.Now()
		est, err := params.EstimateT60(y, c.SampleRate, params.T60Options{})
		cpu += time.Since(start)

		if err != nil {
			return nil, 0, err
		}

		distribution, err := params.EstimateT60Distribution(y, c.SampleRate)
		if err != nil {
			return nil, 0, err
		}

		fused, err := params.FuseT60(est, distribution)
		if err != nil {
			return nil, 0, err
		}

		m, err := metrics.Measure(c.H.Channels[ch], c.H.PreDelay[ch], c.SampleRate, metrics.Options{})
		if err != nil {
			return nil, 0, err
		}

		if len(est.Bands) != len(octaves) || len(m.Bands) != len(octaves) {
			return nil, 0, fmt.Errorf("%d estimated and %d measured bands for %d octaves", len(est.Bands), len(m.Bands), len(octaves))
		}

		for k, ob := range octaves {
			if est.Bands[k].CenterFreq != ob.CenterFreq || m.Bands[k].CenterFreq != ob.CenterFreq {
				return nil, 0, fmt.Errorf("band %d: centres %v (estimate), %v (metrics) and %v (bank)",
					k, est.Bands[k].CenterFreq, m.Bands[k].CenterFreq, ob.CenterFreq)
			}

			covered := 0.0

			for _, iv := range band.Intervals {
				lo, hi := math.Max(iv.LowHz, ob.LowCutoff), math.Min(iv.HighHz, ob.HighCutoff)
				if hi > lo {
					covered += hi - lo
				}
			}

			cell := t60Cell{
				Scenario: c.Scenario.Name,
				Kind:     c.Scenario.Dry.Kind,
				Class:    class,
				SNR:      c.Scenario.SNR,
				Channel:  ch,
				Band:     k,
				Center:   ob.CenterFreq,
				Cover:    covered / (ob.HighCutoff - ob.LowCutoff),
				Truth:    math.NaN(),
				Estimate: est.Bands[k].T60,
				Status:   est.Bands[k].Status,

				Distribution: distribution.Bands[k].T60,
				Fused:        fused.Bands[k].T60,
				Confidence:   fused.Bands[k].Confidence,
			}

			if class != "control" {
				cell.Truth = m.Bands[k].T60
				cell.Limited = m.Bands[k].T60FilterLimited
			}

			cells = append(cells, cell)
		}
	}

	return cells, cpu, nil
}

// t60Stats summarises the cells of one band.
type t60Stats struct {
	// N is the number of cells, Misses those without an estimate.
	N, Misses int
	// Median is the median of |relative error| with +Inf for a miss.
	// Signed is the median of the signed relative error over the cells
	// with an estimate; Largest the largest |relative error| among them.
	// All are NaN without cells.
	Median, Signed, Largest float64
}

func summariseT60(cells []t60Cell) t60Stats {
	s := t60Stats{N: len(cells), Median: math.NaN(), Signed: math.NaN(), Largest: math.NaN()}

	var abs, signed []float64

	for _, c := range cells {
		e := c.relErr()
		if math.IsNaN(e) {
			s.Misses++

			abs = append(abs, math.Inf(1))

			continue
		}

		abs = append(abs, math.Abs(e))
		signed = append(signed, e)

		if !(s.Largest >= math.Abs(e)) {
			s.Largest = math.Abs(e)
		}
	}

	s.Median = t60MedianOf(abs)
	s.Signed = t60MedianOf(signed)

	return s
}

func t60MedianOf(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}

	s := append([]float64(nil), v...)
	sort.Float64s(s)

	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}

	return (s[n/2-1] + s[n/2]) / 2
}

// t60Table returns the statistics per band of the cells that sel accepts,
// for bands bands.
func t60Table(cells []t60Cell, bands int, sel func(t60Cell) bool) []t60Stats {
	out := make([]t60Stats, bands)

	for k := range out {
		var in []t60Cell

		for _, c := range cells {
			if c.Band == k && sel(c) {
				in = append(in, c)
			}
		}

		out[k] = summariseT60(in)
	}

	return out
}

// logT60Table logs a table of t60Table.
func logT60Table(t *testing.T, title string, centres []float64, table []t60Stats) {
	t.Helper()

	var b strings.Builder

	fmt.Fprintf(&b, "%s\n  %8s %5s %6s %9s %9s %9s\n", title, "band", "cells", "misses", "median", "signed", "largest")

	for k, s := range table {
		fmt.Fprintf(&b, "  %6.0f Hz %5d %6d %8.1f%% %8.1f%% %8.1f%%\n",
			centres[k], s.N, s.Misses, 100*s.Median, 100*s.Signed, 100*s.Largest)
	}

	t.Log(b.String())
}

// t60Centres returns the centre frequencies of the bands of the cells.
func t60Centres(cells []t60Cell) []float64 {
	var out []float64

	for _, c := range cells {
		if c.Band == len(out) {
			out = append(out, c.Center)
		}
	}

	return out
}

var (
	t60GridOnce sync.Once
	t60GridRun  t60Run
)

// t60Grid returns the cells of every scenario of Grid, estimated once per
// test binary.
func t60Grid(t *testing.T) t60Run {
	t.Helper()

	grid := gridCases(t)

	t60GridOnce.Do(func() {
		cases := make([]*Case, len(grid))
		for i := range grid {
			cases[i] = grid[i].Case
		}

		t60GridRun = estimateT60Cells(t, cases)
	})

	for i := range grid {
		grid[i].checkUnchanged(t)
	}

	return t60GridRun
}

// TestParamsT60Criterion scores params.EstimateT60 on Grid by the rules at
// the top of this file and pins what it measures. The criterion of docs/decisions.md item
// 2.1 is MISSED in the three lowest bands (63, 125 and 250 Hz) and held from
// 500 Hz to 8 kHz; see the comments at the pinned values.
func TestParamsT60Criterion(t *testing.T) {
	t.Parallel()

	start := time.Now()
	run := t60Grid(t)
	cells := run.Cells
	centres := t60Centres(cells)
	bands := len(centres)

	t.Logf("%d channels of %d samples in all, %.1f s in params.EstimateT60 summed over the concurrent calls (%.3f s per channel), %.1f s of wall time with the rendering shared",
		run.Channels, run.Samples, run.Busy.Seconds(), run.Busy.Seconds()/float64(run.Channels), time.Since(start).Seconds())

	high := func(c t60Cell) bool { return c.SNR >= 30 }

	criterion := t60Table(cells, bands, func(c t60Cell) bool {
		return c.sparse() && high(c) && c.counts(t60Threshold)
	})
	logT60Table(t, "CRITERION: sparse kinds, SNR ≥ 30 dB, cover ≥ 1/2", centres, criterion)

	// The cells that do not count: no truth, or not excited.
	noTruth, notExcited := 0, 0

	for _, c := range cells {
		if !c.sparse() || !high(c) {
			continue
		}

		switch {
		case math.IsNaN(c.Truth) || c.Limited:
			noTruth++
		case c.Cover < t60Threshold:
			notExcited++

			t.Logf("not identifiable: %s ch%d %.0f Hz, cover %.2f, truth %.3f s, estimate %.3f s (%v)",
				c.Scenario, c.Channel, c.Center, c.Cover, c.Truth, c.Estimate, c.Status)
		}
	}

	t.Logf("sparse kinds at SNR ≥ 30 dB: %d cells without a truth (NaN or T60FilterLimited), %d not identifiable (cover < 1/2)", noTruth, notExcited)

	for _, thr := range t60Thresholds {
		table := t60Table(cells, bands, func(c t60Cell) bool { return c.sparse() && high(c) && c.counts(thr) })
		logT60Table(t, fmt.Sprintf("sparse kinds, SNR ≥ 30 dB, cover ≥ %.2f", thr), centres, table)
	}

	for _, kind := range DryKinds() {
		table := t60Table(cells, bands, func(c t60Cell) bool {
			return c.Class != "control" && c.Kind == kind && high(c) && c.counts(t60Threshold)
		})
		logT60Table(t, fmt.Sprintf("kind %s, SNR ≥ 30 dB, cover ≥ 1/2", kind), centres, table)
	}

	for _, class := range []string{"tails", "rooms", "halls"} {
		table := t60Table(cells, bands, func(c t60Cell) bool {
			return c.sparse() && c.Class == class && high(c) && c.counts(t60Threshold)
		})
		logT60Table(t, fmt.Sprintf("class %s, sparse kinds, SNR ≥ 30 dB, cover ≥ 1/2", class), centres, table)
	}

	sustained := t60Table(cells, bands, func(c t60Cell) bool {
		return c.Class != "control" && c.Kind == DrySustained && high(c) && c.counts(t60Threshold)
	})
	logT60Table(t, "SUSTAINED chords (no criterion), SNR ≥ 30 dB, cover ≥ 1/2", centres, sustained)

	low := map[float64][]t60Stats{}

	for _, snr := range []float64{10, 20} {
		low[snr] = t60Table(cells, bands, func(c t60Cell) bool {
			return c.sparse() && c.SNR == snr && c.counts(t60Threshold)
		})
		logT60Table(t, fmt.Sprintf("sparse kinds at %g dB SNR (no criterion), cover ≥ 1/2", snr), centres, low[snr])
	}

	for _, c := range cells {
		if c.Class == "control" {
			t.Logf("dry control %s %.0f Hz: estimate %.3f s (%v)", c.Scenario, c.Center, c.Estimate, c.Status)
		}
	}

	t.Logf("criterion medians: %s", t60Medians(criterion))
	t.Logf("sustained medians: %s", t60Medians(sustained))
	t.Logf("10 dB medians: %s; 20 dB medians: %s", t60Medians(low[10]), t60Medians(low[20]))

	// The criterion: median ≤ 10 % per band. Measured (median/misses of
	// the 88, 110, 110, 110, 110, 110, 88 and 22 cells): 15.1 %/21,
	// 13.5 %/21, 10.9 %/16, 7.7 %/14, 5.0 %/10, 4.2 %/10, 4.1 %/15 and
	// 3.4 %/1 from 63 Hz to 8 kHz. The target is MISSED at 63, 125 and
	// 250 Hz; those bands are pinned to what is measured and not held to
	// 10 %.
	missed := map[int]bool{0: true, 1: true, 2: true}

	for k, s := range criterion {
		if !missed[k] && !(s.Median <= 0.10) {
			t.Errorf("criterion: %.0f Hz reads a median error of %.1f %%, want at most 10 %%", centres[k], 100*s.Median)
		}
	}

	pinT60(t, "criterion", centres, criterion,
		[]float64{0.1509, 0.1353, 0.1090, 0.0769, 0.0497, 0.0417, 0.0409, 0.0338},
		[]int{21, 21, 16, 14, 10, 10, 15, 1})

	// The sustained chords never give an estimate: of 132 counted cells,
	// 105 say the fit failed (fewer than three consistent decays) and 27
	// that no free decay was found (measured). No estimate is better than
	// a wrong one here.
	estimated := 0
	for _, s := range sustained {
		estimated += s.N - s.Misses
	}

	statuses := map[params.Status]int{}

	for _, c := range cells {
		if c.Class != "control" && c.Kind == DrySustained && high(c) && c.counts(t60Threshold) {
			statuses[c.Status]++
		}
	}

	t.Logf("sustained chords, status of the counted cells: %v", statuses)

	if estimated > 2 {
		t.Errorf("sustained chords: %d cells with an estimate, measured 0", estimated)
	}

	// 10 and 20 dB SNR: no criterion, pinned.
	pinT60(t, "10 dB SNR", centres, low[10],
		[]float64{math.Inf(1), 0.7096, 0.1760, 0.0980, 0.0684, 0.0984, math.Inf(1), 0.0018},
		[]int{3, 1, 0, 1, 0, 1, 2, 0})
	pinT60(t, "20 dB SNR", centres, low[20],
		[]float64{0.7565, 0.3007, 0.0847, 0.0586, 0.1758, 0.1127, 0.0424, 0.0037},
		[]int{1, 0, 0, 0, 0, 0, 0, 0})
}

// pinT60 checks a table against the values measured when the test was
// written: the misses within 2, a finite median within 2 points or a fifth
// of its value, whichever is more, and a median of +Inf (half the cells or
// more missed) with at most one miss fewer. The margins allow for the
// rounding of another platform, which can move a single estimate across a
// threshold of the selection.
func pinT60(t *testing.T, label string, centres []float64, got []t60Stats, medians []float64, misses []int) {
	t.Helper()

	for k, s := range got {
		pinT60Row(t, fmt.Sprintf("%s, %.0f Hz", label, centres[k]), s, medians[k], misses[k])
	}
}

// pinT60Row checks one row of a table with the margins of pinT60.
func pinT60Row(t *testing.T, label string, s t60Stats, want float64, misses int) {
	t.Helper()

	if d := s.Misses - misses; d > 2 || d < -2 {
		t.Errorf("%s: %d misses, measured %d", label, s.Misses, misses)
	}

	if math.IsInf(want, 1) {
		if !math.IsInf(s.Median, 1) && s.Misses < misses-1 {
			t.Errorf("%s: median %.1f %% with %d misses, measured +Inf with %d", label, 100*s.Median, s.Misses, misses)
		}

		return
	}

	if !(math.Abs(s.Median-want) <= math.Max(0.02, 0.2*want)) {
		t.Errorf("%s: median %.1f %%, measured %.1f %%", label, 100*s.Median, 100*want)
	}
}

// t60Medians formats the medians of a table for the log.
func t60Medians(table []t60Stats) string {
	parts := make([]string, len(table))
	for k, s := range table {
		parts[k] = fmt.Sprintf("%.4f/%d", s.Median, s.Misses)
	}

	return strings.Join(parts, " ")
}
