package params

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/cwbudde/algo-deconvolve/internal/eventfit"
	"github.com/cwbudde/algo-dsp/dsp/filter/biquad"
	"github.com/cwbudde/algo-dsp/dsp/filter/design"
)

// The event model and what it reads of a signal are in internal/eventfit. These are its names in
// this package.

const (
	ratioLow   = eventfit.RatioLow
	ratioStep  = eventfit.RatioStep
	ratioCount = eventfit.RatioCount
)

// eventCurves is eventfit.Curves.
func eventCurves(p []float64, floor float64, onsets []int, t60, width, dt float64) []curve {
	return eventfit.Curves(p, floor, onsets, t60, width, dt)
}

// curve is a cost over the grid of the ratio of direct over reverberant energy.
type curve = eventfit.Curve

// ratioAt returns grid value i in dB.
func ratioAt(i int) float64 { return eventfit.RatioAt(i) }

// frameSamples returns the length of a frame of the event model in samples.
func frameSamples(fs float64) int { return eventfit.FrameSamples(fs) }

// frameTime returns the length of that frame in seconds.
func frameTime(fs float64) float64 { return eventfit.FrameTime(fs) }

// subframeEnergies is eventfit.Powers.
func subframeEnergies(x []float64, sub, frames int) []float64 {
	return eventfit.Powers(x, sub, frames)
}

// noiseFloor is eventfit.NoiseFloor.
func noiseFloor(energies [][]float64, hop float64) ([]float64, error) {
	floors, err := eventfit.NoiseFloor(energies, hop)
	if err != nil {
		return nil, fmt.Errorf("params: %w", err)
	}

	return floors, nil
}

// detectOnsets is eventfit.Onsets.
func detectOnsets(x []float64, fs float64, nfft, hop int) ([]float64, error) {
	onsets, err := eventfit.Onsets(x, fs, nfft, hop)
	if err != nil {
		return nil, fmt.Errorf("params: %w", err)
	}

	return onsets, nil
}

// onsetFrames is eventfit.OnsetFrames.
func onsetFrames(x []float64, fs float64) ([]int, error) {
	onsets, err := eventfit.OnsetFrames(x, fs)
	if err != nil {
		return nil, fmt.Errorf("params: %w", err)
	}

	return onsets, nil
}

// bandEdges returns the limits in Hz of the bands of the DRR at the sample
// rate fs: the octave bands and, as one more band, what lies above the highest
// of them if that is at least a tenth of an octave.
func bandEdges(fs float64) []float64 {
	var edges []float64

	bands := octaves(fs).Bands()
	for _, b := range bands {
		edges = append(edges, b.LowCutoff)
	}

	top := bands[len(bands)-1].HighCutoff
	edges = append(edges, top)

	if fs/2 > top*math.Pow(2, 0.1) {
		edges = append(edges, fs/2)
	}

	return edges
}

// frameEnergies returns the mean power per sample in frames of
// frameSamples of x in each of the bands of bandEdges.
func frameEnergies(x []float64, fs float64, edges []float64) ([][]float64, error) {
	bk := octaves(fs)
	size := frameSamples(fs)
	frames := len(x) / size

	var energies [][]float64
	for _, xb := range bk.ProcessBlock(x) {
		energies = append(energies, subframeEnergies(xb, size, frames))
	}

	if top := bk.NumBands(); len(edges) > top+1 {
		coeffs, err := design.ButterworthHP(edges[top], bandFilterOrder, fs)
		if err != nil {
			return nil, fmt.Errorf("params: highpass: %w", err)
		}

		rest := slices.Clone(x)
		biquad.NewChain(coeffs).ProcessBlock(rest)

		energies = append(energies, subframeEnergies(rest, size, frames))
	}

	return energies, nil
}

// bandFilterOrder is the order of the octave filters of dsp/filter/bank.
const bandFilterOrder = 4

// channelCurves returns the cost curves of the events of one channel per band
// of frameEnergies. floors holds the noise power of every band and t60 one
// reverberation time per octave band. Above
// the highest octave band no T60 is estimated; there the cost is averaged
// over three values, that of the octave below times 1, 0.4 and 0.15, since the
// air and the walls shorten the decay with the frequency. The result is
// [band][candidate][event].
func channelCurves(energies [][]float64, floors, edges []float64, onsets []int, t60 []float64, dt float64) [][][]curve {
	out := make([][][]curve, len(energies))

	for b, p := range energies {
		width := edges[b+1] - edges[b]

		if b < len(t60) {
			out[b] = [][]curve{eventCurves(p, floors[b], onsets, t60[b], width, dt)}

			continue
		}

		for _, share := range []float64{1, 0.4, 0.15} {
			out[b] = append(out[b], eventCurves(p, floors[b], onsets, share*t60[len(t60)-1], width, dt))
		}
	}

	return out
}

// fillMissing returns the T60 of every band, the nearest one (the lower of
// two) where a band has none, and false if none has one.
func fillMissing(t60 []float64) ([]float64, bool) {
	var known []int

	for i, v := range t60 {
		if !math.IsNaN(v) {
			known = append(known, i)
		}
	}

	if len(known) == 0 {
		return nil, false
	}

	out := make([]float64, len(t60))

	for i := range out {
		near := slices.Clone(known)
		sort.SliceStable(near, func(a, b int) bool {
			return math.Abs(float64(near[a]-i)) < math.Abs(float64(near[b]-i))
		})

		out[i] = t60[near[0]]
	}

	return out, true
}
