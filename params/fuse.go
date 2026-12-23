package params

import (
	"errors"
	"fmt"
	"math"
)

// ErrMismatch is returned by FuseT60 for two estimates that are missing or
// whose sample rates or bands differ.
var ErrMismatch = errors.New("params: the estimates do not belong together")

// fuseAgreement is the largest ratio of the two decay times that still counts
// as agreement: the width of a group of consistent decay times
// (DefaultGroupWidth).
const fuseAgreement = DefaultGroupWidth

// FusedBand is the fused estimate of one octave band with the two estimates
// it comes from.
type FusedBand struct {
	// CenterFreq is the exact centre frequency of the band in Hz.
	CenterFreq float64
	// T60 is the fused reverberation time in seconds, NaN unless Status is
	// StatusOK.
	T60 float64
	// Confidence is the ratio of the shorter to the longer of the two decay
	// times, in [0, 1]: 1 where they are equal, 0.5 where one is twice the
	// other. It is 0 where one or both are missing, because nothing
	// confirms the estimate then. It measures agreement, not a probability:
	// a source that decays more slowly than the room misleads both.
	Confidence float64
	// Decays is the estimate of EstimateT60 from the free decays.
	Decays BandT60
	// Distribution is the estimate of EstimateT60Distribution.
	Distribution BandDistribution
	// Status is StatusOK if at least one of the two has an estimate, else
	// the status of Decays.
	Status Status
}

// FusedT60 is the result of EstimateT60Fused and FuseT60.
type FusedT60 struct {
	// SampleRate is the sample rate of the signal in Hz.
	SampleRate int
	// Bands holds one estimate per octave band, the bands of
	// T60Estimate.Bands.
	Bands []FusedBand
}

// T60s returns the fused T60 of every band, low to high, NaN where a band has
// none: the form of synth.Params.T60.
func (e *FusedT60) T60s() []float64 {
	out := make([]float64, len(e.Bands))
	for i, b := range e.Bands {
		out[i] = b.T60
	}

	return out
}

// EstimateT60Fused estimates the reverberation time per octave band from one
// channel x of a recording with both estimators of the package,
// EstimateT60 with the given options and EstimateT60Distribution, and fuses
// them by the rule of FuseT60.
//
// It returns the errors of the two, so it needs a signal of at least one STFT
// frame (ErrTooShort). It does not change x and is safe for concurrent use.
func EstimateT60Fused(x []float64, sampleRate int, opts T60Options) (*FusedT60, error) {
	_, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	// The distribution first: it is the cheaper one and needs more signal.
	distribution, err := EstimateT60Distribution(x, sampleRate)
	if err != nil {
		return nil, err
	}

	decays, err := EstimateT60(x, sampleRate, opts)
	if err != nil {
		return nil, err
	}

	return FuseT60(decays, distribution)
}

// FuseT60 fuses the two estimates of one signal, band by band:
//
//   - Where the two agree within a factor of 1.25, their difference is taken as
//     scatter, which falls on both sides, and the fused T60 is their
//     geometric mean.
//   - Where they differ by more, one of them reads something else than the
//     room. A source that fades prolongs a decay and never shortens it, so
//     the fused T60 is the shorter of the two.
//   - Where only one has an estimate, the fused T60 is that one, with a
//     Confidence of 0.
//
// It returns ErrMismatch if an estimate is nil or the two differ in the
// sample rate or the bands.
func FuseT60(decays *T60Estimate, distribution *DistributionEstimate) (*FusedT60, error) {
	switch {
	case decays == nil || distribution == nil:
		return nil, fmt.Errorf("%w: an estimate is nil", ErrMismatch)
	case decays.SampleRate != distribution.SampleRate:
		return nil, fmt.Errorf("%w: sample rates %d and %d Hz", ErrMismatch, decays.SampleRate, distribution.SampleRate)
	case len(decays.Bands) != len(distribution.Bands):
		return nil, fmt.Errorf("%w: %d and %d bands", ErrMismatch, len(decays.Bands), len(distribution.Bands))
	}

	out := &FusedT60{SampleRate: decays.SampleRate, Bands: make([]FusedBand, len(decays.Bands))}

	for i, a := range decays.Bands {
		b := distribution.Bands[i]
		if a.CenterFreq != b.CenterFreq {
			return nil, fmt.Errorf("%w: band %d at %v and %v Hz", ErrMismatch, i, a.CenterFreq, b.CenterFreq)
		}

		f := FusedBand{CenterFreq: a.CenterFreq, T60: math.NaN(), Decays: a, Distribution: b, Status: StatusOK}

		switch {
		case a.Status == StatusOK && b.Status == StatusOK:
			f.T60, f.Confidence = fuse(a.T60, b.T60)
		case a.Status == StatusOK:
			f.T60 = a.T60
		case b.Status == StatusOK:
			f.T60 = b.T60
		default:
			f.Status = a.Status
		}

		out.Bands[i] = f
	}

	return out, nil
}

// fuse returns the fused T60 of two estimates and their ratio, the shorter
// over the longer.
func fuse(a, b float64) (t60, ratio float64) {
	short, long := math.Min(a, b), math.Max(a, b)

	ratio = short / long
	if long <= fuseAgreement*short {
		return math.Sqrt(short * long), ratio
	}

	return short, ratio
}
