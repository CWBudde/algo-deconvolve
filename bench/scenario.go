package bench

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/core"
	"github.com/cwbudde/algo-dsp/dsp/signal"
	algofft "github.com/cwbudde/algo-fft"
)

// Scenario describes one case of the bench: a dry signal, an impulse response
// and a noise level. At most one of Tail and Room is set; with neither, the
// impulse response is a unit impulse and the scenario is the dry control.
type Scenario struct {
	// Name identifies the scenario in reports. Grid gives unique names.
	Name string
	// Dry describes the dry signal. Its sample rate is the sample rate of
	// the scenario; Tail and Room must agree with it.
	Dry DryConfig
	// DryFile, if not empty, is a WAV file that replaces the synthetic dry
	// signal (see LoadDry). Of Dry, only SampleRate and Duration then apply.
	DryFile string
	Tail    *TailConfig
	Room    *RoomConfig
	// SNR is the signal-to-noise ratio in dB: the mean power of the
	// reverberant signal of channel 0 over the mean power of the noise, both
	// over the whole length of the observation, silence included. Every
	// channel gets noise of the same power. +Inf gives no noise.
	SNR float64
	// Seed selects the noise. It does not change the dry signal or the
	// impulse response, which have seeds of their own.
	Seed int64
}

// Case is a generated scenario: the ground truth and the observation
//
//	Y[c] = S * H.Channels[c] + Noise[c]
//
// with S the dry signal as it leaves the source and H normalised as described
// at IR (definition A of docs/research.md §3).
type Case struct {
	Scenario   Scenario
	SampleRate int
	// S is the dry signal.
	S []float64
	// H is the impulse response, with one or two channels.
	H *IR
	// Y is the observation per channel, of length len(S) + H.Len() − 1.
	Y [][]float64
	// Noise is the additive noise per channel, of the length of Y.
	Noise [][]float64
}

// Generate renders the scenario. Equal scenarios give equal samples.
func (sc Scenario) Generate() (*Case, error) {
	fs := sc.Dry.SampleRate

	switch {
	case sc.Tail != nil && sc.Room != nil:
		return nil, errors.New("bench: a scenario has a tail or a room, not both")
	case sc.Tail != nil && sc.Tail.SampleRate != fs:
		return nil, fmt.Errorf("bench: tail sample rate %d differs from the dry signal's %d", sc.Tail.SampleRate, fs)
	case sc.Room != nil && sc.Room.SampleRate != fs:
		return nil, fmt.Errorf("bench: room sample rate %d differs from the dry signal's %d", sc.Room.SampleRate, fs)
	}

	var (
		s   []float64
		h   *IR
		err error
	)

	if sc.DryFile != "" {
		s, err = LoadDry(sc.DryFile, fs, sc.Dry.Duration)
	} else {
		s, err = Dry(sc.Dry)
	}

	if err != nil {
		return nil, err
	}

	switch {
	case sc.Tail != nil:
		h, err = PolackIR(*sc.Tail)
	case sc.Room != nil:
		h, err = RoomIR(*sc.Room)
	default:
		h = &IR{SampleRate: fs, Channels: [][]float64{{1}}, PreDelay: []int{0}}
	}

	if err != nil {
		return nil, err
	}

	c, err := Mix(s, h, sc.SNR, sc.Seed)
	if err != nil {
		return nil, err
	}

	c.Scenario = sc

	return c, nil
}

