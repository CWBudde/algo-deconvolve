package params

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-vecmath"
)

// ErrChannels is returned by EstimateRoom for a recording that has not one or
// two channels of equal length.
var ErrChannels = errors.New("params: the recording must have one or two channels of equal length")

// Interval is an estimate with the interval that is meant to hold the true
// value in 90 % of the cases (see "Intervals" in the package comment for
// what it rests on). Low ≤ Value ≤ High. All three are NaN where there is no
// estimate.
type Interval struct {
	Value, Low, High float64
}

// noInterval is the Interval of a quantity without an estimate.
func noInterval() Interval {
	return Interval{Value: math.NaN(), Low: math.NaN(), High: math.NaN()}
}

// Width returns High − Low.
func (i Interval) Width() float64 { return i.High - i.Low }

// Contains reports whether v lies in the interval, ends included. It is false
// for an Interval without an estimate.
func (i Interval) Contains(v float64) bool { return i.Low <= v && v <= i.High }

// RoomEstimate is the result of EstimateRoom.
type RoomEstimate struct {
	// SampleRate is the sample rate of the recording in Hz.
	SampleRate int
	// T60 holds the fused estimate of the reverberation time per channel, as
	// EstimateT60Fused gives it.
	T60 []*FusedT60
	// Status says whether DRR and EnergyRatio have an estimate, and why not
	// if they have none: StatusNoEnergy and StatusNoDecay if the T60 of the
	// octave bands is not that of a room (no excited band in which both
	// estimators find one, and none in half of the bands or more), or if no
	// onset was found; StatusSourceDecay if the decays are those of the source:
	// too smooth for a room, not borne out by the rest of the recording (see
	// Agreement and Rest), or those of a string that rings, by itself or in front of two
	// microphones (see ModeResidual, Undershoot and "Strings" in the package comment).
	// StatusNoDecay also stands for a
	// reverberation more than 20 dB below the direct sound, which is not told
	// from none.
	Status Status
	// Band is the band that the source excites, estimated from the
	// recording: the band of metrics.ExcitedBand after the reverberant
	// energy is taken out of the spectrum of the recording. It is empty
	// without an estimate.
	Band metrics.Band
	// DRR is the direct-to-reverberant ratio in dB in Band as
	// metrics.ChannelReport.DRRBand reads it from an impulse response limited
	// to that band: the energy from the direct path to 2.5 ms after it over
	// the energy that follows. The band limit turns the direct path into a
	// pulse that rings on both sides, so in a narrow band the reading lies
	// below EnergyRatio (by about 2 dB on the band-limited sources of the
	// bench) and cannot exceed a limit that the band sets. For two channels
	// it is one value for the pair, an estimate of the mean of the two DRR in
	// dB.
	DRR Interval
	// EnergyRatio is the same ratio without that window: the energy of the
	// direct path over that of the reverberation in Band, in dB. It is the
	// one to hand to synth.Params.DRR, which is the whole-band ratio of the
	// synthesised response, under the assumption that the ratio outside Band
	// is the one inside. Where Band covers all frequencies it equals DRR.
	EnergyRatio Interval
	// Spread is the standard deviation in dB of the ratio that the
	// recording itself leaves open, by the scatter and the number of its
	// events and by the coherence. The intervals of DRR and EnergyRatio are
	// wider by a calibrated factor; see "Intervals" in the package comment.
	// NaN without an estimate.
	Spread float64
	// Agreement and Rest are the two readings that tell a room from a dry
	// source whose T60 is a chance find, such as a voice (see "Dry sources" in
	// the package comment). They are given whenever a ratio of at most 20 dB was
	// fitted, also where it was then refused with StatusSourceDecay because one of them is too low,
	// and are NaN otherwise.
	//
	// Agreement is the geometric mean of FusedBand.Confidence over the bands in
	// which both estimators found a T60, in (0, 1]: 1 where they agree in
	// every band. Below 0.22 the ratio is refused. It is also NaN if no band has both;
	// the ratio is then refused if the T60 of the bands scatter without a common value
	// (see "Strings").
	Agreement float64
	// Rest compares the energy per octave band with the reverberation that T60
	// and EnergyRatio predict, wherever that is audible: the share of the time
	// in which the energy lies within 6 dB of it, less the share in which it
	// lies below that, in [−1, 1]. In a room the energy comes to rest on the
	// reverberation whenever the source pauses, and never falls below it. Below
	// 0.06 the ratio is refused.
	Rest float64
	// ModeResidual and Undershoot are the two readings that tell a room from a
	// string that rings (see "Strings" in the package comment). The ratio is
	// refused with StatusSourceDecay if ModeResidual is below −15 dB and Undershoot above
	// 0.07. They are read where Agreement and Rest bear the ratio out, unless the
	// coherence of two channels decides, because it proves a reverberation or shows two
	// microphones without one; NaN otherwise. Where
	// two such channels are read as two, they are those of the first channel that is
	// like a room.
	//
	// ModeResidual says how well two modes explain the decays at single
	// frequencies: the median over all decays of 15 dB of the energy that they leave
	// unexplained, in dB. The partial of a string has two modes, a room
	// thousands. It is also NaN, and refuses nothing, with fewer than 20 such decays.
	ModeResidual float64
	// Undershoot is the share of the time and the frequencies at which the energy
	// lies more than 9 dB below the reverberation that T60 and EnergyRatio predict
	// there, of all at which that is audible, in [0, 1]. In a room nothing falls
	// faster than the reverberation.
	Undershoot float64
	// Gap is the time in seconds between the direct sound and the first
	// reflection or the start of the tail, in channel 0. It is not the pre-delay of an
	// impulse response (synth.Params.PreDelay, the travel time to the
	// microphone), which no blind method can know. It is the quantity of
	// synth.Options.Gap, but synth takes only a gap longer than the 2.5 ms
	// window of its direct sound, while the halls of bench.Grid have gaps of
	// 1.4 to 1.7 ms. It is given whenever DRR is; see GapHeard.
	Gap Interval
	// GapHeard says that the recording holds a first reflection that stands
	// out, so that Gap.Value and Gap.High come from the recording. If it is
	// false the whole of Gap is the range of plausible rooms and says nothing
	// about this one.
	GapHeard bool
	// ChannelDelay is, for two channels, the delay in seconds of the direct
	// sound in channel 1 relative to channel 0, negative if channel 1 is the
	// earlier one. It is NaN for one channel, if one of two is
	// silent or holds noise only, and without an estimate of the DRR. Only delays up to 1.7 ms
	// (microphones 0.57 m apart) are searched. With a longer one the channels
	// have nothing in common at any lag searched, and the pair reads as
	// strongly reverberant.
	ChannelDelay Interval
}

