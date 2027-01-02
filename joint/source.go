package joint

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-dsp/dsp/separate"
	"github.com/cwbudde/algo-vecmath"
)

// matrix returns rows of cols zeros.
func matrix(rows, cols int) [][]float64 {
	values := make([]float64, rows*cols)
	m := make([][]float64, rows)

	for i := range m {
		m[i] = values[i*cols : (i+1)*cols]
	}

	return m
}

// roomFilter is the power filter of a room, per bin of a transform: the power of the recording in
// frame l is
//
//	V(l) = now·X(l) + T(l),  T(l) = decay·T(l−1) + next·X(l−1),
//
// with the power X of the direct sound. So the values of the filter are now at lag 0, which
// holds the direct path as 1, and next·decay^(m−1) at lag m.
type roomFilter struct {
	now, next, decay []float64
}

// newRoomFilter returns the filter of a reverberation that decays exponentially from the direct
// path on with the T60 of r and holds energies[b] times the energy of the direct path in
// the third octave b, for frames of nfft samples with a hop of hop. of gives the third octave
// of each bin.
//
// A frame reads the decay through its window; with the power of the source linear between two
// frames the share of the first lags is that of package dereverb ("Late-reverberation spectrum").
func newRoomFilter(r dereverb.Room, energies []float64, of []int, nfft, hop int) *roomFilter {
	f := &roomFilter{now: make([]float64, len(of)), next: make([]float64, len(of)), decay: make([]float64, len(of))}

	for k, b := range of {
		t60 := decayTime(r, math.Max(float64(k)*float64(r.SampleRate)/float64(nfft), 1))
		x := ln10e6 / t60 * float64(hop) / float64(r.SampleRate)
		a := math.Exp(-x)

		// 1 − a·(1 + x) loses its digits for a small x.
		c1 := x/2 - x*x/3
		if x > 1e-4 {
			c1 = (1 - a*(1+x)) / x
		}

		c0 := -math.Expm1(-x) - c1

		f.now[k] = 1 + energies[b]*c0
		f.next[k] = energies[b] * (c1 + c0*a)
		f.decay[k] = a
	}

	return f
}

// forward writes the filtered x to v. carried is T of the first frame, what earlier frames leave in
// it.
func (f *roomFilter) forward(v, x [][]float64, carried []float64) {
	tail := make([]float64, len(carried))
	copy(tail, carried)

	for l := range v {
		vecmath.MulAddBlock(v[l], f.now, x[l], tail)
		f.advance(tail, x[l])
	}
}

// advance turns T of the frame that holds x into that of the next one.
func (f *roomFilter) advance(tail, x []float64) {
	for k, a := range f.decay {
		tail[k] = a*tail[k] + f.next[k]*x[k]
	}
}

// adjoint writes the filter, turned round in time, applied to q to g: g(l) = Σ_m h(m)·q(l+m).
func (f *roomFilter) adjoint(g, q [][]float64) {
	tail := make([]float64, len(f.now))

	for l := len(q) - 1; l >= 0; l-- {
		for k, now := range f.now {
			g[l][k] = now*q[l][k] + f.next[k]*tail[k]
			tail[k] = q[l][k] + f.decay[k]*tail[k]
		}
	}
}

// fit holds the fit of a block of frames: p is the power of the recording, x that of the direct
// sound, v the filtered x. floor keeps quotients finite.
type fit struct {
	room    *roomFilter
	carried []float64
	p, x, v [][]float64
	// ratio is p over v, gradient the adjoint of the filter applied to it and weight the same
	// applied to ones: the quotient of the last two is the multiplicative update of x.
	ratio, gradient, weight [][]float64
	floor                   float64
}

// silence is the mean power of a block below which it counts as silent, for a recording with a peak
// between 0.5 and 1: the shares of it that are added to keep quotients finite would vanish soon after.
const silence = 1e-200

// newFit returns a fit that starts at x = p. It returns nil for silence.
func newFit(p [][]float64, room *roomFilter, carried []float64) *fit {
	frames, bins := len(p), len(p[0])

	mean := 0.0
	for _, row := range p {
		mean += vecmath.Sum(row) / float64(frames*bins)
	}

	if !(mean > silence) {
		return nil
	}

	f := &fit{
		room: room, carried: carried, p: p, x: matrix(frames, bins), v: matrix(frames, bins),
		ratio: matrix(frames, bins), gradient: matrix(frames, bins), weight: matrix(frames, bins),
		floor: 1e-10 * mean,
	}

	for l, row := range p {
		for k, v := range row {
			f.x[l][k] = v + 1e-9*mean
			f.ratio[l][k] = 1
		}
	}

	room.adjoint(f.weight, f.ratio)

	return f
}

// predict brings v and gradient up to date with x.
func (f *fit) predict() {
	f.room.forward(f.v, f.x, f.carried)

	for l, row := range f.p {
		for k, v := range row {
			f.ratio[l][k] = v / (f.v[l][k] + f.floor)
		}
	}

	f.room.adjoint(f.gradient, f.ratio)
}

