package bench

import (
	"fmt"
	"math"
	"testing"

	"github.com/cwbudde/algo-deconvolve/informed"
)

// driftSituation is a group of recordings of the development set with one drift.
type driftSituation struct {
	name string
	ppm  float64
	// level is that of the recording over its bursts in dB, +Inf without.
	level float64
	opts  informed.Options
	// chords takes the sustained chords instead of the sparse kinds.
	chords bool
	// limit is how much the median of NPMBand may rise in dB against the same recordings without a
	// drift, and missed the largest number of recordings whose drift is not corrected.
	limit  float64
	missed int
}

func driftSituations() []driftSituation {
	clean := math.Inf(1)
	wiener := informed.Options{Solver: informed.SolverWiener}

	return []driftSituation{
		{name: "1 ppm", ppm: 1, level: clean, limit: 1, missed: 2},
		{name: "2 ppm", ppm: 2, level: clean, limit: 1, missed: 1},
		{name: "3 ppm", ppm: 3, level: clean, limit: 1, missed: 1},
		{name: "100 ppm", ppm: 100, level: clean, limit: 1, missed: 1},
		{name: "200 ppm", ppm: 200, level: clean, limit: 1, missed: 1},
		{name: "1 ppm, bursts 10 dB below", ppm: 1, level: 10, limit: 1.5, missed: 20},
		{name: "100 ppm, bursts 10 dB below", ppm: 100, level: 10, limit: 1.5, missed: 4},
		{name: "1 ppm, bursts as loud", ppm: 1, level: 0, limit: 1.5, missed: 30},
		{name: "100 ppm, bursts as loud", ppm: 100, level: 0, limit: 1.5, missed: 4},
		{name: "30 ppm, Wiener filter", ppm: 30, level: clean, opts: wiener, limit: 1, missed: 1},
		{name: "30 ppm, chords", ppm: 30, level: clean, chords: true, limit: 1.5, missed: 3},
	}
}

