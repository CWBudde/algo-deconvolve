package wpe

import (
	"fmt"

	"github.com/cwbudde/algo-linalg"
)

// past holds the last frames of a short-time Fourier transform, bin by bin, so
// that the frames that a predictor reads lie next to each other in memory. Every
// value is stored twice, span apart, which spares the reader the wrap of a ring.
// Of several channels a frame holds the bins of one after those of the other, and
// bin k of channel c is bin c·bins + k here.
type past struct {
	delay, taps int
	// span is the number of frames that are held, at least delay + taps − 1.
	span int
	// at is the place of the newest frame, from 0 to span − 1. Older frames
	// follow it.
	at     int
	values []complex128
}

// newPast returns a past of zeros: before the recording there is silence.
func newPast(bins, delay, taps int) *past { return newHistory(bins, delay, taps, 0) }

// newHistory is newPast for a past that also holds what since returns for the last
// batch frames.
func newHistory(bins, delay, taps, batch int) *past {
	span := delay + taps - 1 + batch

	return &past{delay: delay, taps: taps, span: span, values: make([]complex128, 2*span*bins)}
}

// before returns X(ℓ−D), X(ℓ−D−1), …, X(ℓ−D−K+1) of a bin, where ℓ is the frame
// that will be pushed next.
func (p *past) before(bin int) []complex128 {
	from := 2*p.span*bin + p.at + p.delay - 1

	return p.values[from : from+p.taps]
}

// since returns X(ℓ), X(ℓ−1), …, X(ℓ−D−K+1) of a bin, where ℓ is the frame that was
// pushed back frames before the newest one.
func (p *past) since(bin, back int) []complex128 {
	from := 2*p.span*bin + p.at + back

	return p.values[from : from+p.delay+p.taps]
}

// push adds the next frame and drops the oldest one.
func (p *past) push(frame []complex128) {
	p.at = (p.at + p.span - 1) % p.span

	for k, v := range frame {
		at := 2*p.span*k + p.at
		p.values[at], p.values[at+p.span] = v, v
	}
}

// normal accumulates, for every bin, the normal equations R·g = r of the
// prediction of X(ℓ) by gᴴu(ℓ), with u(ℓ) the values that past.before returns:
// R = Σ u(ℓ)·u(ℓ)ᴴ and r = Σ u(ℓ)·X(ℓ)*, over the frames that are added.
//
// While every frame counts alike, and with silence before the first one, R_i+1,j+1
// is the sum of R_i,j moved by one frame: it lacks the term of the last
// frame, and the one it gains is zero. So add accumulates the first column only,
// and complete fills in the rest, which costs K values per frame and bin instead
// of K²/2. With a weight per frame the sums do not move, and addWeighted
// accumulates the whole triangle.
//
// Several channels predict each of them from the past of all: u(ℓ) then holds the
// values of one channel after those of the other, and there is one r per channel.
type normal struct {
	// taps is the order of R, over all channels.
	taps int
	// matrix holds the lower triangle of one R per bin, in rows, and right the
	// r of every bin: taps rows with one value per channel.
	matrix, right []complex128
	// re and im hold the u of one frame of a bin while addWeighted works on it, and
	// now its x per channel.
	re, im []float64
	now    []complex128
}

// newNormal returns equations of the order taps, over all channels, for
// predictions of one channel per bin.
func newNormal(bins, taps int) *normal { return newNormals(bins, taps, 1) }

// newNormals is newNormal for predictions of several channels per bin.
func newNormals(bins, taps, channels int) *normal {
	return &normal{
		taps: taps, matrix: make([]complex128, bins*taps*taps), right: make([]complex128, bins*taps*channels),
		re: make([]float64, taps), im: make([]float64, taps), now: make([]complex128, channels),
	}
}

// bins returns the number of bins that the equations are for.
func (n *normal) bins() int { return len(n.matrix) / (n.taps * n.taps) }

// reset sets the equations back to those without a frame.
func (n *normal) reset() {
	clear(n.matrix)
	clear(n.right)
}

// add accounts for one frame, given the frames before it. While frames are
// added, the first row of each matrix holds the conjugate of its first column.
func (n *normal) add(frame []complex128, before *past) {
	taps := n.taps

	for k, x := range frame {
		u := before.before(k)
		first, right := n.matrix[k*taps*taps:k*taps*taps+taps], n.right[k*taps:(k+1)*taps]
		xr, xi, nr, ni := real(x), imag(x), real(u[0]), imag(u[0])

		// Real arithmetic, because a complex128 product also guards against
		// overflow, which costs more than the multiplication.
		for i, v := range u {
			vr, vi := real(v), imag(v)
			right[i] += complex(vr*xr+vi*xi, vi*xr-vr*xi)
			first[i] += complex(vr*nr+vi*ni, vr*ni-vi*nr)
		}
	}
}

