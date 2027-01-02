package bench

import (
	"errors"

	"github.com/cwbudde/algo-deconvolve/informed"
	"github.com/cwbudde/algo-deconvolve/metrics"
)

// Informed is the estimator that is told the dry signal and nothing else (docs/decisions.md item
// 4.5), informed.Estimate of the library: ĥ by a robust deconvolution of y by the true s, with a
// synthetic decay below the noise, and ŝ = s at the level that it has in the recording. The zero
// value uses the default options.
//
// It reads c.S, c.Y and c.SampleRate. It reads neither c.H nor c.Noise, unlike OracleSource, which
// is told the power of the noise: what it does can be done with any recording whose dry signal is
// at hand.
//
// The estimate follows definition A of docs/research.md §3, with the direct path of channel 0
// exactly 1.0 at PreDelay[0]. It stands on the time axis of the recording: if the response that
// informed.Estimate returns starts before the recording, its first samples are left out, and if it
// starts later, zeros are put before it, so that ŝ * ĥ compares with y as it stands. The bench
// starts s and y together, so the pre-delay is then that of the true response. ŝ stays at the clock of
// its file: if a drift was corrected (informed.Result.Drift), ŝ * ĥ does not compare with y. Grid has
// none.
type Informed struct {
	Options informed.Options
}

// Name returns "informed", or "informed-wiener" with that solver.
func (e Informed) Name() string {
	if e.Options.Solver == informed.SolverWiener {
		return "informed-wiener"
	}

	return "informed"
}

// Estimate returns ŝ and ĥ of informed.Estimate.
func (e Informed) Estimate(c *Case) (*metrics.Estimate, error) {
	if c == nil {
		return nil, errors.New("bench: the case is nil")
	}

	res, err := informed.Estimate(c.Y, c.S, c.SampleRate, e.Options)
	if err != nil {
		return nil, err
	}

	return informedEstimate(res, c.S), nil
}

// informedEstimate returns the result in the form that metrics.Score takes.
func informedEstimate(res *informed.Result, s []float64) *metrics.Estimate {
	est := &metrics.Estimate{S: make([]float64, len(s))}
	for i, v := range s {
		est.S[i] = res.Level * v
	}

	shift := res.Offset
	for _, pre := range res.PreDelay {
		shift = max(shift, -pre)
	}

	for c, h := range res.IR {
		x := make([]float64, max(0, shift), max(0, shift)+len(h))
		est.H = append(est.H, append(x, h[max(0, -shift):]...))
		est.PreDelay = append(est.PreDelay, res.PreDelay[c]+shift)
	}

	// What is left of an offset that the response cannot take.
	est.S = est.S[min(shift-res.Offset, len(est.S)-1):]

	return est
}
