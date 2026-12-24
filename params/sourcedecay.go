package params

import (
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-dsp/dsp/stft"
)

const (
	// decaySpanFrames is the number of STFT frames over which the level of
	// one frequency is followed: 0.15 s and a frame.
	decaySpanFrames = 8
	// decayFallDB is the least fall in dB over the span.
	decayFallDB = 6.0
	// decayRangeDB is how far below the loudest value of the recording the
	// span may start, and decayMarginDB how far above the noise it must end,
	// so that the noise does not roughen it.
	decayRangeDB  = 40.0
	decayMarginDB = 15.0
	// decayRoughnessDB separates the decays of a source from those of a
	// room; see sourceDecays.
	decayRoughnessDB = 0.4
	// decayKneeShare is the least share of its mean slope that a span must
	// fall by over its first three frames; below it the span holds the end of
	// a note.
	decayKneeShare = 0.8
	// minDecaySpans is the number of spans a verdict needs.
	minDecaySpans = 20
	// decayHighHz is the highest frequency that is read.
	decayHighHz = 10000.0
)

// sourceDecays reports whether the decays in x are those of the source and not
// of a room.
//
// The late response of a room is a noise, so after the source stops the level
// at one frequency falls with dips and rises around a straight line in dB. The
// partial of a string, or a note faded out, falls along the line itself. For
// every spectral peak that falls by decayFallDB over decaySpanFrames frames
// the deviation from its line is taken, unless the span starts before the
// source stops (decayKneeShare), and the recording is that of a source if
// the median of the deviations is below decayRoughnessDB. Measured on
// development signals (14 dry and 40 reverberant recordings per kind): dry
// plucked tones 0.01 to 0.13 dB, dry notes with a release of 60 dB in 0.4 s
// 0.04 to 0.34 dB, both in rooms and tails 0.52 dB and more. Where the direct
// sound is more than about 8 dB above the reverberation, rooms go down to
// 0.17 dB: such a recording cannot be told from a dry one by this.
func sourceDecays(x []float64, fs float64) (bool, error) {
	nfft := framesPerWindow
	for float64(nfft) < frameSeconds*fs {
		nfft *= 2
	}

	t, err := stft.New(nfft, nfft/framesPerWindow, stft.WithCenter(stft.PadNone))
	if err != nil {
		return false, fmt.Errorf("params: source decay: %w", err)
	}

	frames := t.FrameCount(len(x))
	if frames < decaySpanFrames {
		return false, nil
	}

	spec := make([]complex128, t.Bins())
	bins := min(t.Bins()-1, int(decayHighHz*float64(nfft)/fs))
	levels := make([][]float64, frames)
	loudest := math.Inf(-1)

	for m := range levels {
		err = t.FrameInto(spec, x, m)
		if err != nil {
			return false, fmt.Errorf("params: source decay: %w", err)
		}

		levels[m] = make([]float64, bins+1)

		for k := range levels[m] {
			levels[m][k] = dB(real(spec[k])*real(spec[k]) + imag(spec[k])*imag(spec[k]) + 1e-30)
			loudest = math.Max(loudest, levels[m][k])
		}
	}

	least := noiseLevel(levels) + decayMarginDB

	var rough []float64

	for m := 0; m+decaySpanFrames <= frames; m += 2 {
		for k := 1; k < bins; k++ {
			v := levels[m][k]
			if v < loudest-decayRangeDB || v < levels[m][k-1] || v < levels[m][k+1] || levels[m+decaySpanFrames-1][k] < least {
				continue
			}

			fall, deviation := lineDeviation(levels[m:m+decaySpanFrames], k)
			start := (v - levels[m+2][k]) / 2 * (decaySpanFrames - 1)

			if fall >= decayFallDB && start >= decayKneeShare*fall {
				rough = append(rough, deviation)
			}
		}
	}

	if len(rough) < minDecaySpans {
		return false, nil
	}

	return median(rough) < decayRoughnessDB, nil
}

// noiseLevel returns a level in dB that the noise of the recording rarely
// exceeds: 5 dB above the median over the bins of the 5 % quantile over time.
func noiseLevel(levels [][]float64) float64 {
	const spacing = 16

	var quiet []float64

	track := make([]float64, len(levels))

	for k := spacing; k < len(levels[0]); k += spacing {
		for m := range levels {
			track[m] = levels[m][k]
		}

		slices.Sort(track)
		quiet = append(quiet, quantile(track, 0.05))
	}

	if len(quiet) == 0 {
		return math.Inf(-1)
	}

	return median(quiet) + 5
}

// lineDeviation fits a straight line to the levels of bin k and returns by how
// much it falls and the root mean square of the deviations from it, in dB.
func lineDeviation(levels [][]float64, k int) (fall, deviation float64) {
	n := float64(len(levels))
	centre := (n - 1) / 2
	mean, slope, norm := 0.0, 0.0, 0.0

	for i := range levels {
		t := float64(i) - centre
		mean += levels[i][k] / n
		slope += t * levels[i][k]
		norm += t * t
	}

	slope /= norm
	sum := 0.0

	for i := range levels {
		d := levels[i][k] - mean - slope*(float64(i)-centre)
		sum += d * d
	}

	return -slope * (n - 1), math.Sqrt(sum / n)
}
