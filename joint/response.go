package joint

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-vecmath"
)

// maxCorrection bounds the gain of a band in the impulse response, as a ratio of energies.
const maxCorrection = 100.0

// responseFrameSeconds is the length of the frames in which the response is scaled. It bounds the
// ringing of the gains.
const responseFrameSeconds = gainstage.DefaultFrameSeconds

// scaleBands scales what follows the direct path in every channel of IR so that the third octave b
// of it holds the energy found[b] where it held made[b]. Direct path, pre-delays and decay times
// stay. If a sample would then reach the level of the direct path, the correction of all bands is
// halved in dB until none does, at most six times; then the response stays as it was.
func (res *Result) scaleBands(found, made []float64) error {
	for c, h := range res.IR {
		x := h[res.PreDelay[c]:]

		if len(x) < 2 || x[0] == 0 {
			continue
		}

		for share := 1.0; ; share /= 2 {
			if share < 1.0/64 {
				break
			}

			rest, err := res.scaledRest(x, found, made, share)
			if err != nil {
				return err
			}

			if vecmath.MaxAbs(rest[1:]) < math.Abs(x[0]) {
				copy(x[1:], rest[1:])

				break
			}
		}
	}

	return nil
}

// scaledRest returns x without its first sample, filtered without a delay by the gains of the
// bands to the power of share.
func (res *Result) scaledRest(x, found, made []float64, share float64) ([]float64, error) {
	nfft := 1 << int(math.Round(math.Log2(responseFrameSeconds*float64(res.SampleRate))))

	transform, err := stft.New(nfft, nfft/4)
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	rest := make([]float64, len(x))
	copy(rest[1:], x[1:])

	gains := make([]float64, nfft/2+1)
	for k, b := range bandOfBins(nfft, res.SampleRate, len(found)) {
		gains[k] = math.Pow(math.Min(math.Max(found[b]/made[b], 1/maxCorrection), maxCorrection), share/2)
	}

	inverse, err := transform.InverseStream(int64(len(rest)))
	if err != nil {
		return nil, fmt.Errorf("joint: %w", err)
	}

	out := make([]float64, len(rest))
	emit := func(at int64, block []float64) error {
		copy(out[at:], block)

		return nil
	}
	bins := make([]complex128, len(gains))

	for l := range transform.FrameCount(len(rest)) {
		err = transform.FrameInto(bins, rest, l)
		if err != nil {
			return nil, fmt.Errorf("joint: %w", err)
		}

		for k, g := range gains {
			bins[k] *= complex(g, 0)
		}

		err = inverse.ProcessFrame(bins, emit)
		if err != nil {
			return nil, fmt.Errorf("joint: %w", err)
		}
	}

	for done := false; !done; {
		done, err = inverse.FinishStep(1<<16, emit)
		if err != nil {
			return nil, fmt.Errorf("joint: %w", err)
		}
	}

	return out, nil
}
