package bench

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// t60GuardSeeds is the number of seed groups of the guard set.
const t60GuardSeeds = 3

// t60GuardScenarios returns the second set of scenarios of docs/decisions.md item 2.1, the
// guard against fitting Grid: Polack tails that Grid does not hold (T60 of
// 0.45, 0.9 and 1.6 s in every band, and a tilted profile from 1.1 s at
// 63 Hz to 0.4 s at 8 kHz, which falls faster above 1 kHz as air absorption
// does in a room), at DRR 0 dB and SNR 40 dB, crossed with the six dry kinds.
// Seed group g gives the dry signals, the tails and the noise seeds that
// Grid does not use. It was run only after the parameters of package params
// were fixed.
func t60GuardScenarios(group int) []Scenario {
	tails := []struct {
		name string
		t60  []float64
	}{
		{"0.45s", []float64{0.45}},
		{"0.9s", []float64{0.9}},
		{"1.6s", []float64{1.6}},
		{"tilted", []float64{1.1, 1.05, 1.0, 0.9, 0.8, 0.7, 0.55, 0.4}},
	}

	var out []Scenario

	for i, tail := range tails {
		for _, kind := range DryKinds() {
			out = append(out, Scenario{
				Name: fmt.Sprintf("guard%d_tail_t60-%s_%s", group, tail.name, kind),
				Dry: DryConfig{
					Kind: kind, SampleRate: GridSampleRate, Duration: gridDuration,
					Seed: int64(100 + 10*group + int(kind)),
				},
				Tail: &TailConfig{
					SampleRate: GridSampleRate,
					T60:        tail.t60,
					DRR:        gridDRR,
					PreDelay:   gridPreDelay,
					Seed:       int64(1000 + 10*group + i),
				},
				SNR:  gridSNR,
				Seed: int64(5000 + 100*group + len(out)),
			})
		}
	}

	return out
}

var (
	t60GuardOnce sync.Once
	t60GuardRuns [t60GuardSeeds]t60Run
	errT60Guard  error
)

// t60Guard returns the cells of the guard set per seed group, rendered and
// estimated once per test binary. The rendered cases are not kept.
func t60Guard(t *testing.T) [t60GuardSeeds]t60Run {
	t.Helper()

	t60GuardOnce.Do(func() {
		cases, err := t60GuardCases()
		if err != nil {
			errT60Guard = err

			return
		}

		for g := range t60GuardSeeds {
			t60GuardRuns[g] = estimateT60Cells(t, cases[g])
		}
	})

	if errT60Guard != nil {
		t.Fatal(errT60Guard)
	}

	return t60GuardRuns
}

// t60GuardCases renders the guard set, one slice of cases per seed group.
func t60GuardCases() ([][]*Case, error) {
	var (
		cases = make([][]*Case, t60GuardSeeds)
		errs  = make([]error, t60GuardSeeds)
		wg    sync.WaitGroup
		mu    sync.Mutex
		slots = make(chan struct{}, runtime.GOMAXPROCS(0))
	)

	for g := range t60GuardSeeds {
		for _, sc := range t60GuardScenarios(g) {
			slots <- struct{}{}

			wg.Go(func() {
				defer func() { <-slots }()

				c, err := sc.Generate()

				mu.Lock()
				defer mu.Unlock()

				if err != nil {
					errs[g] = fmt.Errorf("%s: %w", sc.Name, err)

					return
				}

				cases[g] = append(cases[g], c)
			})
		}
	}

	wg.Wait()

	return cases, errors.Join(errs...)
}

// TestParamsT60Guard runs params.EstimateT60 on the guard set and sets its
// figures beside those of Grid: the medians per band over the counted cells
// of the sparse kinds (the rules of TestParamsT60Criterion), per seed group
// and pooled, the scatter between the seed groups, and the tails of Grid at
// 30 dB SNR and above, the class of Grid closest to the guard set.
func TestParamsT60Guard(t *testing.T) {
	t.Parallel()

	counted := func(c t60Cell) bool { return c.sparse() && c.SNR >= 30 && c.counts(t60Threshold) }

	var (
		pooled  []t60Cell
		centres []float64
		groups  = make([][]t60Stats, t60GuardSeeds)
	)

	for g, run := range t60Guard(t) {
		centres = t60Centres(run.Cells)
		groups[g] = t60Table(run.Cells, len(centres), counted)
		pooled = append(pooled, run.Cells...)

		logT60Table(t, fmt.Sprintf("guard set, seed group %d: sparse kinds, cover ≥ 1/2", g), centres, groups[g])
	}

	guard := t60Table(pooled, len(centres), counted)
	logT60Table(t, "guard set, all seed groups: sparse kinds, cover ≥ 1/2", centres, guard)

	for _, kind := range DryKinds() {
		table := t60Table(pooled, len(centres), func(c t60Cell) bool {
			return c.Kind == kind && c.SNR >= 30 && c.counts(t60Threshold)
		})
		logT60Table(t, fmt.Sprintf("guard set, kind %s, cover ≥ 1/2", kind), centres, table)
	}

	grid := t60Grid(t).Cells
	all := t60Table(grid, len(centres), counted)
	tails := t60Table(grid, len(centres), func(c t60Cell) bool { return counted(c) && c.Class == "tails" })

	var b strings.Builder

	fmt.Fprintf(&b, "medians side by side (misses in brackets)\n  %8s %14s %14s %14s %24s %10s\n",
		"band", "Grid criterion", "Grid tails", "guard pooled", "guard groups", "scatter")

	for k := range centres {
		lo, hi := math.Inf(1), math.Inf(-1)

		var parts []string

		for g := range t60GuardSeeds {
			m := groups[g][k].Median
			lo, hi = math.Min(lo, m), math.Max(hi, m)
			parts = append(parts, fmt.Sprintf("%.1f", 100*m))
		}

		scatter := hi - lo
		gap := math.Abs(guard[k].Median - tails[k].Median)

		flag := ""
		if !(gap <= scatter) {
			flag = fmt.Sprintf("  guard and Grid tails differ by %.1f points, more than the scatter", 100*gap)
		}

		fmt.Fprintf(&b, "  %6.0f Hz %8.1f%% (%2d) %8.1f%% (%2d) %8.1f%% (%2d) %24s %9.1f%s\n",
			centres[k], 100*all[k].Median, all[k].Misses, 100*tails[k].Median, tails[k].Misses,
			100*guard[k].Median, guard[k].Misses, strings.Join(parts, " / "), 100*scatter, flag)
	}

	t.Log(b.String())
	t.Logf("guard medians: %s", t60Medians(guard))

	// Measured (median/misses of 44, 60, 60, 60, 60, 60, 48 and 12 cells):
	// 11.6 %/8, 11.3 %/10, 6.0 %/5, 11.6 %/4, 3.5 %/1, 2.4 %/3, 3.8 %/4 and
	// 0.2 %/0. The guard set misses 10 % at 63, 125 and 500 Hz; Grid misses
	// it at 63, 125 and 250 Hz. Against the tails of Grid every band differs
	// by less than the scatter between the three seed groups.
	pinT60(t, "guard", centres, guard,
		[]float64{0.1165, 0.1129, 0.0603, 0.1163, 0.0346, 0.0237, 0.0379, 0.0024},
		[]int{8, 10, 5, 4, 1, 3, 4, 0})
}
