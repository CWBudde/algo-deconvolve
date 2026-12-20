package metrics

import (
	"math"

	algofft "github.com/cwbudde/algo-fft"
)

// drrGrid returns the FFT length n of the band DRR of two responses of the
// lengths a and b, the smallest power of two that holds twice the longer,
// and the end of the part measured: halfway into the padding of the longer.
func drrGrid(a, b int) (n, end int) {
	longest := max(a, b)

	n = 2
	for n < 2*longest {
		n *= 2
	}

	return n, longest + (n-longest)/2
}

// drrBand returns the DRR of the impulse response x, whose direct path is at
// sample pre, after x is limited to the band on an FFT grid of n points, as
// defined at ChannelReport.DRRBand. The truth and the estimate are limited
// on the same grid (drrGrid), so that a response continued by zeros reads
// as the response. The whole of x is limited, what precedes the direct path
// included, by setting the bins outside the band to zero; the ringing of the
// band edges past the end and before the start share the padding of the
// longer response of the two, so the part measured runs from the direct
// path to halfway into that padding. If every bin of the grid is excited, x
// is measured as it is.
func (a *analysis) drrBand(x []float64, pre, n, end int) float64 {
	if sumSquares(x[pre:]) == 0 {
		return math.NaN()
	}

	m, count := a.band.mask(n, 0, n/2, a.fs)

	switch count {
	case 0:
		return math.NaN()
	case len(m):
		return a.drr(x[pre:])
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return math.NaN()
	}

	buf := make([]float64, n)
	copy(buf, x)

	bins := make([]complex128, plan.SpectrumLen())

	err = plan.Forward(bins, buf)
	if err != nil {
		return math.NaN()
	}

	for k, in := range m {
		if !in {
			bins[k] = 0
		}
	}

	err = plan.Inverse(buf, bins)
	if err != nil {
		return math.NaN()
	}

	return a.drr(buf[pre:end])
}

// drr returns the DRR of an impulse response that starts at its direct
// path, as defined at ChannelReport.DRR; NaN if it has no energy.
func (a *analysis) drr(h []float64) float64 {
	if sumSquares(h) == 0 {
		return math.NaN()
	}

	// measure/ir.Analyzer.DRR centres its window on the largest sample. Here
	// the direct path is sample 0 whatever its level, and the part of that
	// window from the direct path on is the samples 0 to w. Their energy over
	// the energy after them is the clarity with the boundary at w + 1 samples.
	w := math.Round(a.cfg.drrWindowMs * 1e-3 * a.fs)

	v, err := a.an.Clarity(h, 1000*(w+1)/a.fs)
	if err != nil {
		return math.NaN()
	}

	return v
}
