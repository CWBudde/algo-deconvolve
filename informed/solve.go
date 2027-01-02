package informed

import (
	"math"

	"github.com/cwbudde/algo-linalg/optimize"
)

// The constants of the robust solver. The development set of bench chose them
// (docs/decisions.md item 4.5).
const (
	// passes is the number of times that the levels are read and the response is moved.
	passes = 5
	// cooling is the largest factor from pass to pass on the share of the prediction that is
	// expected in the residual.
	cooling = 0.03
	// iterations is the largest number of steps of L-BFGS in a pass, and tolerance ends it
	// earlier, over the largest entry of its first gradient. memory is the number of pairs that
	// it keeps.
	iterations, tolerance, memory = 60, 1e-3, 8
	// minNoise is the least noise that is assumed at a frequency, over the mean power of the
	// recording: −120 dB, so that a recording without noise is a case like any other.
	minNoise = 1e-12
)

// startShares are the constants of the Wiener filters that the robust solver starts from, one of
// them per frequency.
func startShares() []float64 { return []float64{1, 1e-1, 1e-2, 1e-3, 1e-4, 1e-5, 1e-6} }

// problem is the search for the response h of length samples with
//
//	y[n] = Σ h[i]·s[n−lag−i] + v[n]
//
// for a channel y of the recording.
type problem struct {
	length, samples, sampleRate int
	// lead is the sample of h at which the direct path is expected.
	lead int

	// long holds the whole recording with room for the response, and dry is the spectrum of
	// s[n−lag] there, from length−1 samples before the recording on. What the dry signal
	// holds outside of that range cannot be heard in the recording.
	long *transform
	dry  []complex128
	// heard is dry without what sounds before the recording starts, of which the recording holds
	// the reverberation alone. It is the same slice if there is no such part.
	heard []complex128
	work  []complex128
	// energy is that of the dry signal in the range of dry.
	energy float64
	// short has room for twice the response.
	short     *transform
	shortWork []complex128
	frames    *frames
}

func newProblem(dry []float64, lag, lead, length, samples, sampleRate int) (*problem, error) {
	p := &problem{length: length, samples: samples, sampleRate: sampleRate, lead: lead}

	// Sample i of dry is heard first at sample lag+i of the recording.
	from, to := max(0, -lag-(length-1)), min(len(dry), samples-lag)
	if to <= from {
		return nil, ErrNoResponse
	}

	p.energy = energy(dry[from:to])
	if p.energy == 0 {
		return nil, ErrNoResponse
	}

	var err error

	p.frames, err = newFrames(sampleRate)
	if err != nil {
		return nil, err
	}

	p.short, err = newTransform(2 * length)
	if err != nil {
		return nil, err
	}

	// A lag of the autocorrelation needs as much room again.
	p.long, err = newTransform(samples + 2*length - 2)
	if err != nil {
		return nil, err
	}

	p.dry, p.work, p.shortWork = p.long.bins(), p.long.bins(), p.short.bins()
	p.heard = p.dry

	err = p.long.spectrum(p.dry, dry[from:to], lag+from+length-1)
	if err != nil {
		return nil, err
	}

	if start := -lag - lead; start > from && start < to && energy(dry[start:to]) > 0 {
		p.heard = p.long.bins()
		err = p.long.spectrum(p.heard, dry[start:to], lag+start+length-1)
	}

	return p, err
}

// filtered returns the part of the signal of p.work that lies in the recording, filtered by
// gain if that is not nil. It is valid until the next use of p.long.
func (p *problem) filtered(gain curve) ([]float64, error) {
	if gain != nil {
		gain.over(len(p.work), func(k int, g float64) { p.work[k] = times(p.work[k], g) })
	}

	x, err := p.long.signal(p.work)
	if err != nil {
		return nil, err
	}

	return x[p.length-1:][:p.samples], nil
}

// play returns the dry signal through h as the recording would hold it, filtered by gain.
func (p *problem) play(h []float64, gain curve) ([]float64, error) {
	err := p.long.spectrum(p.work, h, 0)
	if err != nil {
		return nil, err
	}

	for k, s := range p.dry {
		p.work[k] *= s
	}

	x, err := p.filtered(gain)

	return append([]float64(nil), x...), err
}

// residual returns y minus the dry signal through h, and the latter, both filtered by gain.
func (p *problem) residual(y, h []float64, gain curve) (rest, played []float64, err error) {
	played, err = p.play(h, gain)
	if err != nil {
		return nil, nil, err
	}

	err = p.long.spectrum(p.work, y, p.length-1)
	if err != nil {
		return nil, nil, err
	}

	x, err := p.filtered(gain)
	if err != nil {
		return nil, nil, err
	}

	rest = append(rest, x...)
	for i, v := range played {
		rest[i] -= v
	}

	return rest, played, nil
}

// fit is what a solver returns.
type fit struct {
	// h is the response, not normalised.
	h []float64
	// known is the share of the response that the data determine over the frequency, from 0 to
	// 1. The rest was pulled to 0.
	known curve
}

