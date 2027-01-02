package joint

import (
	"errors"
	"fmt"
	"math"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-dsp/dsp/conv"
	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-vecmath"
)

// ErrOption is returned for an option out of range.
var ErrOption = errors.New("joint: option out of range")

const (
	// DefaultComponents is the default of Options.Components.
	DefaultComponents = 12
	// FreeSource, as Options.Components, leaves out the model of the source: its power is free in
	// every bin and frame.
	FreeSource = -1
	// DefaultIterations is the default of Options.Iterations.
	DefaultIterations = 20
	// DefaultMaxAttenuationDB is the default of Options.MaxAttenuationDB: a gain of 0.05.
	DefaultMaxAttenuationDB = 26.020599913279625

	// maxComponents bounds Options.Components.
	maxComponents = 1000

	// confirmedBands is the number of octave bands in which both estimators of the T60 have to
	// agree. One agrees by chance now and then: on the development set of bench in 2 of the 18
	// recordings of held chords with a room estimate, and no chord has two.
	confirmedBands = 2
	// unconfirmedAttenuationDB bounds the attenuation where nothing confirms that the decays are
	// those of a room, which is the case for held chords.
	unconfirmedAttenuationDB = 12.0

	// freeIterations is the number of updates with FreeSource. More of them fit the scatter of
	// single bins.
	freeIterations = 8
	// startIterations is the number of updates of the free source that the model starts from, and
	// modelIterations that of the updates of the model on it.
	startIterations, modelIterations = 4, 15

	// blockSeconds is the length of the blocks that a recording is fitted in, and aheadSeconds
	// what a block reads beyond its end: the reverberation that the source leaves there
	// says what the source was. A model of a few components does not hold for minutes.
	blockSeconds, aheadSeconds = 10.0, 2.0

	// earlySeconds is the time after the direct path up to which Band.Early reaches.
	earlySeconds = 0.15
)

// Options sets how a recording is split. The zero value selects the defaults, which were chosen on
// the development set of bench (TestJointDevelopment there).
type Options struct {
	// Components is the number of spectra that the power of the source is made of in every 10 s
	// of the recording, from 1 to 1000. Zero selects DefaultComponents, FreeSource no model.
	Components int
	// Weight selects the form of the cost (Mohammadiha and Doclo 2016). Zero is the integrated one: the
	// source is the model. A value between 0 and 1, both excluded, is the weighted one: the
	// source is free, and its distance from the model is a part of the cost with this share. It
	// must be 0 with FreeSource.
	Weight float64
	// Iterations is the number of updates of the source and its model. Zero selects
	// DefaultIterations, or 8 with FreeSource.
	Iterations int
	// MaxAttenuationDB is the largest attenuation of a bin in dB; positive, +Inf for no limit.
	// Zero selects DefaultMaxAttenuationDB. Where nothing confirms the room (see the package comment) it is 12 dB
	// at most.
	MaxAttenuationDB float64
	// Seed selects the noise of the impulse response, as deconvolve.Options.Seed does.
	Seed int64
}

// Band is what was found in one third octave.
type Band struct {
	// Centre is the centre of the band in Hz.
	Centre float64
	// Energy is the energy of the reverberation over that of the direct path, a ratio of energies,
	// as the events of channel 0 show it, and Expected the one that the room estimate gives the
	// band. They are equal where the recording holds no event in the band, and everywhere if nothing
	// confirms the room.
	Energy, Expected float64
	// Early holds the early power of the room in frames Result.LagSeconds apart, over that of
	// the direct path: value m is what a sound leaves m frames after itself, up to 150 ms. Value 0 is the
	// reverberation in the frame of the sound itself, without the direct path, which is 1.
	Early []float64
}

