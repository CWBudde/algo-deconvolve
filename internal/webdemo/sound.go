package webdemo

import (
	"errors"
	"fmt"
	"math"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-dsp/dsp/effects/reverb"
	"github.com/cwbudde/algo-dsp/dsp/resample"
)

// Errors returned by Listen and Audition.
var (
	// ErrSample is returned for a sample that is NaN, or infinite as a float32.
	ErrSample = errors.New("webdemo: a sample is no finite number")
	// ErrNothingLeft is returned by Audition for a file so short that it has no
	// sample at the sample rate of the room, or that has none to begin with.
	ErrNothingLeft = errors.New("webdemo: the file is too short: no sample of it is left at the sample rate of the room")
	// ErrRoom is returned by Audition for a room without an impulse response, and for
	// a sample rate that is not positive.
	ErrRoom = errors.New("webdemo: an audition needs a file and an impulse response with their sample rates")
)

const (
	// convolutionOrder is the block length of the convolution as a power of two, the
	// largest that reverb.NewConvolutionReverb takes. The latency that it brings is
	// taken out, and it is the fastest: 0.5 s for 3 minutes at 48 kHz in a room of
	// 3 s, against 2.7 s with order 7.
	convolutionOrder = 13

	// The low-pass of toRate: 128 taps per sample at the lower of the two rates, and
	// a Kaiser window for 90 dB. It passes up to 0.905 of half the lower rate and
	// is down by 90 dB from 0.995 on.
	resampleTaps   = 128
	resampleCutoff = 0.95
	resampleBeta   = 9
	// resampleTerms limits both terms of the ratio of two rates, and by that the
	// filter to 1.3 million taps. It is the smallest limit that keeps the ratio of
	// all usual rates from 8 to 768 kHz exact (11.025 to 768 kHz is 10240/147). Any
	// other ratio is off by less than 0.01 %.
	resampleTerms = 10240
)

// Sound holds what the page plays of a split besides the recording and
// deconvolve.Result.Direct. All of it is on the time axis of the recording.
type Sound struct {
	// InRoom is Direct * IR[c] per channel c, the direct sound in the estimated room.
	// It is longer than the recording by the tail of the room. nil if no room was
	// taken out.
	InRoom [][]float64
	// Removed is channel 0 of the recording minus Direct, nil if no room was taken
	// out. There is none for channel 1: Direct is taken from channel 0, so that the
	// difference would mostly be that between the channels.
	Removed []float64
	// Gain is the factor, at most 1, for all of them, the recording and Direct
	// included, so that the level between them stays: 1 if no sample of any channel is
	// beyond ±1, else what brings the largest one to 1. The signals here are not
	// scaled.
	Gain float64
}

// Listen returns what the page plays of the split res of rec. It changes neither.
//
// Direct * IR[c] stands PreDelay[0] samples after channel c of the recording
// (deconvolve.Result). That many samples are cut from its start, which hold something
// only if channel 1 is the earlier one: its first 1.7 ms at most.
func Listen(rec Recording, res *deconvolve.Result) (*Sound, error) {
	out := &Sound{}
	played := rec.Channels

	if !math.IsInf(res.DRR, 1) {
		for _, h := range res.IR {
			x, err := convolve(res.Direct, h, res.PreDelay[0])
			if err != nil {
				return nil, err
			}

			out.InRoom = append(out.InRoom, x)
		}

		out.Removed = make([]float64, len(res.Direct))
		for i, v := range res.Direct {
			out.Removed[i] = rec.Channels[0][i] - v
		}

		played = append([][]float64{res.Direct, out.Removed}, rec.Channels...)
		played = append(played, out.InRoom...)
	}

	var err error

	out.Gain, err = commonGain(played)

	return out, err
}

// Auditioned is a dry file and the same file in a room.
type Auditioned struct {
	// Dry is the first channel of the file at the sample rate of the room.
	Dry []float64
	// InRoom is Dry * IR[c] per channel c of the room, from its first to its last
	// sample: what a convolution reverb makes of Dry with the file of the impulse
	// response. The direct path of channel c stands PreDelay[c] samples late in it.
	InRoom [][]float64
	// Gain is the factor for all of them, as in Sound.
	Gain float64
}

