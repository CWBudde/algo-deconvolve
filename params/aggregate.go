package params

import (
	"math"
	"slices"
	"sort"
)

// minBandwidth is the smallest bandwidth of the kernel density of
// AggregateFirstMode, as a ratio of decay times: decay times within 5 % of
// each other are one mode even when they scatter less than that.
const minBandwidth = 1.05

// aggregated is the estimate of a band from its candidates.
type aggregated struct {
	value, low, high float64
	count            int
}

// aggregate combines the decay times t60s of the candidates of one band by
// the rule of cfg. It reports false if the rule finds no estimate: fewer than
// cfg.minDecays decay times, or no group or mode of that many.
func aggregate(t60s []float64, cfg config) (aggregated, bool) {
	if len(t60s) < cfg.minDecays {
		return aggregated{}, false
	}

	s := slices.Clone(t60s)
	sort.Float64s(s)

	switch cfg.aggregate {
	case AggregateLowQuantile:
		return aggregated{value: quantile(s, cfg.quantile), low: s[0], high: s[len(s)-1], count: len(s)}, true
	case AggregateShortestGroup:
		return shortestGroup(s, cfg.groupWidth, cfg.minDecays)
	case AggregateMedian:
		return aggregated{value: median(s), low: s[0], high: s[len(s)-1], count: len(s)}, true
	default:
		return firstMode(s, minBandwidth, cfg.minDecays)
	}
}

// shortestGroup returns the median of the first window [s[i], width·s[i]] of
// the sorted decay times s that holds at least minCount of them.
func shortestGroup(s []float64, width float64, minCount int) (aggregated, bool) {
	j := 0

	for i := range s {
		j = max(j, i)
		for j+1 < len(s) && s[j+1] <= width*s[i] {
			j++
		}

		if j-i+1 >= minCount {
			g := s[i : j+1]

			return aggregated{value: median(g), low: g[0], high: g[len(g)-1], count: len(g)}, true
		}
	}

	return aggregated{}, false
}

// firstMode returns the first mode, from short to long, of a kernel density
// of ln T60 that has at least minCount decay times within one bandwidth of
// it: the median of those decay times. The kernel is Gaussian, and its
// bandwidth follows Silverman's rule of thumb from the spread of the
// logarithms, 0.9·min(σ, IQR/1.34)·n^(−1/5) (σ alone where the IQR is 0),
// at least ln(minWidth).
func firstMode(s []float64, minWidth float64, minCount int) (aggregated, bool) {
	n := len(s)
	l := make([]float64, n)

	for i, v := range s {
		l[i] = math.Log(v)
	}

	mean := 0.0
	for _, v := range l {
		mean += v
	}

	mean /= float64(n)

	sd := 0.0
	for _, v := range l {
		sd += (v - mean) * (v - mean)
	}

	sd = math.Sqrt(sd / float64(max(n-1, 1)))
	iqr := quantile(l, 0.75) - quantile(l, 0.25)

	spread := math.Min(sd, iqr/1.34)
	if !(spread > 0) {
		// More than half the decay times are equal: the IQR is 0.
		spread = sd
	}

	h := 0.9 * spread * math.Pow(float64(n), -0.2)

	h = math.Max(h, math.Log(minWidth))

	density := func(x float64) float64 {
		d := 0.0
		for _, v := range l {
			z := (x - v) / h
			d += math.Exp(-0.5 * z * z)
		}

		return d
	}

	step := h / 20
	prev, cur := density(l[0]-3*h-step), density(l[0]-3*h)

	for x := l[0] - 3*h; x <= l[n-1]+3*h; x += step {
		next := density(x + step)
		if cur >= prev && cur > next {
			var g []float64

			for i, v := range l {
				if math.Abs(v-x) <= h {
					g = append(g, s[i])
				}
			}

			if len(g) >= minCount {
				return aggregated{value: median(g), low: g[0], high: g[len(g)-1], count: len(g)}, true
			}
		}

		prev, cur = cur, next
	}

	return aggregated{}, false
}

// quantile returns the q-quantile of the sorted s by linear interpolation
// between order statistics.
func quantile(s []float64, q float64) float64 {
	pos := q * float64(len(s)-1)
	lo := int(math.Floor(pos))
	hi := min(lo+1, len(s)-1)

	return s[lo] + (pos-float64(lo))*(s[hi]-s[lo])
}
