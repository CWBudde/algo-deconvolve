package params

import (
	"fmt"
	"math"
	"math/cmplx"
	"slices"

	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-vecmath"
)

const (
	// coherenceFrameSeconds is the least length of the frames of the cross
	// spectrum. The frame is the next power of two: 21 ms at 48 kHz.
	coherenceFrameSeconds = 0.02
	// maxDelaySeconds is the largest delay between the channels that is
	// searched, that of microphones 0.57 m apart in line with the source,
	// and delayStepSeconds the step.
	maxDelaySeconds  = 80.0 / 48000
	delayStepSeconds = 0.25 / 48000

	// coherentAboveHz is the lower edge of the lowest octave band whose
	// coherence is trusted: the field of a spaced pair is coherent below
	// about c/(2d), 700 Hz for a spacing d of 0.25 m, whatever the ratio.
	coherentAboveHz = 700.0
	// coherenceErrorDB is the standard deviation given to the ratio read
	// from the coherence of a band above that frequency, and
	// coherenceLowErrorDB that below it.
	coherenceErrorDB    = 1.0
	coherenceLowErrorDB = 4.0

	// delayHull is the share of the largest coherence that a lag has to
	// reach to lie in the interval of the delay.
	delayHull = 0.85

	// reverberantCoherence is the median coherence of the bands below which
	// two channels hold reverberation for certain: a ratio of 12 dB. Two
	// channels of a dry source, noise taken off, read 0.99 and more.
	reverberantCoherence = 0.94
	// equalCoherence is the median coherence above which two channels count
	// as copies of one: a ratio of 20 dB, the largest that EstimateRoom
	// reports.
	equalCoherence = 0.99
	// invertedMargin is how much larger the correlation of the channels has
	// to be with one of them inverted before it is taken as inverted.
	invertedMargin = 1.2
	// coherenceRangeDB is how far below the band of the highest power density
	// a band may lie for its coherence to count: below it, it may hold noise
	// only.
	coherenceRangeDB = 30.0
)

// coherence is what two channels have in common, per band.
type coherence struct {
	edges []float64
	// value is the real part of the cross spectrum of the band at the delay
	// of the direct sound over the geometric mean of the two powers; NaN for
	// a band without energy.
	value []float64
	// density is the geometric mean of the two powers per Hz of the band.
	density []float64
	// lag is the delay of channel 1 in seconds at which the summed value is
	// largest, low and high the outermost lags at which it reaches
	// delayHull of that.
	lag, low, high float64
	// undelayed is the median coherence without a delay between the channels.
	undelayed float64
}

// delay returns the interval of the delay of channel 1.
func (c *coherence) delay() Interval {
	return Interval{Value: c.lag, Low: c.low, High: c.high}
}

// heard reports whether band b holds enough energy for its coherence to count.
func (c *coherence) heard(b int) bool {
	return c.density[b] > slices.Max(c.density)*math.Pow(10, -coherenceRangeDB/10)
}

// timedBands marks the bands that tell the delay between the channels: those
// that are heard, without the two lowest octaves, which turn too slowly
// over the lags searched, unless nothing else is heard.
func (c *coherence) timedBands() []bool {
	const slow = 2

	out := make([]bool, len(c.density))
	found := false

	for b := range out {
		out[b] = b >= slow && c.heard(b)
		found = found || out[b]
	}

	if !found {
		for b := range out {
			out[b] = c.heard(b)
		}
	}

	return out
}

// median returns the median coherence of the bands that are heard and lie
// above coherentAboveHz, or of all that are heard if none lies there (at a
// low sample rate); NaN if there is none.
func (c *coherence) median() float64 { return c.medianOf(c.value) }

// medianOf is median for other values per band.
func (c *coherence) medianOf(coherences []float64) float64 {
	var values, low []float64

	for b, v := range coherences {
		switch {
		case !c.heard(b):
		case c.edges[b] >= coherentAboveHz:
			values = append(values, v)
		default:
			low = append(low, v)
		}
	}

	if len(values) == 0 {
		values = low
	}

	return median(values)
}

// measureCoherence measures the cross spectrum of the channels a and b over
// the whole recording, summed over the frames and over the bins of a band.
// The stationary noise per bin, by minimum statistics, is taken off the
// powers. The channels are first shifted against each other by the
// delay found, since frames that hold different stretches of the sound
// would lose coherence, and measured again. Where the correlation is larger
// with one channel inverted, that is taken as the wiring and not as
// reverberation.
func measureCoherence(a, b []float64, fs float64, edges []float64) (*coherence, error) {
	c, err := coherenceNear(a, b, fs, edges)
	if err != nil {
		return nil, err
	}

	shift := int(math.Round(c.lag * fs))
	if shift == 0 || max(shift, -shift) >= len(a)/2 {
		return c, nil
	}

	a, b = shifted(a, b, shift)

	aligned, err := coherenceNear(a, b, fs, edges)
	if err != nil {
		return nil, err
	}

	// The delay and its interval stay those of the search from zero.
	aligned.lag, aligned.low, aligned.high = c.lag, c.low, c.high
	aligned.undelayed = c.undelayed

	return aligned, nil
}

