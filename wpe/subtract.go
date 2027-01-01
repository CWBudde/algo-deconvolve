package wpe

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-vecmath"
)

// ErrChannels is returned for channels of different length.
var ErrChannels = errors.New("wpe: the channels differ in length")

const (
	// DefaultSubtractFrameSeconds is the default of SubtractOptions.FrameSeconds.
	DefaultSubtractFrameSeconds = 8192.0 / 48000
	// DefaultSubtractFilterSeconds is the default of SubtractOptions.FilterSeconds.
	DefaultSubtractFilterSeconds = 1.0
	// DefaultShape is the default of SubtractOptions.Shape.
	DefaultShape = 0.25
	// DefaultModelFrameSeconds is the default of SubtractOptions.FrameSeconds with
	// SubtractOptions.Components.
	DefaultModelFrameSeconds = 16384.0 / 48000
	// DefaultModelShape is the default of SubtractOptions.Shape with
	// SubtractOptions.Components.
	DefaultModelShape = 0.25
	// DefaultIterations is the default of SubtractOptions.Iterations.
	DefaultIterations = 1
	// DefaultSubtractLoading is the default of SubtractOptions.Loading.
	DefaultSubtractLoading = 1e-5
	// LowHz is the frequency in Hz below which SubtractOptions.LowFilterSeconds
	// applies.
	LowHz = 500.0

	// maxIterations and maxComponents bound the time.
	maxIterations, maxComponents = 100, 1000
)

// SubtractOptions sets how the reverberation is predicted and how much of the
// prediction is subtracted. The zero value selects the defaults, which were chosen
// together on the development set of bench, one set for one channel and for several.
type SubtractOptions struct {
	// Amount scales the prediction that is subtracted, from 0 to 1. 1 subtracts all
	// of it; at 0 the output equals the input sample for sample. nil selects 1.
	// It is a pointer for the reason given at Options.Amount.
	Amount *float64
	// FrameSeconds is the length of a frame in seconds, rounded to the nearest power
	// of two in samples, with a hop of a quarter of it. Zero selects
	// DefaultSubtractFrameSeconds, and with Components DefaultModelFrameSeconds, twice as
	// much.
	FrameSeconds float64
	// DelaySeconds is the time between a frame and the latest one it is predicted
	// from, rounded to the nearest hop, at least one and at most 512 hops. What
	// arrives within it is kept. Zero selects three hops, three quarters of a
	// frame: 128 ms, and 256 ms with the default frame of Components; with a shorter delay the direct sound is predicted from the samples that
	// the frames share.
	DelaySeconds float64
	// FilterSeconds is the time that the frames span that a prediction is made
	// from, rounded to the nearest hop, at least one and at most 512 hops. A short
	// recording gets a shorter filter: one coefficient per 8 frames, over all
	// channels. The memory grows with the square of the filter times the square of the
	// number of channels, and equations that would need more than 1 GiB are out of
	// range. Zero selects DefaultSubtractFilterSeconds, or the longest filter below it
	// that is in range for the frame, the number of channels and the sample rate. One
	// coefficient per channel is in range for up to 90 channels at 48 kHz, and for 63 with
	// the default frame of Components.
	FilterSeconds float64
	// LowFilterSeconds takes the place of FilterSeconds below LowHz. A shorter filter
	// there is one way to keep more of low notes that are held
	// (docs/research.md §5.2); on the development set of bench it did not raise the
	// number of recordings that improve. Zero selects FilterSeconds.
	LowFilterSeconds float64
	// Shape is the p of the weights, from 0 to 2: a frame of a bin counts with
	// max(power, floor)^(p/2 − 1), where the power is that of the frame after the
	// subtraction. 0 is the Gaussian source whose variance changes from frame to frame,
	// the original weighted prediction error; 1 is the Laplacian one; 2 counts every
	// frame alike, as Suppress does. Quiet frames count more the smaller it is:
	// that keeps notes followed by a pause, and removes less of the
	// reverberation. nil selects DefaultShape, and with Components DefaultModelShape. It
	// is a pointer because 0 is a value of its own.
	Shape *float64
	// Components switches on a model of the source and is the number of spectra in it, up
	// to 1000: the power that a weight is worked out from is then not that of the frame but
	// that of a sum of so many spectra, each with a level per frame, which is fitted to the
	// whole recording (Jukić, Mohammadiha et al. 2015). 0 is no model. It is meant for held
	// chords in a room, does harm where there is none, and gains little over the same
	// frame without it: read the section on the source model in the package comment first. 60
	// was chosen on recordings of 12 s. Take some 5 per second of the recording, which reaches
	// 1000 at 200 s: with one per second it does more harm than no model, and with 1.5 it
	// was about as good. A source that so few spectra do not describe
	// loses more of itself.
	//
	// The model takes most of the time of Subtract, and it needs memory that
	// grows with the recording: a recording for which it would need more than 2 GiB, of
	// some 11 minutes at 48 kHz, is an error (ErrOption).
	Components int
	// Iterations is the number of times that the weights are worked out and the
	// filters fitted to them, from 1 to 100. The first weights are those of the
	// recording as it is. The time grows with it. Zero selects DefaultIterations.
	Iterations int
	// Loading is added to the diagonal of the weighted normal equations of a bin, as
	// a share of the mean of that diagonal, from 1e-9 to 1. Zero selects
	// DefaultSubtractLoading.
	Loading float64
}