// EstimateRoom estimates the parameters of the room from a recording y of one
// or two channels at the given sample rate, without knowing the source: the
// reverberation time per octave band, the direct-to-reverberant ratio, the
// gap before the first reflection and, for two channels, the delay between
// them, all but the first with an interval (docs/decisions.md item 2.3, docs/research.md
// §5.1). The options are those of EstimateT60. See the package comment for
// the method and its limits.
//
// It returns the errors of EstimateT60Fused, and ErrChannels if y has not one
// or two channels of equal length. It does not change y and is safe for
// concurrent use; equal input gives equal output.
func EstimateRoom(y [][]float64, sampleRate int, opts T60Options) (*RoomEstimate, error) {
	if len(y) != 1 && len(y) != 2 {
		return nil, fmt.Errorf("%w: %d channels", ErrChannels, len(y))
	}

	if len(y) == 2 && len(y[0]) != len(y[1]) {
		return nil, fmt.Errorf("%w: %d and %d samples", ErrChannels, len(y[0]), len(y[1]))
	}

	est := &RoomEstimate{
		SampleRate: sampleRate, Spread: math.NaN(), Agreement: math.NaN(), Rest: math.NaN(),
		ModeResidual: math.NaN(), Undershoot: math.NaN(),
		DRR: noInterval(), EnergyRatio: noInterval(), Gap: noInterval(), ChannelDelay: noInterval(),
	}

	for c, x := range y {
		t60, err := EstimateT60Fused(x, sampleRate, opts)
		if err != nil {
			return nil, fmt.Errorf("channel %d: %w", c, err)
		}

		est.T60 = append(est.T60, t60)
	}

	var err error

	est.Status, err = confirmedT60(y, est.T60, sampleRate)
	if err != nil {
		return nil, err
	}

	if est.Status != StatusOK {
		return est, nil
	}

	fs := float64(sampleRate)
	sound, t60s := prepare(y, est.T60)

	var co *coherence

	if len(sound) == 2 {
		co, err = measureCoherence(sound[0], sound[1], fs, bandEdges(fs))
		if err != nil {
			return nil, err
		}
	}

	// A dry source is the same in both channels, reverberation is not.
	var spectra []*spectrogram

	if co == nil || !(co.median() < reverberantCoherence) {
		smooth := true

		for _, x := range sound {
			s, err := newSpectrogram(x, fs)
			if err != nil {
				return nil, err
			}

			spectra = append(spectra, s)
			smooth = smooth && s.sourceDecays()
		}

		if smooth {
			est.Status = StatusSourceDecay

			return est, nil
		}
	}

	err = est.fillDRR(sound, t60s, co, spectra)
	if err != nil {
		return nil, err
	}

	return est, nil
}

