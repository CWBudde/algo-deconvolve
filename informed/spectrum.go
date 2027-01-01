package informed

import (
	"math"

	algofft "github.com/cwbudde/algo-fft"
)

// transform is a real FFT with a buffer for its input.
type transform struct {
	*algofft.PlanReal[float64, complex128]

	buf []float64
}

// newTransform returns a transform of at least n points, of a length that algo-fft is
// fast at.
func newTransform(n int) (*transform, error) {
	n = fastLength(n)

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return nil, err
	}

	return &transform{PlanReal: plan, buf: make([]float64, n)}, nil
}

// fastLength returns the smallest m·2^k that is not below n, with m one of 1, 3, 5, 9 and 15
// and k at least 4.
func fastLength(n int) int {
	best := math.MaxInt

	for _, m := range []int{1, 3, 5, 9, 15} {
		size := m << 4
		for size < n {
			size *= 2
		}

		best = min(best, size)
	}

	return best
}

// spectrum writes the spectrum of x, continued by zeros and delayed by at samples, to dst.
func (t *transform) spectrum(dst []complex128, x []float64, at int) error {
	clear(t.buf)
	copy(t.buf[at:], x)

	return t.Forward(dst, t.buf)
}

// signal returns the signal of the spectrum x. It is valid until the next call and x is not
// kept.
func (t *transform) signal(x []complex128) ([]float64, error) {
	err := t.Inverse(t.buf, x)

	return t.buf, err
}

// bins returns a new spectrum.
func (t *transform) bins() []complex128 { return make([]complex128, t.SpectrumLen()) }

// power returns |x|².
func power(x complex128) float64 { return real(x)*real(x) + imag(x)*imag(x) }

// times returns x·g for a real g.
func times(x complex128, g float64) complex128 { return complex(real(x)*g, imag(x)*g) }

// timesConj returns x·conj(y).
func timesConj(x, y complex128) complex128 {
	return complex(real(x)*real(y)+imag(x)*imag(y), imag(x)*real(y)-real(x)*imag(y))
}

// curve is a function of the frequency, given on equally spaced points from 0 Hz to half the
// sample rate and linear between them.
type curve []float64

// over calls visit with the value of the curve at each of n bins from 0 Hz to half the sample
// rate.
func (c curve) over(n int, visit func(k int, v float64)) {
	step := float64(len(c)-1) / float64(n-1)

	for k := range n {
		at := float64(k) * step
		i := min(int(at), len(c)-2)
		visit(k, c[i]+(at-float64(i))*(c[i+1]-c[i]))
	}
}