// wiener returns the response by plain Wiener deconvolution, Y·S*/(|S|² + λ), with λ over the mean
// of |S|² given over the frequency.
func (p *problem) wiener(y []float64, share curve) (fit, error) {
	mean := 0.0
	for _, s := range p.heard {
		mean += power(s) / float64(len(p.heard))
	}

	err := p.long.spectrum(p.work, y, p.length-1)
	if err != nil {
		return fit{}, err
	}

	share.over(len(p.work), func(k int, v float64) {
		s := p.heard[k]
		p.work[k] = times(timesConj(p.work[k], s), 1/(power(s)+v*mean))
	})

	x, err := p.long.signal(p.work)
	if err != nil {
		return fit{}, err
	}

	f := fit{h: append([]float64(nil), x[:p.length]...)}

	share.over(len(p.work), func(k int, v float64) {
		s := power(p.heard[k])
		p.work[k] = complex(s/(s+v*mean), 0)
	})

	x, err = p.long.signal(p.work)
	if err != nil {
		return fit{}, err
	}

	f.known, err = p.lags(x, p.triangle)

	return f, err
}

// triangle is the window that makes of the lags of a signal its spectrum as the length of the
// response resolves it. That is a mean over the spectrum, and so never negative but for rounding.
func (p *problem) triangle(t int) float64 { return 1 - float64(t)/float64(p.length) }

// lags returns the spectrum at the bins of p.short of the even signal that is x[t]·window(t)
// for t below the length of the response, and zero from there on.
func (p *problem) lags(x []float64, window func(t int) float64) ([]float64, error) {
	buf := p.short.buf
	clear(buf)

	buf[0] = x[0] * window(0)
	for t := 1; t < p.length; t++ {
		buf[t] = x[t] * window(t)
		buf[len(buf)-t] = buf[t]
	}

	err := p.short.Forward(p.shortWork, buf)
	if err != nil {
		return nil, err
	}

	out := make([]float64, len(p.shortWork))
	for k, v := range p.shortWork {
		out[k] = real(v)
	}

	return out, nil
}

// start returns the constant per frequency of the Wiener deconvolution that the robust solver starts
// from. It is chosen among shares by the residual that it leaves where the dry signal is loud. A
// large constant leaves much of the recording there. A small one puts other sounds into the
// response, through which they are then heard whenever the dry signal is.
func (p *problem) start(y []float64, shares []float64) (curve, error) {
	direct := make([]float64, p.length)
	direct[min(p.lead, p.length-1)] = 1

	dry, err := p.play(direct, nil)
	if err != nil {
		return nil, err
	}

	least, share := make(curve, len(p.frames.bins)), make(curve, len(p.frames.bins))
	for k := range least {
		least[k] = math.Inf(1)
	}

	for _, s := range shares {
		f, err := p.wiener(y, curve{s, s})
		if err != nil {
			return nil, err
		}

		rest, _, err := p.residual(y, f.h, nil)
		if err != nil {
			return nil, err
		}

		_, loud, err := p.frames.readLevels(rest, dry)
		if err != nil {
			return nil, err
		}

		for k, v := range loud {
			if v < least[k] {
				least[k], share[k] = v, math.Log(s)
			}
		}
	}

	share = share.smooth()
	for k, v := range share {
		share[k] = math.Exp(v)
	}

	return share, nil
}

// robust minimises the Huber loss of the frames of the residual, over the level that is expected at
// a frequency, plus a small share of the energy of h. limit is the threshold of the loss over the
// expected level, and share holds the constants of start, nil to work them out.
//
// Every pass reads the levels anew and then replaces h by the minimum of a quadratic function that
// touches the loss at h and lies above it everywhere: the least squares for the recording without
// what the limit cuts off.
func (p *problem) robust(y []float64, share curve, limit float64) (fit, error) {
	if share == nil {
		var err error

		share, err = p.start(y, startShares())
		if err != nil {
			return fit{}, err
		}
	}

	first, err := p.wiener(y, share)
	if err != nil {
		return fit{}, err
	}

	h := first.h

	var (
		q     *quadratic
		last  levels // without the gain
		gain  = make(curve, len(p.frames.bins))
		least = minNoise * energy(y) / float64(len(y))
		// The energy that the response has by the levels of the two signals is energy(y)/p.energy.
		// Least squares for a noise and a response as expected would take one over its power per
		// sample as the ridge, which is p.length times as much. That holds the response down in the
		// first passes, in which other sounds still count, and the falling limit then keeps it there.
		// This one only keeps the equations regular. What bounds the noise in the response at
		// frequencies at which the dry signal is weak is the number of iterations.
		ridge = p.energy / energy(y)
	)

	for k := range gain {
		gain[k] = 1
	}

	for pass := range passes {
		rest, played, err := p.residual(y, h, gain)
		if err != nil {
			return fit{}, err
		}

		l, _, err := p.frames.readLevels(rest, played)
		if err != nil {
			return fit{}, err
		}

		for k, g := range gain {
			l.noise[k] += least * g * g

			// The levels only fall. Where the dry signal is weak, an error of h would otherwise raise
			// the limit, and a higher limit the error.
			if pass > 0 {
				l.noise[k] = math.Min(l.noise[k], last.noise[k]*g*g)
				l.share[k] = math.Min(l.share[k], cooling*last.share[k])
			}
		}

		rest, variance, err := p.frames.clip(rest, played, l, limit)
		if err != nil {
			return fit{}, err
		}

		next, back := make(curve, len(gain)), make(curve, len(gain))
		last = levels{noise: make(curve, len(gain)), share: l.share}

		for k, g := range gain {
			last.noise[k] = l.noise[k] / (g * g)
			next[k] = g / math.Sqrt(math.Max(variance[k], least*g*g))
			back[k] = next[k] * next[k] / g
		}

		gain = next

		q, err = p.quadratic(gain, ridge)
		if err != nil {
			return fit{}, err
		}

		err = p.step(rest, h, back, q)
		if err != nil {
			return fit{}, err
		}
	}

	return fit{h: h, known: q.known()}, nil
}

