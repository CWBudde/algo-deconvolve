package informed

import (
	"errors"
	"fmt"
	"math"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-vecmath"
)

// Errors returned for input the package cannot use.
var (
	// ErrSampleRate is returned for a sample rate outside 8 to 384 kHz.
	ErrSampleRate = errors.New("informed: sample rate out of range")
	// ErrChannels is returned for a recording that does not have one or two channels of equal
	// length.
	ErrChannels = errors.New("informed: the recording must have one or two channels of equal length")
	// ErrTooShort is returned for a recording or a dry signal of less than 0.1 s.
	ErrTooShort = errors.New("informed: the signal is too short")
	// ErrNonFinite is returned for a signal that holds NaN or ±Inf.
	ErrNonFinite = errors.New("informed: the signal holds NaN or Inf")
	// ErrSilent is returned if the dry signal or a channel of the recording holds only zeros.
	ErrSilent = errors.New("informed: the signal is silent")
	// ErrNoResponse is returned if nothing in the recording answers to the dry signal, as where
	// the two share only silence. A dry signal that does not belong to the recording mostly gives
	// a response all the same: see Result.Explained.
	ErrNoResponse = errors.New("informed: the recording holds no response to the dry signal")
	// ErrOption is returned for an option out of range.
	ErrOption = errors.New("informed: option out of range")
)

const (
	// DefaultLimit is the default of Options.Limit.
	DefaultLimit = 1.5
	// DefaultWienerShare is the default of Options.WienerShare.
	DefaultWienerShare = 1e-6
	// DefaultLengthSeconds is the default of Options.LengthSeconds.
	DefaultLengthSeconds = 2.5
	// DefaultMaxOffsetSeconds is the default of Options.MaxOffsetSeconds.
	DefaultMaxOffsetSeconds = 10.0

	minSampleRate, maxSampleRate = 8000, 384000
	// minSeconds is the shortest signal.
	minSeconds           = 0.1
	minLength, maxLength = 0.1, 10.0
	maxOffset            = 3600.0
)

// Solver selects how the recording is deconvolved by the dry signal.
type Solver int

const (
	// SolverRobust minimises a robust loss of the residual in the time-frequency domain, in which
	// other sounds that come and go count little. It is the default.
	SolverRobust Solver = iota
	// SolverWiener is plain Wiener deconvolution with one constant for all frequencies, the
	// baseline. It takes about a tenth of the time.
	SolverWiener
)

// String returns "robust" or "wiener".
func (s Solver) String() string {
	switch s {
	case SolverRobust:
		return "robust"
	case SolverWiener:
		return "wiener"
	default:
		return fmt.Sprintf("Solver(%d)", int(s))
	}
}

// Options sets how the response is estimated. The zero value selects the defaults.
type Options struct {
	// Solver selects the method.
	Solver Solver
	// Limit is the magnitude of a bin of a frame of the residual, over the one that is expected
	// there (root mean square), from which on SolverRobust counts it in proportion and no longer
	// squared. A lower limit holds off other sounds better and uses a clean recording less
	// well. It must be positive, and +Inf is least squares. Zero selects DefaultLimit.
	Limit float64
	// WienerShare is the constant λ of SolverWiener over the mean of |S|²: the response is
	// Y·S*/(|S|² + λ). Other sounds in the recording need a much larger one than the default,
	// 0.1 to 1. It must be positive and finite. Zero selects DefaultWienerShare.
	WienerShare float64
	// LengthSeconds is the length of the response that is fitted, from 0.1 to 10 s, but no
	// longer than the recording. What the recording holds of a longer response counts as
	// noise, so it should reach to where the decay is lost in the noise. The synthetic tail can
	// go on beyond it. The time grows with it, and not only with the recording. Zero selects
	// DefaultLengthSeconds.
	LengthSeconds float64
	// MaxOffsetSeconds is how much earlier or later than the recording the dry signal can start,
	// up to an hour. The memory grows with it where it is not short against the signals. Zero
	// selects DefaultMaxOffsetSeconds.
	MaxOffsetSeconds float64
	// NoTail leaves the response as it was fitted below the point where its decay meets the
	// noise, instead of continuing it by a synthetic decay (see Decay).
	NoTail bool
	// NoFill leaves out of the response what the dry signal does not excite (Result.Band),
	// instead of continuing the direct path and the decay there. IR is then limited to that band.
	// Its direct path is a pulse that the band makes wide and low, but that is still scaled to
	// 1.0, so that all of IR is louder than the true response: by 12 dB if a quarter of all
	// frequencies up to half the sample rate is excited. Level makes up for it.
	NoFill bool
	// NoDrift takes the clocks of the two files to run at the same speed, as they do if one device
	// played the dry signal and recorded it, instead of estimating the drift between them and
	// correcting it (see Result.Drift). That saves the time of the search.
	NoDrift bool
	// Seed selects the noise of the synthetic parts. Equal input, options and seeds give equal
	// output on one platform.
	Seed int64
}

