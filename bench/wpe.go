package bench

import (
	"fmt"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/wpe"
)

// WPE scores the package wpe of the library (docs/decisions.md item 4.1): ŝ is channel 0
// of the recording with the late reverberation suppressed that delayed linear
// prediction finds in it. It reads c.Y and c.SampleRate only. The zero value uses
// the default options.
//
// The method gives no impulse response, so ĥ is a unit impulse for every channel,
// as that of TrivialSplit, and only the scores of ŝ say something about it. ŝ
// keeps the early part of the reverberation (closer to definition B of
// docs/research.md §3) and is scored against the dry source (definition A), so
// what it keeps counts as an error.
type WPE struct {
	Options wpe.Options
}

// Name returns "wpe".
func (WPE) Name() string { return "wpe" }

// Estimate returns ŝ of wpe.Suppress for channel 0 and ĥ = δ for every channel.
func (e WPE) Estimate(c *Case) (*metrics.Estimate, error) {
	est, err := TrivialSplit{}.Estimate(c)
	if err != nil {
		return nil, err
	}

	est.S, err = wpe.Suppress(c.Y[0], c.SampleRate, e.Options)
	if err != nil {
		return nil, fmt.Errorf("bench: %w", err)
	}

	return est, nil
}

// WPESubtract scores wpe.Subtract (docs/decisions.md item 4.2): ŝ is channel 0 of the recording
// minus what weighted linear prediction finds predictable in it from the past of all
// channels. It reads c.Y and c.SampleRate only. The zero value uses the default options
// and every channel. What WPE says of ĥ and of the early part holds here as well.
type WPESubtract struct {
	Options wpe.SubtractOptions
	// Mono leaves out every channel but the first.
	Mono bool
}

// Name returns "wpe-subtract", or "wpe-subtract-mono" with Mono.
func (e WPESubtract) Name() string {
	if e.Mono {
		return "wpe-subtract-mono"
	}

	return "wpe-subtract"
}

// Estimate returns ŝ of wpe.Subtract for channel 0 and ĥ = δ for every channel.
func (e WPESubtract) Estimate(c *Case) (*metrics.Estimate, error) {
	est, err := TrivialSplit{}.Estimate(c)
	if err != nil {
		return nil, err
	}

	channels := c.Y
	if e.Mono {
		channels = channels[:1]
	}

	out, err := wpe.Subtract(channels, c.SampleRate, e.Options)
	if err != nil {
		return nil, fmt.Errorf("bench: %w", err)
	}

	est.S = out[0]

	return est, nil
}