// shifted returns the stretches of a and b in which b is late by lag samples, or
// early if lag is negative.
func shifted(a, b []float64, lag int) (x, y []float64) {
	if lag > 0 {
		return a[:len(a)-lag], b[lag:]
	}

	return a[-lag:], b[:len(b)+lag]
}

// coherenceFrame returns the length in samples of the frames of the cross
// spectrum.
func coherenceFrame(fs float64) int {
	nfft := 64
	for float64(nfft) < coherenceFrameSeconds*fs {
		nfft *= 2
	}

	return nfft
}

// coherenceNear measures the coherence of a and b as they are.
func coherenceNear(a, b []float64, fs float64, edges []float64) (*coherence, error) {
	nfft := coherenceFrame(fs)

	cross, powers, err := crossSpectrum(a, b, fs, nfft)
	if err != nil {
		return nil, err
	}

	bands := len(edges) - 1
	bandOf := make([]int, len(cross))
	energy := [2][]float64{make([]float64, bands), make([]float64, bands)}

	for k := range cross {
		bandOf[k] = -1

		f := float64(k) * fs / float64(nfft)
		for i := range bands {
			if f >= edges[i] && f < edges[i+1] {
				bandOf[k] = i
				energy[0][i] += powers[0][k]
				energy[1][i] += powers[1][k]
			}
		}
	}

	scale := make([]float64, bands)
	density := make([]float64, bands)

	for i := range scale {
		if p := energy[0][i] * energy[1][i]; p > 0 {
			scale[i] = 1 / math.Sqrt(p)
			density[i] = math.Sqrt(p) / (edges[i+1] - edges[i])
		}
	}

	c := &coherence{edges: edges, density: density}
	timed := c.timedBands()

	at := func(lag float64) ([]float64, float64) {
		values := make([]float64, bands)

		for k, x := range cross {
			if i := bandOf[k]; i >= 0 {
				sin, cos := math.Sincos(2 * math.Pi * float64(k) * lag * fs / float64(nfft))
				values[i] += (real(x)*cos - imag(x)*sin) * scale[i]
			}
		}

		sum := 0.0

		for i, v := range values {
			if timed[i] {
				sum += v
			}
		}

		return values, sum
	}

	sign := 1.0
	steps := int(math.Round(maxDelaySeconds / delayStepSeconds))
	sums := make([]float64, 2*steps+1)
	for i := range sums {
		_, sums[i] = at(float64(i-steps) * delayStepSeconds)
	}

	if -slices.Min(sums) > invertedMargin*slices.Max(sums) {
		sign = -1

		for i := range sums {
			sums[i] = -sums[i]
		}
	}

	best := slices.Index(sums, slices.Max(sums))

	first, last := best, best

	for i, v := range sums {
		if v >= delayHull*sums[best] {
			first, last = min(first, i), max(last, i)
		}
	}

	c.lag = float64(best-steps) * delayStepSeconds
	c.low = float64(first-steps) * delayStepSeconds
	c.high = float64(last-steps) * delayStepSeconds
	c.value, _ = at(c.lag)
	undelayed, _ := at(0)

	for i, s := range scale {
		c.value[i] *= sign
		undelayed[i] *= sign

		if s == 0 {
			c.value[i], undelayed[i] = math.NaN(), math.NaN()
		}
	}

	c.undelayed = c.medianOf(undelayed)

	return c, nil
}

// crossSpectrum returns the sum over the frames of conj(a)·b, whose phase
// falls with the frequency if b is late, and of the two powers above their
// stationary noise (noiseFloor), per bin.
func crossSpectrum(a, b []float64, fs float64, nfft int) ([]complex128, [2][]float64, error) {
	var powers [2][]float64

	hop := nfft / 2

	t, err := stft.New(nfft, hop, stft.WithCenter(stft.PadNone))
	if err != nil {
		return nil, powers, fmt.Errorf("params: cross spectrum: %w", err)
	}

	bins, frames := t.Bins(), t.FrameCount(len(a))
	cross := make([]complex128, bins)

	if frames == 0 {
		return cross, [2][]float64{make([]float64, bins), make([]float64, bins)}, nil
	}

	spectra := [2][]complex128{make([]complex128, bins), make([]complex128, bins)}

	// The power of every bin over the frames.
	var tracks [2][][]float64

	for c := range tracks {
		tracks[c] = make([][]float64, bins)
		for k := range tracks[c] {
			tracks[c][k] = make([]float64, frames)
		}
	}

	for m := range frames {
		for c, x := range [][]float64{a, b} {
			err = t.FrameInto(spectra[c], x, m)
			if err != nil {
				return nil, powers, fmt.Errorf("params: cross spectrum: %w", err)
			}

			for k, v := range spectra[c] {
				tracks[c][k][m] = real(v)*real(v) + imag(v)*imag(v)
			}
		}

		for k := range cross {
			cross[k] += cmplx.Conj(spectra[0][k]) * spectra[1][k]
		}
	}

	for c := range powers {
		floors, err := noiseFloor(tracks[c], float64(hop)/fs)
		if err != nil {
			return nil, powers, err
		}

		powers[c] = make([]float64, bins)
		for k, track := range tracks[c] {
			powers[c][k] = math.Max(0, vecmath.Sum(track)-float64(frames)*floors[k])
		}
	}

	return cross, powers, nil
}