// step moves h to the least squares for the residual rest, which back brings to the weights of q.
func (p *problem) step(rest, h []float64, back curve, q *quadratic) error {
	err := p.long.spectrum(p.work, rest, p.length-1)
	if err != nil {
		return err
	}

	back.over(len(p.work), func(k int, g float64) { p.work[k] = times(timesConj(p.work[k], p.dry[k]), g) })

	x, err := p.long.signal(p.work)
	if err != nil {
		return err
	}

	b := append([]float64(nil), x[:p.length]...)
	for i, v := range h {
		b[i] -= q.ridge * v
	}

	d, err := q.minimum(b)
	if err != nil {
		return err
	}

	for i, v := range d {
		h[i] += v
	}

	return nil
}

// quadratic is the function ½·dᵀ(T + ridge)d − bᵀd of a response d, where T holds the
// autocorrelation of the filtered dry signal. Its cost does not depend on the length of the
// recording.
type quadratic struct {
	p     *problem
	ridge float64
	// system is the spectrum of T + ridge, and half that of the inverse square root of a
	// circulant matrix near it, which makes the search well conditioned.
	system, half []float64
}

func (p *problem) quadratic(gain curve, ridge float64) (*quadratic, error) {
	gain.over(len(p.work), func(k int, g float64) { p.work[k] = complex(g*g*power(p.dry[k]), 0) })

	x, err := p.long.signal(p.work)
	if err != nil {
		return nil, err
	}

	q := &quadratic{p: p, ridge: ridge}

	q.system, err = p.lags(x, func(int) float64 { return 1 })
	if err != nil {
		return nil, err
	}

	// The optimal circulant of T. Chan (1988), on twice the length.
	q.half, err = p.lags(x, p.triangle)
	if err != nil {
		return nil, err
	}

	for k := range q.system {
		q.system[k] += ridge
		q.half[k] = 1 / math.Sqrt(math.Max(q.half[k], 0)+ridge)
	}

	return q, nil
}

// known returns the share of the response that the data determine over the frequency, as the
// preconditioner sees the dry signal. Right outside of an edge at which the dry signal ends abruptly
// it is too high, because the lags of the response do not resolve the edge better.
func (q *quadratic) known() curve {
	out := make(curve, len(q.half))
	for k, v := range q.half {
		out[k] = math.Max(0, 1-q.ridge*v*v)
	}

	return out
}

// apply writes x, filtered by the real spectrum gain and cut to the length of the response,
// to dst, which can be x.
func (q *quadratic) apply(dst, x, gain []float64) error {
	err := q.p.short.spectrum(q.p.shortWork, x, 0)
	if err != nil {
		return err
	}

	for k, g := range gain {
		q.p.shortWork[k] = times(q.p.shortWork[k], g)
	}

	out, err := q.p.short.signal(q.p.shortWork)
	copy(dst, out[:len(dst)])

	return err
}

// minimum returns the d at which the function is least, as far as L-BFGS gets.
func (q *quadratic) minimum(b []float64) ([]float64, error) {
	n := len(b)
	u, d, t := make([]float64, n), make([]float64, n), make([]float64, n)

	err := q.apply(t, b, q.half)
	if err != nil {
		return nil, err
	}

	largest := 0.0
	for _, v := range t {
		largest = math.Max(largest, math.Abs(v))
	}

	if largest == 0 {
		return d, nil
	}

	var failed error

	objective := func(u, grad []float64) float64 {
		err := q.apply(d, u, q.half)
		if err == nil {
			err = q.apply(t, d, q.system)
		}

		value := 0.0

		for i, v := range d {
			value += v * (t[i]/2 - b[i])
			t[i] -= b[i]
		}

		if err == nil {
			err = q.apply(grad, t, q.half)
		}

		if err != nil {
			failed = err
		}

		return value
	}

	_, err = optimize.LBFGS(objective, u, optimize.LBFGSOptions{
		MaxIterations: iterations, GradientTolerance: tolerance * largest, Memory: memory,
	})
	if err == nil {
		err = failed
	}

	if err != nil {
		return nil, err
	}

	return d, q.apply(d, u, q.half)
}

// energy returns the sum of squares of x.
func energy(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}

	return sum
}