// DecayStatus says what became of the decay in an octave band.
type DecayStatus int

const (
	// DecayMeasured marks a band whose T60 was measured, and whose tail is replaced unless
	// Options.NoTail is set.
	DecayMeasured DecayStatus = iota
	// DecayNotExcited marks a band that the dry signal excites over less than half of its
	// width. What lies outside of Result.Band is filled unless Options.NoFill is set.
	DecayNotExcited
	// DecayNotMeasured marks a band that is excited, but in which no decay stands out of the
	// noise. The response stays there as it was fitted, its noise included.
	DecayNotMeasured
	// DecayTooShort marks a band that decays about as fast as the octave filter that it is
	// measured with, as where there is no room. The response stays there as it was fitted.
	DecayTooShort
)

// String names the status.
func (s DecayStatus) String() string {
	switch s {
	case DecayMeasured:
		return "measured"
	case DecayNotExcited:
		return "not excited"
	case DecayNotMeasured:
		return "not measured"
	case DecayTooShort:
		return "too short"
	default:
		return fmt.Sprintf("DecayStatus(%d)", int(s))
	}
}

// Decay is the decay of the fitted response in one octave band, and where the synthetic one takes
// over.
type Decay struct {
	// CenterFreq is the exact centre frequency of the band in Hz, as in synth.Bands.
	CenterFreq float64
	// Excited is the share of the width of the band that Result.Band covers, from 0 to 1.
	Excited float64
	// T60 is the reverberation time in seconds as metrics.Measure reads it from the fitted
	// response. Where that finds too little range above the noise it comes from a fit of an
	// exponential and a noise (measure/ir.Analyzer.FitDecay), if that is within a factor of 2
	// of the nearest lower band that has one. It is NaN unless Status is DecayMeasured.
	T60 float64
	// Splice is the time in seconds after the direct path at which the synthetic decay takes
	// over: 5 dB above the point at which the decay meets the noise (Lundeby 1995), but not
	// before 50 ms. It is NaN unless Status is DecayMeasured.
	Splice float64
	Status DecayStatus
}

