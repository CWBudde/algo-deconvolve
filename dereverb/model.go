package dereverb

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/synth"
)

// lebartDelay is the time in seconds after which ModelLebart counts all energy
// as reverberation, before it is rounded to frames: the mixing time of synth.
const lebartDelay = synth.DefaultMixingTime

// minDRR is the lowest DRR in dB that is accepted, far below any room and far
// from an overflow of its inverse.
const minDRR = -300

// Room holds the parameters of a room that the suppression needs.
type Room struct {
	// SampleRate is the sample rate in Hz of the recording.
	SampleRate int
	// T60 is the reverberation time in seconds, one value for all bands or one
	// per band of synth.Bands(SampleRate), low to high, each finite and at least
	// one sample long.
	T60 []float64
	// DRR is the energy of the direct path over the energy of the
	// reverberation in dB, without a window around the direct path (see the
	// package comment), as the mean over Band. +Inf means no reverberation;
	// NaN and values below −300 dB are errors.
	DRR float64
	// Band holds the frequencies that DRR was measured on. Empty means all
	// frequencies up to half the sample rate.
	Band metrics.Band
}

// FromEstimate returns the parameters in a blind estimate, and false if est is
// nil or has no ratio (its Status is not params.StatusOK).
//
// The T60 of a band is the geometric mean over the channels that have one. A
// band without any is interpolated from its neighbours in log T60. The ratio is
// EnergyRatio.Value. If both estimators of the T60 agree in no band of any
// channel (every params.FusedBand.Confidence is 0), nothing confirms that the
// decays are those of a room, which is the case for held chords; then it is
// EnergyRatio.High, the end of the interval that removes least.
func FromEstimate(est *params.RoomEstimate) (Room, bool) {
	if est == nil || est.Status != params.StatusOK || len(est.T60) == 0 {
		return Room{}, false
	}

	var at, logs []float64

	confirmed := false

	for b := range est.T60[0].Bands {
		sum, n := 0.0, 0

		for _, ch := range est.T60 {
			if v := ch.Bands[b].T60; v > 0 {
				sum += math.Log(v)
				n++
			}

			confirmed = confirmed || ch.Bands[b].Confidence > 0
		}

		if n > 0 {
			at, logs = append(at, float64(b)), append(logs, sum/float64(n))
		}
	}

	if len(at) == 0 {
		return Room{}, false
	}

	r := Room{SampleRate: est.SampleRate, DRR: est.EnergyRatio.Value, Band: est.Band}
	if !confirmed {
		r.DRR = est.EnergyRatio.High
	}

	for b := range est.T60[0].Bands {
		r.T60 = append(r.T60, math.Exp(interpolate(at, logs, float64(b))))
	}

	return r, true
}

// check returns an error for parameters out of range.
func (r Room) check() error {
	if r.SampleRate <= 0 {
		return fmt.Errorf("%w: %d Hz", ErrSampleRate, r.SampleRate)
	}

	bands := len(synth.Bands(r.SampleRate))

	switch {
	case bands == 0:
		return fmt.Errorf("%w: %d Hz has no octave band from 63 Hz on below half of it", ErrSampleRate, r.SampleRate)
	case len(r.T60) != 1 && len(r.T60) != bands:
		return fmt.Errorf("%w: T60 needs 1 or %d values at %d Hz, got %d", ErrRoom, bands, r.SampleRate, len(r.T60))
	case !(r.DRR >= minDRR):
		return fmt.Errorf("%w: DRR of %g dB", ErrRoom, r.DRR)
	}

	for b, v := range r.T60 {
		if !(v*float64(r.SampleRate) >= 1) || math.IsInf(v, 1) {
			return fmt.Errorf("%w: T60 of %g s in band %d", ErrRoom, v, b)
		}
	}

	return nil
}

// decayTimes returns the T60 at every bin of a transform of nfft samples and
// its mean over the bins in r.Band, or over all bins if none lies in it.
func (r Room) decayTimes(nfft int) (t60 []float64, mean float64) {
	centres := synth.Bands(r.SampleRate)
	at, logs := make([]float64, len(centres)), make([]float64, len(centres))

	for b, f := range centres {
		at[b], logs[b] = math.Log(f), math.Log(r.T60[min(b, len(r.T60)-1)])
	}

	t60 = make([]float64, nfft/2+1)
	in, count, all := 0.0, 0, 0.0

	for k := range t60 {
		f := float64(k) * float64(r.SampleRate) / float64(nfft)
		t60[k] = math.Exp(interpolate(at, logs, math.Log(math.Max(f, 1))))
		all += t60[k]

		if r.Band.Contains(f) {
			in += t60[k]
			count++
		}
	}

	if count == 0 {
		return t60, all / float64(len(t60))
	}

	return t60, in / float64(count)
}

