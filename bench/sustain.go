package bench

import (
	"errors"
	"fmt"
	"math"

	algofft "github.com/cwbudde/algo-fft"
)

// Sustain says what a method did to the source and to the reverberation of a
// recording, apart from each other (docs/research.md §5.2). It was made for held tones,
// of which linear prediction removes a part together with the room, and holds for any
// source.
//
// With s the dry signal on the time axis of channel 0 and r_j the part of its
// reverberation there that arrives between two of the times of sustainEdges after the
// direct sound, the estimate is split by least squares into
//
//	ŝ = a·s + Σ_j b_j·r_j + e.
//
// One gain for all of the reverberation would be simpler and misleads: a method that
// keeps what arrives early and removes what arrives late leaves something that is no
// multiple of r, and the least squares put its likeness with s into a. An estimate of
// the untouched source with the first 50 ms of a hall then reads as a source that lost
// 10 dB. In parts it reads right to half a decibel (TestMeasureSustain).
type Sustain struct {
	// Loss is the level of the source in the estimate, 20·lg|a| in dB: 0 for a
	// source that is kept, −6 for one that is halved. A gain on the whole
	// estimate counts as a loss.
	Loss float64
	// Late is the level of the reverberation that arrives sustainLate and more after
	// the direct sound, Σ b_j·r_j over those parts against Σ r_j, in dB. NaN without
	// such reverberation.
	Late float64
	// Rest is the energy of all of the estimate but its part a·s, over that of
	// y − s, in dB: early and late reverberation, noise, and what the method adds. NaN if
	// the recording is the source without noise.
	Rest float64
}

// sustainEdges returns the times in seconds after the direct sound at which Sustain
// divides the reverberation, and sustainLate the one from which on it is late: the delay
// of the prediction of package wpe, by its defaults, as long as nothing else is said
// there.
func sustainEdges() []float64 { return []float64{0.016, 0.032, 0.064, sustainLate, 0.256, 0.512} }

const sustainLate = 0.128

// MeasureSustain returns what each estimate of the dry signal of c, on the time axis of
// channel 0, keeps of the source and of the rest. It fails for an estimate that has another
// length than the recording and for a silent source or estimate.
func MeasureSustain(c *Case, estimates ...[]float64) ([]Sustain, error) {
	length, direct := len(c.Y[0]), c.H.PreDelay[0]

	// The parts of the reverberation, the latest first, and the source last.
	parts, late, err := reverberation(c)
	if err != nil {
		return nil, err
	}

	dry := make([]float64, length)
	copy(dry[direct:], c.S)

	source := energy(dry)
	if source == 0 {
		return nil, errors.New("bench: the source is silent")
	}

	whole := sumOf(parts[:late], length)
	parts = append(parts, dry)
	basis, triangle := orthogonal(parts, 1e-20*source)

	rest := 0.0
	for i, y := range c.Y[0] {
		rest += (y - dry[i]) * (y - dry[i])
	}

	out := make([]Sustain, len(estimates))

	for n, s := range estimates {
		if len(s) != length {
			return nil, fmt.Errorf("bench: estimate %d has %d samples, the recording %d", n, len(s), length)
		}

		gains := make([]float64, len(parts))

		for j := len(parts) - 1; j >= 0; j-- {
			if triangle[j][j] == 0 {
				continue
			}

			gains[j] = innerProduct(s, basis[j])
			for k := j + 1; k < len(parts); k++ {
				gains[j] -= triangle[j][k] * gains[k]
			}

			gains[j] /= triangle[j][j]
		}

		a := gains[len(parts)-1]
		if a == 0 {
			return nil, fmt.Errorf("bench: the source is not in estimate %d", n)
		}

		kept, left := make([]float64, length), 0.0

		for j, part := range parts[:late] {
			for i, v := range part {
				kept[i] += gains[j] * v
			}
		}

		for i, v := range dry {
			left += (s[i] - a*v) * (s[i] - a*v)
		}

		out[n] = Sustain{Loss: 20 * math.Log10(math.Abs(a)), Late: math.NaN(), Rest: math.NaN()}

		if e := energy(whole); e > 1e-20*source {
			out[n].Late = 10 * math.Log10(energy(kept)/e)
		}

		if rest > 1e-20*source {
			out[n].Rest = 10 * math.Log10(left/rest)
		}
	}

	return out, nil
}

// reverberation returns the parts r_j of the reverberation of channel 0, the latest
// first, each of the length of the recording, and the number of them that are late.
// What a response holds before the direct sound belongs to the first part.
func reverberation(c *Case) (parts [][]float64, late int, err error) {
	h, direct := c.H.Channels[0], c.H.PreDelay[0]
	edges := sustainEdges()
	to := len(h)

	for j := len(edges); j >= 0; j-- {
		from := 0
		if j > 0 {
			from = min(direct+int(math.Round(edges[j-1]*float64(c.SampleRate))), to)
		}

		taps := make([]float64, len(h))
		copy(taps[from:to], h[from:to])
		taps[direct] = 0
		part := make([]float64, len(c.S)+len(h)-1)

		if energy(taps) > 0 {
			err = algofft.ConvolveReal64(part, c.S, taps)
			if err != nil {
				return nil, 0, fmt.Errorf("bench: %w", err)
			}
		}

		parts = append(parts, part)
		to = from

		if j > 0 && edges[j-1] >= sustainLate {
			late = len(parts)
		}
	}

	return parts, late, nil
}

// orthogonal returns orthonormal signals q_j that span the given ones, x_k = Σ_j≤k
// t_jk·q_j, by modified Gram-Schmidt. A signal with an energy below least, or that
// those before it make up to a millionth, gets t_kk = 0 and is left out.
func orthogonal(x [][]float64, least float64) (q, t [][]float64) {
	q, t = make([][]float64, len(x)), make([][]float64, len(x))
	for k := range x {
		q[k], t[k] = append([]float64(nil), x[k]...), make([]float64, len(x))
	}

	for k := range x {
		before := energy(x[k])

		for j := range k {
			if t[j][j] == 0 {
				continue
			}

			t[j][k] = innerProduct(q[k], q[j])
			for i, v := range q[j] {
				q[k][i] -= t[j][k] * v
			}
		}

		if e := energy(q[k]); e > least && e > 1e-12*before {
			t[k][k] = math.Sqrt(e)
			for i := range q[k] {
				q[k][i] /= t[k][k]
			}
		}
	}

	return q, t
}

// sumOf returns the sum of the signals, which have the given length.
func sumOf(x [][]float64, length int) []float64 {
	out := make([]float64, length)

	for _, part := range x {
		for i, v := range part {
			out[i] += v
		}
	}

	return out
}

// innerProduct returns the sum of the products of two signals of equal length.
func innerProduct(a, b []float64) float64 {
	sum := 0.0
	for i, v := range a {
		sum += v * b[i]
	}

	return sum
}
