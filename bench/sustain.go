package bench

import (
	"errors"
	"fmt"
	"math"

	algofft "github.com/cwbudde/algo-fft"
	"github.com/cwbudde/algo-linalg"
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
// channel 0, keeps of the source and of the rest. An estimate that holds nothing of the
// source has a Loss of −Inf. It fails for a case without a source, a recording and
// a response that belong together, for an estimate that has another length than the recording or
// is silent, and for a source that cannot be told from its reverberation.
func MeasureSustain(c *Case, estimates ...[]float64) ([]Sustain, error) {
	err := checkSustain(c)
	if err != nil {
		return nil, err
	}

	length, direct := len(c.Y[0]), c.H.PreDelay[0]

	dry := make([]float64, length)
	copy(dry[direct:], c.S)

	source := energy(dry)
	if source == 0 {
		return nil, errors.New("bench: the source is silent")
	}

	// The source first, then the parts of the reverberation, the latest first.
	parts, late, err := reverberation(c, 1e-20*source)
	if err != nil {
		return nil, err
	}

	columns := append([][]float64{dry}, parts...)

	fit, err := leastSquares(columns)
	if err != nil {
		return nil, fmt.Errorf("bench: tell the source from its reverberation: %w", err)
	}

	rest := 0.0
	for i, y := range c.Y[0] {
		rest += (y - dry[i]) * (y - dry[i])
	}

	whole := energy(sumOf(parts[:late], nil, length))
	out, gains := make([]Sustain, len(estimates)), make([]float64, len(columns))

	for n, s := range estimates {
		switch {
		case len(s) != length:
			return nil, fmt.Errorf("bench: estimate %d has %d samples, the recording %d", n, len(s), length)
		case energy(s) == 0:
			return nil, fmt.Errorf("bench: estimate %d is silent", n)
		}

		err = fit.Solve(gains, s)
		if err != nil {
			return nil, fmt.Errorf("bench: estimate %d: %w", n, err)
		}

		a, left := gains[0], 0.0
		for i, v := range dry {
			left += (s[i] - a*v) * (s[i] - a*v)
		}

		out[n] = Sustain{Loss: 20 * math.Log10(math.Abs(a)), Late: math.NaN(), Rest: math.NaN()}

		if late > 0 {
			out[n].Late = 10 * math.Log10(energy(sumOf(parts[:late], gains[1:], length))/whole)
		}

		if rest > 1e-20*source {
			out[n].Rest = 10 * math.Log10(left/rest)
		}
	}

	return out, nil
}

// checkSustain validates what MeasureSustain reads of a case.
func checkSustain(c *Case) error {
	switch {
	case c == nil:
		return errors.New("bench: the case is nil")
	case len(c.S) == 0:
		return errors.New("bench: the case has no source")
	case len(c.Y) == 0 || len(c.Y[0]) == 0:
		return errors.New("bench: the case has no observation")
	case c.SampleRate <= 0:
		return fmt.Errorf("bench: sample rate %d must be positive", c.SampleRate)
	case c.H == nil || len(c.H.Channels) == 0 || len(c.H.PreDelay) == 0:
		return errors.New("bench: the case has no impulse response")
	}

	taps, direct := len(c.H.Channels[0]), c.H.PreDelay[0]

	switch {
	case direct < 0 || direct >= taps:
		return fmt.Errorf("bench: a pre-delay of %d in a response of %d samples", direct, taps)
	case len(c.Y[0]) != len(c.S)+taps-1:
		return fmt.Errorf("bench: a recording of %d samples, want the %d of the source and the response", len(c.Y[0]), len(c.S)+taps-1)
	}

	return nil
}

// leastSquares returns the factorised system whose columns are the given signals.
func leastSquares(columns [][]float64) (*linalg.LeastSquares, error) {
	rows, cols := len(columns[0]), len(columns)

	fit, err := linalg.NewLeastSquares(rows, cols)
	if err != nil {
		return nil, err
	}

	matrix := make([]float64, rows*cols)
	for j, column := range columns {
		for i, v := range column {
			matrix[i*cols+j] = v
		}
	}

	return fit, fit.Factor(matrix)
}

// reverberation returns the parts r_j of the reverberation of channel 0, the latest
// first, each of the length of the recording, and the number of them that are late.
// What a response holds before the direct sound belongs to the first part. Parts with an
// energy of least and below are left out.
func reverberation(c *Case, least float64) (parts [][]float64, late int, err error) {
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

		if energy(part) > least {
			parts = append(parts, part)
		}

		to = from

		if j > 0 && edges[j-1] >= sustainLate {
			late = len(parts)
		}
	}

	return parts, late, nil
}

// sumOf returns the sum of the signals, which have the given length, each with its gain,
// or with 1 if gains is nil.
func sumOf(x [][]float64, gains []float64, length int) []float64 {
	out := make([]float64, length)

	for j, part := range x {
		gain := 1.0
		if gains != nil {
			gain = gains[j]
		}

		for i, v := range part {
			out[i] += gain * v
		}
	}

	return out
}