// Result is a recording split into the direct sound and an impulse response, by definition A of
// docs/research.md §3.
type Result struct {
	// SampleRate is the sample rate in Hz of Direct and IR.
	SampleRate int
	// Direct is ŝ: channel 0 of the recording with every bin of every frame lowered to the share
	// that the model gives the direct sound. It has the length and the time axis of that channel. As in
	// deconvolve.Result, it is then lowered as a whole until Direct * IR[0] has the energy of
	// channel 0 (both without their mean), and never raised.
	Direct []float64
	// IR is ĥ, one impulse response per channel, all of equal length, with the direct path
	// included: 1.0 at PreDelay[0] in channel 0, the level of channel 1 over that of channel 0 at
	// PreDelay[1], and 0 before it. It is the response of deconvolve.Split with every
	// third octave of what follows the direct path scaled from Band.Expected to Band.Energy. The
	// decay times stay, and so do the directions of no reflection: none is found.
	IR [][]float64
	// PreDelay is the sample of the direct path in each channel of IR, as in deconvolve.Result.
	PreDelay []int
	// Bands holds what was found per third octave, low to high. It is empty without a room.
	Bands []Band
	// LagSeconds is the time between two values of Band.Early.
	LagSeconds float64
	// Confirmed says that both estimators of the T60 agree (params.FusedBand.Confidence above 0) in
	// two octave bands or more. Without that the decays may be those of the source: the bands then keep what the room estimate gives them, at the end of its interval
	// that removes least, the attenuation is limited to 12 dB, and IR stays that of deconvolve.Split,
	// which is made with the middle of that interval.
	Confirmed bool
	// Room is the estimate that the split rests on.
	Room *params.RoomEstimate
}

// Split splits a recording y of one source in one room, with one or two channels of equal length,
// into the direct sound of channel 0 and one impulse response per channel, without knowing either
// (definition A of docs/research.md §3: the direct path of channel 0 is exactly 1.0 at PreDelay[0]).
// See the package comment for the method.
//
// If the recording gives no room estimate (Room.Status is not params.StatusOK), that is no error:
// Direct is then a copy of channel 0, and every channel of IR is a unit impulse of one sample.
//
// It returns the errors of deconvolve.Split for the recording, and ErrOption. It does not change y
// and is safe for concurrent use. Equal input gives equal output.
func Split(y [][]float64, sampleRate int, opts Options) (*Result, error) {
	// Before the estimate, which takes most of the time of a wrong call.
	_, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	room, err := params.EstimateRoom(y, sampleRate, params.T60Options{})
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	return SplitRoom(y, sampleRate, room, opts)
}

// SplitRoom is Split with a room estimate that the caller has, from params.EstimateRoom of the same
// recording. It returns the errors of deconvolve.SplitRoom for an estimate that does not fit, and
// otherwise what Split returns. With the same estimate, a recording scaled by a power of two gives Direct
// scaled by it and the same IR. The estimate itself depends a little on the level.
func SplitRoom(y [][]float64, sampleRate int, room *params.RoomEstimate, opts Options) (*Result, error) {
	opts, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	// The response is that of deconvolve.Split. An Amount of 0 leaves the direct sound alone.
	none := 0.0

	split, err := deconvolve.SplitRoom(y, sampleRate, room, deconvolve.Options{Dereverb: dereverb.Options{Amount: &none}, Seed: opts.Seed})
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	res := &Result{SampleRate: sampleRate, Direct: split.Direct, IR: split.IR, PreDelay: split.PreDelay, Room: room}

	parameters, ok := dereverb.FromEstimate(room)
	if !ok {
		return res, nil
	}

	// A peak between 0.5 and 1 keeps the powers in range at any level.
	_, exponent := math.Frexp(vecmath.MaxAbs(res.Direct))
	gainstage.Scale(res.Direct, -exponent)

	err = res.split(parameters, split.DRR, opts)
	if err != nil {
		return nil, err
	}

	gainstage.Scale(res.Direct, exponent)

	return res, nil
}

