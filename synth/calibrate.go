package synth

import (
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

const (
	// minAskedRatio and maxAskedRatio bound the T60 that the calibration
	// asks of an octave band, relative to its target (Params.T60). Over the
	// flat, tilted and stepped profiles of the tests (20 seeds, one to four
	// passes) the calibrated value stayed within 0.66 to 1.45 times the
	// target wherever the reading of the band follows its envelope. Where
	// it does not, in a band between neighbours that decay more slowly, the
	// reading rises as the value falls, and without a bound the value fell
	// geometrically, to 0.05 of the target after four passes.
	minAskedRatio = 0.5
	maxAskedRatio = 2.0
)

// calibration holds the octave-band T60 of one channel during its
// calibration.
type calibration struct {
	target []float64 // Params.T60 per octave band
	asked  []float64 // the T60 of the current synthesis
}

func newCalibration(target []float64) *calibration {
	return &calibration{target: target, asked: slices.Clone(target)}
}

// step returns the T60 per octave band of the next synthesis from the
// reading m of the current one: per band the value asked times the target
// over the reading, bounded to minAskedRatio … maxAskedRatio times the
// target. A band keeps its value where the reading is not a positive finite
// number, or where metrics marks it as the decay of its octave filter,
// which does not follow the envelope. It returns an error if the bands of m
// are not the octave bands of the T60.
func (cal *calibration) step(m *metrics.Measurement) ([]float64, error) {
	if len(m.Bands) != len(cal.target) {
		return nil, fmt.Errorf("synth: metrics reads %d octave bands, the T60 has %d", len(m.Bands), len(cal.target))
	}

	next := slices.Clone(cal.asked)

	for k := range next {
		b := m.Bands[k]
		if !(b.T60 > 0) || math.IsInf(b.T60, 1) || b.T60FilterLimited {
			continue
		}

		v := cal.asked[k] * cal.target[k] / b.T60
		next[k] = math.Min(math.Max(v, minAskedRatio*cal.target[k]), maxAskedRatio*cal.target[k])
	}

	return next, nil
}

// accept makes next the T60 of the current synthesis.
func (cal *calibration) accept(next []float64) {
	cal.asked = next
}