// TestInformedDriftDevelopment measures the correction of a drift on the development set, on which
// its constants were chosen: small and large drifts, with bursts, with chords and with the other
// solver, and dry signals that do not belong to the recording. It takes more than an hour of
// processor time, so it runs only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -run TestInformedDriftDevelopment -v .
//
// The rules of the choice: in a recording without a drift none is corrected, and none with a dry
// signal of another recording, but for one in some tens; and then as many of the others as
// possible.
func TestInformedDriftDevelopment(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to measure the correction of a drift")
	}

	set := splitDevelopmentSet(t)
	sparse := informedDevelopment(set)

	var chords []int

	for i, src := range set.sources {
		if src.condition >= 0 && src.kind == DrySustained {
			chords = append(chords, i)
		}
	}

	// The recordings without a drift, which several situations share.
	type base struct{ npm, corrected []float64 }

	bases := map[string]*base{}

	for _, s := range driftSituations() {
		picked := sparse
		if s.chords {
			picked = chords[:14]
		}

		key := fmt.Sprint(s.level, s.opts.Solver, s.chords)
		known := bases[key]

		if known == nil {
			bases[key] = &base{make([]float64, len(picked)), make([]float64, len(picked))}
		}

		type cell struct{ without, with, off, corrected float64 }

		cells := make([]cell, len(picked))

		err := drrParallel(len(picked), func(j int) error {
			c, _, err := set.recording(picked[j], 1)
			if err != nil {
				return err
			}

			ppm := s.ppm * (1 - 2*float64(j%2))

			run := func(y []float64, opts informed.Options) (informedScore, float64, error) {
				if !math.IsInf(s.level, 1) {
					y, err = withBursts(y, burstKind(j/len(sparseKinds())%int(burstKinds)), s.level, burstDevelopmentSeed+int64(picked[j]))
					if err != nil {
						return informedScore{}, 0, err
					}
				}

				score, res, err := informedRun(c, [][]float64{y}, opts)
				if err != nil {
					return informedScore{}, 0, err
				}

				return score, res.Drift, nil
			}

			if known == nil {
				without, corrected, err := run(c.Y[0], s.opts)
				if err != nil {
					return err
				}

				bases[key].npm[j], bases[key].corrected[j] = without.NPM, corrected
			}

			y, err := withDrift(c, 0, ppm*1e-6)
			if err != nil {
				return err
			}

			with, found, err := run(y, s.opts)
			if err != nil {
				return err
			}

			cells[j] = cell{bases[key].npm[j], with.NPM, (found - ppm) * 1e-6 * float64(len(y)), bases[key].corrected[j]}

			if found == 0 {
				cells[j].off = math.NaN()
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		var without, with, off, lost []float64

		wrong, missed, most := 0, 0, 0.0

		for _, c := range cells {
			without, with = append(without, c.without), append(with, c.with)

			if c.corrected != 0 {
				wrong++
				most = math.Max(most, math.Abs(c.corrected))
			}

			if math.IsNaN(c.off) {
				missed++
				lost = append(lost, c.with-c.without)
			} else {
				off = append(off, math.Abs(c.off))
			}
		}

		t.Logf("%-28s NPMBand %6.2f dB without the drift, %6.2f dB with it | off by %.4f, at most %.4f samples | not corrected in %d of %d, a loss of %.2f dB there | without the drift corrected in %d, at most %.3f ppm",
			s.name, t60MedianOf(without), t60MedianOf(with), t60MedianOf(off), maxOf(off), missed, len(cells), t60MedianOf(append(lost, 0)), wrong, most)

		if !(t60MedianOf(with) <= t60MedianOf(without)+s.limit) || missed > s.missed || wrong > 1 {
			t.Errorf("%s: NPMBand %.2f dB, %.2f dB without the drift; %d not corrected, %d without a drift corrected",
				s.name, t60MedianOf(with), t60MedianOf(without), missed, wrong)
		}
	}

	for _, seconds := range []float64{0, 6, 3} {
		driftForeign(t, set, sparse, seconds)
	}
}

// driftForeign checks that no drift is reported for a dry signal of another recording, of which
// each gets two, and logs what Explained says with and without the search. seconds cuts the
// recordings short if it is not 0.
func driftForeign(t *testing.T, set developmentSet, picked []int, seconds float64) {
	t.Helper()

	cut := func(x []float64) []float64 {
		if seconds == 0 {
			return x
		}

		return x[2*GridSampleRate:][:int(seconds*GridSampleRate)]
	}

	drifts, with, before := make([]float64, 2*len(picked)), make([]float64, 2*len(picked)), make([]float64, 2*len(picked))

	err := drrParallel(len(drifts), func(j int) error {
		c, _, err := set.recording(picked[j/2], 1)
		if err != nil {
			return err
		}

		other, _, err := set.recording(picked[(j/2+3+8*(j%2))%len(picked)], 1)
		if err != nil {
			return err
		}

		y, s := [][]float64{cut(c.Y[0])}, cut(other.S)

		res, err := informed.Estimate(y, s, c.SampleRate, informed.Options{})
		if err != nil {
			return err
		}

		drifts[j], with[j], before[j] = res.Drift, res.Explained[0], res.Explained[0]

		// Without a drift the result is that of NoDrift (TestInformedDrift).
		if res.Drift != 0 {
			res, err = informed.Estimate(y, s, c.SampleRate, informed.Options{NoDrift: true})
			if err != nil {
				return err
			}

			before[j] = res.Explained[0]
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	corrected, line := 0, ""

	for j, v := range drifts {
		if v != 0 {
			corrected++
			line += fmt.Sprintf("; %+.1f ppm, explained %.3f, %.3f without", v, with[j], before[j])
		}
	}

	t.Logf("another dry signal, %g s: a drift in %d of %d%s | explained %.3f, at most %.3f; without the search %.3f, at most %.3f",
		seconds, corrected, len(drifts), line, t60MedianOf(with), maxOf(with), t60MedianOf(before), maxOf(before))

	if corrected > len(drifts)/40 || !(maxOf(with) <= maxOf(before)+0.01) {
		t.Errorf("another dry signal, %g s: a drift in %d of %d, explained at most %.3f, %.3f without the search",
			seconds, corrected, len(drifts), maxOf(with), maxOf(before))
	}
}