// subtraction holds validated options.
type subtraction struct {
	model

	amount    float64
	nfft, hop int
}

// resolve validates the options and fills in the defaults.
func (o SubtractOptions) resolve(sampleRate, channels int) (subtraction, error) {
	frame, shape := DefaultSubtractFrameSeconds, DefaultShape
	if o.Components > 0 {
		frame, shape = DefaultModelFrameSeconds, DefaultModelShape
	}

	stage, err := gainstage.Options{
		Amount:       o.Amount,
		FrameSeconds: gainstage.OrDefault(o.FrameSeconds, frame),
	}.Resolve(sampleRate)
	if err != nil {
		return subtraction{}, fmt.Errorf("%w: %w", ErrOption, err)
	}

	hop := float64(stage.Hop) / float64(sampleRate)
	bins := stage.Gain.Bins
	filter := gainstage.OrDefault(o.FilterSeconds, DefaultSubtractFilterSeconds)
	delay := math.Round(gainstage.OrDefault(o.DelaySeconds, defaultDelay*hop) / hop)
	taps := math.Round(filter / hop)
	low := math.Round(gainstage.OrDefault(o.LowFilterSeconds, filter) / hop)
	loading := gainstage.OrDefault(o.Loading, DefaultSubtractLoading)

	edge := min(int(math.Ceil(LowHz*float64(stage.NFFT)/float64(sampleRate))), bins)

	// The default filter is one that is in range, down to one coefficient per channel.
	if o.FilterSeconds == 0 {
		for taps = math.Min(taps, maxTaps); ; taps-- {
			if o.LowFilterSeconds == 0 {
				low = taps
			}

			if taps <= 1 || !(equationValues(channels, edge, low)+equationValues(channels, bins-edge, taps) > maxValues) {
				break
			}
		}
	}

	iterations := o.Iterations

	if o.Shape != nil {
		shape = *o.Shape
	}

	if iterations == 0 {
		iterations = DefaultIterations
	}

	values := equationValues(channels, edge, low) + equationValues(channels, bins-edge, taps)

	switch {
	case !(delay >= 1 && delay <= maxDelay):
		return subtraction{}, fmt.Errorf("%w: a delay of %g frames, want 1 to %d", ErrOption, delay, maxDelay)
	case !(taps >= 1 && taps <= maxTaps):
		return subtraction{}, fmt.Errorf("%w: a filter of %g frames, want 1 to %d", ErrOption, taps, maxTaps)
	case !(low >= 1 && low <= maxTaps):
		return subtraction{}, fmt.Errorf("%w: a filter of %g frames at low frequencies, want 1 to %d", ErrOption, low, maxTaps)
	case values > maxValues:
		return subtraction{}, fmt.Errorf("%w: a filter of %g frames for %d bins and %d channels needs more than 1 GiB", ErrOption, taps, bins, channels)
	case !(shape >= 0 && shape <= 2):
		return subtraction{}, fmt.Errorf("%w: a shape of %g, want 0 to 2", ErrOption, shape)
	case o.Components < 0 || o.Components > maxComponents:
		return subtraction{}, fmt.Errorf("%w: %d components, want 0 to %d", ErrOption, o.Components, maxComponents)
	case iterations < 1 || iterations > maxIterations:
		return subtraction{}, fmt.Errorf("%w: %d iterations, want 1 to %d", ErrOption, iterations, maxIterations)
	case !(loading >= minLoading && loading <= maxLoading):
		return subtraction{}, fmt.Errorf("%w: a loading of %g, want %g to %g", ErrOption, loading, minLoading, maxLoading)
	}

	s := subtraction{amount: stage.Amount, nfft: stage.NFFT, hop: stage.Hop, model: model{
		channels: channels, bins: bins, delay: int(delay), shape: shape, iterations: iterations, loading: loading,
		source: lowRank{o.Components},
		bands:  []band{{0, edge, int(low)}, {edge, bins, int(taps)}},
	}}

	if edge == bins {
		s.bands = s.bands[:1]
	}

	return s, nil
}