// addCoherence adds the ratio that the coherence of each band gives, as a
// Gaussian in dB, where the band is heard. With a direct sound that is the same in both channels up to
// a delay and reverberation that is not, the coherence is
//
//	Γ = 1/√((1 + 1/D₀)(1 + 1/D₁)) = D/(1 + D) for D₀ = D₁ = D
//
// so 1/D = 1/Γ − 1 (Jeub et al. 2011; Schwarz and Kellermann 2015 with a
// diffuse coherence of 0).
func (e *bandEvidence) addCoherence(c *coherence) {
	for b, v := range c.value {
		if math.IsNaN(v) || !c.heard(b) {
			continue
		}

		// Between 1/50 and 1 − 1/500: −17 to +27 dB.
		v = math.Max(0.02, math.Min(0.998, v))
		d := -dB(1/v - 1)

		sd := coherenceErrorDB
		if e.edges[b] < coherentAboveHz {
			sd = coherenceLowErrorDB
		}

		for g := range e.cost[b] {
			z := (ratioAt(g) - d) / sd
			e.cost[b][g] += z * z
		}
	}
}

const (
	// quietFactor is how far a value may lie above the noise floor to count as
	// noise: a stationary noise lies below twice its mean in six cases of
	// seven.
	quietFactor = 2.0
	// minQuietFrames is the least number of frames of a bin with noise only.
	minQuietFrames = 8
	// commonNoise is the coherence of the noise of two channels above which they
	// hold the same noise. That of copies is 1, that of independent noises over n
	// frames about 1/√n, at most 0.35.
	commonNoise = 0.6
)

// twoMicrophones reports whether two channels with the same sound were
// recorded by two microphones and are no copies of one recording. c is their
// coherence as measureCoherence returns it.
//
// Two channels whose coherence exceeds equalCoherence hold nothing that
// reverberates, unless both are copies of one recording. Copies have no delay, or
// one that an editor gave them, and then they share the noise as well. So a
// delay, without which the coherence is lower, and noises that differ
// show two microphones. Channels without any noise are taken for copies.
func (c *coherence) twoMicrophones(a, b []float64, fs float64) (bool, error) {
	if !(c.median() > equalCoherence) || c.undelayed > equalCoherence {
		return false, nil
	}

	a, b = shifted(a, b, int(math.Round(c.lag*fs)))

	noise, err := noiseCoherence(a, b, fs)
	if err != nil {
		return false, err
	}

	return noise < commonNoise, nil
}

// noiseCoherence returns the coherence of the noise in a and b, the median over
// the bins of the cross spectrum: of the magnitude of the sum over the
// frames in which both channels are quiet, over the geometric mean of the powers
// there. It is NaN if no bin has minQuietFrames of them.
func noiseCoherence(a, b []float64, fs float64) (float64, error) {
	nfft := coherenceFrame(fs)

	t, err := stft.New(nfft, nfft/2, stft.WithCenter(stft.PadNone))
	if err != nil {
		return 0, fmt.Errorf("params: noise coherence: %w", err)
	}

	bins, frames := t.Bins(), t.FrameCount(len(a))
	if frames < minQuietFrames {
		return math.NaN(), nil
	}

	var (
		values [2][][]complex128
		tracks [2][][]float64
		floors [2][]float64
	)

	for c, x := range [][]float64{a, b} {
		values[c], tracks[c] = make([][]complex128, bins), make([][]float64, bins)
		for k := range bins {
			values[c][k], tracks[c][k] = make([]complex128, frames), make([]float64, frames)
		}

		spec := make([]complex128, bins)

		for m := range frames {
			err = t.FrameInto(spec, x, m)
			if err != nil {
				return 0, fmt.Errorf("params: noise coherence: %w", err)
			}

			for k, v := range spec {
				values[c][k][m], tracks[c][k][m] = v, power(v)
			}
		}

		floors[c], err = noiseFloor(tracks[c], float64(nfft/2)/fs)
		if err != nil {
			return 0, err
		}
	}

	var out []float64

	for k := range bins {
		var cross complex128

		powers := [2]float64{}
		quiet := 0

		for m := range frames {
			p, q := tracks[0][k][m], tracks[1][k][m]
			if !(p < quietFactor*floors[0][k] && q < quietFactor*floors[1][k]) {
				continue
			}

			cross += cmplx.Conj(values[0][k][m]) * values[1][k][m]
			powers[0] += p
			powers[1] += q
			quiet++
		}

		if e := powers[0] * powers[1]; quiet >= minQuietFrames && e > 0 {
			out = append(out, cmplx.Abs(cross)/math.Sqrt(e))
		}
	}

	return median(out), nil
}
