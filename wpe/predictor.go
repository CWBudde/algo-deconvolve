package wpe

import (
	"fmt"

	"github.com/cwbudde/algo-linalg"
)

// past holds the last frames of a short-time Fourier transform, bin by bin, so
// that the frames that a predictor reads lie next to each other in memory. Every
// value is stored twice, span apart, which spares the reader the wrap of a ring.
type past struct {
	delay, taps int
	// span is the number of frames that are held, delay + taps − 1.
	span int
	// at is the place of the newest frame, from 0 to span − 1. Older frames
	// follow it.
	at     int
	values []complex128
}

// newPast returns a past of zeros: before the recording there is silence.
func newPast(bins, delay, taps int) *past {
	span := delay + taps - 1

	return &past{delay: delay, taps: taps, span: span, values: make([]complex128, 2*span*bins)}
}

// before returns X(ℓ−D), X(ℓ−D−1), …, X(ℓ−D−K+1) of a bin, where ℓ is the frame
// that will be pushed next.
func (p *past) before(bin int) []complex128 {
	from := 2*p.span*bin + p.at + p.delay - 1

	return p.values[from : from+p.taps]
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
// Every frame counts alike, and before the first one there is silence. R_i+1,j+1
// is then the sum of R_i,j moved by one frame: it lacks the term of the last
// frame, and the one it gains is zero. So add accumulates the first column only,
// and complete fills in the rest, which costs K values per frame and bin instead
// of K²/2. With a weight per frame the sums do not move, and add has to
// accumulate the whole triangle.
type normal struct {
	taps int
	// matrix holds the lower triangle of one R per bin, in rows, and right one
	// r per bin.
	matrix, right []complex128
}

func newNormal(bins, taps int) *normal {
	return &normal{taps: taps, matrix: make([]complex128, bins*taps*taps), right: make([]complex128, bins*taps)}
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

// solve returns the coefficients g of every bin, one bin after the other, and
// uses up the equations. The diagonal of each R is loaded by the share loading
// of its mean, which is the power of the bin summed over the frames. A bin
// without power, or with so little that the arithmetic loses its digits, gets the
// coefficients 0.
func (n *normal) solve(loading float64) ([]complex128, error) {
	taps := n.taps

	for k := range len(n.right) / taps {
		matrix, right := n.matrix[k*taps*taps:(k+1)*taps*taps], n.right[k*taps:(k+1)*taps]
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
			err = linalg.CholeskySolveComplex(matrix, taps, right, 1)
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
		re, im := 0.0, 0.0
		g := coefficients[k*before.taps : (k+1)*before.taps]

		for i, u := range before.before(k) {
			gr, gi := real(g[i]), imag(g[i])
			re += gr*real(u) + gi*imag(u)
			im += gr*imag(u) - gi*real(u)
		}

		power[k] = re*re + im*im
	}
}
