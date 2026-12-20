package metrics

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/cwbudde/algo-dsp/dsp/spectrum"
	"github.com/cwbudde/algo-dsp/dsp/stft"
	algofft "github.com/cwbudde/algo-fft"
)

const (
	// DefaultBandSmoothing is the default N of the 1/N-octave smoothing of
	// the power spectrum of s that defines the excited band (Band).
	DefaultBandSmoothing = 3
	// DefaultBandRangeDB is the default range in dB below the largest
	// smoothed power of s within which a frequency counts as excited.
	DefaultBandRangeDB = 30.0

	// bandMaxResolutionHz is the coarsest bin spacing of the averaged
	// periodogram of s: its segment length is the smallest power of two
	// whose bin spacing is at most this (1.46 Hz at 48 kHz).
	bandMaxResolutionHz = 2.0
)

// Interval is a closed range of frequencies in Hz.
type Interval struct {
	LowHz  float64 `json:"low_hz"`
	HighHz float64 `json:"high_hz"`
}

// Band is the set of frequencies that the dry signal s excites: those at
// which the power spectrum of s, smoothed in 1/N octave, is within R dB of
// its largest value (N = Options.BandSmoothing, R = Options.BandRangeDB).
// No blind method can recover h where s has no energy (docs/research.md
// §1.2), so the band-restricted scores of ChannelReport compare h and ĥ
// there only.
//
// The power spectrum is an averaged periodogram (Welch 1967): segments of
// 2^k samples, the smallest power of two whose bin spacing fs/2^k is at most
// 2 Hz (1.46 Hz at 48 kHz, 1.35 Hz at 44.1 kHz), with a periodic Hann window
// and half a segment of overlap, s continued by zeros at both ends so that
// the Hann windows of the segments that hold a sample add up to 1 for every
// sample. A signal shorter than a segment is one zero-padded segment. The smoothing is
// spectrum.SmoothFractionalOctave over the bins above 0 Hz. Bin k stands for
// the frequencies within half a bin of k·fs/2^k; the lowest bin also for
// those down to 0 Hz and the highest one, at half the sample rate, for those
// from half a bin below it. Adjacent excited bins form one interval.
type Band struct {
	// Intervals are the excited frequencies, sorted and disjoint. A harmonic
	// source leaves gaps, so there can be many. It is empty if s has no
	// energy.
	Intervals []Interval `json:"intervals"`
	// Share is the part of the range of the log-spectral distances, 44.7 Hz
	// to 11.2 kHz or to half the sample rate if that is lower, that the
	// intervals cover, measured in Hz: about the share of the bins of that
	// range over which the band-restricted log-spectral distances average.
	// It is between 0 and 1.
	Share float64 `json:"share"`
	// ResolutionHz is the bin spacing of the periodogram in Hz.
	ResolutionHz float64 `json:"resolution_hz"`
}

// ExcitedBand returns the band that s excites at the sample rate fs, with N
// and R from opts (the other options are validated and ignored). An s
// without energy gives an empty band and no error. It returns an error for
// an empty or non-finite s, a sample rate that is not positive and an option
// out of range.
func ExcitedBand(s []float64, sampleRate int, opts Options) (Band, error) {
	cfg, err := opts.resolve()
	if err != nil {
		return Band{}, err
	}

	if sampleRate <= 0 {
		return Band{}, fmt.Errorf("metrics: sample rate %d must be positive", sampleRate)
	}

	err = validateSignal("s", s)
	if err != nil {
		return Band{}, err
	}

	return excitedBand(s, float64(sampleRate), cfg.bandFraction, cfg.bandRangeDB)
}

// excitedBand is ExcitedBand with validated input.
func excitedBand(s []float64, fs float64, fraction int, rangeDB float64) (Band, error) {
	nfft := 2
	for fs/float64(nfft) > bandMaxResolutionHz {
		nfft *= 2
	}

	resolution := fs / float64(nfft)
	band := Band{Intervals: []Interval{}, ResolutionHz: resolution}

	power, err := welch(s, nfft)
	if err != nil {
		return band, err
	}

	// Bin 0 has no octave; the smoothing runs over the bins above it.
	freqs := make([]float64, nfft/2)
	for k := range freqs {
		freqs[k] = float64(k+1) * resolution
	}

	smooth, err := spectrum.SmoothFractionalOctave(freqs, power[1:], fraction)
	if err != nil {
		return band, fmt.Errorf("metrics: smooth the spectrum of s: %w", err)
	}

	largest := 0.0
	for _, p := range smooth {
		largest = math.Max(largest, p)
	}

	if !(largest > 0) {
		return band, nil
	}

	threshold := largest * math.Pow(10, -rangeDB/10)
	nyquist := fs / 2

	for k, p := range smooth {
		if !(p >= threshold) {
			continue
		}

		lo := freqs[k] - resolution/2
		if k == 0 {
			lo = 0
		}

		hi := math.Min(nyquist, freqs[k]+resolution/2)

		if n := len(band.Intervals); n > 0 && band.Intervals[n-1].HighHz >= lo {
			band.Intervals[n-1].HighHz = hi

			continue
		}

		band.Intervals = append(band.Intervals, Interval{LowHz: lo, HighHz: hi})
	}

	band.Share = band.cover(lsdLowHz, math.Min(lsdHighHz, nyquist))

	return band, nil
}

