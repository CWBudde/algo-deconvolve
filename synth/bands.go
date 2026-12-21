package synth

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
)

// thirdsPerOctave is the number of synthesis bands per octave band of
// ResolutionThirdOctave.
const thirdsPerOctave = 3

// thirdOctaves returns the third-octave bank of dsp/filter/bank (Butterworth
// filters of order 4) whose bands tile the octave bands of Bands at the
// sample rate fs: three per octave band, the middle one at its centre, the
// lowest starting at the lower edge of the 63 Hz band and the highest ending
// at the upper edge of the highest octave band (IEC 61260, base 10, so the
// edges agree up to rounding). At 48 kHz these are the 24 bands from 50 Hz
// to 10 kHz. It returns an error if the bank has another number of bands.
func thirdOctaves(fs float64) (*bank.Bank, error) {
	octave := octaves(fs).Bands()
	if len(octave) == 0 {
		return nil, fmt.Errorf("synth: no octave band at %g Hz", fs)
	}

	// The centres of the outer third-octave bands lie a third of an octave
	// outside the outer octave centres. The range of bank.Octave is a range
	// of centres; a quarter step more on either side keeps rounding from
	// dropping an outer band without taking in another.
	step := math.Pow(10, 0.1) // a third of an octave, base 10
	margin := math.Pow(step, 0.25)
	lo := octave[0].CenterFreq / step / margin
	hi := octave[len(octave)-1].CenterFreq * step * margin

	b := bank.Octave(thirdsPerOctave, fs, bank.WithFrequencyRange(lo, hi))
	if b.NumBands() != thirdsPerOctave*len(octave) {
		return nil, fmt.Errorf("synth: %d third-octave bands for %d octave bands at %g Hz", b.NumBands(), len(octave), fs)
	}

	return b, nil
}

// interpolation says how the T60 of one synthesis band follows from the T60
// of the octave bands: log T60 = (1−w)·log T60[lo] + w·log T60[hi].
type interpolation struct {
	lo, hi int
	w      float64
}

// at returns the T60 of the band from the octave values t60. Where w is 0 or
// lo equals hi it is t60[lo] exactly.
func (ip interpolation) at(t60 []float64) float64 {
	if ip.w == 0 || ip.lo == ip.hi {
		return t60[ip.lo]
	}

	return math.Exp((1-ip.w)*math.Log(t60[ip.lo]) + ip.w*math.Log(t60[ip.hi]))
}

// thirdInterpolation returns the interpolation of third-octave band j of
// thirdOctaves, with octaves octave bands. Band j lies in octave band j/3;
// the middle one of the three shares the centre of the octave band, the
// lower one lies a third of an octave below it and the upper one a third
// above. In log frequency the centres are equally spaced (base-10 bands), so
// the lower band lies two thirds of the way from the centre of the octave
// band below, and the upper one a third of the way to the centre of the
// octave band above. Below the lowest and above the highest octave centre
// the T60 is held at the outer octave value.
func thirdInterpolation(j, octaves int) interpolation {
	i := j / thirdsPerOctave

	switch j % thirdsPerOctave {
	case 0:
		if i == 0 {
			return interpolation{lo: 0, hi: 0}
		}

		return interpolation{lo: i - 1, hi: i, w: 2.0 / 3}
	case 2:
		if i == octaves-1 {
			return interpolation{lo: i, hi: i}
		}

		return interpolation{lo: i, hi: i + 1, w: 1.0 / 3}
	default:
		return interpolation{lo: i, hi: i}
	}
}