// equationValues returns the number of values that normal holds for the given number of
// bins and of coefficients per channel: a matrix and a right-hand side per channel for each bin.
func equationValues(channels, bins int, taps float64) float64 {
	order := float64(channels) * taps

	return float64(bins) * order * (order + float64(channels))
}

// limit shortens the filters for a recording of the given number of frames, so that
// there are framesPerTap of them per coefficient, and reports whether any
// coefficient is left.
func (s *subtraction) limit(frames int) bool {
	most := (frames - s.delay) / (framesPerTap * s.channels)

	for b := range s.bands {
		s.bands[b].taps = min(s.bands[b].taps, most)
	}

	return most >= 1
}

// Subtract returns the channels of a recording without the part of each that is
// predictable from the past of all of them, by the weighted prediction error method that
// the package comment describes: new slices of the same length on the same time axis. It
// does not change channels.
//
// What it aims at is the direct sound with the early reflections that arrive within
// SubtractOptions.DelaySeconds, definition B of docs/research.md §3, in every channel with the level
// and the delay that it has there. It works from the recording alone and does not find
// out whether there is a room: a tone that is held until the recording ends is removed
// almost whole (see the package comment).
//
// Silence stays silence. A silent channel and a copy of another one add nothing to the
// prediction, but they count as channels where the filter is shortened for a short
// recording, so leave them out. A recording that is too short for one coefficient per channel, of
// fewer than 3 + 8 frames per channel at the default delay, comes back unchanged.
//
// It fails without a channel or a sample (ErrEmpty), for channels of different length
// (ErrChannels), NaN or Inf (ErrNonFinite), a sample rate that is not positive
// (ErrSampleRate) and options out of range (ErrOption), also those that a low sample
// rate or, with SubtractOptions.Components, a long recording makes so. It keeps no state and may be called from several goroutines at
// once. Equal input gives equal output, and a recording scaled by a power of two gives the
// output scaled by it, as long as neither leaves the range of a float64: the output can have a
// larger peak than the input.
func Subtract(channels [][]float64, sampleRate int, opts SubtractOptions) ([][]float64, error) {
	peak, err := checkChannels(channels, sampleRate)
	if err != nil {
		return nil, err
	}

	s, err := opts.resolve(sampleRate, len(channels))
	if err != nil {
		return nil, err
	}

	out := make([][]float64, len(channels))
	for c, x := range channels {
		out[c] = append([]float64(nil), x...)
	}

	transform, err := stft.New(s.nfft, s.hop)
	if err != nil {
		return nil, fmt.Errorf("wpe: %w", err)
	}

	count := transform.FrameCount(len(out[0]))

	// Here and not in resolve, because it depends on the length of the recording.
	if values := modelValues(s.source.components, count, s.bins); s.source.components > 0 && values > maxModelValues {
		return nil, fmt.Errorf("%w: a source model of %d frames of %d bins needs %.2f GiB, more than 2", ErrOption, count, s.bins, values/(1<<27))
	}

	if s.amount == 0 || peak == 0 || !s.limit(count) {
		return out, nil
	}

	// A peak between 0.5 and 1 keeps the powers in range at any level.
	_, exponent := math.Frexp(peak)
	for _, x := range out {
		gainstage.Scale(x, -exponent)
	}

	read := s.frames(out, transform)

	f, err := s.estimate(read)
	if err != nil {
		return nil, fmt.Errorf("wpe: %w", err)
	}

	late, err := s.prediction(f, read, transform, len(out[0]))
	if err != nil {
		return nil, fmt.Errorf("wpe: %w", err)
	}

	for c, x := range channels {
		gainstage.Scale(late[c], exponent)

		for i, v := range x {
			out[c][i] = v - s.amount*late[c][i]
		}
	}

	return out, nil
}

