package eventfit

import (
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-dsp/measure/music/features"
	"github.com/cwbudde/algo-dsp/measure/music/onset"
)

// onsetRMSGateDB is the frame RMS, in dB below the loudest frame, below
// which no onset is accepted.
const onsetRMSGateDB = 40.0

// Powers returns the mean power per sample of x in each of frames
// consecutive sub-frames of sub samples.
func Powers(x []float64, sub, frames int) []float64 {
	out := make([]float64, frames)

	for k := range out {
		sum := 0.0
		for _, v := range x[k*sub : (k+1)*sub] {
			sum += v * v
		}

		out[k] = sum / float64(sub)
	}

	return out
}

// NoiseFloor returns the noise power per sample of each band: the lowest
// value over time of the minimum-statistics estimate (Martin 2001, by
// restoration.MinimumStatistics of algo-dsp) of the sub-frame energies of the
// bands, taken over the frames after the first search window (over all frames
// if the signal is shorter than that). The search window is that of the
// paper, 1.536 s, or longer if the sub-frames are too long for it.
func NoiseFloor(energies [][]float64, hop float64) ([]float64, error) {
	bands, frames := len(energies), len(energies[0])
	window := math.Max(1.536, 3*8*hop)

	ms, err := restoration.NewMinimumStatistics(restoration.MinimumStatisticsConfig{
		Bins:          bands,
		HopSeconds:    hop,
		WindowSeconds: window,
	})
	if err != nil {
		return nil, fmt.Errorf("noise floor: %w", err)
	}

	settle := int(math.Ceil(window / hop))
	if settle >= frames {
		settle = 0
	}

	tracks := make([][]float64, bands)
	frame := make([]float64, bands)
	est := make([]float64, bands)

	for k := range frames {
		for b := range bands {
			frame[b] = energies[b][k]
		}

		err = ms.Update(frame)
		if err != nil {
			return nil, fmt.Errorf("noise floor: %w", err)
		}

		if k < settle {
			continue
		}

		err = ms.NoiseInto(est)
		if err != nil {
			return nil, fmt.Errorf("noise floor: %w", err)
		}

		for b := range bands {
			tracks[b] = append(tracks[b], est[b])
		}
	}

	out := make([]float64, bands)
	for b, tr := range tracks {
		out[b] = slices.Min(tr)
	}

	return out, nil
}

// Onsets runs features.Extract and onset.Detect on one signal.
func Onsets(x []float64, fs float64, nfft, hop int) ([]float64, error) {
	edges := []float64{}
	for _, e := range features.DefaultBandEdges() {
		if e < fs/2 {
			edges = append(edges, e)
		}
	}

	if len(edges) < 2 {
		edges = []float64{0, fs / 2}
	}

	ch := [][]float64{x}

	frames, err := features.Extract(ch, features.Config{
		SampleRate: fs, FFTSize: nfft, Hop: hop, BandEdges: edges, Gate: 0,
	})
	if err != nil {
		return nil, fmt.Errorf("features: %w", err)
	}

	loudest := 0.0
	for _, r := range frames.RMS {
		loudest = math.Max(loudest, r)
	}

	if !(loudest > 0) {
		return nil, nil
	}

	events, err := onset.Detect(ch, frames, onset.WithRMSGate(loudest*math.Pow(10, -onsetRMSGateDB/20)))
	if err != nil {
		return nil, fmt.Errorf("onsets: %w", err)
	}

	out := make([]float64, len(events))
	for i, e := range events {
		out[i] = e.Time
	}

	return out, nil
}

// OnsetFrames returns the onsets of x in frames of the event model.
func OnsetFrames(x []float64, fs float64) ([]int, error) {
	nfft := 64
	for float64(nfft) < 0.04*fs {
		nfft *= 2
	}

	times, err := Onsets(x, fs, nfft, nfft/4)
	if err != nil {
		return nil, err
	}

	out := make([]int, len(times))
	for i, t := range times {
		out[i] = int(t * fs / float64(FrameSamples(fs)))
	}

	return out, nil
}
