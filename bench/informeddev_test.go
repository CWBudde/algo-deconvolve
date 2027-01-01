package bench

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/informed"
)

// informedArm is a setting of informed.Estimate under comparison.
type informedArm struct {
	name string
	opts informed.Options
}

func informedArms() (limits, constants []informedArm) {
	for _, v := range []float64{1, informed.DefaultLimit, 2, 3, math.Inf(1)} {
		limits = append(limits, informedArm{fmt.Sprintf("limit %g", v), informed.Options{Limit: v}})
	}

	for _, v := range []float64{10, 3, 1, 0.3, 0.1, 0.03, 1e-2, 1e-3, 1e-4, 1e-5, 1e-6, 1e-7} {
		constants = append(constants, informedArm{fmt.Sprintf("Wiener %g", v), informed.Options{Solver: informed.SolverWiener, WienerShare: v}})
	}

	return limits, constants
}

// informedDevelopment returns the indices in splitDevelopmentSources of the recordings that the
// settings are compared on: one sparse kind in each of the 40 responses, the kinds in turn.
func informedDevelopment(set developmentSet) []int {
	var out []int

	kinds := sparseKinds()

	for i, src := range set.sources {
		if src.condition >= 0 && src.kind == kinds[src.condition%len(kinds)] {
			out = append(out, i)
		}
	}

	return out
}

// TestInformedDevelopment compares the threshold of the robust loss and the constants of the Wiener
// filter on the development set, without bursts and with bursts 10 and 0 dB below the recording.
// It takes some ten minutes, so it runs only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -run TestInformedDevelopment -v .
//
// The rule of the choice is the lowest median of NPMBand: for the Wiener filter in each of the three
// situations by itself, which gives wienerClean and wienerBursts, and for the threshold in the
// mean of the three, as no one knows beforehand which one it is. The test asserts that the
// defaults are within 0.5 dB of the best.
func TestInformedDevelopment(t *testing.T) {
	if !calibrating() {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to compare the settings of package informed")
	}

	set := splitDevelopmentSet(t)
	picked := informedDevelopment(set)
	levels := append([]float64{math.Inf(1)}, burstLevels()...)
	limits, constants := informedArms()
	arms := slices.Concat(limits, constants)
	scores := make([][][]informedScore, len(levels))

	for l := range scores {
		scores[l] = make([][]informedScore, len(arms))
		for a := range arms {
			scores[l][a] = make([]informedScore, len(picked))
		}
	}

	err := drrParallel(len(picked)*len(levels), func(j int) error {
		i, l := j/len(levels), j%len(levels)

		c, _, err := set.recording(picked[i], 1)
		if err != nil {
			return err
		}

		y := c.Y[0]
		if !math.IsInf(levels[l], 1) {
			y, err = withBursts(y, burstKind(i/len(sparseKinds())%int(burstKinds)), levels[l], burstDevelopmentSeed+int64(picked[i]))
			if err != nil {
				return err
			}
		}

		for a, arm := range arms {
			scores[l][a][i], _, err = informedRun(c, [][]float64{y}, arm.opts)
			if err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	median := make([][]float64, len(arms))

	for a, arm := range arms {
		median[a] = make([]float64, len(levels)+1)
		line := fmt.Sprintf("%-14s", arm.name)

		for l, level := range levels {
			var npm, early, t60 []float64
			for _, s := range scores[l][a] {
				npm, early, t60 = append(npm, s.NPM), append(early, s.Early), append(t60, s.T60)
			}

			median[a][l] = t60MedianOf(npm)
			median[a][len(levels)] += median[a][l] / float64(len(levels))
			line += fmt.Sprintf(" | %4g dB: NPMBand %6.2f LSDEarly %5.2f T60 %5.1f%%", level, median[a][l], t60MedianOf(early), t60MedianOf(t60))
		}

		t.Logf("%s | mean %6.2f", line, median[a][len(levels)])
	}

	check := func(what string, arms []informedArm, first, column int, chosen func(informed.Options) bool) {
		best, at := math.Inf(1), math.Inf(1)

		for a, arm := range arms {
			best = math.Min(best, median[first+a][column])
			if chosen(arm.opts) {
				at = median[first+a][column]
			}
		}

		if !(at <= best+0.5) {
			t.Errorf("%s reads %.2f dB, the best setting %.2f dB", what, at, best)
		}
	}

	check("the default limit", limits, 0, len(levels), func(o informed.Options) bool { return o.Limit == informed.DefaultLimit })
	check("wienerClean", constants, len(limits), 0, func(o informed.Options) bool { return o.WienerShare == wienerClean })

	for l, level := range burstLevels() {
		check(fmt.Sprintf("the constant for bursts at %g dB", level), constants, len(limits), 1+l,
			func(o informed.Options) bool { return o.WienerShare == wienerBursts(level) })
	}
}
