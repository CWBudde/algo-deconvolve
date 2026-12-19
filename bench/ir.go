package bench

import (
	"errors"
	"fmt"
	"math"
)

// IR is a ground-truth impulse response for one source and one or two
// microphones.
//
// Normalisation (definition A of docs/research.md §3): the direct path of
// channel 0 has the value 1.0 at sample PreDelay[0], and every sample before
// it is zero unless the generator says otherwise. A second channel keeps its
// level and delay relative to channel 0, so its direct path at PreDelay[1] is
// in general not 1.0: the level and time difference between the microphones
// is part of the truth.
type IR struct {
	SampleRate int
	// Channels holds one impulse response per microphone, all of equal length.
	Channels [][]float64
	// PreDelay holds, per channel, the sample index of the direct path.
	PreDelay []int
	// Echoes holds, per channel, the discrete arrivals of the early part in
	// order of arrival, the direct path first. It is nil for an IR that was
	// not made from a room geometry.
	Echoes [][]Echo
}

// Len returns the number of samples per channel.
func (h *IR) Len() int {
	if h == nil || len(h.Channels) == 0 {
		return 0
	}

	return len(h.Channels[0])
}

// validate checks the invariants every generator in this package promises.
func (h *IR) validate() error {
	if h.SampleRate <= 0 {
		return errors.New("bench: IR sample rate must be positive")
	}

	if len(h.Channels) == 0 || len(h.Channels) != len(h.PreDelay) {
		return fmt.Errorf("bench: IR has %d channels and %d pre-delays", len(h.Channels), len(h.PreDelay))
	}

	for c, x := range h.Channels {
		if len(x) != len(h.Channels[0]) {
			return fmt.Errorf("bench: IR channel %d has %d samples, channel 0 has %d", c, len(x), len(h.Channels[0]))
		}

		if h.PreDelay[c] < 0 || h.PreDelay[c] >= len(x) {
			return fmt.Errorf("bench: pre-delay %d of channel %d is outside the IR", h.PreDelay[c], c)
		}

		for i, v := range x {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("bench: IR channel %d is not finite at sample %d", c, i)
			}
		}
	}

	if h.Channels[0][h.PreDelay[0]] != 1 {
		return fmt.Errorf("bench: direct path of channel 0 is %g, want 1", h.Channels[0][h.PreDelay[0]])
	}

	return nil
}

// energy returns the sum of squares of x.
func energy(x []float64) float64 {
	e := 0.0
	for _, v := range x {
		e += v * v
	}

	return e
}

// peakIndex returns the index of the largest magnitude in x[from:to].
func peakIndex(x []float64, from, to int) int {
	from = max(from, 0)
	to = min(to, len(x))

	best, at := -1.0, from

	for i := from; i < to; i++ {
		if a := math.Abs(x[i]); a > best {
			best, at = a, i
		}
	}

	return at
}