// cost returns the generalised Kullback-Leibler divergence of p from v.
func (f *fit) cost() float64 {
	f.room.forward(f.v, f.x, f.carried)

	sum := 0.0

	for l, row := range f.p {
		for k, p := range row {
			v := f.v[l][k] + f.floor
			if p > 0 {
				sum += p * math.Log(p/v)
			}

			sum += v - p
		}
	}

	return sum
}

// free updates x with every bin and frame on its own (Mohammadiha and Doclo 2016, equation 11,
// without a sparsity term).
func (f *fit) free(iterations int) {
	for range iterations {
		f.predict()

		for l := range f.x {
			for k := range f.x[l] {
				f.x[l][k] *= f.gradient[l][k] / f.weight[l][k]
			}
		}
	}
}

// model is an NMF of the power of the source: x ≈ activations·spectra, both by rows, with the spectra
// of unit sum.
type model struct {
	// spectra is [component][bin], activations [frame][component].
	spectra, activations [][]float64
	// num and den hold the sums of an update of the spectra.
	num, den [][]float64
}

// newModel fits a model to x.
func newModel(x [][]float64, components, iterations int, seed uint64) (*model, error) {
	nmf, err := separate.NewNMF(components, separate.WithBeta(separate.BetaKL), separate.WithMaxIterations(iterations),
		separate.WithTolerance(0), separate.WithSeed(seed))
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	w, h, _, err := nmf.Fit(x)
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	m := &model{spectra: w, activations: matrix(len(x), components), num: matrix(components, len(x[0])), den: matrix(components, len(x[0]))}

	for c, row := range h {
		for l, v := range row {
			m.activations[l][c] = v
		}
	}

	return m, nil
}

// into writes the power that the model gives the source to x, at least floor.
func (m *model) into(x [][]float64, floor float64) {
	for l, row := range x {
		for k := range row {
			row[k] = floor
		}

		for c, a := range m.activations[l] {
			vecmath.AddScaledBlockInPlace(row, m.spectra[c], a)
		}
	}
}

// update multiplies the activations and the spectra by the quotients of the gradients of the cost:
// gradient over weight, as in equations 15 and 16 (integrated) and 32 and 33 (weighted) of
// Mohammadiha and Doclo 2016. Both are updated from the same gradients.
func (m *model) update(gradient, weight [][]float64) {
	for c := range m.num {
		clear(m.num[c])
		clear(m.den[c])
	}

	for l, row := range m.activations {
		for c, a := range row {
			w := m.spectra[c]
			num, den := vecmath.DotProduct(w, gradient[l]), vecmath.DotProduct(w, weight[l])

			vecmath.AddScaledBlockInPlace(m.num[c], gradient[l], a)
			vecmath.AddScaledBlockInPlace(m.den[c], weight[l], a)

			if den > 0 {
				row[c] = a * num / den
			}
		}
	}

	for c, w := range m.spectra {
		sum := 0.0

		for k := range w {
			if m.den[c][k] > 0 {
				w[k] *= m.num[c][k] / m.den[c][k]
			}

			sum += w[k]
		}

		if !(sum > 0) {
			continue
		}

		vecmath.ScaleBlockInPlace(w, 1/sum)

		for l := range m.activations {
			m.activations[l][c] *= sum
		}
	}
}

// integrated fits x = activations·spectra inside the filter of the room: the cost is that of the recording
// alone (equation 13 without its sparsity term).
func (f *fit) integrated(m *model, iterations int) {
	m.into(f.x, f.floor)

	for range iterations {
		f.predict()
		m.update(f.gradient, f.weight)
		m.into(f.x, f.floor)
	}
}

// weighted fits x to the recording and to the model at once: the sum of both costs, with the
// share weight for that of the model (equation 20 without its sparsity terms). The update of x is equation 22.
func (f *fit) weighted(m *model, weight float64, iterations int) {
	frames, bins := len(f.x), len(f.x[0])
	source, ratio, ones := matrix(frames, bins), matrix(frames, bins), matrix(frames, bins)

	for _, row := range ones {
		for k := range row {
			row[k] = 1
		}
	}

	m.into(source, f.floor)

	odds := weight / (1 - weight)

	for range iterations {
		f.predict()

		for l, row := range f.x {
			for k, x := range row {
				c := x * f.gradient[l][k] / odds
				if !(c > 0) {
					row[k] = 0

					continue
				}

				row[k] = c / lambertExp(math.Log(c/source[l][k])+f.weight[l][k]/odds)
			}
		}

		for l, row := range f.x {
			for k, x := range row {
				ratio[l][k] = x / source[l][k]
			}
		}

		m.update(ratio, ones)
		m.into(source, f.floor)
	}
}

// lambertExp returns the z > 0 with z + ln z = q, which is the Lambert W function of e^q. It does not overflow
// for a large q.
func lambertExp(q float64) float64 {
	if q < -30 {
		return math.Exp(q)
	}

	// Below the solution Newton's method rises to it on the concave side.
	z := math.Exp(math.Min(q, 0)) / 2
	if q > 1 {
		z = q - math.Log(q)
	}

	for range 20 {
		step := (z + math.Log(z) - q) * z / (1 + z)
		z -= step

		if math.Abs(step) <= 1e-14*z {
			break
		}
	}

	return z
}
