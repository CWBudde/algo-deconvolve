package bench

import (
	"errors"

	"github.com/cwbudde/algo-deconvolve/joint"
	"github.com/cwbudde/algo-deconvolve/metrics"
)

// Joint is the blind estimator of PLAN.md item 5.1, joint.Split of the library: ŝ by the share
// of the direct sound in a model of the recording, the power of a source of a few spectra in a room
// whose energy per third octave is read from the recording, and ĥ of deconvolve.Split with those
// energies. It reads c.Y and c.SampleRate only. The zero value uses the default options.
//
// The estimate follows definition A of docs/research.md §3, with the direct path of channel 0
// exactly 1.0 at PreDelay[0]. Where channel 1 is the earlier one it stands on the time axis that Split
// describes.
type Joint struct {
	Options joint.Options
}

// Name returns "joint", "joint-weighted" for the weighted form of the cost and "joint-free" without a
// model of the source.
func (e Joint) Name() string {
	switch {
	case e.Options.Components == joint.FreeSource:
		return "joint-free"
	case e.Options.Weight > 0:
		return "joint-weighted"
	default:
		return "joint"
	}
}

// Estimate returns ŝ and ĥ of joint.Split.
func (e Joint) Estimate(c *Case) (*metrics.Estimate, error) {
	if c == nil {
		return nil, errors.New("bench: the case is nil")
	}

	res, err := joint.Split(c.Y, c.SampleRate, e.Options)
	if err != nil {
		return nil, err
	}

	return jointEstimate(res), nil
}

// jointEstimate returns the result in the form that metrics.Score takes.
func jointEstimate(res *joint.Result) *metrics.Estimate {
	return &metrics.Estimate{
		S:        res.Direct[min(res.PreDelay[0], len(res.Direct)-1):],
		H:        res.IR,
		PreDelay: res.PreDelay,
	}
}
