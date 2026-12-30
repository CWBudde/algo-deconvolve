package bench

import (
	"errors"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/metrics"
)

// Split is the blind estimator of docs/decisions.md item 2.5, deconvolve.Split: ŝ by the
// suppression of the late reverberation, ĥ synthesised from the estimated room
// parameters. It reads c.Y and c.SampleRate only. The zero value uses the
// default options.
//
// The estimate follows definition A of docs/research.md §3, with the direct path
// of channel 0 exactly 1.0 at PreDelay[0]. Where channel 1 is the earlier one,
// deconvolve.Split keeps ŝ on the time axis of channel 0 and gives that channel
// a pre-delay of L samples, so that ŝ * ĥ is L samples late; Estimate then leaves
// out the first L samples of ŝ (at most 1.7 ms), because metrics.Score compares
// ŝ * ĥ with y as they stand.
type Split struct {
	Options deconvolve.Options
}

// Name returns "split".
func (Split) Name() string { return "split" }

// Estimate returns ŝ and ĥ of deconvolve.Split.
func (e Split) Estimate(c *Case) (*metrics.Estimate, error) {
	if c == nil {
		return nil, errors.New("bench: the case is nil")
	}

	res, err := deconvolve.Split(c.Y, c.SampleRate, e.Options)
	if err != nil {
		return nil, err
	}

	return splitEstimate(res), nil
}

// splitEstimate returns the result in the form that metrics.Score takes.
func splitEstimate(res *deconvolve.Result) *metrics.Estimate {
	return &metrics.Estimate{
		S:        res.Direct[min(res.PreDelay[0], len(res.Direct)-1):],
		H:        res.IR,
		PreDelay: res.PreDelay,
	}
}
