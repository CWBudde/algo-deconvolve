package bench

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

// TrivialSplit is the floor of the bench (PLAN item 1.3 a): the estimate of
// a method that does nothing, ĥ = δ and ŝ = y.
//
// It reads c.Y and c.SampleRate only. Estimate.S is channel 0 of c.Y, not a
// copy. Every channel gets the same ĥ: a unit impulse at sample 0 followed
// by zeros up to one second (c.SampleRate samples), with PreDelay 0. The
// direct path is thus exactly 1.0 at PreDelay[0], as the convention of
// Estimator asks (definition A of docs/research.md §3, read with the whole
// observation taken for the direct sound).
//
// The one second of zeros makes the decay times of ĥ those of the octave
// filters of metrics.Score, which the report marks as limited by the filter
// (metrics.BandReport.FilterT60); a single sample would have no decay time
// at all. Nothing else depends on the length: what follows the unit impulse
// is zero.
//
// Every channel thus reports a pre-delay error of minus its true pre-delay.
// For a stereo case the trivial split does not separate the channels either:
// ŝ is y of channel 0, and ĥ of channel 1 is the same unit impulse at sample
// 0, so the re-synthesis of channel 1 is y of channel 0 compared with y of
// channel 1.
type TrivialSplit struct{}

// Name returns "trivial-split".
func (TrivialSplit) Name() string { return "trivial-split" }

// Estimate returns ŝ = y of channel 0 and ĥ = δ for every channel.
func (TrivialSplit) Estimate(c *Case) (*metrics.Estimate, error) {
	switch {
	case c == nil:
		return nil, errors.New("bench: the case is nil")
	case len(c.Y) == 0 || len(c.Y[0]) == 0:
		return nil, errors.New("bench: the case has no observation")
	case c.SampleRate <= 0:
		return nil, fmt.Errorf("bench: sample rate %d must be positive", c.SampleRate)
	}

	delta := make([]float64, c.SampleRate)
	delta[0] = 1

	est := &metrics.Estimate{S: c.Y[0]}

	// The channels share the slice: the estimate is only read.
	for range c.Y {
		est.H = append(est.H, delta)
		est.PreDelay = append(est.PreDelay, 0)
	}

	return est, nil
}

// oracleNoiseFloor is the noise power, relative to the power of the signal,
// that OracleSource assumes for a channel without noise: about the rounding
// of float64, so that the Wiener filter stays defined and a case without
// noise is deconvolved as far as the arithmetic allows.
const oracleNoiseFloor = 1e-30

// OracleSource is the ceiling of the bench for a method that is told the dry
// signal (PLAN item 1.3 c): ŝ = s, and ĥ by non-blind Wiener deconvolution of
// y by the true s, channel by channel (conv.Deconvolve with DeconvWiener of
// algo-dsp).
//
// It reads c.S, c.Y and the power of c.Noise per channel. It does not read
// c.H: the length and the pre-delay of ĥ are not given to it.
//
//   - The length of ĥ is len(y) − len(s) + 1, the length conv.Deconvolve
//     returns. In the bench y ends where s * h ends, so this is the length of
//     h; a recording with a margin after the decay would give a longer ĥ
//     whose end holds noise.
//   - The pre-delay of each channel is the index of the largest magnitude of
//     its ĥ.
//   - The Wiener filter Y·S*/(|S|² + λ) of conv.Deconvolve adds one constant
//     λ to every bin. For white noise v and a response whose spectrum is
//     flat on average, the constant that minimises the mean square error is
//     E|V|²/E|H|² = ‖v‖²/‖h‖², and ‖h‖² ≈ ‖x‖²/‖s‖² with x = y − v, so
//     λ = ‖s‖²·‖v‖²/(‖y‖² − ‖v‖²). The oracle reads ‖v‖² from c.Noise; it
//     does not estimate it. A channel without noise takes ‖v‖² as
//     oracleNoiseFloor times ‖y‖². λ follows from this formula in every
//     case; it is not tuned per scenario.
//
// ĥ is not rescaled. Deconvolution by the true s gives h at its own level
// wherever s has energy, so the direct path is not 1.0 where s is band
// limited: what s does not excite is missing from ĥ, and the direct impulse
// of h is then a band-limited pulse whose largest sample is well below 1
// (0.2 to 0.4 on the band-limited dry signals of Grid).
// Scaling ĥ to 1.0 there would raise its level in the band that s excites by
// the same factor. The convention of Estimator (1.0 in channel 0) holds only
// where s is broadband, as for the impulse train.
//
// The scores of this estimator are the limit of what can be said about h
// from (s, y): no estimate of h from y alone can know more in a band that s
// does not excite, and none can remove the noise in y.
type OracleSource struct{}

// Name returns "oracle-source".
func (OracleSource) Name() string { return "oracle-source" }

// Estimate returns ŝ = s and ĥ = y deconvolved by s, per channel.
func (OracleSource) Estimate(c *Case) (*metrics.Estimate, error) {
	return oracleEstimate(c, 1)
}

// oracleEstimate is OracleSource.Estimate with the Wiener constant λ
// multiplied by scale, which the tests vary to check that the formula sits
// at the optimum.
func oracleEstimate(c *Case, scale float64) (*metrics.Estimate, error) {
	switch {
	case c == nil:
		return nil, errors.New("bench: the case is nil")
	case len(c.S) == 0:
		return nil, errors.New("bench: the case has no dry signal")
	case len(c.Y) == 0:
		return nil, errors.New("bench: the case has no observation")
	case len(c.Noise) != len(c.Y):
		return nil, fmt.Errorf("bench: the case has %d noise channels and %d observed channels", len(c.Noise), len(c.Y))
	}

	ss := energy(c.S)
	if !(ss > 0) || math.IsInf(ss, 1) {
		return nil, fmt.Errorf("bench: the dry signal has the energy %g", ss)
	}

	est := &metrics.Estimate{S: c.S}

	for ch, y := range c.Y {
		if len(y) < len(c.S) {
			return nil, fmt.Errorf("bench: y of channel %d has %d samples, fewer than the %d of s", ch, len(y), len(c.S))
		}

		yy, vv := energy(y), energy(c.Noise[ch])
		if vv == 0 {
			vv = oracleNoiseFloor * yy
		}

		if !(yy > vv) {
			return nil, fmt.Errorf("bench: y of channel %d has no energy above its noise", ch)
		}

		h, err := conv.Deconvolve(y, c.S, conv.DeconvOptions{
			Method: conv.DeconvWiener,
			// conv.Deconvolve adds NoiseVariance/SignalVariance to |S|².
			NoiseVariance:  scale * ss * vv / (yy - vv),
			SignalVariance: 1,
		})
		if err != nil {
			return nil, fmt.Errorf("bench: deconvolve channel %d: %w", ch, err)
		}

		est.H = append(est.H, h)
		est.PreDelay = append(est.PreDelay, peakIndex(h, 0, len(h)))
	}

	return est, nil
}
