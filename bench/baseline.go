package bench

import (
	"errors"
	"fmt"
	"hash/fnv"
	"math"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

// TrivialSplit is the floor of the bench (docs/decisions.md item 1.3 a): the estimate of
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
// signal (docs/decisions.md item 1.3 c): ŝ = s, and ĥ by non-blind Wiener deconvolution of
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

// OracleParams is the estimate of a method that is told the room parameters
// of the truth and synthesises an impulse response from them (docs/decisions.md item
// 1.3 b): the parametric layer of docs/research.md §5.1 with perfect parameter
// estimates, its ceiling.
//
// It reads c.H, c.Y, c.SampleRate and c.Scenario.Name. It does not read c.S
// or c.Noise.
//
//   - From c.H it takes, per channel, the parameters that metrics.Score
//     reports on the True side, by metrics.Measure with the default options:
//     the T60 per octave band from 63 Hz to 8 kHz (the noise-compensated T30
//     of measure/ir, else T20) and the DRR with the window of 2.5 ms at the
//     direct path, both measured from the direct path on, and the pre-delay
//     of the truth. A band whose T60 is NaN (no decay that can be measured)
//     takes the T60 of the nearest band that has one, the lower on a tie.
//   - It hands them to synth.Synthesize with the default options of synth
//     (noise tail, equalised carrier, third-octave bands with interpolated
//     T60, two calibration passes, mixing time 50 ms, gap 5 ms; nothing
//     tuned to the bench) and a seed derived from the scenario name and the
//     channel, so the channels are independent, the estimate is
//     deterministic, and Estimate keeps no state and may run in the
//     goroutines of Run.
//   - The calibration of synth makes metrics.Measure read the T60 it is
//     given from the synthesised response, so the T60 that Score reads
//     from ĥ is close to the truth by construction: on Grid the median
//     error per class and band is within 3.9 % and the largest within
//     12.6 %. What the ceiling still measures is the rest: the shape of the
//     decay (EDT, EDC distance, C50, C80), which is that of an exponential
//     with a generic early part, and the spectra and waveform of one
//     realisation of a noise. Since the response is made to read like the
//     truth through the analysis of metrics, its T60 error is no evidence
//     that its decay is the true one.
//   - Channel c of ĥ is that synthesis times the true value of h[c] at
//     PreDelay[c] (1.0 in channel 0): the level difference between the
//     microphones is part of the truth (see IR), so a channel's direct path
//     is h[c][PreDelay[c]] and its DRR is unchanged. Estimate.PreDelay[c] is
//     the true pre-delay. No sample of c.H enters ĥ except through these
//     parameters and that one value.
//   - If no band of a channel has a T60, or its DRR is +Inf (the dry control,
//     whose h is a unit impulse), ĥ of that channel is a unit impulse at the
//     true pre-delay followed by zeros up to one second after it, as in
//     TrivialSplit. A DRR that is NaN or −Inf is an error, and so is a
//     direct path of 0, which would scale ĥ to zero.
//
// ŝ is channel 0 of c.Y, not a copy, as in TrivialSplit: there is no
// dereverberation before docs/decisions.md item 2.5, and the estimator is told
// parameters of the room, not of the source. So only the scores of ĥ are a
// ceiling, and only of a parametric ĥ: a synthesised tail shares no sample
// with the true one. SI-SDR and the re-synthesis error are those of a
// method that leaves the signal as it is.
//
// The response follows the normalisation of synth (definition A of
// docs/research.md §3): in channel 0 the direct path is exactly 1.0 at the
// pre-delay with zeros before it.
type OracleParams struct{}

// Name returns "oracle-params".
func (OracleParams) Name() string { return "oracle-params" }

// Estimate returns ŝ = y of channel 0 and, per channel, ĥ synthesised from
// the true T60 per band, DRR and pre-delay.
func (OracleParams) Estimate(c *Case) (*metrics.Estimate, error) {
	switch {
	case c == nil:
		return nil, errors.New("bench: the case is nil")
	case len(c.Y) == 0 || len(c.Y[0]) == 0:
		return nil, errors.New("bench: the case has no observation")
	case c.SampleRate <= 0:
		return nil, fmt.Errorf("bench: sample rate %d must be positive", c.SampleRate)
	case c.H == nil || len(c.H.Channels) != len(c.Y) || len(c.H.PreDelay) != len(c.Y):
		return nil, fmt.Errorf("bench: the case has %d observed channels and no impulse response for each", len(c.Y))
	}

	est := &metrics.Estimate{S: c.Y[0]}

	for ch, h := range c.H.Channels {
		pre := c.H.PreDelay[ch]

		x, err := oracleChannel(h, pre, c.SampleRate, oracleSeed(c.Scenario.Name, ch))
		if err != nil {
			return nil, fmt.Errorf("bench: channel %d: %w", ch, err)
		}

		// The level of the channel relative to channel 0.
		for i := range x {
			x[i] *= h[pre]
		}

		est.H = append(est.H, x)
		est.PreDelay = append(est.PreDelay, pre)
	}

	return est, nil
}

// oracleChannel returns the response synthesised from the parameters of h,
// whose direct path is at pre, with the direct path 1.0, or the unit impulse
// followed by one second of zeros where h has no T60 or no reverberation.
func oracleChannel(h []float64, pre, fs int, seed int64) ([]float64, error) {
	m, err := metrics.Measure(h, pre, fs, metrics.Options{})
	if err != nil {
		return nil, err
	}

	t60, ok := oracleT60(m)

	switch {
	case math.IsNaN(m.DRR) || math.IsInf(m.DRR, -1):
		return nil, fmt.Errorf("the true DRR is %g dB", m.DRR)
	case h[pre] == 0:
		return nil, errors.New("the true direct path is 0, which would make ĥ zero")
	case !ok || math.IsInf(m.DRR, 1):
		x := make([]float64, pre+fs)
		x[pre] = 1

		return x, nil
	}

	ir, err := synth.Synthesize(synth.Params{SampleRate: fs, T60: t60, DRR: m.DRR, PreDelay: pre}, synth.Options{Seed: seed})
	if err != nil {
		return nil, err
	}

	return ir.Channels[0], nil
}

// oracleT60 returns the true T60 per band of m with every NaN replaced by
// the T60 of the nearest band that has one, the lower on a tie. It reports
// false if no band has one.
func oracleT60(m *metrics.Measurement) ([]float64, bool) {
	t60 := make([]float64, len(m.Bands))

	for i := range t60 {
		t60[i] = math.NaN()

		for d := 0; d < len(t60); d++ {
			if j := i - d; j >= 0 && !math.IsNaN(m.Bands[j].T60) {
				t60[i] = m.Bands[j].T60

				break
			}

			if j := i + d; j < len(t60) && !math.IsNaN(m.Bands[j].T60) {
				t60[i] = m.Bands[j].T60

				break
			}
		}

		if math.IsNaN(t60[i]) {
			return nil, false
		}
	}

	return t60, len(t60) > 0
}

// oracleSeed derives the seed of the synthesis of channel ch of a scenario
// from its name (FNV-1a), so that equal scenarios get equal responses.
func oracleSeed(scenario string, ch int) int64 {
	f := fnv.New64a()
	_, _ = fmt.Fprintf(f, "%s/%d", scenario, ch)

	return int64(f.Sum64()) //nolint:gosec // a seed, any bit pattern will do
}
