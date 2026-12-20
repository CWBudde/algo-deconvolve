package metrics

import (
	"fmt"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

// Measurement holds the room-acoustic quantities of one impulse response,
// taken from its direct path on, exactly as Score takes them for each side
// of a comparison: Score fills the True and the Estimate sides of
// ChannelReport.DRR, C50, C80 and of every BandReport from one Measurement
// each. A quantity that does not exist is NaN.
type Measurement struct {
	// Bands holds the decay times per octave band from 63 Hz to 8 kHz, low
	// to high, the bands of ChannelReport.Bands: those whose upper edge is
	// below half the sample rate.
	Bands []BandMeasurement
	// DRR is the direct-to-reverberant ratio in dB as defined at
	// ChannelReport.DRR, with the direct-sound window of
	// Options.DRRWindowMs at the direct path: +Inf if nothing follows the
	// window, −Inf if the window holds no energy, NaN if the response has
	// no energy from its direct path on.
	DRR float64
	// C50 and C80 are the clarity in dB as defined at ChannelReport.C50.
	C50 float64
	C80 float64
	// edc is the Schroeder integral of ChannelReport.EDCDistance, nil if
	// the response has no energy.
	edc []float64
}

// BandMeasurement holds the decay times of one octave band of one impulse
// response, as the True or the Estimate side of a BandReport.
type BandMeasurement struct {
	// CenterFreq is the exact centre frequency of the band in Hz, as
	// BandReport.CenterFreq.
	CenterFreq float64
	// T60 is the reverberation time in seconds: the noise-compensated T30
	// of measure/ir.Analyzer.AnalyzeBands, else its T20, NaN if the band has
	// neither. T60From says which.
	T60     float64
	T60From DecaySource
	// EDT is the early decay time in seconds, NaN if the band has none.
	EDT float64
	// FilterT60 is the reverberation time of the octave filter itself, as
	// BandReport.FilterT60.
	FilterT60 float64
	// T60FilterLimited and EDTFilterLimited mark a decay time that is
	// finite and shorter than FilterLimitFactor times FilterT60, as
	// BandReport.T60FilterLimited and EDTFilterLimited do.
	T60FilterLimited bool
	EDTFilterLimited bool
}

// Measure returns the room-acoustic quantities of the impulse response h,
// whose direct path is at sample preDelay, taken from that sample on as
// Score takes them (definition A of docs/research.md §3): the decay times
// per octave band with the limit of the octave filter, the DRR with the
// window of opts.DRRWindowMs, and the clarity. Only opts.DRRWindowMs of the
// options matters; every option is validated as Score does. For the same
// response, sample rate and options it gives bit for bit the values that
// Score reports for that response.
//
// It returns an error for a sample rate that is not positive, an empty or
// not finite h, a pre-delay outside h, or an option out of range.
func Measure(h []float64, preDelay, sampleRate int, opts Options) (*Measurement, error) {
	cfg, err := opts.resolve()
	if err != nil {
		return nil, err
	}

	switch {
	case sampleRate <= 0:
		return nil, fmt.Errorf("metrics: sample rate %d must be positive", sampleRate)
	case preDelay < 0 || preDelay >= len(h):
		return nil, fmt.Errorf("metrics: pre-delay %d is outside the %d samples of the response", preDelay, len(h))
	}

	err = validateSignal("the response", h)
	if err != nil {
		return nil, err
	}

	a := newAnalysis(cfg, sampleRate)
	m := a.measure(h[preDelay:])

	return &m, nil
}

// newAnalysis returns the analysis of Score and Measure at the sample rate
// fs, without the excited band, which only Score needs.
func newAnalysis(cfg config, fs int) *analysis {
	a := &analysis{
		cfg:     cfg,
		fs:      float64(fs),
		an:      mir.NewAnalyzer(float64(fs)),
		octaves: bank.Octave(1, float64(fs), bank.WithFrequencyRange(bandLowHz, bandHighHz)),
	}

	a.filterT60 = a.filterDecay(fs)

	return a
}