// Result is an impulse response by definition A of docs/research.md §3, with its level and its
// place in the recording: recording[c] is about Level times the convolution of the dry signal
// with IR[c], put Offset samples later,
//
//	recording[c][n] ≈ Level · Σ_i IR[c][i] · dry[n−Offset−i]
//
// If a drift between the clocks was corrected, IR and Offset belong to the clock of the recording, and
// the dry signal in this equation is the one that this clock would have recorded,
//
//	dry′[m] = dry(m / (1 + Drift·1e-6))
//
// in place of dry. To get the recording back, convert the dry signal to 1+Drift·1e-6 times its
// sample rate first, for example with dsp/resample of algo-dsp: NewRational(N+1, N) with N the
// whole number next to 1e6/Drift, or NewRational(N−1, N) with 1e6/|Drift| for a negative drift, with
// WithCutoffScale(1) and WithTapsPerPhase(64), and the delay of its filter, GroupDelayOutput, taken out. That
// is a filter of 64·N coefficients, and half a gigabyte for 1 ppm.
type Result struct {
	// SampleRate is the sample rate in Hz of IR.
	SampleRate int
	// IR holds one impulse response per channel, all of equal length, with the direct path
	// included. In channel 0 the direct path is exactly 1.0 at PreDelay[0]. Channel 1 keeps its
	// level and its delay relative to channel 0. The samples before a direct path hold the error
	// of the estimate, and what arrives before the sound that was taken for the direct path.
	IR [][]float64
	// PreDelay is the sample of the direct path in each channel of IR: the first peak that
	// reaches half the largest sample, in the excited band. In the earlier channel it is 5 ms
	// as a rule. It is not the travel time to the microphone. The direct paths of the two channels
	// can be up to 0.1 s apart. Offset+PreDelay[c] is the delay of the direct
	// sound in channel c of the recording against the dry signal.
	PreDelay []int
	// Level is the level of the dry signal in the recording, by its direct path in channel 0. It
	// is negative if the recording has the opposite polarity.
	Level float64
	// Offset is the sample of the recording to which sample 0 of the convolution belongs. It is
	// negative if the dry signal starts before the recording does, and can be down to −5 ms if
	// they start together. A drift counts from sample 0 of the dry signal on, so where that lies far
	// outside of the recording an error of Drift moves Offset: by half a sample at 48 kHz for 0.01 ppm
	// and a quarter of an hour.
	Offset int
	// Drift is how much longer the dry signal takes in the recording than in its file, in parts per
	// million: positive if the clock of the recording runs faster than that of whatever played the
	// dry signal. It is the one ratio for the whole recording and both channels that was corrected,
	// and 0 if none was, because there is no drift, because it does not stand out of its uncertainty, or
	// because it lies beyond 300 ppm. See the package comment.
	Drift float64
	// Band is the set of frequencies that the dry signal excites, as metrics.ExcitedBand
	// defines it: those within 30 dB of its loudest one, smoothed in third octaves. Outside of it
	// IR is not measured but continued, or empty with Options.NoFill.
	Band metrics.Band
	// Explained is the share of the energy of each channel of the recording, from the start of the
	// dry signal to LengthSeconds after its end, that the dry signal through the fitted response
	// explains, before any of it is replaced. IR explains less, because it is measured in Band only and
	// its tail is synthetic: on a real recording of music 0.98 and 0.96 in the two channels instead
	// of 0.99. It is 1 for a recording that holds nothing else, and can be negative. It tells a dry signal that does not belong to
	// the recording only if the recording is several times as long as the response: with 13 s and
	// the default of 2.5 s such a signal reads below 0.25, and with 3 s up to 0.65. The package
	// comment has more numbers.
	Explained []float64
	// Decays holds the decay per channel and octave band, low to high.
	Decays [][]Decay
}

// Estimate returns the impulse response between a dry signal and a recording of it with one or two
// channels, at the same sample rate. See the package comment for the method, and Result for the
// normalisation (definition A of docs/research.md §3: the direct path of channel 0 is exactly 1.0
// at PreDelay[0]).
//
// The two files need not start together, and either can hold what the other does not, up to
// Options.MaxOffsetSeconds. Nor do their clocks have to run at the same speed: a constant drift of up to
// 300 ppm between them is estimated and corrected (Result.Drift), unless Options.NoDrift is set.
//
// It returns the errors of this package, which say what the input is not. It does not change its
// input and is safe for concurrent use.
func Estimate(recording [][]float64, dry []float64, sampleRate int, opts Options) (*Result, error) {
	opts, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	err = check(recording, dry, sampleRate)
	if err != nil {
		return nil, err
	}

	band, err := metrics.ExcitedBand(dry, sampleRate, metrics.Options{})
	if err != nil {
		return nil, fmt.Errorf("informed: %w", err)
	}

	res := &Result{SampleRate: sampleRate, Band: band}

	err = res.estimate(recording, dry, opts)

	switch {
	case errors.Is(err, ErrNoResponse):
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("informed: %w", err)
	}

	return res, nil
}