// welch returns the averaged periodogram of x, segments of nfft samples, as
// nfft/2 + 1 powers. The scale is that of a sum of squared FFT bins; only
// ratios are used.
func welch(x []float64, nfft int) ([]float64, error) {
	hop := nfft / 2

	t, err := stft.New(nfft, hop)
	if err != nil {
		return nil, fmt.Errorf("metrics: periodogram of s: %w", err)
	}

	// Centred frames at k·hop for k = 0 … len/hop cover every sample twice,
	// with Hann weights that sum to 1; the signal is padded to a multiple of
	// hop so that the last frame is accepted.
	padded := make([]float64, (len(x)+hop-1)/hop*hop)
	copy(padded, x)

	frames := len(padded)/hop + 1
	bins := make([]complex128, t.Bins())
	sum := make([]float64, t.Bins())

	for f := range frames {
		err = t.FrameInto(bins, padded, f)
		if err != nil {
			return nil, fmt.Errorf("metrics: periodogram of s: %w", err)
		}

		for k, v := range bins {
			sum[k] += real(v)*real(v) + imag(v)*imag(v)
		}
	}

	for k := range sum {
		sum[k] /= float64(frames)
	}

	return sum, nil
}

// cover returns the part of the range lo to hi in Hz that the intervals
// cover, 0 if the range is empty.
func (b Band) cover(lo, hi float64) float64 {
	if !(hi > lo) {
		return 0
	}

	covered := 0.0

	for _, iv := range b.Intervals {
		covered += math.Max(0, math.Min(hi, iv.HighHz)-math.Max(lo, iv.LowHz))
	}

	return covered / (hi - lo)
}

// Contains reports whether the frequency f in Hz lies in one of the
// intervals, edges included.
func (b Band) Contains(f float64) bool {
	i := sort.Search(len(b.Intervals), func(i int) bool { return b.Intervals[i].HighHz >= f })

	return i < len(b.Intervals) && b.Intervals[i].LowHz <= f
}

// mask returns, for the bins from to to of an FFT of n points at the sample
// rate fs, whether the frequency of each bin lies in the band, and the
// number of bins that do.
func (b Band) mask(n, from, to int, fs float64) ([]bool, int) {
	m := make([]bool, to-from+1)
	count := 0

	for k := range m {
		if b.Contains(float64(from+k) * fs / float64(n)) {
			m[k] = true
			count++
		}
	}

	return m, count
}

// errEmptyBand marks a band-restricted score that has no bin to compare.
var errEmptyBand = errors.New("metrics: no bin of the band")

// bandSpectra holds two responses on one FFT grid and the weights of the
// band on that grid.
type bandSpectra struct {
	n      int
	h, est []complex128
	// weight is 0 for a bin outside the band, 1 for an excited bin without
	// a mirror (0 Hz, half the sample rate) and 2 for the others.
	weight []float64
}

// alignedSpectra returns the spectra of h and est aligned at their direct
// paths (sample pre of h corresponds to sample preHat of est) and continued
// by zeros, on the smallest power-of-two grid that holds the aligned span of
// both, with the weights of the band on that grid. It returns errEmptyBand
// if no bin of the grid is excited.
func alignedSpectra(h []float64, pre int, est []float64, preHat int, band Band, fs float64) (bandSpectra, error) {
	start := -max(pre, preHat)
	end := max(len(h)-pre, len(est)-preHat)

	n := 2
	for n < end-start {
		n *= 2
	}

	m, count := band.mask(n, 0, n/2, fs)
	if count == 0 {
		return bandSpectra{}, errEmptyBand
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return bandSpectra{}, err
	}

	a := make([]float64, n)
	b := make([]float64, n)

	for j := start; j < end; j++ {
		a[j-start] = at(h, pre+j)
		b[j-start] = at(est, preHat+j)
	}

	out := bandSpectra{n: n, h: make([]complex128, plan.SpectrumLen()), est: make([]complex128, plan.SpectrumLen())}

	err = plan.Forward(out.h, a)
	if err != nil {
		return bandSpectra{}, err
	}

	err = plan.Forward(out.est, b)
	if err != nil {
		return bandSpectra{}, err
	}

	out.weight = make([]float64, len(m))

	for k, in := range m {
		switch {
		case !in:
		case k == 0 || k == n/2:
			out.weight[k] = 1
		default:
			out.weight[k] = 2
		}
	}

	return out, nil
}

// npmBand returns the NPM restricted to the band, as defined at
// ChannelReport.NPMBand.
func npmBand(h []float64, pre int, est []float64, preHat int, band Band, fs float64) float64 {
	sp, err := alignedSpectra(h, pre, est, preHat, band, fs)
	if err != nil {
		return math.NaN()
	}

	hh, he, ee := 0.0, 0.0, 0.0

	for k, w := range sp.weight {
		if w == 0 {
			continue
		}

		x, y := sp.h[k], sp.est[k]
		hh += w * (real(x)*real(x) + imag(x)*imag(x))
		he += w * (real(x)*real(y) + imag(x)*imag(y))
		ee += w * (real(y)*real(y) + imag(y)*imag(y))
	}

	switch {
	case hh == 0:
		return math.NaN()
	case ee == 0:
		return 0
	}

	g := he / ee
	res := 0.0

	for k, w := range sp.weight {
		if w == 0 {
			continue
		}

		dr := real(sp.h[k]) - g*real(sp.est[k])
		di := imag(sp.h[k]) - g*imag(sp.est[k])
		res += w * (dr*dr + di*di)
	}

	return 10 * math.Log10(res/hh)
}
