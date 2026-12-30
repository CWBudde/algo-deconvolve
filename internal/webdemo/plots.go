package webdemo

import (
	"errors"
	"fmt"
	"math"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

// ErrTruth is returned by ExampleTruth for another recording than the built-in one,
// and by Plot for a truth of another number of channels than the split.
var ErrTruth = errors.New("webdemo: the true room does not belong to the recording")

const (
	// StagePlots is Plot, which a caller of Split runs after it.
	StagePlots Stage = "plots"

	// waveColumns is the largest number of columns of a waveform: one per pixel
	// of the plot on a screen with two pixels per CSS pixel.
	waveColumns = 1200
	// responseColumns is the largest number of columns of an impulse response.
	// Fewer than there are pixels: the peak over more samples scatters less.
	responseColumns = 280
	// decayPoints is the largest number of points of a decay curve.
	decayPoints = 400

	// ResponseFloorDB is the lowest level of Response.Levels.
	ResponseFloorDB = -80.0

	// The octave bands of params and metrics, by nominal centre frequency in Hz.
	bandLowHz  = 63.0
	bandHighHz = 8000.0
)

// Truth is the room that a recording was made in, where it is known.
type Truth struct {
	// IR holds the true impulse response per channel with its direct path, 1.0 in
	// channel 0, at PreDelay (definition A of docs/research.md §3).
	IR [][]float64
	// PreDelay is the sample of the direct path in each channel of IR.
	PreDelay []int
	// T60 is the reverberation time in seconds per octave band, low to high.
	T60 []float64
}

// Plots holds a split reduced to what the plots of the page show: a few thousand
// numbers for a recording of any length. All of them are finite.
type Plots struct {
	// Seconds is the length of the recording and of its direct sound.
	Seconds float64
	// Peak is the largest magnitude of a sample in the recording, over all
	// channels, and in the direct sound: the common end of their level axes.
	Peak float64
	// Recording holds the recording per channel.
	Recording []Signal
	// Direct is deconvolve.Result.Direct, nil if no room was taken out.
	Direct *Signal
	// Grid is the grid of every Signal.Levels.
	Grid Grid

	// ResponseSeconds is the length from the direct path on of the longest
	// response in Estimate and Truth.
	ResponseSeconds float64
	// LevelStep is the width in seconds of a column of Response.Levels.
	LevelStep float64
	// DecayStep is the distance in seconds of the points of Response.Decay.
	DecayStep float64
	// Estimate holds deconvolve.Result.IR per channel, nil if no room was taken
	// out.
	Estimate []Response
	// Truth holds Truth.IR per channel, nil without a truth or an estimate.
	Truth []Response
}

// Signal is a signal reduced to a waveform and a spectrogram.
type Signal struct {
	// Min and Max hold the smallest and the largest sample per column. Column k of
	// n stands for the samples from k/n to (k+1)/n of the length.
	Min, Max []float64
	// Levels is the spectrogram on Plots.Grid: cell (column, row) is element
	// column·Rows + row. A level is in dB relative to the loudest cell of all the
	// signals of the Plots, so that they can be compared, and limited to
	// −Grid.RangeDB from below.
	Levels []float64
}

// Response is an impulse response from its direct path on, at time 0.
type Response struct {
	// Levels holds the largest magnitude per column in dB relative to 1.0, the
	// direct path of channel 0, limited to ResponseFloorDB from below.
	Levels []float64
	// Decay holds the energy decay curve per octave band from 63 Hz to 8 kHz, low
	// to high: the Schroeder integral of the response after the filter of the band,
	// in dB relative to its value at the direct path. A band without energy has no
	// points.
	Decay [][]float64
}

// Plot reduces the split res of rec to what the page draws. truth is the room of the
// recording, or nil if it is not known. If res holds no reverberation (its DRR is
// +Inf) only the recording is there. It changes none of its arguments.
//
// The decay curves are those that metrics.Measure reads its decay times from, before
// the compensation of a noise floor, which neither a response of package synth nor
// the estimate has: the octave bank of dsp/filter/bank, and the Schroeder integral
// of measure/ir. Package metrics exports the decay times and not the curves.
func Plot(rec Recording, res *deconvolve.Result, truth *Truth) (*Plots, error) {
	fs := float64(rec.SampleRate)
	n := len(res.Direct)
	signals := rec.Channels
	room := !math.IsInf(res.DRR, 1)

	if room {
		signals = append(signals[:len(signals):len(signals)], res.Direct)
	}

	p := &Plots{Seconds: float64(n) / fs}

	for _, x := range signals {
		var s Signal

		s.Min, s.Max = envelope(x, waveColumns)
		for k := range s.Min {
			p.Peak = max(p.Peak, -s.Min[k], s.Max[k])
		}

		p.Recording = append(p.Recording, s)
	}

	err := p.spectrograms(signals, rec.SampleRate)
	if err != nil {
		return nil, err
	}

	if !room {
		return p, nil
	}

	last := len(rec.Channels)
	p.Direct = &p.Recording[last]
	p.Recording = p.Recording[:last]

	return p, p.responses(res, truth)
}

// responses fills the part of p about the impulse responses.
func (p *Plots) responses(res *deconvolve.Result, truth *Truth) error {
	if truth != nil && (len(truth.IR) != len(res.IR) || len(truth.PreDelay) != len(res.IR)) {
		return fmt.Errorf("%w: %d channels for %d", ErrTruth, len(truth.IR), len(res.IR))
	}

	// From the direct path on, which aligns them.
	from := func(ir [][]float64, preDelay []int) [][]float64 {
		out := make([][]float64, len(ir))
		for c, h := range ir {
			out[c] = h[preDelay[c]:]
		}

		return out
	}

	estimate := from(res.IR, res.PreDelay)
	all := estimate

	if truth != nil {
		all = append(all[:len(all):len(all)], from(truth.IR, truth.PreDelay)...)
	}

	longest := 0
	for _, h := range all {
		longest = max(longest, len(h))
	}

	fs := float64(res.SampleRate)
	levelStep, decayStep := ceilDiv(longest, responseColumns), ceilDiv(longest, decayPoints)
	p.ResponseSeconds = float64(longest) / fs
	p.LevelStep, p.DecayStep = float64(levelStep)/fs, float64(decayStep)/fs

	out := make([]Response, len(all))
	for i, h := range all {
		decay, err := decayCurves(h, fs, decayStep)
		if err != nil {
			return err
		}

		out[i] = Response{Levels: peakLevels(h, levelStep), Decay: decay}
	}

	p.Estimate = out[:len(estimate)]
	if truth != nil {
		p.Truth = out[len(estimate):]
	}

	return nil
}

// ceilDiv returns a/b rounded up, for a ≥ 0 and b > 0.
func ceilDiv(a, b int) int { return (a + b - 1) / b }

// envelope returns the smallest and the largest sample of x in each of at most
// columns parts of equal length, which hold every sample once.
func envelope(x []float64, columns int) (lo, hi []float64) {
	columns = min(columns, len(x))
	lo, hi = make([]float64, columns), make([]float64, columns)

	for k := range columns {
		part := x[k*len(x)/columns : (k+1)*len(x)/columns]
		lo[k], hi[k] = part[0], part[0]

		for _, v := range part {
			lo[k], hi[k] = min(lo[k], v), max(hi[k], v)
		}
	}

	return lo, hi
}

// peakLevels returns the largest magnitude of every step samples of h as
// Response.Levels has it.
func peakLevels(h []float64, step int) []float64 {
	out := make([]float64, 0, ceilDiv(len(h), step))

	for from := 0; from < len(h); from += step {
		peak := 0.0
		for _, v := range h[from:min(from+step, len(h))] {
			peak = max(peak, math.Abs(v))
		}

		out = append(out, max(ResponseFloorDB, 20*math.Log10(peak)))
	}

	return out
}

// decayCurves returns every step-th point of the energy decay curves of h, as
// Response.Decay has them.
func decayCurves(h []float64, fs float64, step int) ([][]float64, error) {
	an := mir.NewAnalyzer(fs)
	bands := bank.Octave(1, fs, bank.WithFrequencyRange(bandLowHz, bandHighHz)).Bands()
	out := make([][]float64, len(bands))
	x := make([]float64, len(h))

	for i, band := range bands {
		copy(x, h)
		band.LP.ProcessBlock(x)
		band.HP.ProcessBlock(x)

		energy := 0.0
		for _, v := range x {
			energy += v * v
		}

		// The integral of silence reads 0 dB throughout.
		if energy == 0 {
			continue
		}

		curve, err := an.SchroederIntegral(x)
		if err != nil {
			return nil, fmt.Errorf("webdemo: decay curve: %w", err)
		}

		for k := 0; k < len(curve); k += step {
			out[i] = append(out[i], curve[k])
		}
	}

	return out, nil
}
