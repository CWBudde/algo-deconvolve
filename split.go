package deconvolve

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/conv"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
	"github.com/cwbudde/algo-vecmath"
)

var (
	// ErrSilentReference is returned for two channels of which channel 0, the
	// one that the direct sound is taken from, is constant while the other
	// is not.
	ErrSilentReference = errors.New("deconvolve: channel 0 is silent and channel 1 is not")
	// ErrRoom is returned by SplitRoom for an estimate that is nil or that
	// does not belong to the recording.
	ErrRoom = errors.New("deconvolve: the room estimate does not fit the recording")
)

const (
	// peakStepDB and peakSteps bound the search for a ratio that synth can
	// realise (see Result.DRR).
	peakStepDB = 1.0
	peakSteps  = 60
)

// Options sets how a recording is split. The zero value selects the defaults.
type Options struct {
	// Dereverb sets the suppression of the reverberation in the direct sound.
	// Its Amount, nil for 1, scales the effect on Result.Direct from the
	// whole suppression down to none at 0, where Direct equals channel 0 of the
	// recording sample for sample. It does not change the impulse response.
	Dereverb dereverb.Options
	// Seed selects the noise that the impulse response is made of. Equal
	// input, options and seeds give equal output on one platform. Another seed
	// also moves the level of Result.Direct by a fraction of a dB.
	Seed int64
	// Dry says that the recording holds no room to take out: it is dry, or its
	// source rings on by itself, as a string instrument does, whose decay
	// params.EstimateRoom cannot always tell from that of a room (see its package
	// comment). Direct is then a copy of channel 0, every channel of IR a unit
	// impulse of one sample and DRR +Inf, as for a recording without a room
	// estimate, whatever the estimator found. Result.Room still holds that, so
	// that what was set aside can be seen. Seed and Dereverb then have no
	// effect, but an option of Dereverb that is out of range stays an error.
	Dry bool
}

// Result is a recording split into the direct sound and an impulse response,
// by definition A of docs/research.md §3.
type Result struct {
	// SampleRate is the sample rate in Hz of Direct and IR.
	SampleRate int
	// Direct is ŝ, one signal for all channels: channel 0 of the recording
	// with the late reverberation attenuated. It has the length and the time
	// axis of that channel. Since the direct path of IR[0] is fixed at 1.0, the
	// level of Direct is what puts the re-synthesis on the level of the
	// recording: Direct is lowered as a whole until Direct * IR[0] has the
	// energy of channel 0 (both without their mean), because the reverberation that the suppression
	// leaves would otherwise count twice. It is never raised. An Amount below 1
	// scales this step in dB as it scales the attenuation.
	Direct []float64
	// IR is ĥ, one impulse response per channel, all of equal length, with the
	// direct path included. In channel 0 the direct path is exactly 1.0 at
	// PreDelay[0]. In channel 1 it is the level of that channel over that
	// of channel 0, at PreDelay[1]. Every sample before a direct path is 0.
	// The tails of the two channels are independent, also where the recording
	// holds one channel twice, and a channel of inverted polarity is not
	// recognised.
	IR [][]float64
	// PreDelay is the sample of the direct path in each channel of IR. It is
	// not the travel time to the microphone, which no blind method can know:
	// the earlier of the two channels has 0, and the other one the estimated
	// delay between them. For one channel it is 0.
	//
	// Direct * IR[c] therefore stands PreDelay[0] samples after channel c of
	// the recording. That is 0 unless channel 1 is the earlier one, by
	// at most 1.7 ms.
	PreDelay []int
	// DRR is the direct-to-reverberant ratio in dB of every channel of IR over
	// all frequencies: Room.EnergyRatio.Value, or the next higher value in
	// steps of 1 dB at which no reflection reaches the level of the direct path
	// (synth.ErrPeak), which a low ratio with a short decay can ask for. It is
	// +Inf without a room and with Options.Dry.
	DRR float64
	// Room is the estimate that the split rests on, with its status and its
	// intervals. With Options.Dry it is what the estimator found and the split
	// set aside.
	Room *params.RoomEstimate
}

