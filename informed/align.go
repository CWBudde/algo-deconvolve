package informed

import (
	"math"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

// This file finds the place of the dry signal in the recording.

const (
	// alignShare is what the filter that finds the direct path adds to the power of the dry signal
	// at a frequency, over the mean of that power within alignHz and alignWidth times the
	// frequency on either side.
	alignShare, alignHz, alignWidth = 0.1, 10.0, 0.02
	// alignLimit is the largest magnitude of a bin of a frame of the recording that the filter
	// hears, over the usual one at its frequency.
	alignLimit = 2.0
	// channelSeconds is the largest delay between the direct paths of the two channels, in which
	// sound travels some 34 m.
	channelSeconds = 0.1
	// leadSeconds is the time before the earliest direct path at which the response starts.
	leadSeconds = 0.005
	// arrivalSeconds is how far before the largest sample of the rough response the direct path
	// is looked for, and arrivalShare the share of that sample that an earlier one has to reach.
	arrivalSeconds, arrivalShare = 0.1, 0.25
	// edgeOctaves is the width of the transition outside of an interval of the excited band.
	edgeOctaves = 1.0 / 12
)

// arrival is where the direct path of a channel can lie, as the sample of the recording to which
// it brings sample 0 of the dry signal: from the first sample of a rough response that stands out
// to its largest one.
type arrival struct{ first, largest int }

// align returns the arrival in every channel within ±limit samples, and in the second channel
// within channelSeconds of the first. Where the dry signal excites few frequencies, or the direct
// path is weak, the largest sample can be a reflection: newResponse decides, by the better
// response of the solver.
func align(recording [][]float64, dry []float64, band metrics.Band, sampleRate, limit int) ([]arrival, error) {
	// With this length a lag within the limit is not taken for another one.
	t, err := newTransform(max(len(recording[0]), len(dry)) + limit + 1)
	if err != nil {
		return nil, err
	}

	f, err := newFrames(sampleRate)
	if err != nil {
		return nil, err
	}

	s, y := t.bins(), t.bins()

	err = t.spectrum(s, dry, 0)
	if err != nil {
		return nil, err
	}

	mask := excited(band, len(s), sampleRate)
	added := neighbourhood(s, sampleRate)
	lo, hi := max(-limit, 1-len(dry)), min(limit, len(recording[0])-1)
	out := make([]arrival, len(recording))

	for c, x := range recording {
		noise, err := limited(t, f, y, x)
		if err != nil {
			return nil, err
		}

		// The energy of the noise at a bin over that of the response.
		scale := float64(len(x)) * energy(dry) / energy(x)

		noise.over(len(y), func(k int, v float64) {
			if below := power(s[k]) + alignShare*added[k] + scale*v; mask[k] > 0 && below > 0 {
				y[k] = times(timesConj(y[k], s[k]), mask[k]/below)
			} else {
				y[k] = 0
			}
		})

		h, err := t.signal(y)
		if err != nil {
			return nil, err
		}

		if c > 0 {
			spread := int(channelSeconds * float64(sampleRate))
			lo, hi = max(lo, out[0].first-spread), min(hi, out[0].largest+spread)
		}

		out[c] = find(func(lag int) float64 { return math.Abs(h[(lag+len(h))%len(h)]) },
			lo, hi, int(arrivalSeconds*float64(sampleRate)))
	}

	return out, nil
}

// find returns the arrival in a response with the magnitudes at, from lag lo to lag hi.
func find(at func(lag int) float64, lo, hi, before int) arrival {
	a := arrival{largest: lo}

	for lag := lo; lag <= hi; lag++ {
		if at(lag) > at(a.largest) {
			a.largest = lag
		}
	}

	a.first = max(lo, a.largest-before)
	for at(a.first) < arrivalShare*at(a.largest) {
		a.first++
	}

	return a
}

// limited writes the spectrum of x to dst after what is much louder than usual at its frequency
// was turned down, so that single loud sounds of something else do not decide the search. It
// returns the usual power per sample over the frequency.
func limited(t *transform, f *frames, dst []complex128, x []float64) (curve, error) {
	silence := make([]float64, len(x))

	l, _, err := f.readLevels(x, silence)
	if err != nil {
		return nil, err
	}

	least := minNoise * energy(x) / float64(len(x))
	gain := make(curve, len(l.noise))
	white := levels{noise: make(curve, len(gain)), share: make(curve, len(gain))}

	for k := range gain {
		l.noise[k] += least
		gain[k] = 1 / math.Sqrt(l.noise[k])
		white.noise[k] = 1
	}

	err = t.spectrum(dst, x, 0)
	if err != nil {
		return nil, err
	}

	gain.over(len(dst), func(k int, g float64) { dst[k] = times(dst[k], g) })

	z, err := t.signal(dst)
	if err != nil {
		return nil, err
	}

	z, _, err = f.clip(z[:len(x)], silence, white, alignLimit)
	if err != nil {
		return nil, err
	}

	err = t.spectrum(dst, z, 0)
	gain.over(len(dst), func(k int, g float64) { dst[k] = times(dst[k], 1/g) })

	return l.noise, err
}

// neighbourhood returns per bin of s the mean of |s|² around it. A filter that adds a share of it
// to |s|² returns about the same share of a response at all frequencies, whatever the colour of
// the dry signal.
func neighbourhood(s []complex128, sampleRate int) []float64 {
	sum := make([]float64, len(s)+1)
	for k, v := range s {
		sum[k+1] = sum[k] + power(v)
	}

	out := make([]float64, len(s))
	step := float64(sampleRate) / 2 / float64(len(s)-1)

	for k := range out {
		width := int(alignHz/step + alignWidth*float64(k))
		lo, hi := max(0, k-width), min(len(s), k+width+1)
		out[k] = math.Max(0, sum[hi]-sum[lo]) / float64(hi-lo)
	}

	return out
}

// excited returns the weight of each of the bins from 0 Hz to half the sample rate in the excited
// band: 1 inside, and a transition of edgeOctaves to 0 outside.
func excited(band metrics.Band, bins, sampleRate int) []float64 {
	out := make([]float64, bins)
	step := float64(sampleRate) / 2 / float64(bins-1)
	i := 0

	for k := range out {
		f := float64(k) * step
		for i < len(band.Intervals) && band.Intervals[i].HighHz < f {
			i++
		}

		// The distance to the nearest interval in octaves, not positive inside of one.
		away := math.Inf(1)
		if i < len(band.Intervals) {
			away = math.Log2(band.Intervals[i].LowHz / math.Max(f, step/2))
		}

		if i > 0 {
			away = math.Min(away, math.Log2(f/band.Intervals[i-1].HighHz))
		}

		switch {
		case away <= 0:
			out[k] = 1
		case away < edgeOctaves:
			out[k] = (1 + math.Cos(math.Pi*away/edgeOctaves)) / 2
		}
	}

	return out
}
