package params

import (
	"errors"
	"fmt"
	"math"
)

// Errors returned by the estimators for input they cannot read.
var (
	// ErrSampleRate is returned for a sample rate that is not positive.
	ErrSampleRate = errors.New("params: sample rate must be positive")
	// ErrEmpty is returned for an empty signal.
	ErrEmpty = errors.New("params: the signal is empty")
	// ErrNonFinite is returned for a signal that holds NaN or ±Inf.
	ErrNonFinite = errors.New("params: the signal holds NaN or Inf")
	// ErrTooShort is returned for a signal shorter than one sub-frame of
	// EstimateT60 or one STFT frame of EstimateT60Distribution.
	ErrTooShort = errors.New("params: the signal is shorter than one analysis frame")
	// ErrOption is returned for an option out of range.
	ErrOption = errors.New("params: option out of range")
	// ErrNoBands is returned for a sample rate so low that no octave band
	// from 63 Hz on lies below half of it.
	ErrNoBands = errors.New("params: no octave band lies below half the sample rate")
)

// Status says whether a band has an estimate, and why not if it has none.
type Status int

const (
	// StatusNone is the zero value: the band was not estimated.
	StatusNone Status = iota
	// StatusOK means the band has an estimate.
	StatusOK
	// StatusNoEnergy means the band never rises far enough above its noise
	// floor for a decay of MinDropDB to be seen: the source does not excite
	// the band, or the noise covers it, or the signal is silent. A
	// stationary signal without pauses (a steady tone, legato chords) also
	// gives it, because the floor tracker takes such a signal for noise.
	StatusNoEnergy
	// StatusNoDecay means the band has energy above its noise floor but no
	// run of falling sub-frame energy passed the selection: the source
	// never stops in this band for long enough (a steady tone, steady
	// noise, legato playing).
	StatusNoDecay
	// StatusFitFailed means candidates were found, but too few fits of them
	// gave a decay time, or the fitted decay times hold no group of
	// MinDecays consistent ones.
	StatusFitFailed
	// StatusSourceDecay means the decays of the recording are those of the
	// source and not of a room. Either they are too smooth: single frequencies
	// fall along a straight line in dB, as the partials of a plucked string or
	// of a note with a long release do. Or they are chance finds, as among the
	// ends of the syllables of a dry voice: the two estimators of the T60 read
	// different ones, or the recording falls silent faster than the
	// reverberation they stand for would let it. EstimateRoom gives it where it has no DRR for that reason;
	// no estimator of the T60 does.
	StatusSourceDecay
)

// String returns a short name of the status.
func (s Status) String() string {
	switch s {
	case StatusNone:
		return "none"
	case StatusOK:
		return "ok"
	case StatusNoEnergy:
		return "no energy above the noise"
	case StatusNoDecay:
		return "no free decay"
	case StatusFitFailed:
		return "fit failed"
	case StatusSourceDecay:
		return "the source itself decays"
	default:
		return fmt.Sprintf("Status(%d)", int(s))
	}
}

// FitMethod selects how a decay time is fitted to one candidate decay.
type FitMethod int

const (
	// FitLikelihood is the maximum-likelihood fit of the damped-noise model
	// of Ratnam et al. (2003) to the samples of the band signal, extended by
	// a stationary noise term whose power is the noise floor of the band
	// (see the package comment). It is the default.
	FitLikelihood FitMethod = iota
	// FitDecayCurve fits the decay-plus-noise model of
	// algo-dsp/measure/ir.FitDecayFunction (one slope and a free noise term)
	// to the backward integral of the squared band signal over the
	// candidate. It is the alternative the package was measured against.
	FitDecayCurve
)

// String returns "likelihood" or "decay-curve".
func (m FitMethod) String() string {
	switch m {
	case FitLikelihood:
		return "likelihood"
	case FitDecayCurve:
		return "decay-curve"
	default:
		return fmt.Sprintf("FitMethod(%d)", int(m))
	}
}

// Aggregation selects how the decay times of the candidates of one band
// become the estimate of that band.
type Aggregation int