// prepare returns the channels that hold a sound, with their mean taken off and
// scaled by one factor to a peak of 1, and their T60 estimates. A channel is
// left out if it is constant, or if no band of it has a T60 while the other
// channel has one: it then holds noise only, and next to a channel with the
// recording it would read as reverberation. The scale
// matters to features.Extract, whose spectral flux is that of
// ln(1 + magnitude); the mean would make a step at the ends of a recording.
func prepare(y [][]float64, t60s []*FusedT60) ([][]float64, []*FusedT60) {
	var (
		out   [][]float64
		of    []*FusedT60
		peaks []float64
	)

	for c, x := range y {
		mean := 0.0
		for _, v := range x {
			mean += v / float64(len(x))
		}

		z := make([]float64, len(x))
		for i, v := range x {
			z[i] = v - mean
		}

		// What is left of a constant is the rounding of its mean.
		peak := vecmath.MaxAbs(z)
		if _, decays := fillMissing(t60s[c].T60s()); decays && peak > 1e-9*vecmath.MaxAbs(x) {
			out, of, peaks = append(out, z), append(of, t60s[c]), append(peaks, peak)
		}
	}

	for _, z := range out {
		vecmath.ScaleBlockInPlace(z, 1/slices.Max(peaks))
	}

	return out, of
}

// confirmedT60 returns StatusOK if a channel holds the T60 of a room: an octave
// band that the recording excites over at least a third of its width in which
// both estimators of the package find a T60 (a confidence above 0), or more
// than half of the octave bands with a T60 from either. A room decays in
// every band that it is excited in. On dry clicks, chirps, stopped notes,
// noise bursts and held chords one of the two estimators finds a chance decay
// in one or two bands. Without such a T60 the status is StatusNoDecay, or
// StatusNoEnergy if no band has energy above its noise.
func confirmedT60(y [][]float64, t60 []*FusedT60, sampleRate int) (Status, error) {
	status := StatusNoEnergy

	for c, x := range y {
		band, err := metrics.ExcitedBand(x, sampleRate, metrics.Options{})
		if err != nil {
			return StatusNone, fmt.Errorf("params: excited band: %w", err)
		}

		bands := octaves(float64(sampleRate)).Bands()
		found := 0

		for i, o := range bands {
			b := t60[c].Bands[i]
			if b.Status != StatusNoEnergy {
				status = StatusNoDecay
			}

			if b.Status == StatusOK {
				found++
			}

			if b.Confidence > 0 && covered(band, o.LowCutoff, o.HighCutoff) >= (o.HighCutoff-o.LowCutoff)/3 {
				return StatusOK, nil
			}
		}

		if 2*found > len(bands) {
			return StatusOK, nil
		}
	}

	return status, nil
}

// covered returns how much of the range lo to hi the band covers, in Hz.
func covered(b metrics.Band, lo, hi float64) float64 {
	sum := 0.0
	for _, iv := range b.Intervals {
		sum += math.Max(0, math.Min(hi, iv.HighHz)-math.Max(lo, iv.LowHz))
	}

	return sum
}