// Split splits a recording y of one source in one room, with one or two
// channels of equal length, into the direct sound and one impulse response per
// channel, without knowing either. See the package comment for the method and
// Result for the normalisation (definition A of docs/research.md §3: the direct
// path of channel 0 is exactly 1.0 at PreDelay[0]).
//
// If the recording gives no room estimate (Room.Status is not params.StatusOK
// and says why: no pause to hear a decay in, a source that decays by itself, no
// reverberation), that is no error. Direct is then a copy of channel 0, and
// every channel of IR is a unit impulse of one sample. Options.Dry asks for the
// same where the caller knows better than the estimate.
//
// It returns the errors of params.EstimateRoom (no or more than two channels,
// channels of unequal length, NaN or Inf, a recording shorter than an analysis
// frame of about 0.1 s, a sample rate out of range), those of
// dereverb.Suppress for options out of range, and ErrSilentReference. It
// does not change y and is safe for concurrent use.
func Split(y [][]float64, sampleRate int, opts Options) (*Result, error) {
	room, err := params.EstimateRoom(y, sampleRate, params.T60Options{})
	if err != nil {
		return nil, fmt.Errorf("deconvolve: %w", err)
	}

	return SplitRoom(y, sampleRate, room, opts)
}

// SplitRoom is Split with a room estimate that the caller has, from an earlier
// Split or from params.EstimateRoom of the same recording: the estimate takes
// most of the time, and it does not depend on the options. It returns ErrRoom
// for an estimate that is nil or of another sample rate or number of channels,
// and otherwise what Split returns.
func SplitRoom(y [][]float64, sampleRate int, room *params.RoomEstimate, opts Options) (*Result, error) {
	err := checkRecording(y)
	if err != nil {
		return nil, err
	}

	switch {
	case room == nil:
		return nil, fmt.Errorf("%w: it is nil", ErrRoom)
	case room.SampleRate != sampleRate || len(room.T60) != len(y):
		return nil, fmt.Errorf("%w: %d channels at %d Hz for a recording of %d at %d Hz",
			ErrRoom, len(room.T60), room.SampleRate, len(y), sampleRate)
	}

	res := &Result{SampleRate: sampleRate, PreDelay: make([]int, len(y)), DRR: math.Inf(1), Room: room}

	parameters, ok := dereverb.FromEstimate(room)

	ok = ok && !opts.Dry
	if !ok {
		// Without reverberation Suppress only checks its input and copies it.
		parameters = dereverb.Room{SampleRate: sampleRate, T60: []float64{1}, DRR: math.Inf(1)}
	}

	res.Direct, err = dereverb.Suppress(y[0], parameters, opts.Dereverb)
	if err != nil {
		return nil, fmt.Errorf("deconvolve: %w", err)
	}

	if !ok {
		for range y {
			res.IR = append(res.IR, []float64{1})
		}

		return res, nil
	}

	scale := exponent(y)
	reference := centre(y[0], scale)

	level := 1.0
	if len(y) == 2 {
		level = math.Sqrt(energy(centre(y[1], scale)) / energy(reference))
	}

	if math.IsInf(level, 1) || math.IsNaN(level) {
		return nil, ErrSilentReference
	}

	h, drr, err := synthesise(parameters.T60, room, len(y), opts.Seed)
	if err != nil {
		return nil, err
	}

	amount := 1.0
	if opts.Dereverb.Amount != nil {
		amount = *opts.Dereverb.Amount
	}

	err = res.matchLevel(reference, scale, h.Channels[0], amount)
	if err != nil {
		return nil, err
	}

	res.DRR = drr
	res.place(h, level, room.ChannelDelay.Value)

	return res, nil
}

// matchLevel lowers Direct so that its convolution with h has the energy of the
// recording, by the share amount of the difference in dB (see Result.Direct).
// reference is channel 0 of the recording as centre returns it with scale. Means
// are left out on both sides, because the gain of h at 0 Hz is that of a noise.
func (res *Result) matchLevel(reference []float64, scale int, h []float64, amount float64) error {
	if amount == 0 {
		return nil
	}

	z, err := conv.Convolve(centre(res.Direct, scale), h)
	if err != nil {
		return fmt.Errorf("deconvolve: %w", err)
	}

	want, got := energy(reference), energy(z)
	if !(got > want) {
		return nil
	}

	vecmath.ScaleBlockInPlace(res.Direct, math.Pow(want/got, amount/2))

	return nil
}

