package params

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/spectrum"
	algofft "github.com/cwbudde/algo-fft"
)

const (
	// gapLow, gapTypical and gapHigh are the range of plausible gaps in
	// seconds. In a room the first reflection comes from the nearest
	// surface, mostly the floor or a wall: with source and microphone at the
	// distances a and b from it and r apart it is (√(r² + 4ab) − r)/c late,
	// 1.1 ms at 1.2 m and 1.2 m over 7 m, and 9 ms at 1.7 m and 1.7 m over
	// 0.4 m. Artificial reverberation adds a gap of its own, often 10 ms and
	// more, hence the upper end. The typical value is synth.DefaultGap.
	gapLow     = 0.001
	gapTypical = 0.005
	gapHigh    = 0.016

	// A reflection is read only from sources that excite at least
	// gapBandShare of the range of the scores, 44.7 Hz to 11.2 kHz, and at
	// a ratio of at least gapMinRatioDB: the autocorrelation of a harmonic
	// or narrow source has peaks of its own, and in a strong reverberation
	// the products of reflections come before the first of them.
	gapBandShare  = 0.9
	gapMinRatioDB = 0.0
	// gapMinPeak is the least normalised autocorrelation of a reflection
	// that stands out, and gapMinSigma its least distance from zero in
	// standard errors over the events.
	gapMinPeak  = 0.1
	gapMinSigma = 5.0
	// gapToleranceSeconds is added above the lag of that reflection.
	gapToleranceSeconds = 0.0003

	// gapPeriodic is the share of the largest peak that a peak at twice its
	// lag has to reach for the source to count as periodic: a pitch repeats,
	// a reflection does not.
	gapPeriodic = 0.5
	// gapFrameSeconds is the least length of the piece of an event that is
	// analysed.
	gapFrameSeconds = 0.17
)

// estimateGap returns the interval of the gap between the direct sound and the
// first reflection, and whether the recording narrows it. est holds the band
// and the ratio of the recording.
//
// The response is the same after every onset while the source changes, so
// the autocorrelations of the events, whitened in third octaves, are
// averaged. The first lag that stands out (gapMinPeak, gapMinSigma) is a
// reflection, and the gap is not longer than that. It can be shorter, since a
// weaker reflection may come before: the lower end stays that of the
// plausible range.
func estimateGap(x []float64, fs float64, onsets []int, est *RoomEstimate) (Interval, bool, error) {
	plausible := Interval{Value: gapTypical, Low: gapLow, High: gapHigh}

	if est.Band.Share < gapBandShare || est.EnergyRatio.Value < gapMinRatioDB {
		return plausible, false, nil
	}

	mean, deviation, err := eventAutocorrelation(x, fs, onsets)
	if err != nil || mean == nil {
		return plausible, false, err
	}

	first, end := int(math.Ceil(gapLow*fs)), int(gapHigh*fs)
	if periodic(mean, first, end, int(math.Ceil(1e-4*fs))) {
		return plausible, false, nil
	}

	for i := first; i < end; i++ {
		if math.Abs(mean[i]) >= gapMinPeak && math.Abs(mean[i]) >= gapMinSigma*deviation[i] {
			at := float64(i) / fs

			return Interval{Value: at, Low: gapLow, High: at + gapToleranceSeconds}, true, nil
		}
	}

	return plausible, false, nil
}

// periodic reports whether the largest value of the autocorrelation between the
// lags first and end comes back at twice its lag, give or take slack.
func periodic(mean []float64, first, end, slack int) bool {
	at := first

	for i := first; i < end; i++ {
		if math.Abs(mean[i]) > math.Abs(mean[at]) {
			at = i
		}
	}

	again := 0.0
	for i := 2*at - slack; i <= 2*at+slack; i++ {
		again = math.Max(again, math.Abs(mean[i]))
	}

	return again >= gapPeriodic*math.Abs(mean[at])
}

// eventAutocorrelation returns the mean over the events of the normalised
// autocorrelation of x after each onset, up to a little more than twice the
// lag gapHigh, and its standard error; nil with fewer than three events. The spectrum of each event
// is divided by its third-octave mean, so that the colour of the source does
// not enter.
func eventAutocorrelation(x []float64, fs float64, onsets []int) (mean, deviation []float64, err error) {
	n := 64
	for float64(n) < gapFrameSeconds*fs {
		n *= 2
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return nil, nil, fmt.Errorf("params: autocorrelation: %w", err)
	}

	freqs := make([]float64, n/2)
	for k := range freqs {
		freqs[k] = float64(k+1) * fs / float64(n)
	}

	lags := int(2.1 * gapHigh * fs)
	sum, squares := make([]float64, lags), make([]float64, lags)
	frame, bins := make([]float64, n), make([]complex128, plan.SpectrumLen())
	power := make([]float64, n/2)
	count := 0.0

	for _, onset := range onsets {
		// One frame of the event model early, the scatter of an onset.
		start := (onset - 1) * frameSamples(fs)
		if start < 0 || start+n > len(x) {
			continue
		}

		// The end is faded out over half the frame.
		for i := range frame {
			frame[i] = x[start+i]
			if i > n/2 {
				frame[i] *= 0.5 + 0.5*math.Cos(math.Pi*float64(i-n/2)/float64(n/2))
			}
		}

		err = plan.Forward(bins, frame)
		if err != nil {
			return nil, nil, fmt.Errorf("params: autocorrelation: %w", err)
		}

		for k := range power {
			power[k] = real(bins[k+1])*real(bins[k+1]) + imag(bins[k+1])*imag(bins[k+1])
		}

		smooth, err := spectrum.SmoothFractionalOctave(freqs, power, 3)
		if err != nil {
			return nil, nil, fmt.Errorf("params: autocorrelation: %w", err)
		}

		loudest := 0.0
		for _, v := range smooth {
			loudest = math.Max(loudest, v)
		}

		used := 0.0

		clear(bins)

		for k, v := range smooth[:n/2-1] {
			if v > 1e-3*loudest {
				bins[k+1] = complex(power[k]/v-1, 0)
				used++
			}
		}

		if used == 0 {
			continue
		}

		err = plan.Inverse(frame, bins)
		if err != nil {
			return nil, nil, fmt.Errorf("params: autocorrelation: %w", err)
		}

		// At lag 0 the used bins would add up to 2·used/n.
		for i := range sum {
			v := frame[i] * float64(n) / (2 * used)
			sum[i] += v
			squares[i] += v * v
		}

		count++
	}

	if count < 3 {
		return nil, nil, nil
	}

	for i := range sum {
		sum[i] /= count
		squares[i] = math.Sqrt(math.Max(0, squares[i]/count-sum[i]*sum[i]) / (count - 1))
	}

	return sum, squares, nil
}