const (
	// AggregateFirstMode takes the first mode, from short to long, of a
	// kernel density of the logarithms of the decay times that has at least
	// MinDecays of them within one bandwidth: the median of those. The
	// bandwidth follows the scatter of the decay times (Silverman's rule of
	// thumb), so decay times that agree within their scatter form one mode,
	// and a separate group of longer ones (decays the source prolongs) does
	// not move it. It reads the histogram of Ratnam et al. (2003) and
	// Löllmann et al. (2010) from its short end, after Kendrick et al.
	// (2008). It is the default.
	AggregateFirstMode Aggregation = iota
	// AggregateShortestGroup takes the shortest group of consistent decay
	// times of a fixed width: the candidates are sorted by decay time, and
	// the first window [T, T·GroupWidth] in that order that holds at least
	// MinDecays of them is the group. The estimate is the median of the
	// group.
	AggregateShortestGroup
	// AggregateLowQuantile takes the LowQuantile quantile of the decay
	// times (at least MinDecays of them).
	AggregateLowQuantile
	// AggregateMedian takes the median of all decay times (at least
	// MinDecays of them). It leans to no side and is there for comparison.
	AggregateMedian
)

// String returns a short name of the rule.
func (a Aggregation) String() string {
	switch a {
	case AggregateFirstMode:
		return "first-mode"
	case AggregateShortestGroup:
		return "shortest-group"
	case AggregateLowQuantile:
		return "low-quantile"
	case AggregateMedian:
		return "median"
	default:
		return fmt.Sprintf("Aggregation(%d)", int(a))
	}
}

// Defaults of T60Options. Their reasons are in the package comment.
const (
	// DefaultSubframeSeconds is the default length of a sub-frame.
	DefaultSubframeSeconds = 0.01
	// DefaultMinDropDB is the default smallest fall in dB of the smoothed
	// sub-frame energy over a candidate.
	DefaultMinDropDB = 10.0
	// DefaultMinDecaySeconds is the default shortest candidate in seconds.
	DefaultMinDecaySeconds = 0.05
	// DefaultMinDecays is the default number of consistent decays a band
	// estimate needs.
	DefaultMinDecays = 3
	// DefaultGroupWidth is the default ratio of the longest to the shortest
	// decay time in a group of AggregateShortestGroup.
	DefaultGroupWidth = 1.25
	// DefaultLowQuantile is the default quantile of AggregateLowQuantile.
	DefaultLowQuantile = 0.25
)

// T60Options sets how EstimateT60 works. The zero value selects the
// defaults.
type T60Options struct {
	// SubframeSeconds is the length in seconds of the sub-frames whose
	// energy is followed to find candidate decays. Zero selects
	// DefaultSubframeSeconds.
	SubframeSeconds float64
	// MinDropDB is the smallest fall in dB of the smoothed sub-frame energy,
	// from the start of a candidate to its end, that makes a candidate.
	// Zero selects DefaultMinDropDB.
	MinDropDB float64
	// MinDecaySeconds is the shortest candidate in seconds. Zero selects
	// DefaultMinDecaySeconds.
	MinDecaySeconds float64
	// MinDecays is the number of consistent decay times a band needs for an
	// estimate. Zero selects DefaultMinDecays.
	MinDecays int
	// Fit selects the fit of one candidate. Zero selects FitLikelihood.
	Fit FitMethod
	// Aggregate selects how the candidates of a band become its estimate.
	// Zero selects AggregateFirstMode.
	Aggregate Aggregation
	// GroupWidth is the ratio of the longest to the shortest decay time of
	// a group of AggregateShortestGroup, above 1. Zero selects
	// DefaultGroupWidth.
	GroupWidth float64
	// LowQuantile is the quantile of AggregateLowQuantile, in (0, 1). Zero
	// selects DefaultLowQuantile.
	LowQuantile float64
	// TwoSlope also fits each candidate with two exponential terms (by
	// measure/ir.FitDecayFunction) and reports their aggregated decay times
	// in BandT60.EarlyT60 and LateT60. T60 is not affected.
	TwoSlope bool
}

// config holds validated options.
type config struct {
	subframe   float64
	minDropDB  float64
	minDecay   float64
	minDecays  int
	fit        FitMethod
	aggregate  Aggregation
	groupWidth float64
	quantile   float64
	twoSlope   bool
}

