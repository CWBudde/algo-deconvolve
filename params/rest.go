package params

import (
	"math"
	"slices"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

const (
	// minAgreement is the least Agreement of a room: on average over the bands
	// the two estimators of the T60 must not differ by more than the factor
	// 1/0.22 = 4.5.
	minAgreement = 0.22
	// minRest is the least Rest of a room whose Agreement is fullAgreement or
	// more. Below that the two weigh together: Rest counts by the share
	// Agreement/fullAgreement.
	minRest       = 0.06
	fullAgreement = 0.4

	// restMarginDB is how far the energy may lie from the predicted
	// reverberation to count as resting on it, on either side. A single
	// recording leaves the ratio open by about 3 dB, and the energy of a
	// narrow band over restFrames scatters by as much.
	restMarginDB = 6.0
	// restFrames is the number of frames of the event model, 50 ms in all,
	// over which the energies are averaged.
	restFrames = 5
	// restAboveFloor is how far above the noise floor the predicted
	// reverberation must lie to be compared with what is there: 10 dB, so that
	// the noise cannot stand in for it.
	restAboveFloor = 10.0
	// restRangeDB is how far below the loudest window of the band the predicted
	// reverberation may lie. Where the recording holds digital silence the noise
	// floor can be 0, and a prediction that decays into it without end would count
	// the end of a file filled up with zeros as a room gone silent. The limit is
	// meant for that case alone: with noise in the recording the floor decides.
	restRangeDB = 80.0
)

// agreement returns the geometric mean of FusedBand.Confidence over the bands of
// all channels in which both estimators found a T60, NaN if there is none.
//
// The two estimators read the decay in different ways. In a room both read the
// decay of the room. In a dry voice there is nothing common to read: each finds
// a chance mode among the ends of the syllables, not the same one.
func agreement(t60s []*FusedT60) float64 {
	sum, count := 0.0, 0.0

	for _, e := range t60s {
		for _, b := range e.Bands {
			if b.Confidence > 0 {
				sum += math.Log(b.Confidence)
				count++
			}
		}
	}

	return math.Exp(sum / count) // 0/0 is NaN
}

// borneOut reports whether the two readings are those of a room. An agreement of
// NaN, where no band has two T60 to compare, counts as full.
func borneOut(agreement, rest float64) bool {
	if math.IsNaN(agreement) {
		agreement = fullAgreement
	}

	return agreement >= minAgreement && rest*math.Min(1, agreement/fullAgreement) >= minRest
}

// restCount counts the frames in which the predicted reverberation is
// audible: all of them, those whose energy lies within restMarginDB of it, and
// those that lie below that.
type restCount struct {
	all, at, below int
}

// share returns (at − below)/all, 0 if the reverberation is audible nowhere.
func (c restCount) share() float64 {
	if c.all == 0 {
		return 0
	}

	return float64(c.at-c.below) / float64(c.all)
}

// predictReverberation returns the reverberation λ that a room of the given T60 in
// seconds and direct-to-reverberant ratio (of energies, not in dB) leaves in the
// energies p of one band, in frames of dt seconds with the noise power floor.
// It is the model of Habets, Gannot and Cohen (2009) that the ratio was estimated
// with, run forward. With x = ln(10⁶)·dt/T60 and a = exp(−x), the direct sound S
// of a frame, spread evenly over it, leaves the share now·S in the same frame and
// before·S in the next one, from where on it falls by a per frame:
//
//	λ[i] = a·Λ[i−1] + before·S[i−1],  S[i] = (P[i] − N − λ[i])/(1 + now),
//	Λ[i] = λ[i] + now·S[i].
//
// This is the recursion of dereverb.LatePSD, which cannot be called here because
// that package imports this one. Counting all of (1 − a)/ratio·S in the next frame
// instead is not stable for a short T60 with a low ratio: an error of λ is then
// multiplied by a − (1 − a)/ratio per frame, which lies below −1 for a ratio of
// −7 dB at a T60 of 0.3 s. For the same reason S is not clamped at 0.
func predictReverberation(p []float64, floor, t60, ratio, dt float64) []float64 {
	x := ln10e6 / t60 * dt
	decay := math.Exp(-x)

	// 1 − a·(1 + x) loses its digits for a small x.
	next := x/2 - x*x/3
	if x > 1e-4 {
		next = (1 - decay*(1+x)) / x
	}

	before, now := next/ratio, (-math.Expm1(-x)-next)/ratio
	reverb := make([]float64, len(p))
	state, direct := 0.0, 0.0

	for i, v := range p {
		late := decay*state + before*direct
		direct = (v - floor - late) / (1 + now)
		state = late + now*direct
		reverb[i] = math.Max(late, 0)
	}

	return reverb
}

// add compares the energies p of one band with the reverberation that
// predictReverberation gives for it.
func (c *restCount) add(p []float64, floor, t60, ratio, dt float64) {
	there, predicted := sums(p, restFrames), sums(predictReverberation(p, floor, t60, ratio, dt), restFrames)
	if len(there) == 0 {
		return
	}

	margin := math.Pow(10, restMarginDB/10)
	audible := math.Max(restAboveFloor*restFrames*floor, slices.Max(there)*math.Pow(10, -restRangeDB/10))

	for i, sum := range there {
		if !(predicted[i] > audible) {
			continue
		}

		c.all++

		switch {
		case sum < predicted[i]/margin:
			c.below++
		case sum < predicted[i]*margin:
			c.at++
		}
	}
}

// sums returns the sum of every n consecutive values of p.
func sums(p []float64, n int) []float64 {
	var out []float64

	for i := 0; i+n <= len(p); i++ {
		sum := 0.0
		for _, v := range p[i : i+n] {
			sum += v
		}

		out = append(out, sum)
	}

	return out
}

// channelEnergies holds what the event model reads of one channel: the energies
// per band and frame, the noise floor per band, and the T60 per octave band.
type channelEnergies struct {
	p      [][]float64
	floors []float64
	t60    []float64
}

// confirm fills Agreement and Rest from the channels that the ratio was
// estimated on, and ModeResidual and Undershoot from their spectra, and takes the
// estimate back, with StatusSourceDecay, if they are not those of a room, or if
// dry says that the coherence shows a source without one. There are no spectra
// where the coherence proves the reverberation. It reports whether the estimate
// stands.
func (est *RoomEstimate) confirm(t60s []*FusedT60, channels []channelEnergies, spectra []*spectrogram, dry bool) (bool, error) {
	dt := frameTime(float64(est.SampleRate))
	ratio := math.Pow(10, est.EnergyRatio.Value/10)

	var count restCount

	for _, c := range channels {
		for b, t60 := range c.t60 {
			count.add(c.p[b], c.floors[b], t60, ratio, dt)
		}
	}

	est.Agreement, est.Rest = agreement(t60s), count.share()
	stands := borneOut(est.Agreement, est.Rest) && !dry

	if stands && len(spectra) > 0 {
		rings, err := est.sourceRings(channels, spectra, ratio)
		if err != nil {
			return false, err
		}

		stands = !rings && (!math.IsNaN(est.Agreement) || decaysThroughout(t60s))
	}

	if stands {
		return true, nil
	}

	est.Status, est.Spread, est.Band = StatusSourceDecay, math.NaN(), metrics.Band{}
	est.DRR, est.EnergyRatio = noInterval(), noInterval()

	return false, nil
}