// estimate fills in the result from input that was checked.
func (res *Result) estimate(recording [][]float64, dry []float64, opts Options) error {
	// Powers of two, so that the level of a signal changes no bit of the response.
	s, dryScale := scaled(dry)
	y, scales := make([][]float64, len(recording)), make([]int, len(recording))

	for c, x := range recording {
		y[c], scales[c] = scaled(x)
	}

	arrivals, loud, err := align(y, s, res.Band, res.SampleRate, opts.maxOffset(res.SampleRate))
	if err != nil {
		return err
	}

	var starts []curve

	if !opts.NoDrift {
		s, arrivals, starts, err = res.synchronise(y, s, arrivals, loud, opts)
		if err != nil {
			return err
		}
	}

	at, err := res.place(y, len(s), arrivals, opts)
	if err != nil {
		return err
	}

	lead := at.lead
	res.Offset = at.offset

	responses, mask, err := res.fit(at.window(y), s, at, starts, opts)
	if err != nil {
		return err
	}

	early := responses[0].direct

	for _, r := range responses {
		if r.level == 0 || math.IsNaN(r.level) || math.IsInf(r.level, 0) {
			return ErrNoResponse
		}

		early = min(early, r.direct)
	}

	// What lies further before the direct path than the lead is no part of the response.
	early = max(0, early-lead)
	res.Offset += early

	for c, r := range responses {
		r.h, r.direct = r.h[early:], r.direct-early

		h, decays, err := r.finish(mask, opts, 2*opts.Seed+int64(c))
		if err != nil {
			return err
		}

		// Channel 1 at its level over that of channel 0.
		vecmath.ScaleBlockInPlace(h, math.Ldexp(r.level/responses[0].level, scales[c]-scales[0]))

		res.IR, res.PreDelay, res.Decays = append(res.IR, h), append(res.PreDelay, r.direct), append(res.Decays, decays)
	}

	res.normalise()
	res.Level *= math.Ldexp(responses[0].level, scales[0]-dryScale)

	return nil
}

// placement is where the response to the dry signal is looked for in the recording.
type placement struct {
	// offset is the sample of the recording to which sample 0 of the response brings sample 0 of the
	// dry signal.
	offset int
	// from and to bound what of the recording is used. What it holds before the dry signal starts
	// and after its reverberation has gone says nothing about the response.
	from, to int
	// lead is the sample of the response at which the direct path is expected, length is its
	// length, and the direct path is looked for in its first search samples.
	lead, length, search int
}

// window returns the part of a recording that is used.
func (at placement) window(y [][]float64) [][]float64 {
	out := make([][]float64, len(y))
	for c, x := range y {
		out[c] = x[at.from:at.to]
	}

	return out
}

// place returns where the response is looked for, from the arrivals of a dry signal of a number of
// samples.
func (res *Result) place(y [][]float64, samples int, arrivals []arrival, opts Options) (placement, error) {
	fs := float64(res.SampleRate)

	first, last := arrivals[0].first, arrivals[0].largest
	for _, a := range arrivals {
		first, last = min(first, a.first), max(last, a.largest)
	}

	at := placement{lead: int(math.Round(leadSeconds * fs)), length: min(int(math.Round(opts.LengthSeconds*fs)), len(y[0]))}
	at.offset, at.search = first-at.lead, last-first+2*at.lead+1
	at.from, at.to = max(0, at.offset), min(len(y[0]), at.offset+samples+at.length)

	if at.to <= at.from {
		return placement{}, ErrNoResponse
	}

	for _, x := range at.window(y) {
		if energy(x) == 0 {
			return placement{}, ErrNoResponse
		}
	}

	return at, nil
}

// fit returns the fitted response of every channel of y, the window of the recording at the given
// place, and the weights of the excited band that it is limited to. starts holds the constants
// that the robust solver starts from, nil if they are not known yet.
func (res *Result) fit(y [][]float64, s []float64, at placement, starts []curve, opts Options) ([]*response, []float64, error) {
	p, err := newProblem(s, at.offset-at.from, at.lead, at.length, len(y[0]), res.SampleRate)
	if err != nil {
		return nil, nil, err
	}

	mask := excited(res.Band, p.short.SpectrumLen(), res.SampleRate)
	responses := make([]*response, len(y))

	for c, x := range y {
		var f fit

		if opts.Solver == SolverWiener {
			f, err = p.wiener(x, curve{opts.WienerShare, opts.WienerShare})
		} else {
			var share curve
			if starts != nil {
				share = starts[c]
			}

			f, err = p.robust(x, share, opts.Limit)
		}

		if err != nil {
			return nil, nil, err
		}

		rest, _, err := p.residual(x, f.h, nil)
		if err != nil {
			return nil, nil, err
		}

		res.Explained = append(res.Explained, 1-energy(rest)/energy(x))

		responses[c], err = newResponse(p.short, f, mask, at.search, res.SampleRate)
		if err != nil {
			return nil, nil, err
		}
	}

	return responses, mask, nil
}

