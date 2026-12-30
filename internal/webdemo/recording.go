package webdemo

import (
	"fmt"
	"slices"

	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/conv"
	"github.com/cwbudde/algo-dsp/dsp/core"
	"github.com/cwbudde/algo-dsp/dsp/signal"
)

const (
	// exampleRate is the lowest of the usual sample rates at which all eight
	// octave bands from 63 Hz to 8 kHz lie below half of it. Split takes about
	// half the time that it takes at 48 kHz.
	exampleRate = 24000
	// exampleSeconds is the length of the built-in recording.
	exampleSeconds = 4
	// exampleDRR is the direct-to-reverberant ratio in dB of its room.
	exampleDRR = 0.0
	// exampleSeed selects its noise.
	exampleSeed = 1
	// exampleLevel is the peak of the dry bursts, low enough that the
	// recording stays below 1.
	exampleLevel = 0.2
	// exampleNoise is the peak of the noise of the microphones.
	exampleNoise = 1e-4
)

// exampleT60 returns the reverberation time in seconds of the room of the
// built-in recording per octave band from 63 Hz to 8 kHz.
func exampleT60() []float64 {
	return []float64{0.9, 0.85, 0.8, 0.75, 0.7, 0.65, 0.55, 0.45}
}

// Recording is a recording of one source in one room.
type Recording struct {
	// SampleRate is the sample rate in Hz.
	SampleRate int
	// Channels holds the samples per channel.
	Channels [][]float64
}

// Example returns the built-in recording with one or two channels: 4 s at
// 24 kHz of white-noise bursts of 0.05 to 0.2 s with pauses of 0.5 to 0.9 s, in
// a room that package synth makes, with a DRR of 0 dB and a T60 that falls from
// 0.9 s at 63 Hz to 0.45 s at 8 kHz, and a little noise of the microphones.
// The two channels have independent reverberation and the same direct sound at
// the same time; the recording with one channel is channel 0 of the one with two.
//
// On Apple silicon with Go 1.27.1, Split takes 0.38 s on one channel and 0.56 s on
// two, and 0.83 s and 1.5 s in WebAssembly (node 24). The DRR and every T60 differ
// between the two by less than 1e-10, in dB and as a ratio.
//
// Every sample is a float32 value, so that it is the same after the way through a
// Float32Array. Equal calls give equal samples.
func Example(channels int) (*Recording, error) {
	h, err := exampleRoom(channels)
	if err != nil {
		return nil, err
	}

	dry, err := bursts()
	if err != nil {
		return nil, err
	}

	rec := &Recording{SampleRate: exampleRate}

	for c, ir := range h.Channels {
		wet, err := conv.Convolve(dry, ir)
		if err != nil {
			return nil, fmt.Errorf("webdemo: the built-in recording: %w", err)
		}

		hiss, err := noise(exampleSeed+2+int64(c), exampleNoise, len(dry))
		if err != nil {
			return nil, err
		}

		y := make([]float64, len(dry))
		for i := range y {
			y[i] = float64(float32(wet[i] + hiss[i]))
		}

		rec.Channels = append(rec.Channels, y)
	}

	return rec, nil
}

// exampleRoom returns the impulse response of the built-in recording.
func exampleRoom(channels int) (*synth.IR, error) {
	h, err := synth.Synthesize(
		synth.Params{SampleRate: exampleRate, T60: exampleT60(), DRR: exampleDRR},
		synth.Options{Channels: channels, Seed: exampleSeed, Calibration: synth.NoCalibration},
	)
	if err != nil {
		return nil, fmt.Errorf("webdemo: the room of the built-in recording: %w", err)
	}

	return h, nil
}

// ExampleTruth returns the room that the built-in recording was made in. rec has to be
// that recording, as Example returns it, so that its room is never taken for that of
// another one: anything else gives ErrTruth.
func ExampleTruth(rec Recording) (*Truth, error) {
	want, err := Example(len(rec.Channels))
	if err != nil {
		return nil, err
	}

	if rec.SampleRate != want.SampleRate || !slices.EqualFunc(rec.Channels, want.Channels, slices.Equal) {
		return nil, fmt.Errorf("%w: it is not the built-in one", ErrTruth)
	}

	h, err := exampleRoom(len(rec.Channels))
	if err != nil {
		return nil, err
	}

	truth := &Truth{IR: h.Channels, T60: exampleT60()}
	for range h.Channels {
		truth.PreDelay = append(truth.PreDelay, h.PreDelay)
	}

	return truth, nil
}

// bursts returns the dry source of the built-in recording.
func bursts() ([]float64, error) {
	x, err := noise(exampleSeed, exampleLevel, exampleSeconds*exampleRate)
	if err != nil {
		return nil, err
	}

	// Two draws in [-1, 1] per burst, more than there is room for.
	draws, err := noise(exampleSeed+1, 1, 4*exampleSeconds)
	if err != nil {
		return nil, err
	}

	samples := func(from, to, draw float64) int {
		return int((from + (to-from)*(draw+1)/2) * exampleRate)
	}

	at := 0
	for k := 0; k+1 < len(draws) && at < len(x); k += 2 {
		pause := samples(0.5, 0.9, draws[k])
		if k == 0 {
			pause = exampleRate / 10
		}

		clear(x[at:min(at+pause, len(x))])
		at += pause + samples(0.05, 0.2, draws[k+1])
	}

	return x, nil
}

// noise returns n samples of white noise in [-peak, peak].
func noise(seed int64, peak float64, n int) ([]float64, error) {
	g := signal.NewGeneratorWithOptions(
		[]core.ProcessorOption{core.WithSampleRate(exampleRate)}, signal.WithSeed(seed))

	x, err := g.WhiteNoise(peak, n)
	if err != nil {
		return nil, fmt.Errorf("webdemo: noise: %w", err)
	}

	return x, nil
}