// addWeighted accounts for the last frames that were pushed to history, one row of
// weights per frame, the oldest frame first, with one weight per bin. The equations
// are those of the bins from the one called from on. It must not be mixed with add
// and needs no complete.
//
// The matrices of all bins do not fit into the cache of a processor. Several
// frames at a time touch each of them once instead of once per frame.
func (n *normal) addWeighted(history *past, weights [][]float64, from int) {
	channels := len(n.right) / (n.bins() * n.taps)
	bins, taps := len(weights[0]), n.taps/channels

	for k := range n.bins() {
		matrix, right := n.matrix[k*n.taps*n.taps:(k+1)*n.taps*n.taps], n.right[k*n.taps*channels:(k+1)*n.taps*channels]

		for back := range weights {
			weight := weights[len(weights)-1-back][from+k]

			for c := range channels {
				x := history.since(c*bins+from+k, back)
				n.now[c] = x[0]

				for i, v := range x[history.delay:][:taps] {
					n.re[c*taps+i], n.im[c*taps+i] = real(v), imag(v)
				}
			}

			n.update(matrix, right, weight)
		}
	}
}

// update adds weight·u·uᴴ to the lower triangle of matrix and weight·u·x* to right for
// every channel, with u in n.re and n.im and the x in n.now.
func (n *normal) update(matrix, right []complex128, weight float64) {
	channels := len(n.now)

	// Real arithmetic, for the reason given at add.
	for i := range n.re {
		vr, vi := weight*n.re[i], weight*n.im[i]
		row := matrix[i*n.taps : i*n.taps+i+1]
		ur, ui := n.re[:len(row)], n.im[:len(row)]

		for j := range row {
			row[j] += complex(vr*ur[j]+vi*ui[j], vi*ur[j]-vr*ui[j])
		}

		for c, x := range n.now {
			right[i*channels+c] += complex(vr*real(x)+vi*imag(x), vi*real(x)-vr*imag(x))
		}
	}
}

// complete fills in the lower triangles after the last frame. before holds the
// frames before that one: those that its values u were read from.
func (n *normal) complete(before *past) {
	taps := n.taps

	for k := range len(n.right) / taps {
		matrix, u := n.matrix[k*taps*taps:(k+1)*taps*taps], before.before(k)

		for i := 1; i < taps; i++ {
			matrix[i*taps] = complex(real(matrix[i]), -imag(matrix[i]))
		}

		for i := 1; i < taps; i++ {
			vr, vi := real(u[i-1]), imag(u[i-1])

			for j := 1; j <= i; j++ {
				wr, wi := real(u[j-1]), imag(u[j-1])
				matrix[i*taps+j] = matrix[(i-1)*taps+j-1] - complex(vr*wr+vi*wi, vi*wr-vr*wi)
			}
		}
	}
}

// solve returns the coefficients g of every bin, one bin after the other in the
// layout of right, and uses up the equations. The diagonal of each R is loaded by the share loading
// of its mean, which is the power of the bin summed over the frames, each with its weight. A bin
// without power, or with so little that the arithmetic loses its digits, gets the
// coefficients 0.
func (n *normal) solve(loading float64) ([]complex128, error) {
	taps, bins := n.taps, n.bins()
	size := len(n.right) / bins

	for k := range bins {
		matrix, right := n.matrix[k*taps*taps:(k+1)*taps*taps], n.right[k*size:(k+1)*size]
		trace := 0.0

		for i := range taps {
			trace += real(matrix[i*taps+i])
		}

		if trace < minTrace {
			clear(right)

			continue
		}

		err := linalg.AddDiagonalComplex(matrix, taps, loading*trace/float64(taps))
		if err == nil {
			err = linalg.CholeskyComplex(matrix, taps)
		}

		if err == nil {
			err = linalg.CholeskySolveComplex(matrix, taps, right, size/taps)
		}

		if err != nil {
			return nil, fmt.Errorf("bin %d: %w", k, err)
		}
	}

	return n.right, nil
}

// predict writes the power of the prediction gᴴu of the next frame to power, one
// value per bin.
func predict(power []float64, coefficients []complex128, before *past) {
	for k := range power {
		re, im := inner(coefficients[k*before.taps:(k+1)*before.taps], before.before(k))
		power[k] = re*re + im*im
	}
}

// inner returns the real and the imaginary part of gᴴu.
func inner(g, u []complex128) (re, im float64) {
	u = u[:len(g)]

	for i, v := range g {
		gr, gi, ur, ui := real(v), imag(v), real(u[i]), imag(u[i])
		re += gr*ur + gi*ui
		im += gr*ui - gi*ur
	}

	return re, im
}