// resolve validates the options and fills in the defaults.
func (o Options) resolve() (Options, error) {
	if o.Components == 0 {
		o.Components = DefaultComponents
	}

	if o.Iterations == 0 {
		o.Iterations = DefaultIterations
		if o.Components == FreeSource {
			o.Iterations = freeIterations
		}
	}

	if o.MaxAttenuationDB == 0 {
		o.MaxAttenuationDB = DefaultMaxAttenuationDB
	}

	switch {
	case o.Components != FreeSource && (o.Components < 1 || o.Components > maxComponents):
		return o, fmt.Errorf("%w: %d components", ErrOption, o.Components)
	case !(o.Weight >= 0 && o.Weight < 1):
		return o, fmt.Errorf("%w: weight %g outside 0 to 1", ErrOption, o.Weight)
	case o.Weight > 0 && o.Components == FreeSource:
		return o, fmt.Errorf("%w: a weight of %g without a model", ErrOption, o.Weight)
	case o.Iterations < 0:
		return o, fmt.Errorf("%w: %d iterations", ErrOption, o.Iterations)
	case !(o.MaxAttenuationDB > 0):
		return o, fmt.Errorf("%w: largest attenuation of %g dB", ErrOption, o.MaxAttenuationDB)
	}

	return o, nil
}

// split finds the energies of the bands, attenuates res.Direct, which holds channel 0, and scales the bands of res.IR. drr
// is the ratio in dB that res.IR was made with.
func (res *Result) split(room dereverb.Room, drr float64, opts Options) error {
	res.Confirmed = confirmed(res.Room)

	attenuation := opts.MaxAttenuationDB
	if !res.Confirmed {
		room.DRR = res.Room.EnergyRatio.High
		attenuation = math.Min(attenuation, unconfirmedAttenuationDB)
	}

	stage, err := gainstage.Options{
		MaxAttenuationDB: attenuation, Rule: restoration.GainWiener,
		NeighbourWeight: gainstage.NoSmoothing, RiseSeconds: gainstage.NoSmoothing,
	}.Resolve(room.SampleRate)
	if err != nil {
		return fmt.Errorf("joint: %w", err)
	}

	centres := thirdOctaves(room.SampleRate)
	expected := expectedEnergies(room, room.DRR, centres)
	energies := expected

	if res.Confirmed {
		energies, err = findEnergies(res.Direct, room, centres, expected)
		if err != nil {
			return err
		}
	}

	of := bandOfBins(stage.NFFT, room.SampleRate, len(centres))
	filter := newRoomFilter(room, energies, of, stage.NFFT, stage.Hop)
	res.fillBands(room, stage, centres, energies, expected)

	recording := append([]float64(nil), res.Direct...)

	err = attenuate(res.Direct, stage, filter, room.SampleRate, opts)
	if err != nil {
		return err
	}

	if res.Confirmed {
		// Where the ratio had to be raised for the response, it starts from there.
		err = res.scaleBands(energies, expectedEnergies(room, drr, centres))
		if err != nil {
			return err
		}
	}

	return res.matchLevel(recording)
}

// confirmed reports whether both estimators of the T60 agree in at least confirmedBands octave bands,
// each in one channel or the other.
func confirmed(room *params.RoomEstimate) bool {
	n := 0

	for b := range room.T60[0].Bands {
		for _, channel := range room.T60 {
			if channel.Bands[b].Confidence > 0 {
				n++

				break
			}
		}
	}

	return n >= confirmedBands
}

// fillBands sets Bands and LagSeconds.
func (res *Result) fillBands(room dereverb.Room, stage gainstage.Config, centres, energies, expected []float64) {
	// One bin per third octave, at its centre.
	of := make([]int, len(centres))
	for b := range of {
		of[b] = b
	}

	res.LagSeconds = float64(stage.Hop) / float64(room.SampleRate)

	for b, f := range centres {
		one := dereverb.Room{SampleRate: room.SampleRate, T60: []float64{decayTime(room, f)}}
		h := newRoomFilter(one, energies[b:b+1], []int{0}, stage.NFFT, stage.Hop)
		band := Band{Centre: f, Energy: energies[b], Expected: expected[b], Early: []float64{h.now[0] - 1}}

		for m, v := 1, h.next[0]; float64(m)*res.LagSeconds <= earlySeconds; m++ {
			band.Early = append(band.Early, v)
			v *= h.decay[0]
		}

		res.Bands = append(res.Bands, band)
	}
}

