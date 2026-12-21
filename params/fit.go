package params

import (
	"math"

	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const (
	// ln10e6 converts an energy decay rate β (1/s) into a reverberation
	// time: T60 = ln(10⁶)/β.
	ln10e6 = 6 * math.Ln10

	// The fitted T60 of one candidate must lie in [minFitT60, maxFitT60]
	// seconds; outside it the fit counts as failed.
	minFitT60 = 0.02
	maxFitT60 = 30.0

	// fitMaxIterations bounds the Fisher-scoring iterations of one fit, and
	// fitMaxHalvings the step halvings within one iteration.
	fitMaxIterations = 100
	fitMaxHalvings   = 40
	// fitTolerance ends the iterations when the Fisher-scoring step moves
	// no parameter (ln A, ln β) by more than this. fitStallTolerance is the
	// largest step at which a fit whose step no halving can improve still
	// counts as converged.
	fitTolerance      = 1e-7
	fitStallTolerance = 1e-4

	// strideOversampling sets the step between the samples the likelihood
	// reads: about 1/(strideOversampling·f_high) seconds, f_high the upper
	// band edge, at least one sample. Four times the Nyquist rate of the
	// band keeps every carrier period represented while it cuts the cost of
	// the low bands by up to 100.
	strideOversampling = 8.0

	// recomputeEvery is how often the recursion e^(−β·t) is restarted
	// from an exact exp to keep its rounding error small.
	recomputeEvery = 256
)

// fit returns the T60 of one candidate in seconds by the method of the
// options, and whether the fit gave one.
func (a *bandAnalysis) fit(c candidate) (float64, bool) {
	if a.cfg.fit == FitDecayCurve {
		return a.fitCurve(c)
	}

	noise := a.noise
	if a.cfg.opts.noNoiseTerm {
		noise = 0
	}

	stride := max(1, int(a.fs/(strideOversampling*a.high)))

	return fitLikelihood(a.x[c.from:c.to], stride, a.fs, noise, a.energy, c.from/a.sub, a.sub)
}

// fitLikelihood returns the T60 in seconds that maximises the likelihood of
// the samples x[0], x[stride], x[2·stride], … under the model of a damped
// Gaussian noise in a stationary Gaussian noise,
//
//	x(t) ~ N(0, v(t)),  v(t) = A·e^(−β·t) + N,
//
// with t in seconds from x[0], the noise power N per sample known, and A and
// β fitted: Ratnam et al. (2003) with the noise term added. The negative
// log-likelihood ½·Σ(ln v + x²/v) is minimised over (ln A, ln β) by Fisher
// scoring with step halving. energy and first locate the sub-frame powers
// of the band from which the start values are taken (sub samples each);
// with noise = 0 the model is that of Ratnam et al.
func fitLikelihood(x []float64, stride int, fs, noise float64, energy []float64, first, sub int) (float64, bool) {
	n := (len(x) + stride - 1) / stride
	if n < 4 {
		return math.NaN(), false
	}

	dt := float64(stride) / fs

	// Whole sub-frames only: a partial last one can reach into the next
	// onset.
	lnA, lnB, ok := startValues(energy, first, max(1, len(x)/sub), float64(sub)/fs, noise)
	if !ok {
		return math.NaN(), false
	}

	m := likelihood{x: x, stride: stride, dt: dt, noise: noise}

	cur := m.eval(lnA, lnB)
	if !cur.ok {
		return math.NaN(), false
	}

	converged := false

	for range fitMaxIterations {
		dA, dB, ok := cur.step()
		if !ok {
			break
		}

		// The Fisher step is the distance to the maximum of the local
		// quadratic model: a small one is convergence.
		size := math.Max(math.Abs(dA), math.Abs(dB))
		if size < fitTolerance {
			converged = true

			break
		}

		scale := 1.0
		accepted := false

		for range fitMaxHalvings {
			trial := m.eval(lnA+scale*dA, lnB+scale*dB)
			if trial.ok && trial.nll <= cur.nll+1e-12*math.Abs(cur.nll) {
				lnA += scale * dA
				lnB += scale * dB
				cur = trial
				accepted = true

				break
			}

			scale /= 2
		}

		if !accepted {
			// No step improves the likelihood: only at the maximum, to
			// rounding, is that convergence.
			converged = size < fitStallTolerance

			break
		}
	}

	if !converged {
		return math.NaN(), false
	}

	t60 := ln10e6 / math.Exp(lnB)
	if !(t60 >= minFitT60 && t60 <= maxFitT60) {
		return math.NaN(), false
	}

	return t60, true
}

// startValues returns ln A and ln β from a straight line fitted to the
// logarithm of the sub-frame powers energy[first:first+count], minus the
// noise, over the sub-frames at least 6 dB above it (over all if fewer than
// two are).
func startValues(energy []float64, first, count int, step, noise float64) (float64, float64, bool) {
	last := min(first+count, len(energy))

	var ts, ys []float64

	for pass := range 2 {
		ts, ys = ts[:0], ys[:0]

		for k := first; k < last; k++ {
			e := energy[k] - noise
			if pass == 0 && !(energy[k] > 4*noise) {
				continue
			}

			if !(e > 0) {
				continue
			}

			ts = append(ts, (float64(k-first)+0.5)*step)
			ys = append(ys, math.Log(e))
		}

		if len(ts) >= 2 {
			break
		}
	}

	if len(ts) < 2 {
		return 0, 0, false
	}

	slope, intercept := line(ts, ys)

	beta := -slope
	if !(beta > ln10e6/maxFitT60) {
		beta = ln10e6 / 1.0
	}

	return intercept, math.Log(beta), true
}

// line returns the slope and the intercept of the least-squares line.
func line(ts, ys []float64) (float64, float64) {
	var st, sy, stt, sty float64
	for i, t := range ts {
		st += t
		sy += ys[i]
		stt += t * t
		sty += t * ys[i]
	}

	n := float64(len(ts))
	slope := (n*sty - st*sy) / (n*stt - st*st)

	return slope, (sy - slope*st) / n
}

// likelihood evaluates the model of fitLikelihood.
type likelihood struct {
	x      []float64
	stride int
	dt     float64
	noise  float64
}

// point is the model evaluated at one parameter vector: the negative
// log-likelihood, its score and the Fisher information.
type point struct {
	ok            bool
	nll           float64
	sA, sB        float64 // gradient of the log-likelihood
	iAA, iAB, iBB float64 // Fisher information
}

// eval returns the model at (ln A, ln β).
func (m likelihood) eval(lnA, lnB float64) point {
	amp, beta := math.Exp(lnA), math.Exp(lnB)
	if math.IsInf(amp, 0) || amp == 0 || math.IsInf(beta, 0) || beta == 0 {
		return point{}
	}

	p := point{ok: true}
	q := math.Exp(-beta * m.dt)

	var g float64

	for j, i := 0, 0; i < len(m.x); j, i = j+1, i+m.stride {
		t := float64(j) * m.dt
		if j%recomputeEvery == 0 {
			g = amp * math.Exp(-beta*t)
		}

		v := g + m.noise
		if !(v > 0) {
			// The decay has underflowed and there is no noise term.
			return point{}
		}

		y2 := m.x[i] * m.x[i]
		r := y2 / v

		p.nll += 0.5 * (math.Log(v) + r)

		dA := g / v             // (∂v/∂lnA)/v
		dB := -beta * t * g / v // (∂v/∂lnβ)/v
		w := 0.5 * (r - 1)

		p.sA += w * dA
		p.sB += w * dB
		p.iAA += 0.5 * dA * dA
		p.iAB += 0.5 * dA * dB
		p.iBB += 0.5 * dB * dB

		g *= q
	}

	if math.IsNaN(p.nll) || math.IsInf(p.nll, 0) {
		return point{}
	}

	return p
}

// step returns the Fisher-scoring step I⁻¹·s.
func (p point) step() (float64, float64, bool) {
	det := p.iAA*p.iBB - p.iAB*p.iAB
	if !(det > 0) || math.IsInf(det, 0) {
		return 0, 0, false
	}

	dA := (p.iBB*p.sA - p.iAB*p.sB) / det
	dB := (p.iAA*p.sB - p.iAB*p.sA) / det

	if math.IsNaN(dA) || math.IsNaN(dB) {
		return 0, 0, false
	}

	return dA, dB, true
}

// decayCurve returns the backward integral of the squared samples of the
// candidate, d[k] = Σ_{j≥k} x²[j].
func (a *bandAnalysis) decayCurve(c candidate) []float64 {
	x := a.x[c.from:c.to]
	curve := make([]float64, len(x))
	sum := 0.0

	for k := len(x) - 1; k >= 0; k-- {
		sum += x[k] * x[k]
		curve[k] = sum
	}

	return curve
}

// fitCurve returns the T60 of one candidate by measure/ir.FitDecayFunction
// with one slope, fitted from the start of the candidate on.
func (a *bandAnalysis) fitCurve(c candidate) (float64, bool) {
	f, err := mir.FitDecayFunction(a.decayCurve(c), 1/a.fs, 1, mir.WithFitStartTime(0))
	if err != nil || len(f.Terms) != 1 || !f.Terms[0].Resolved || !f.Status.Converged() {
		return math.NaN(), false
	}

	t60 := f.Terms[0].T60
	if !(t60 >= minFitT60 && t60 <= maxFitT60) {
		return math.NaN(), false
	}

	return t60, true
}

// fitTwoSlope returns the T60 of the fast and of the slow term of a
// two-slope fit of one candidate by measure/ir.FitDecayFunction, and whether
// the fit resolved both.
func (a *bandAnalysis) fitTwoSlope(c candidate) (float64, float64, bool) {
	f, err := mir.FitDecayFunction(a.decayCurve(c), 1/a.fs, 2, mir.WithFitStartTime(0))
	if err != nil || len(f.Terms) != 2 || !f.Terms[0].Resolved || !f.Terms[1].Resolved || !f.Status.Converged() {
		return math.NaN(), math.NaN(), false
	}

	return f.Terms[0].T60, f.Terms[1].T60, true
}
