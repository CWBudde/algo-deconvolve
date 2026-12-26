package bench

import (
	"math"
	"os"
	"slices"
	"testing"
)

// drrSpreadFloor returns spreadFloorMono or spreadFloorStereo of package params.
func drrSpreadFloor(channels int) float64 {
	if channels == 2 {
		return 2.5
	}

	return 0.9
}

// TestParamsDRRCalibration derives the constants of the intervals of
// params.EstimateRoom, widthFactorMono and widthFactorStereo, on the
// development set. It
// takes a minute and asserts nothing that the other tests do not, so it runs
// only with ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -run TestParamsDRRCalibration -v .
//
// The set: tails and rooms with a whole-band DRR of −11 to +11.4 dB, mono and
// stereo, the five sparse dry kinds and gated noise, at 30, 35, 40 and 60 dB
// SNR. For every recording with an estimate it takes the half-width h that
// the interval of the energy ratio would need to hold the truth, divides it by
// √(floor² + spread²), and takes the 90 % quantile of the result over each
// class, as in split conformal prediction: the ⌈0.9·(n+1)⌉-th smallest of n
// values. The constant is the larger one of the two classes, rounded up to
// 0.05. The same is done without the division, for an interval of constant
// width, as the alternative, and for other floors. For one channel the
// median width at that coverage is flat to 0.2 dB for floors of 0.6 to 1.3 dB;
// for a pair the spread hardly varies, and it is least from 1.8 dB on.
func TestParamsDRRCalibration(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to derive the interval constants of package params")
	}

	conditions := drrDevelopment()
	kinds := append(sparseKinds(), drrGated)
	snrs := []float64{40, 30, 60, 35}

	var sources []drrSource

	for i := range conditions {
		for k, kind := range kinds {
			sources = append(sources, drrSource{i, kind, snrs[(i+k)%len(snrs)], int64(700000 + len(sources))})
		}
	}

	cells := drrCells(t, conditions, renderConditions(t, conditions), sources)

	var groups []drrGroup

	for _, class := range []string{"tails", "rooms"} {
		groups = append(groups, drrGroup{class, func(c drrCell) bool { return c.Class == class }})

		for ch := 1; ch <= 2; ch++ {
			groups = append(groups, drrGroup{class + [...]string{"", " mono", " stereo"}[ch], func(c drrCell) bool {
				return c.Class == class && c.Channels == ch
			}})

			for _, kind := range kinds {
				groups = append(groups, drrGroup{"  " + drrKindName(kind), func(c drrCell) bool {
					return c.Class == class && c.Channels == ch && c.Kind == kind
				}})
			}
		}
	}

	logDRR(t, "development set", cells, groups)

	for ch := 1; ch <= 2; ch++ {
		scaled, constant := 0.0, 0.0

		for _, class := range []string{"tails", "rooms"} {
			var a, b, scale []float64

			for _, c := range cells {
				if c.Class != class || c.Channels != ch || math.IsNaN(c.Estimate.DRR.Value) {
					continue
				}

				h := neededHalfWidth(c)
				s := math.Hypot(drrSpreadFloor(ch), c.Estimate.Spread)
				a, b, scale = append(a, h/s), append(b, h), append(scale, s)
			}

			qa, qb := conformalQuantile(a, 0.9), conformalQuantile(b, 0.9)
			t.Logf("%d channel(s), %s, %d recordings: factor %.2f (median full width %.2f dB), constant half-width %.2f dB (full %.2f dB)",
				ch, class, len(a), qa, 2*qa*t60MedianOf(scale), qb, 2*qb)

			scaled, constant = math.Max(scaled, qa), math.Max(constant, qb)
		}

		t.Logf("%d channel(s): factor %.2f; alternative of constant half-width %.2f dB", ch, math.Ceil(20*scaled)/20, math.Ceil(20*constant)/20)

		// The choice of the floor: the widths that other floors give at the
		// same coverage.
		for _, floor := range []float64{0.3, 0.6, 0.9, 1.3, 1.8, 2.5} {
			worst := 0.0

			var scale []float64

			for _, class := range []string{"tails", "rooms"} {
				var a []float64

				for _, c := range cells {
					if c.Class == class && c.Channels == ch && !math.IsNaN(c.Estimate.DRR.Value) {
						s := math.Hypot(floor, c.Estimate.Spread)
						a, scale = append(a, neededHalfWidth(c)/s), append(scale, s)
					}
				}

				worst = math.Max(worst, conformalQuantile(a, 0.9))
			}

			slices.Sort(scale)
			t.Logf("%d channel(s), floor %.1f dB: factor %.2f, full width %.1f, %.1f, %.1f dB (10 %%, 50 %%, 90 %% of the recordings)", ch, floor, worst,
				2*worst*scale[len(scale)/10], 2*worst*scale[len(scale)/2], 2*worst*scale[len(scale)*9/10])
		}
	}
}

// neededHalfWidth returns the half-width in dB of the interval of the energy
// ratio at which the interval of the DRR reaches the truth, +Inf if none
// does. The DRR is dB(w/(l + x)) with x the reverberant over the direct
// energy, so 10^(−DRR/10) is linear in x, and two points of the estimate give
// the line.
func neededHalfWidth(c drrCell) float64 {
	power := func(d float64) float64 { return math.Pow(10, -d/10) }
	e := c.Estimate

	x0, x1 := power(e.EnergyRatio.Value), power(e.EnergyRatio.Low)
	y0, y1 := power(e.DRR.Value), power(e.DRR.Low)
	x := x0 + (power(c.Truth)-y0)*(x1-x0)/(y1-y0)

	if !(x > 0) {
		return math.Inf(1)
	}

	return math.Abs(-10*math.Log10(x) - e.EnergyRatio.Value)
}

// conformalQuantile returns the ⌈q·(n+1)⌉-th smallest value, +Inf if there are
// not that many.
func conformalQuantile(v []float64, q float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)

	i := int(math.Ceil(q * float64(len(s)+1)))
	if i > len(s) {
		return math.Inf(1)
	}

	return s[i-1]
}