// Audition puts the first channel of file into a room, whose Channels are the impulse
// responses of deconvolve.Result.IR, direct paths included. It converts the file to the
// sample rate of the room and changes neither of its arguments.
func Audition(file, room Recording) (*Auditioned, error) {
	if len(file.Channels) == 0 || len(room.Channels) == 0 || file.SampleRate <= 0 || room.SampleRate <= 0 {
		return nil, ErrRoom
	}

	// Before the conversion, which would spread it.
	_, err := commonGain(file.Channels[:1])
	if err != nil {
		return nil, err
	}

	dry, err := toRate(file.Channels[0], file.SampleRate, room.SampleRate)
	if err != nil {
		return nil, err
	}

	if len(dry) == 0 {
		return nil, ErrNothingLeft
	}

	out := &Auditioned{Dry: dry}

	for _, h := range room.Channels {
		x, err := convolve(dry, h, 0)
		if err != nil {
			return nil, err
		}

		out.InRoom = append(out.InRoom, x)
	}

	out.Gain, err = commonGain(append([][]float64{dry}, out.InRoom...))

	return out, err
}

// convolve returns x * h without its first skip samples and with its whole tail:
// len(x) + len(h) − 1 − skip samples.
func convolve(x, h []float64, skip int) ([]float64, error) {
	r, err := reverb.NewConvolutionReverb(h, convolutionOrder)
	if err != nil {
		return nil, fmt.Errorf("webdemo: convolution: %w", err)
	}

	r.SetWetDry(1, 0)

	out := make([]float64, len(x)+len(h)-1-skip)
	block := make([]float64, 1<<convolutionOrder)

	// from is the place of the block in out.
	for from := -r.Latency() - skip; from < len(out); from += len(block) {
		at := from + r.Latency() + skip
		n := copy(block, x[min(at, len(x)):])
		clear(block[n:])

		err = r.ProcessInPlace(block)
		if err != nil {
			return nil, fmt.Errorf("webdemo: convolution: %w", err)
		}

		if from+len(block) > 0 {
			copy(out[max(from, 0):], block[max(-from, 0):])
		}
	}

	return out, nil
}

// toRate converts x from one sample rate in Hz to another. A sample at time t stands
// at time t, to within half a sample of the new rate.
//
// It takes the Resampler of dsp/resample and not its ResampleAligned, for two reasons
// (measured with v0.20.0). That function takes the rest of the delay of the filter, a
// part of a sample, out by linear interpolation, which costs up to 3 dB at half of the
// band whatever the filter: here the rest stays. And the default filter has 32 taps
// whatever the ratio, so that it passes what lies above the new band: from 768 to 3 kHz
// all of it. Here it grows with the ratio.
func toRate(x []float64, from, to int) ([]float64, error) {
	if from == to {
		return x, nil
	}

	in, out := float64(from), float64(to)

	r, err := resample.NewForRates(in, out,
		resample.WithTapsPerPhase(int(math.Ceil(resampleTaps*max(1, in/out)))),
		resample.WithCutoffScale(resampleCutoff),
		resample.WithKaiserBeta(resampleBeta),
		resample.WithMaxDenominator(int(resampleTerms/max(1, out/in))))
	if err != nil {
		return nil, fmt.Errorf("webdemo: from %d to %d Hz: %w", from, to, err)
	}

	up, down := r.Ratio()
	step := float64(down) / float64(up)
	delay := int(math.Round(r.GroupDelayOutput()))
	n := int(math.Round(float64(len(x)) / step))
	flush := make([]float64, int(math.Ceil(r.GroupDelayInput()+step))+1)
	y := make([]float64, r.PredictOutputLen(len(x)+len(flush)))

	written, err := r.ProcessInto(y, x)
	if err == nil {
		_, err = r.ProcessInto(y[written:], flush)
	}

	if err != nil {
		return nil, fmt.Errorf("webdemo: from %d to %d Hz: %w", from, to, err)
	}

	return y[delay : delay+n], nil
}

// commonGain returns Sound.Gain for the signals: a float32, as the page applies it, by
// which none of their samples leaves ±1. It returns ErrSample if one of them is no
// finite float32.
func commonGain(signals [][]float64) (float64, error) {
	peak := 0.0

	for _, x := range signals {
		for _, v := range x {
			// The built-in max keeps a NaN.
			peak = max(peak, math.Abs(v))
		}
	}

	// As the page has it.
	peak = float64(float32(peak))
	if math.IsNaN(peak) || math.IsInf(peak, 0) {
		return 0, ErrSample
	}

	if peak <= 1 {
		return 1, nil
	}

	gain := float32(1 / peak)
	if float64(gain)*peak > 1 {
		gain = math.Nextafter32(gain, 0)
	}

	return float64(gain), nil
}