func (o T60Options) resolve() (config, error) {
	cfg := config{
		subframe:   orDefault(o.SubframeSeconds, DefaultSubframeSeconds),
		minDropDB:  orDefault(o.MinDropDB, DefaultMinDropDB),
		minDecay:   orDefault(o.MinDecaySeconds, DefaultMinDecaySeconds),
		minDecays:  o.MinDecays,
		fit:        o.Fit,
		aggregate:  o.Aggregate,
		groupWidth: orDefault(o.GroupWidth, DefaultGroupWidth),
		quantile:   orDefault(o.LowQuantile, DefaultLowQuantile),
		twoSlope:   o.TwoSlope,
	}

	if cfg.minDecays == 0 {
		cfg.minDecays = DefaultMinDecays
	}

	switch {
	case !positiveFinite(cfg.subframe):
		return cfg, fmt.Errorf("%w: SubframeSeconds %v", ErrOption, o.SubframeSeconds)
	case !positiveFinite(cfg.minDropDB):
		return cfg, fmt.Errorf("%w: MinDropDB %v", ErrOption, o.MinDropDB)
	case !positiveFinite(cfg.minDecay):
		return cfg, fmt.Errorf("%w: MinDecaySeconds %v", ErrOption, o.MinDecaySeconds)
	case cfg.minDecays < 1:
		return cfg, fmt.Errorf("%w: MinDecays %d", ErrOption, o.MinDecays)
	case cfg.fit != FitLikelihood && cfg.fit != FitDecayCurve:
		return cfg, fmt.Errorf("%w: Fit %v", ErrOption, o.Fit)
	case cfg.aggregate < AggregateFirstMode || cfg.aggregate > AggregateMedian:
		return cfg, fmt.Errorf("%w: Aggregate %v", ErrOption, o.Aggregate)
	case !(cfg.groupWidth > 1) || math.IsInf(cfg.groupWidth, 0):
		return cfg, fmt.Errorf("%w: GroupWidth %v", ErrOption, o.GroupWidth)
	case !(cfg.quantile > 0 && cfg.quantile < 1):
		return cfg, fmt.Errorf("%w: LowQuantile %v", ErrOption, o.LowQuantile)
	}

	return cfg, nil
}

func orDefault(v, def float64) float64 {
	if v == 0 {
		return def
	}

	return v
}

func positiveFinite(v float64) bool {
	return v > 0 && !math.IsInf(v, 0)
}

// BandT60 is the estimate of one octave band.
type BandT60 struct {
	// CenterFreq is the exact centre frequency of the band in Hz (IEC 61260,
	// base 10), as metrics.BandMeasurement.CenterFreq and synth.Bands give
	// it.
	CenterFreq float64
	// T60 is the estimated reverberation time in seconds, NaN unless
	// Status is StatusOK.
	T60 float64
	// Low and High bound the decay times the estimate rests on, in seconds:
	// the shortest and the longest of them (the mode of AggregateFirstMode,
	// the group of AggregateShortestGroup, all of them for the other
	// rules). They are a spread of the estimate, not a confidence interval.
	// NaN unless Status is StatusOK.
	Low, High float64
	// Decays is the number of candidate decays the estimate rests on: those
	// between Low and High.
	Decays int
	// Candidates is the number of candidate decays that were fitted with a
	// result, in or out of the group.
	Candidates int
	// Rejected is the number of runs of falling energy that passed the
	// length and drop limits but were left out because their decay curve
	// bends the wrong way for a free decay (concave in dB: the source was
	// still fading; see the package comment).
	Rejected int
	// NoisePower is the noise floor of the band: the mean power per sample
	// of the band signal that the minimum-statistics tracker reads, in the
	// squared units of the signal.
	NoisePower float64
	// PeakToNoiseDB is the largest smoothed sub-frame energy of the band over
	// its noise floor, in dB; −Inf for a silent band.
	PeakToNoiseDB float64
	// EarlyT60 and LateT60 are the decay times of the fast and the slow term
	// of the two-slope fit, aggregated over the candidates in which the fit
	// resolved both terms, in seconds. NaN unless T60Options.TwoSlope is set
	// and at least MinDecays candidates resolved both terms.
	EarlyT60, LateT60 float64
	// Status says whether the band has an estimate.
	Status Status
}

// T60Estimate is the result of EstimateT60.
type T60Estimate struct {
	// SampleRate is the sample rate of the signal in Hz.
	SampleRate int
	// Bands holds one estimate per octave band from 63 Hz to 8 kHz whose
	// upper edge lies below half the sample rate, low to high: the bands of
	// metrics.Measure and of synth.Bands.
	Bands []BandT60
	// Onsets is the number of onsets found in the signal and in its
	// percussive part, merged; candidates do not cross them.
	Onsets int
}

// T60s returns the estimated T60 of every band, low to high, NaN where a
// band has none: the form of synth.Params.T60.
func (e *T60Estimate) T60s() []float64 {
	out := make([]float64, len(e.Bands))
	for i, b := range e.Bands {
		out[i] = b.T60
	}

	return out
}