// Mix convolves the dry signal s with every channel of h and adds white noise
// (uniformly distributed, independent between channels) at the given SNR in
// dB, as defined at Scenario.SNR. It is the last step of Scenario.Generate and
// can be used directly for material from elsewhere.
func Mix(s []float64, h *IR, snr float64, seed int64) (*Case, error) {
	switch {
	case len(s) == 0:
		return nil, errors.New("bench: the dry signal is empty")
	case h == nil:
		return nil, errors.New("bench: the impulse response is nil")
	case math.IsNaN(snr) || math.IsInf(snr, -1):
		return nil, errors.New("bench: SNR must be a number or +Inf")
	}

	err := h.validate()
	if err != nil {
		return nil, err
	}

	c := &Case{SampleRate: h.SampleRate, S: s, H: h}
	length := len(s) + h.Len() - 1
	noisePower := 0.0

	for ch, taps := range h.Channels {
		y := make([]float64, length)

		if len(taps) == 1 {
			// A single tap needs no FFT, and the dry control stays exact.
			for i, v := range s {
				y[i] = v * taps[0]
			}
		} else {
			err = algofft.ConvolveReal64(y, s, taps)
			if err != nil {
				return nil, fmt.Errorf("bench: convolve channel %d: %w", ch, err)
			}
		}

		if ch == 0 {
			noisePower = energy(y) / float64(length) * math.Pow(10, -snr/10)
		}

		noise := make([]float64, length)

		if noisePower > 0 {
			gen := signal.NewGeneratorWithOptions(
				[]core.ProcessorOption{core.WithSampleRate(float64(h.SampleRate))},
				// 2·seed + channel: no channel of one seed shares its
				// noise with a channel of the next seed.
				signal.WithSeed(2*seed+int64(ch)),
			)

			noise, err = gen.WhiteNoise(1, length)
			if err != nil {
				return nil, fmt.Errorf("bench: generate noise: %w", err)
			}

			gain := math.Sqrt(noisePower * float64(length) / energy(noise))
			for i := range noise {
				noise[i] *= gain
				y[i] += noise[i]
			}
		}

		c.Y = append(c.Y, y)
		c.Noise = append(c.Noise, noise)
	}

	return c, nil
}

// GridSampleRate is the sample rate in Hz of the scenarios of Grid.
const GridSampleRate = 48000

const (
	// gridDuration is the length in seconds of the dry signals of Grid.
	gridDuration = 10.0
	// gridPreDelay is the pre-delay in samples of the tails of Grid (5 ms).
	gridPreDelay = 240
	// The centre of the grid: every axis is varied alone from here.
	gridT60 = 0.6
	gridDRR = 0.0
	gridSNR = 40.0
	// hallScattering is the scattering coefficient of the walls of the
	// halls of Grid.
	hallScattering = 0.5
)

