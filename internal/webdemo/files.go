package webdemo

import (
	"math"
	"slices"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/internal/wavfile"
)

// Files is a split as WAV files of 32-bit float samples, which hold the samples of
// the split rounded to the nearest float32 and nothing else changed.
type Files struct {
	// Direct is deconvolve.Result.Direct, one channel.
	Direct []byte
	// IR is deconvolve.Result.IR, normalised as it is there (definition A of
	// docs/research.md §3): the direct path of channel 0 is exactly 1.0.
	IR []byte
	// IRWet is the reverberation of IR alone, for a convolution reverb on a send:
	// what Wet returns. It is nil without a room, where it would be silence.
	IRWet []byte
}

// Wet returns the impulse responses of res without their direct paths, or nil if
// res holds no reverberation (its DRR is +Inf). The direct path of channel c is one
// sample, IR[c][PreDelay[c]], which is set to 0; the reverberation starts at least
// 2.5 ms after it. Length, timing and level are those of res.IR: relative to the
// direct path of channel 0, which would be 1.0 (definition A of docs/research.md
// §3).
func Wet(res *deconvolve.Result) [][]float64 {
	if math.IsInf(res.DRR, 1) {
		return nil
	}

	out := make([][]float64, len(res.IR))
	for c, h := range res.IR {
		out[c] = slices.Clone(h)
		out[c][res.PreDelay[c]] = 0
	}

	return out
}

func encode(res *deconvolve.Result) (*Files, error) {
	direct, err := wavfile.Encode(res.SampleRate, [][]float64{res.Direct})
	if err != nil {
		return nil, err
	}

	ir, err := wavfile.Encode(res.SampleRate, res.IR)
	if err != nil {
		return nil, err
	}

	out := &Files{Direct: direct, IR: ir}

	wet := Wet(res)
	if wet == nil {
		return out, nil
	}

	out.IRWet, err = wavfile.Encode(res.SampleRate, wet)
	if err != nil {
		return nil, err
	}

	return out, nil
}