// attenuate lowers every bin of every frame of x to the share of the direct sound in the model
// of the recording: the power of the source over that of the source in the room.
func attenuate(x []float64, stage gainstage.Config, room *roomFilter, sampleRate int, opts Options) error {
	shares, err := directShares(x, stage, room, sampleRate, opts)
	if err != nil {
		return err
	}

	frame := 0

	// Under the Wiener rule the gain is 1 less the share of the interference.
	err = stage.Apply(x, func(late []float64, _ []complex128, power []float64) error {
		for k, v := range power {
			late[k] = v * (1 - float64(shares[frame][k]))
		}

		frame++

		return nil
	})
	if err != nil {
		return fmt.Errorf("joint: %w", err)
	}

	return nil
}

// directShares returns the share of the direct sound in the power of every frame and bin of x. The
// recording is fitted in blocks. Each starts from the reverberation that the one before leaves, and
// reads ahead.
func directShares(x []float64, stage gainstage.Config, room *roomFilter, sampleRate int, opts Options) ([][]float32, error) {
	transform, err := stage.Transform()
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	rate := float64(sampleRate) / float64(stage.Hop)
	frames := transform.FrameCount(len(x))
	blocks := max(1, int(math.Round(float64(frames)/(blockSeconds*rate))))
	ahead := int(math.Ceil(aheadSeconds * rate))

	shares := make([][]float32, 0, frames)
	carried := make([]float64, stage.Gain.Bins)
	nothing := make([]float64, stage.Gain.Bins)
	bins := make([]complex128, stage.Gain.Bins)

	for b := range blocks {
		from, to := b*frames/blocks, (b+1)*frames/blocks
		power := matrix(min(frames, to+ahead)-from, stage.Gain.Bins)

		for l, row := range power {
			err = transform.FrameInto(bins, x, from+l)
			if err != nil {
				return nil, fmt.Errorf("joint: %w", err)
			}

			for k, c := range bins {
				row[k] = float64(real(c)*real(c)) + imag(c)*imag(c)
			}
		}

		source, model, err := fitBlock(power, room, carried, opts)
		if err != nil {
			return nil, err
		}

		for l := range to - from {
			row := make([]float32, stage.Gain.Bins)

			for k := range row {
				row[k] = 1
				if source != nil && model[l][k] > 0 {
					row[k] = float32(source[l][k] / model[l][k])
				}
			}

			shares = append(shares, row)

			if source == nil {
				room.advance(carried, nothing)
			} else {
				room.advance(carried, source[l])
			}
		}
	}

	return shares, nil
}

// fitBlock returns the power of the source and of the source in the room in a block of frames, both nil for
// silence. carried is the reverberation that earlier frames leave in the first one.
func fitBlock(power [][]float64, room *roomFilter, carried []float64, opts Options) (source, model [][]float64, err error) {
	f := newFit(power, room, carried)
	if f == nil {
		return nil, nil, nil
	}

	if opts.Components == FreeSource {
		f.free(opts.Iterations)
	} else {
		f.free(startIterations)

		m, err := newModel(f.x, opts.Components, modelIterations, 1)
		if err != nil {
			return nil, nil, err
		}

		if opts.Weight > 0 {
			f.weighted(m, opts.Weight, opts.Iterations)
		} else {
			f.integrated(m, opts.Iterations)
		}
	}

	f.room.forward(f.v, f.x, f.carried)

	return f.x, f.v, nil
}

// matchLevel lowers Direct so that Direct * IR[0] has the energy of the recording.
func (res *Result) matchLevel(recording []float64) error {
	z, err := conv.Convolve(centred(res.Direct), res.IR[0][res.PreDelay[0]:])
	if err != nil {
		return fmt.Errorf("joint: %w", err)
	}

	y := centred(recording)

	want, got := vecmath.DotProduct(y, y), vecmath.DotProduct(z, z)
	if got > want {
		vecmath.ScaleBlockInPlace(res.Direct, math.Sqrt(want/got))
	}

	return nil
}

// centred returns x without its mean.
func centred(x []float64) []float64 {
	mean := vecmath.Sum(x) / float64(len(x))
	z := make([]float64, len(x))

	for i, v := range x {
		z[i] = v - mean
	}

	return z
}