// checkChannels validates the recording and returns its peak over all channels.
func checkChannels(channels [][]float64, sampleRate int) (float64, error) {
	if len(channels) == 0 || len(channels[0]) == 0 {
		return 0, ErrEmpty
	}

	peak := 0.0

	for c, x := range channels {
		if len(x) != len(channels[0]) {
			return 0, fmt.Errorf("%w: channel %d has %d samples, channel 0 has %d", ErrChannels, c, len(x), len(channels[0]))
		}

		for i, v := range x {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return 0, fmt.Errorf("%w: channel %d, sample %d", ErrNonFinite, c, i)
			}
		}

		peak = math.Max(peak, vecmath.MaxAbs(x))
	}

	if sampleRate <= 0 {
		return 0, fmt.Errorf("%w: %d Hz", ErrSampleRate, sampleRate)
	}

	return peak, nil
}

// frames returns the frames of the channels x as transform makes them.
func (s *subtraction) frames(x [][]float64, transform *stft.STFT) frames {
	frame := make([]complex128, s.channels*s.bins)

	return func(visit func([]complex128) error) error {
		for i := range transform.FrameCount(len(x[0])) {
			for c := range x {
				err := transform.FrameInto(frame[c*s.bins:(c+1)*s.bins], x[c], i)
				if err != nil {
					return err
				}
			}

			err := visit(frame)
			if err != nil {
				return err
			}
		}

		return nil
	}
}

// prediction returns the predicted reverberation of every channel as a signal of the
// given length.
func (s *subtraction) prediction(f *filters, read frames, transform *stft.STFT, length int) ([][]float64, error) {
	out, inverse := make([][]float64, s.channels), make([]*stft.InverseStream, s.channels)

	for c := range out {
		out[c] = make([]float64, length)

		var err error

		inverse[c], err = transform.InverseStream(int64(length))
		if err != nil {
			return nil, err
		}
	}

	emit := func(c int) func(int64, []float64) error {
		return func(at int64, block []float64) error {
			copy(out[c][at:], block)

			return nil
		}
	}
	before, late := s.past(), make([]complex128, s.channels*s.bins)

	err := read(func(frame []complex128) error {
		f.predict(late, before)
		before.push(frame)

		for c := range out {
			err := inverse[c].ProcessFrame(late[c*s.bins:(c+1)*s.bins], emit(c))
			if err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	for c := range out {
		for done := false; !done; {
			done, err = inverse[c].FinishStep(1<<16, emit(c))
			if err != nil {
				return nil, err
			}
		}
	}

	return out, nil
}
