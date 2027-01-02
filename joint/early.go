package joint

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/internal/eventfit"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
)

const (
	// ln10e6 is the natural logarithm of the energy ratio of 60 dB.
	ln10e6 = 6 * math.Ln10

	// lowestThird is the number of the lowest third octave, counted from the one at 1 kHz.
	lowestThird = -14
	// bankLow and bankHigh bound the centres in Hz of the filter banks that the events are read in.
	bankLow, bankHigh = 40.0, 16000.0

	// octaveDeviation and thirdDeviation are the standard deviations in dB of the energy of an
	// octave around what the room estimate gives, and of a third octave around that of its
	// octave. Above the octave bands of the room estimate nothing is known about the decay, and
	// responses often end there; octaveTop and thirdTop hold from there on.
	octaveDeviation, octaveTop = 3.0, 5.0
	thirdDeviation, thirdTop   = 2.0, 10.0
	// bandTemper scales the cost of the events of a band before it is weighed against those
	// deviations: what a room does to one event it does to the next.
	bandTemper = 0.3

	// The grid of a deviation, in standard deviations.
	gridEdge, gridSteps = 3.0, 60
)

// thirdOctaves returns the centres in Hz of the third octaves below half the sample rate, from
// 39 Hz on.
func thirdOctaves(sampleRate int) []float64 {
	var out []float64

	for i := lowestThird; ; i++ {
		f := 1000 * math.Pow(2, float64(i)/3)
		if f >= float64(sampleRate)/2 {
			return out
		}

		out = append(out, f)
	}
}

// bandOfBins returns the third octave, of bands in all, that each bin of a transform of nfft
// samples belongs to. Bins beyond the outer bands belong to those.
func bandOfBins(nfft, sampleRate, bands int) []int {
	of := make([]int, nfft/2+1)

	for k := range of {
		f := math.Max(float64(k)*float64(sampleRate)/float64(nfft), 1)
		of[k] = min(max(int(math.Round(3*math.Log2(f/1000)))-lowestThird, 0), bands-1)
	}

	return of
}

// decayTime returns the T60 in seconds of the room at the frequency f in Hz: linear in log T60
// over log f between the octave bands, held outside them.
func decayTime(r dereverb.Room, f float64) float64 {
	centres := synth.Bands(r.SampleRate)
	t60 := func(b int) float64 { return r.T60[min(b, len(r.T60)-1)] }

	for b, c := range centres {
		if f > c {
			continue
		}

		if b == 0 {
			return t60(0)
		}

		w := math.Log(f/centres[b-1]) / math.Log(c/centres[b-1])

		return math.Exp((1-w)*math.Log(t60(b-1)) + w*math.Log(t60(b)))
	}

	return t60(len(centres) - 1)
}

// expectedEnergies returns the energy of the reverberation over that of the direct path that the
// room estimate gives each third octave. The reverberation starts white (docs/research.md §1.2),
// so the energy at a frequency is in proportion to the T60 there; the mean over all frequencies is
// that of the ratio drr in dB.
func expectedEnergies(r dereverb.Room, drr float64, centres []float64) []float64 {
	const points = 2048

	mean := 0.0
	for k := range points {
		mean += decayTime(r, (float64(k)+0.5)*float64(r.SampleRate)/2/points) / points
	}

	out := make([]float64, len(centres))
	for b, f := range centres {
		out[b] = math.Pow(10, -drr/10) * decayTime(r, f) / mean
	}

	return out
}

// eventEvidence holds, for the bands of a filter bank, what the events of a recording say about
// the ratio of direct over reverberant energy.
type eventEvidence struct {
	centres []float64
	costs   []eventfit.Curve
}

// readEvents fits the event model (internal/eventfit) to x in octaves (fraction 1) or third
// octaves (3), with the decay of the room. onsets are the onsets in frames of that model.
func readEvents(x []float64, r dereverb.Room, fraction int, onsets []int) (*eventEvidence, error) {
	fs := float64(r.SampleRate)
	filters := bank.Octave(fraction, fs, bank.WithFrequencyRange(bankLow, bankHigh))
	size := eventfit.FrameSamples(fs)

	// The band signals of a long recording are many times its size, so that they are made in
	// pieces.
	const piece = 100

	powers := make([][]float64, filters.NumBands())

	for at := 0; at+size <= len(x); {
		frames := min(piece, (len(x)-at)/size)

		for b, xb := range filters.ProcessBlock(x[at : at+frames*size]) {
			powers[b] = append(powers[b], eventfit.Powers(xb, size, frames)...)
		}

		at += frames * size
	}

	dt := eventfit.FrameTime(fs)

	floors, err := eventfit.NoiseFloor(powers, dt)
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	e := &eventEvidence{}

	for b, band := range filters.Bands() {
		f := math.Sqrt(band.LowCutoff * band.HighCutoff)
		curves := eventfit.Curves(powers[b], floors[b], onsets, decayTime(r, f), band.HighCutoff-band.LowCutoff, dt)

		e.centres = append(e.centres, f)
		e.costs = append(e.costs, eventfit.Sum([][]eventfit.Curve{curves}))
	}

	return e, nil
}

// refine returns the energies of the third octaves at centres given the evidence of the band that
// is nearest to each: the mean in dB under a normal deviation around expected. deviation
// returns its standard deviation in dB at a centre.
func (e *eventEvidence) refine(centres, expected []float64, deviation func(f float64) float64) []float64 {
	out := make([]float64, len(centres))

	for b, f := range centres {
		near := 0
		for i, c := range e.centres {
			if math.Abs(math.Log(c/f)) < math.Abs(math.Log(e.centres[near]/f)) {
				near = i
			}
		}

		ratio, sd := -10*math.Log10(expected[b]), deviation(f)

		var costs [gridSteps + 1]float64

		least := math.Inf(1)
		at := func(i int) float64 { return gridEdge * (2*float64(i)/gridSteps - 1) }

		for i := range costs {
			z := at(i)
			costs[i] = bandTemper*e.costs[near].At(ratio+z*sd)/2 + z*z/2
			least = math.Min(least, costs[i])
		}

		sum, norm := 0.0, 0.0

		for i, c := range costs {
			w := math.Exp(least - c)
			sum += w * at(i) * sd
			norm += w
		}

		out[b] = math.Pow(10, -(ratio+sum/norm)/10)
	}

	return out
}

// findEnergies returns the energy of the reverberation over that of the direct path in each third
// octave as the events of x show it, starting from what the room estimate gives: first per octave,
// where a band holds more independent values, then per third octave around that.
func findEnergies(x []float64, r dereverb.Room, centres, expected []float64) ([]float64, error) {
	// params.EstimateRoom gives no estimate for a recording this short, but a caller can.
	if len(x) < eventfit.FrameSamples(float64(r.SampleRate)) {
		return expected, nil
	}

	onsets, err := eventfit.OnsetFrames(x, float64(r.SampleRate))
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	bands := synth.Bands(r.SampleRate)
	// The top third of the highest octave counts as beyond it.
	top := 1.2 * bands[len(bands)-1]
	energies := expected

	for _, stage := range []struct {
		fraction   int
		inside, up float64
	}{{1, octaveDeviation, octaveTop}, {3, thirdDeviation, thirdTop}} {
		e, err := readEvents(x, r, stage.fraction, onsets)
		if err != nil {
			return nil, err
		}

		energies = e.refine(centres, energies, func(f float64) float64 {
			if f > top {
				return stage.up
			}

			return stage.inside
		})
	}

	return energies, nil
}
