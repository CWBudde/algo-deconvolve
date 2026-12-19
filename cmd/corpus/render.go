package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/cwbudde/algo-dsp/dsp/resample"
	algofft "github.com/cwbudde/algo-fft"
)

const (
	// peakCeiling is the level a rendered file is scaled down to when the
	// convolution exceeds full scale.
	peakCeiling = 0.99
	noiseSeed   = 20261218
)

var (
	errRate     = errors.New("sample rates differ")
	errNeedFile = errors.New("missing file argument")
)

func convolve(a, b []float64) ([]float64, error) {
	out := make([]float64, len(a)+len(b)-1)

	err := algofft.ConvolveReal64(out, a, b)
	if err != nil {
		return nil, fmt.Errorf("convolve: %w", err)
	}

	return out, nil
}

func energy(x []float64) float64 {
	e := 0.0
	for _, v := range x {
		e += v * v
	}

	return e
}

// bestLag returns the shift of b against a that maximises their correlation:
// a[n+lag] lines up with b[n]. The correlation is computed as a convolution
// with the time-reversed signal, so it costs one FFT pass.
func bestLag(a, b []float64) (int, error) {
	rev := make([]float64, len(b))
	for i, v := range b {
		rev[len(b)-1-i] = v
	}

	xc, err := convolve(a, rev)
	if err != nil {
		return 0, err
	}

	best, at := 0.0, 0

	for i, v := range xc {
		if math.Abs(v) > best {
			best, at = math.Abs(v), i
		}
	}

	return at - (len(b) - 1), nil
}

// fit compares a measured signal with an estimate at a given lag and returns
// the least-squares gain of the estimate and the resulting signal-to-error
// ratio in dB.
func fit(measured, estimate []float64, lag int) (gain, snr float64) {
	var num, den, sig float64

	for n, e := range estimate {
		m := n + lag
		if m < 0 || m >= len(measured) {
			continue
		}

		num += measured[m] * e
		den += e * e
		sig += measured[m] * measured[m]
	}

	if den == 0 || sig == 0 {
		return 0, math.Inf(-1)
	}

	gain = num / den
	// With the optimal gain the residual energy is sig - gain*num.
	return gain, 10 * math.Log10(sig/math.Max(sig-gain*num, sig*1e-30))
}

// checkCmd tests a dry/IR/wet triplet for consistency: it convolves the dry
// signal with the IR and reports how well that explains the wet recording.
func checkCmd(fl *flag.FlagSet, args []string) error {
	dryPath := fl.String("dry", "", "dry signal (first channel is used)")
	irPath := fl.String("ir", "", "impulse response")
	wetPath := fl.String("wet", "", "reverberant recording")

	err := fl.Parse(args)
	if err != nil {
		return err
	}

	if *dryPath == "" || *irPath == "" || *wetPath == "" {
		return fmt.Errorf("%w: check needs -dry, -ir and -wet", errNeedFile)
	}

	dry, err := readWAV(*dryPath)
	if err != nil {
		return err
	}

	ir, err := readWAV(*irPath)
	if err != nil {
		return err
	}

	wet, err := readWAV(*wetPath)
	if err != nil {
		return err
	}

	if dry.Rate != ir.Rate || dry.Rate != wet.Rate {
		return fmt.Errorf("%w: dry %d, ir %d, wet %d", errRate, dry.Rate, ir.Rate, wet.Rate)
	}

	for ch := range wet.Data {
		est, err := convolve(dry.Data[0], ir.Data[min(ch, len(ir.Data)-1)])
		if err != nil {
			return err
		}

		lag, err := bestLag(wet.Data[ch], est)
		if err != nil {
			return err
		}

		gain0, snr0 := fit(wet.Data[ch], est, 0)
		gain, snr := fit(wet.Data[ch], est, lag)

		fmt.Printf("ch %d: as stored: gain %.4f, SER %5.1f dB | best lag %+d: gain %.4f, SER %5.1f dB\n",
			ch, gain0, snr0, lag, gain, snr)
	}

	return nil
}

// renderCmd generates a reverberant signal from a dry signal and an IR. The IR
// is used as it is: no normalisation, so the file states what was convolved.
// A common gain is applied only when the result would exceed full scale, and
// it is printed, because the bench needs it to relate the wet file to the IR.
func renderCmd(fl *flag.FlagSet, args []string) error {
	dryPath := fl.String("dry", "", "dry signal (first channel is used)")
	irPath := fl.String("ir", "", "impulse response, one output channel per IR channel")
	outPath := fl.String("out", "", "output file")
	rate := fl.Int("rate", 0, "output sample rate, 0 keeps the rate of the dry signal")
	snr := fl.Float64("snr", 0, "add white noise at this signal-to-noise ratio in dB, 0 adds none")

	err := fl.Parse(args)
	if err != nil {
		return err
	}

	if *dryPath == "" || *irPath == "" || *outPath == "" {
		return fmt.Errorf("%w: render needs -dry, -ir and -out", errNeedFile)
	}

	dry, err := readWAV(*dryPath)
	if err != nil {
		return err
	}

	ir, err := readWAV(*irPath)
	if err != nil {
		return err
	}

	if *rate == 0 {
		*rate = dry.Rate
	}

	src, err := toRate(dry.Data[0], dry.Rate, *rate)
	if err != nil {
		return err
	}

	wet := clip{Rate: *rate, Data: make([][]float64, len(ir.Data))}
	rng := rand.New(rand.NewPCG(noiseSeed, noiseSeed))

	for ch := range ir.Data {
		h, err := toRate(ir.Data[ch], ir.Rate, *rate)
		if err != nil {
			return err
		}

		wet.Data[ch], err = convolve(src, h)
		if err != nil {
			return err
		}

		if *snr > 0 {
			y := wet.Data[ch]
			sigma := math.Sqrt(energy(y) / float64(len(y)) / math.Pow(10, *snr/10))

			for i := range y {
				y[i] += sigma * rng.NormFloat64()
			}
		}
	}

	gain := 1.0
	if p := wet.peak(); p > peakCeiling {
		gain = peakCeiling / p

		for _, ch := range wet.Data {
			for i := range ch {
				ch[i] *= gain
			}
		}
	}

	err = writeWAV(*outPath, wet)
	if err != nil {
		return err
	}

	fmt.Printf("%s: %d Hz, %d ch, %.2f s, gain %.6f\n",
		*outPath, wet.Rate, len(wet.Data), float64(wet.frames())/float64(wet.Rate), gain)

	return nil
}

func toRate(x []float64, from, to int) ([]float64, error) {
	if from == to {
		return x, nil
	}

	y, err := resample.ResampleAligned(x, float64(from), float64(to))
	if err != nil {
		return nil, fmt.Errorf("resample %d to %d Hz: %w", from, to, err)
	}

	return y, nil
}