// Grid returns the committed scenarios of the bench: 138 cases at 48 kHz, each
// with a dry signal of 10 s. Nothing is rendered until Scenario.Generate is
// called.
//
// Every axis is varied alone around the centre T60 = 0.6 s, DRR = 0 dB,
// SNR = 40 dB, and every condition is combined with all six dry kinds:
//   - Polack tails with T60 = 0.3, 0.6, 1.2, 2 and 3 s, equal in all bands;
//   - DRR = −5, 0, +5 and +10 dB;
//   - SNR = 10, 20, 30, 40 and 60 dB;
//   - one tail whose T60 falls from 0.72 s at 63 Hz to 0.42 s at 8 kHz;
//   - the dry control without a room, at 40 dB SNR;
//   - a shoebox room of 6 × 4.5 × 2.8 m with damped and with live walls, the
//     microphone 0.5 m and 2.7 m from the source, and a spaced pair of two
//     microphones 0.3 m apart at 2.7 m. Their walls scatter little (0.1),
//     and their decay is slower than Eyring's formula predicts;
//   - three halls with scattering walls (0.5) and a T60 of 1.2, 2 and 3 s by
//     Eyring's formula with the air term, as the mean of the 500 Hz and the
//     1 kHz band: 10 × 7 × 5 m, 20 × 14 × 9 m and 32 × 20 × 14 m, with one
//     microphone 4.5 m, 7.8 m and 9.9 m from the source.
//
// The reverberation time and the DRR of the rooms follow from the geometry
// and are measured from Case.H. Above 1 kHz the air shortens the decay of
// every room (see RoomConfig.EyringT60), so a hall of 3 s has about 2 s at
// 4 kHz and 1 s at 8 kHz. The scenarios of the halls come last; the others
// keep their order and their seeds.
func Grid() []Scenario {
	type condition struct {
		name string
		tail *TailConfig
		room *RoomConfig
		snr  float64
	}

	var conditions []condition

	tail := func(name string, t60 []float64, drr, snr float64) {
		conditions = append(conditions, condition{
			name: name,
			tail: &TailConfig{
				SampleRate: GridSampleRate,
				T60:        t60,
				DRR:        drr,
				PreDelay:   gridPreDelay,
				Seed:       int64(len(conditions)) + 1,
			},
			snr: snr,
		})
	}

	for _, t60 := range []float64{0.3, 0.6, 1.2, 2, 3} {
		tail(fmt.Sprintf("tail_t60-%gs_drr%+gdB_snr%gdB", t60, gridDRR, gridSNR), []float64{t60}, gridDRR, gridSNR)
	}

	for _, drr := range []float64{-5, 5, 10} {
		tail(fmt.Sprintf("tail_t60-%gs_drr%+gdB_snr%gdB", gridT60, drr, gridSNR), []float64{gridT60}, drr, gridSNR)
	}

	for _, snr := range []float64{10, 20, 30, 60} {
		tail(fmt.Sprintf("tail_t60-%gs_drr%+gdB_snr%gdB", gridT60, gridDRR, snr), []float64{gridT60}, gridDRR, snr)
	}

	tail(fmt.Sprintf("tail_t60-tilted_drr%+gdB_snr%gdB", gridDRR, gridSNR),
		[]float64{0.72, 0.69, 0.66, 0.6, 0.57, 0.54, 0.48, 0.42}, gridDRR, gridSNR)

	conditions = append(conditions, condition{name: fmt.Sprintf("control_snr%gdB", gridSNR), snr: gridSNR})

	walls := []struct {
		name       string
		absorption []float64
	}{
		{"damped", []float64{0.2, 0.22, 0.25, 0.3, 0.32, 0.35, 0.38, 0.4}},
		{"live", []float64{0.08, 0.09, 0.1, 0.12, 0.13, 0.15, 0.18, 0.22}},
	}

	microphones := []struct {
		name      string
		receivers [][3]float64
	}{
		{"near-mono", [][3]float64{{1.9, 1.5, 1.4}}},
		{"far-mono", [][3]float64{{3.6, 2.9, 1.6}}},
		{"far-stereo", [][3]float64{{3.6, 2.9, 1.6}, {3.6, 2.6, 1.6}}},
	}

	for _, wall := range walls {
		for _, mic := range microphones {
			conditions = append(conditions, condition{
				name: fmt.Sprintf("room-%s_%s_snr%gdB", wall.name, mic.name, gridSNR),
				room: &RoomConfig{
					SampleRate: GridSampleRate,
					Size:       [3]float64{6, 4.5, 2.8},
					Absorption: wall.absorption,
					Scattering: 0.1,
					Source:     [3]float64{1.5, 1.2, 1.3},
					Receivers:  mic.receivers,
					Seed:       int64(len(conditions)) + 1,
				},
				snr: gridSNR,
			})
		}
	}

	// Halls with scattering walls, one microphone beyond the critical
	// distance. The absorption is the same in all bands and puts the mean
	// of RoomConfig.EyringT60 at 500 Hz and 1 kHz on the T60 of the name.
	// The mixing time leaves at least 40 image sources in the window in
	// which the late field is scaled (see RoomIR).
	halls := []struct {
		t60        string
		size       [3]float64
		absorption float64
		source     [3]float64
		receiver   [3]float64
		mixing     float64
	}{
		{"1.2s", [3]float64{10, 7, 5}, 0.137, [3]float64{2.5, 2.8, 1.5}, [3]float64{6.6, 4.6, 1.6}, 0},
		{"2s", [3]float64{20, 14, 9}, 0.153, [3]float64{4, 6, 1.5}, [3]float64{11.2, 8.9, 1.6}, 0.1},
		{"3s", [3]float64{32, 20, 14}, 0.152, [3]float64{6, 8.5, 1.5}, [3]float64{15.2, 12.1, 1.6}, 0.2},
	}

	for _, hall := range halls {
		conditions = append(conditions, condition{
			name: fmt.Sprintf("room-t60-%s_far-mono_snr%gdB", hall.t60, gridSNR),
			room: &RoomConfig{
				SampleRate: GridSampleRate,
				Size:       hall.size,
				Absorption: []float64{hall.absorption},
				Scattering: hallScattering,
				Source:     hall.source,
				Receivers:  [][3]float64{hall.receiver},
				MixingTime: hall.mixing,
				Seed:       int64(len(conditions)) + 1,
			},
			snr: gridSNR,
		})
	}

	grid := make([]Scenario, 0, len(conditions)*len(DryKinds()))

	for _, cond := range conditions {
		for _, kind := range DryKinds() {
			grid = append(grid, Scenario{
				Name: cond.name + "_" + kind.String(),
				Dry:  DryConfig{Kind: kind, SampleRate: GridSampleRate, Duration: gridDuration, Seed: int64(kind) + 1},
				Tail: cond.tail,
				Room: cond.room,
				SNR:  cond.snr,
				Seed: int64(len(grid)) + 1,
			})
		}
	}

	return grid
}