// exponent returns the power of two that brings the peak over all channels of y
// between 0.5 and 1, so that energies neither overflow nor vanish; 0 for
// silence.
func exponent(y [][]float64) int {
	peak := 0.0
	for _, x := range y {
		peak = math.Max(peak, vecmath.MaxAbs(x))
	}

	_, e := math.Frexp(peak)

	return e
}

// centre returns x over 2^scale without its mean, and zeros for a constant,
// whose mean leaves a residue of rounding.
func centre(x []float64, scale int) []float64 {
	z := make([]float64, len(x))
	mean := 0.0

	for i, v := range x {
		z[i] = math.Ldexp(v, -scale)
		mean += z[i] / float64(len(x))
	}

	peak := vecmath.MaxAbs(z)
	for i := range z {
		z[i] -= mean
	}

	if vecmath.MaxAbs(z) <= 1e-9*peak {
		clear(z)
	}

	return z
}

// energy returns the sum of squares of x.
func energy(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}

	return sum
}

// checkRecording checks what SplitRoom reads of y itself; the samples of
// channel 0 are checked by dereverb.Suppress.
func checkRecording(y [][]float64) error {
	if len(y) != 1 && len(y) != 2 {
		return fmt.Errorf("deconvolve: %w: %d channels", params.ErrChannels, len(y))
	}

	if len(y[0]) != len(y[len(y)-1]) {
		return fmt.Errorf("deconvolve: %w: %d and %d samples", params.ErrChannels, len(y[0]), len(y[1]))
	}

	for i, v := range y[len(y)-1] {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("deconvolve: %w: sample %d", params.ErrNonFinite, i)
		}
	}

	return nil
}

// synthesise returns the impulse response of the room, 1.0 at sample 0 in every
// channel, and its DRR.
func synthesise(t60 []float64, room *params.RoomEstimate, channels int, seed int64) (*synth.IR, float64, error) {
	p := synth.Params{SampleRate: room.SampleRate, T60: t60, DRR: room.EnergyRatio.Value}
	o := synth.Options{Channels: channels, Seed: seed, Gap: usableGap(room.Gap.Value, room.SampleRate)}

	for step := 0; ; step++ {
		h, err := synth.Synthesize(p, o)

		switch {
		case err == nil:
			return h, p.DRR, nil
		case !errors.Is(err, synth.ErrPeak) || step == peakSteps:
			return nil, 0, fmt.Errorf("deconvolve: %w", err)
		}

		p.DRR += peakStepDB
	}
}

// usableGap returns the gap in seconds, or the shortest one that synth takes if
// it is shorter: one sample more than the direct-sound window of measure/ir.
func usableGap(gap float64, sampleRate int) float64 {
	fs := float64(sampleRate)

	return math.Max(gap, (math.Round(mir.DefaultDRRWindowMs*1e-3*fs)+1)/fs)
}

// place sets IR and PreDelay from a response with its direct paths at sample 0:
// channel 1 is scaled by level and arrives delay seconds after channel 0, or
// before it if delay is negative. A delay that is NaN counts as 0.
func (res *Result) place(h *synth.IR, level, delay float64) {
	if len(h.Channels) == 2 && !math.IsNaN(delay) {
		d := int(math.Round(delay * float64(res.SampleRate)))
		res.PreDelay[0], res.PreDelay[1] = max(0, -d), max(0, d)
	}

	longest := 0
	for c, x := range h.Channels {
		longest = max(longest, res.PreDelay[c]+len(x))
	}

	for c, x := range h.Channels {
		out := make([]float64, longest)
		copy(out[res.PreDelay[c]:], x)

		if c == 1 {
			for i := range out {
				out[i] *= level
			}
		}

		res.IR = append(res.IR, out)
	}
}