// normalise brings the responses to one length and the direct path of channel 0 to exactly 1, and
// sets Level to what that takes.
func (res *Result) normalise() {
	longest := 0
	for _, h := range res.IR {
		longest = max(longest, len(h))
	}

	res.Level = res.IR[0][res.PreDelay[0]]

	for c, h := range res.IR {
		h = append(h, make([]float64, longest-len(h))...)
		vecmath.ScaleBlockInPlace(h, 1/res.Level)
		res.IR[c] = h
	}

	res.IR[0][res.PreDelay[0]] = 1
}

// resolve checks the options and fills in the defaults.
func (o Options) resolve() (Options, error) {
	for _, v := range []struct {
		value *float64
		def   float64
	}{
		{&o.Limit, DefaultLimit},
		{&o.WienerShare, DefaultWienerShare},
		{&o.LengthSeconds, DefaultLengthSeconds},
		{&o.MaxOffsetSeconds, DefaultMaxOffsetSeconds},
	} {
		if *v.value == 0 {
			*v.value = v.def
		}
	}

	switch {
	case o.Solver != SolverRobust && o.Solver != SolverWiener:
		return o, fmt.Errorf("%w: %v", ErrOption, o.Solver)
	case !(o.Limit > 0):
		return o, fmt.Errorf("%w: a limit of %g", ErrOption, o.Limit)
	case !(o.WienerShare > 0) || math.IsInf(o.WienerShare, 1):
		return o, fmt.Errorf("%w: a Wiener constant of %g", ErrOption, o.WienerShare)
	case !(o.LengthSeconds >= minLength && o.LengthSeconds <= maxLength):
		return o, fmt.Errorf("%w: a response of %g s, want %g to %g s", ErrOption, o.LengthSeconds, minLength, maxLength)
	case !(o.MaxOffsetSeconds > 0 && o.MaxOffsetSeconds <= maxOffset):
		return o, fmt.Errorf("%w: a largest offset of %g s, want up to %g s", ErrOption, o.MaxOffsetSeconds, maxOffset)
	}

	return o, nil
}

// maxOffset returns MaxOffsetSeconds in samples.
func (o Options) maxOffset(sampleRate int) int {
	return int(math.Round(o.MaxOffsetSeconds * float64(sampleRate)))
}

// check returns an error for signals that the package cannot use.
func check(recording [][]float64, dry []float64, sampleRate int) error {
	switch {
	case sampleRate < minSampleRate || sampleRate > maxSampleRate:
		return fmt.Errorf("%w: %d Hz", ErrSampleRate, sampleRate)
	case len(recording) != 1 && len(recording) != 2:
		return fmt.Errorf("%w: %d channels", ErrChannels, len(recording))
	case len(recording[0]) != len(recording[len(recording)-1]):
		return fmt.Errorf("%w: %d and %d samples", ErrChannels, len(recording[0]), len(recording[1]))
	}

	for i, x := range append([][]float64{dry}, recording...) {
		name := "the dry signal"
		if i > 0 {
			name = fmt.Sprintf("channel %d of the recording", i-1)
		}

		if float64(len(x)) < minSeconds*float64(sampleRate) {
			return fmt.Errorf("%w: %s has %d samples", ErrTooShort, name, len(x))
		}

		for j, v := range x {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("%w: %s at sample %d", ErrNonFinite, name, j)
			}
		}

		if vecmath.MaxAbs(x) == 0 {
			return fmt.Errorf("%w: %s", ErrSilent, name)
		}
	}

	return nil
}

// scaled returns x over the power of two that brings its largest sample between 0.5 and 1, and
// the exponent of that power.
func scaled(x []float64) ([]float64, int) {
	_, exponent := math.Frexp(vecmath.MaxAbs(x))
	out := make([]float64, len(x))

	for i, v := range x {
		out[i] = math.Ldexp(v, -exponent)
	}

	return out, exponent
}