// LatePSD follows the power of the late reverberation in every bin of a
// short-time Fourier transform, frame by frame, by one of the models of the
// package comment. One caller owns a LatePSD.
type LatePSD struct {
	// Per bin: the decay a over one hop, and c₀/D and c₁/D.
	decay, now, before []float64
	// Per bin: Λ and S of the previous frame, estimates that can be negative.
	reverb, direct []float64
	// past holds, for ModelLebart, the powers of the last frames as a ring.
	past [][]float64
	at   int
}

// NewLatePSD returns the model of the room for frames of nfft samples that
// advance by hop samples. The window does not matter. It fails for parameters
// out of range (ErrRoom, ErrSampleRate) and for a frame below 2 samples, a hop
// below 1 or an unknown model (ErrOption).
func NewLatePSD(r Room, model Model, nfft, hop int) (*LatePSD, error) {
	err := r.check()
	if err != nil {
		return nil, err
	}

	if nfft < 2 || hop < 1 {
		return nil, fmt.Errorf("%w: frames of %d samples with a hop of %d", ErrOption, nfft, hop)
	}

	if model != ModelEnergy && model != ModelLebart {
		return nil, fmt.Errorf("%w: %v", ErrOption, model)
	}

	t60, mean := r.decayTimes(nfft)
	bins := len(t60)
	step := float64(hop) / float64(r.SampleRate)
	inverse := math.Pow(10, -r.DRR/10) // 1/D

	p := &LatePSD{
		decay: make([]float64, bins), now: make([]float64, bins), before: make([]float64, bins),
		reverb: make([]float64, bins), direct: make([]float64, bins),
	}

	delay := max(1, int(math.Round(lebartDelay/step)))
	if model == ModelLebart {
		p.past = make([][]float64, delay)
		for i := range p.past {
			p.past[i] = make([]float64, bins)
		}
	}

	for k, t := range t60 {
		x := 6 * math.Ln10 / t * step
		a := math.Exp(-x)

		if model == ModelLebart {
			p.decay[k] = math.Pow(a, float64(delay))

			continue
		}

		// 1 − a·(1 + x) loses its digits for a small x. The second term of the
		// series matters: with c₁ above c₀ the recursion is not stable at a very
		// low DRR.
		c1 := x/2 - x*x/3
		if x > 1e-4 {
			c1 = (1 - a*(1+x)) / x
		}

		p.decay[k] = a
		p.before[k] = c1 * inverse * t / mean
		p.now[k] = (-math.Expm1(-x) - c1) * inverse * t / mean
	}

	return p, nil
}

// Update takes the power |Y|² per bin of the next frame and writes the power of
// the late reverberation in that frame to late, in the same units: what the
// sound of earlier frames leaves in it, not negative. Both hold nfft/2+1 values
// and must not be the same slice. It fails for another length (ErrOption), and does not
// check the values, which must be finite and not negative.
func (p *LatePSD) Update(late, power []float64) error {
	if len(late) != len(p.decay) || len(power) != len(p.decay) {
		return fmt.Errorf("%w: %d and %d bins, want %d", ErrOption, len(late), len(power), len(p.decay))
	}

	if p.past != nil {
		old := p.past[p.at]
		for k, v := range old {
			late[k] = p.decay[k] * v
		}

		copy(old, power)
		p.at = (p.at + 1) % len(p.past)

		return nil
	}

	for k, v := range power {
		late[k] = p.decay[k]*p.reverb[k] + p.before[k]*p.direct[k]
		// Not clamped at 0: see the package comment.
		p.direct[k] = (v - late[k]) / (1 + p.now[k])
		p.reverb[k] = late[k] + p.now[k]*p.direct[k]
		late[k] = math.Max(late[k], 0)
	}

	return nil
}

// interpolate returns the value at x of the polygon through the points
// (xs, ys), xs rising, held constant outside them.
func interpolate(xs, ys []float64, x float64) float64 {
	if x <= xs[0] {
		return ys[0]
	}

	for i := 1; i < len(xs); i++ {
		if x <= xs[i] {
			w := (x - xs[i-1]) / (xs[i] - xs[i-1])

			return ys[i-1] + w*(ys[i]-ys[i-1])
		}
	}

	return ys[len(ys)-1]
}
