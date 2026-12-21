package synth

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-dsp/dsp/core"
	"github.com/cwbudde/algo-dsp/dsp/filter/biquad"
	"github.com/cwbudde/algo-dsp/dsp/filter/design"
	"github.com/cwbudde/algo-dsp/dsp/signal"
)

const (
	// filterOrder is the order of the two outer band filters, the default
	// order of dsp/filter/bank, whose octave filters are used as they are.
	filterOrder = 4
	// equaliserPeriods is the length of the window of CarrierEqualised in
	// periods of the centre frequency of a band.
	equaliserPeriods = 4.0
	// equaliserPulses is the shortest window of CarrierEqualised in grid
	// periods of the carrier.
	equaliserPulses = 4.0
)

// IR is a synthesised impulse response with one or two channels.
//
// Normalisation (definition A of docs/research.md §3): in every channel the
// direct path is exactly 1.0 at sample PreDelay, every sample before it is
// exactly 0, and every later sample is smaller than 1 in magnitude.
type IR struct {
	// SampleRate is the sample rate in Hz.
	SampleRate int
	// Channels holds one impulse response per channel, all of equal length.
	Channels [][]float64
	// PreDelay is the sample index of the direct path, the same in every
	// channel.
	PreDelay int
	// T60 holds per channel the T60 in seconds per octave band of Bands,
	// low to high, that the envelopes of the response were made from:
	// Params.T60 without calibration, the calibrated values with it. It is
	// nil for the unit impulse of a DRR of +Inf.
	T60 [][]float64
	// Passes holds per channel the number of calibration passes that the
	// response is the result of: that of Options.Calibration, or fewer
	// where the next pass would have made a sample after the direct path
	// reach 1 (ErrPeak) or left no tail, in which case the response is made
	// from the T60 of the last pass that did not. A pass that is not applied
	// is no error: a caller who needs the calibration checks Passes. It is
	// nil for the unit impulse of a DRR of +Inf.
	Passes []int
}

// Synthesize returns an impulse response with the reverberation times, the
// DRR and the pre-delay of p, made as the package comment describes.
//
// Normalisation (definition A of docs/research.md §3, "direct sound" as the
// anechoic source): in every channel the direct path is exactly 1.0 at
// sample p.PreDelay, every sample before it is exactly 0, and every later
// sample is smaller than 1 in magnitude. If a sample after the direct path
// would reach 1, Synthesize returns an error that wraps ErrPeak and names
// the parameter to change; it does not clip the response or rescale the
// direct path.
//
// The DRR is exact by construction: the energy of the direct path (1) over
// the energy of everything after it, which starts at the gap, beyond the
// direct-sound window of algo-dsp/measure/ir, so that ir.Analyzer.DRR with
// its default window reads p.DRR up to rounding. With p.DRR = +Inf the
// response is the unit impulse alone, p.PreDelay + 1 samples long.
// Otherwise every channel holds p.PreDelay + 1 + round(DecayDB/60 · T · fs)
// samples, at least up to the mixing time, where T is the longest T60 of p
// or, with calibration, the longest of those and of the calibrated values
// of every channel (IR.T60), at most twice the longest of p and at most the
// 60 s that Synthesize renders.
//
// By default (Options.Calibration) every channel is calibrated so that
// metrics.Measure reads the T60 of p from it; see the package comment for
// how close it comes and where it cannot.
//
// A second channel (Options.Channels = 2) has the same parameters and the
// direct path 1.0 at the same sample, and early part and tail of its own,
// independent of the first; it is calibrated from its own reading.
//
// Synthesize keeps no state between calls and may be called from several
// goroutines at once.
func Synthesize(p Params, o Options) (*IR, error) {
	cfg, err := resolve(p, o)
	if err != nil {
		return nil, err
	}

	h := &IR{SampleRate: p.SampleRate, PreDelay: cfg.pre}

	if math.IsInf(cfg.drr, 1) {
		for range cfg.channels {
			x := make([]float64, cfg.pre+1)
			x[cfg.pre] = 1
			h.Channels = append(h.Channels, x)
		}

		return h, nil
	}

	bands, err := cfg.filterBands()
	if err != nil {
		return nil, err
	}

	sigs := make([]*bandSignals, cfg.channels)

	for c := range cfg.channels {
		x, sig, t60, passes, err := cfg.calibrated(bands, c)
		if err != nil {
			return nil, err
		}

		sigs[c] = sig
		h.Channels = append(h.Channels, x)
		h.T60 = append(h.T60, t60)
		h.Passes = append(h.Passes, passes)
	}

	if cfg.passes == 0 {
		return h, nil
	}

	// The calibrated responses are rendered once more, at the length that
	// their longest T60 needs, but not shorter than that of Params.T60, and
	// equal in every channel. The tail is cut before it is scaled to the
	// DRR, which stays exact. Cutting it raises the scale by the energy
	// beyond the cut; if that would make a sample reach the direct path or
	// leave no tail, every channel keeps the response of its last pass, at
	// the length of the passes, which was checked when it was made.
	n := cfg.length

	for _, t60 := range h.T60 {
		n = max(n, cfg.lengthFor(t60))
	}

	cut := make([][]float64, len(sigs))

	for c, sig := range sigs {
		x, err := cfg.channel(sig, h.T60[c], n)

		switch {
		case errors.Is(err, ErrPeak) || errors.Is(err, errSilent):
			return h, nil
		case err != nil:
			return nil, err
		}

		cut[c] = x
	}

	h.Channels = cut

	return h, nil
}

// lengthFor returns the number of samples from the direct path on that the
// octave-band T60 t60 need: DecayDB/60 times the longest of them, at least
// up to the mixing time, and at most cfg.render.
func (cfg *config) lengthFor(t60 []float64) int {
	n := max(cfg.mix, int(math.Round(cfg.decay/60*slices.Max(t60)*cfg.fs))) + 1

	return min(n, cfg.render)
}

// calibrated synthesises channel c and calibrates it. It returns the
// response, cfg.render samples from the direct path on, the band signals
// it was made from, the octave-band T60 of its envelopes and the number of
// calibration passes applied. Each pass reads the response with
// metrics.Measure, corrects the T60 (calibration.step) and synthesises
// again from the same band signals. A pass whose synthesis would reach the
// direct path (ErrPeak) or leave no tail ends the calibration with the T60
// of the pass before; every other error is returned. See the package
// comment.
func (cfg *config) calibrated(bands []filterBand, c int) ([]float64, *bandSignals, []float64, int, error) {
	grid, err := cfg.grid(c)
	if err != nil {
		return nil, nil, nil, 0, err
	}

	cal := newCalibration(cfg.t60)
	sig := cfg.newBandSignals(bands, grid, c, cfg.passes > 0)

	x, err := cfg.channel(sig, cal.asked, cfg.render)
	if err != nil {
		return nil, nil, nil, 0, err
	}

	for pass := range cfg.passes {
		m, err := metrics.Measure(x, cfg.pre, int(cfg.fs), metrics.Options{})
		if err != nil {
			return nil, nil, nil, 0, fmt.Errorf("synth: calibration pass %d of channel %d: %w", pass+1, c, err)
		}

		next, err := cal.step(m)
		if err != nil {
			return nil, nil, nil, 0, fmt.Errorf("synth: calibration pass %d of channel %d: %w", pass+1, c, err)
		}

		y, err := cfg.channel(sig, next, cfg.render)

		switch {
		case errors.Is(err, ErrPeak) || errors.Is(err, errSilent):
			return x, sig, cal.asked, pass, nil
		case err != nil:
			return nil, nil, nil, 0, fmt.Errorf("synth: calibration pass %d of channel %d: %w", pass+1, c, err)
		}

		x = y
		cal.accept(next)
	}

	return x, sig, cal.asked, cfg.passes, nil
}

// filterBand is one band of the synthesis: a band filter and how its decay
// follows from the T60 of the octave bands.
type filterBand struct {
	lp, hp *biquad.Chain // nil passes the signal unchanged
	t60    interpolation
	// power is the power at the output of the band filter for white noise of
	// unit power at its input: the energy of its impulse response.
	power float64
	// window is the length in samples of the sliding window of
	// CarrierEqualised.
	window int
	// gain multiplies the band signal before its envelope: 1 for an octave
	// band and the two outer bands, and for a third-octave band the root of
	// the power of the octave band it lies in over the summed power of the
	// three third-octave bands that tile it (see filterBands).
	gain float64
}

// filter runs x in place through the band filter from a state of rest.
func (b *filterBand) filter(x []float64) {
	if b.lp != nil {
		b.lp.Reset()
		b.lp.ProcessBlock(x)
	}

	if b.hp != nil {
		b.hp.Reset()
		b.hp.ProcessBlock(x)
	}
}

// filterBands returns the bands of the synthesis, low to high: a lowpass at
// the lower edge of the lowest octave band, the bands of the resolution
// (the octave bands of Bands, or the third-octave bands of thirdOctaves
// that tile them), and a highpass at the upper edge of the highest octave
// band, so that the bands cover 0 Hz to half the sample rate and meet at
// their −3 dB points. An octave band takes its own T60, a third-octave band
// the interpolated one, and the two outer bands the T60 of the outer octave
// bands.
func (cfg *config) filterBands() ([]filterBand, error) {
	octave := octaves(cfg.fs).Bands()
	last := len(octave) - 1

	lowpass, err := design.ButterworthLP(octave[0].LowCutoff, filterOrder, cfg.fs)
	if err != nil {
		return nil, fmt.Errorf("synth: lowpass below %g Hz: %w", octave[0].LowCutoff, err)
	}

	highpass, err := design.ButterworthHP(octave[last].HighCutoff, filterOrder, cfg.fs)
	if err != nil {
		return nil, fmt.Errorf("synth: highpass above %g Hz: %w", octave[last].HighCutoff, err)
	}

	inner := octave

	var ip func(j int) interpolation

	switch cfg.res {
	case ResolutionThirdOctave:
		thirds, err := thirdOctaves(cfg.fs)
		if err != nil {
			return nil, err
		}

		inner = thirds.Bands()
		ip = func(j int) interpolation { return thirdInterpolation(j, len(octave)) }
	default:
		ip = func(j int) interpolation { return interpolation{lo: j, hi: j} }
	}

	bands := make([]filterBand, 0, len(inner)+2)
	centres := make([]float64, 0, len(inner)+2)

	bands = append(bands, filterBand{lp: biquad.NewChain(lowpass), t60: interpolation{lo: 0, hi: 0}})
	centres = append(centres, octave[0].LowCutoff)

	for j, o := range inner {
		bands = append(bands, filterBand{lp: o.LP, hp: o.HP, t60: ip(j)})
		centres = append(centres, o.CenterFreq)
	}

	bands = append(bands, filterBand{hp: biquad.NewChain(highpass), t60: interpolation{lo: last, hi: last}})
	centres = append(centres, octave[last].HighCutoff)

	grid := 1.0
	if cfg.tail == TailVelvet {
		grid = cfg.fs / VelvetDensity
	}

	// One second holds the impulse response of every band filter down to
	// the rounding: the slowest, the third-octave band at 50 Hz, decays by
	// 60 dB in well under 0.5 s.
	probe := make([]float64, int(cfg.fs))
	power := func(b *filterBand) float64 {
		clear(probe)
		probe[0] = 1
		b.filter(probe)

		return energy(probe)
	}

	for i := range bands {
		bands[i].power = power(&bands[i])
		bands[i].window = int(math.Ceil(math.Max(equaliserPeriods*cfg.fs/centres[i], equaliserPulses*grid)))
		bands[i].gain = 1
	}

	// The third-octave filters of order 4 overlap far more than the octave
	// filters do: three of them pass about 0.73 dB more power of a white
	// noise than the octave band they tile, so a tail made of them would
	// start louder between the outer bands than outside them. Each group of
	// three is scaled to the power of its octave band, so that the tail
	// starts as white as with octave bands. The lowpass and the highpass
	// keep the gain 1; where they overlap the outer third-octave bands the
	// power per Hz is not matched by construction, and TestWhiteStart
	// measures the two ends within 0.31 dB of the mean.
	if cfg.res == ResolutionThirdOctave {
		for i, o := range octave {
			sum := 0.0
			for j := range thirdsPerOctave {
				sum += bands[1+thirdsPerOctave*i+j].power
			}

			g := math.Sqrt(power(&filterBand{lp: o.LP, hp: o.HP}) / sum)
			for j := range thirdsPerOctave {
				bands[1+thirdsPerOctave*i+j].gain = g
			}
		}
	}

	return bands, nil
}

// bandSignals holds the signal of every band of one channel before its
// envelope: the carrier through the band filter and, for CarrierEqualised,
// the equaliser. The carriers depend on the seed, the channel and the band
// alone, so the signals do not depend on the T60, and every synthesis of a
// channel can share them.
type bandSignals struct {
	cfg   *config
	bands []filterBand
	grid  pulseGrid
	c     int
	// cache holds the signal of every band once computed; nil computes
	// every signal again on each use, which saves the memory where the
	// channel is synthesised once.
	cache [][]float64
	// buf and prefix are workspaces of computeBand.
	buf, prefix []float64
}

// newBandSignals returns the band signals of channel c on the grid g,
// cached if cache is set.
func (cfg *config) newBandSignals(bands []filterBand, g pulseGrid, c int, cache bool) *bandSignals {
	s := &bandSignals{cfg: cfg, bands: bands, grid: g, c: c, buf: make([]float64, cfg.render)}
	if cfg.carrier == CarrierEqualised {
		s.prefix = make([]float64, cfg.render+1)
	}

	if cache {
		s.cache = make([][]float64, len(bands))
	}

	return s
}

// band returns the signal of band b. The slice is valid until the next call
// if the signals are not cached, and must not be written.
func (s *bandSignals) band(b int) ([]float64, error) {
	if s.cache != nil && s.cache[b] != nil {
		return s.cache[b], nil
	}

	x := s.buf
	if s.cache != nil {
		x = make([]float64, s.cfg.render)
	}

	err := s.cfg.fillCarrier(x, s.grid, s.c, b)
	if err != nil {
		return nil, err
	}

	band := &s.bands[b]
	band.filter(x)

	if s.cfg.carrier == CarrierEqualised {
		equalise(x, s.prefix, s.cfg.mix, band.window, band.power)
	}

	if s.cache != nil {
		s.cache[b] = x
	}

	return x, nil
}

// channel synthesises the first n samples after the direct path of the
// channel of the band signals sig with the octave-band T60 t60: per band the
// band signal times its gain and its envelope, summed over the bands,
// scaled to the DRR and placed after the direct path. Two calls with other
// t60 differ in the envelopes only, and in the scale.
func (cfg *config) channel(sig *bandSignals, t60 []float64, n int) ([]float64, error) {
	c := sig.c
	tail := make([]float64, n)

	for b := range sig.bands {
		buf, err := sig.band(b)
		if err != nil {
			return nil, err
		}

		band := &sig.bands[b]

		// The envelope exp(−6·ln10·t/T60) in energy, t from the direct path.
		decay := 3 * math.Ln10 / (band.t60.at(t60) * cfg.fs)
		for i, v := range buf[:n] {
			tail[i] += band.gain * v * math.Exp(-decay*float64(i))
		}
	}

	e := energy(tail)
	if !(e > 0) || math.IsInf(e, 1) {
		return nil, fmt.Errorf("%w: channel %d, energy %g", errSilent, c, e)
	}

	gain := math.Sqrt(math.Pow(10, -cfg.drr/10) / e)
	if !(gain > 0) {
		return nil, fmt.Errorf("%w: a DRR of %g dB leaves no tail in float64; use +Inf for the unit impulse alone", errSilent, cfg.drr)
	}

	x := make([]float64, cfg.pre+n)
	x[cfg.pre] = 1

	// The carrier is zero before the gap, and the band filters are causal.
	for i := cfg.gap; i < n; i++ {
		v := gain * tail[i]
		if math.Abs(v) >= 1 || math.IsNaN(v) {
			return nil, cfg.peakError(c, i, v)
		}

		x[cfg.pre+i] = v
	}

	return x, nil
}

// errSilent is returned, wrapped, when the tail of a channel has no finite
// positive energy, so that it cannot be scaled to the DRR.
var errSilent = errors.New("synth: the tail has no finite positive energy")

// peakError describes a sample n after the direct path of channel c whose
// magnitude is not below that of the direct path.
func (cfg *config) peakError(c, n int, v float64) error {
	at := 1000 * float64(n) / cfg.fs
	if n < cfg.mix {
		return fmt.Errorf("%w: %.3g in channel %d at %.2f ms after it, before the mixing time; raise the DRR, lower the mixing time or raise the gap",
			ErrPeak, v, c, at)
	}

	return fmt.Errorf("%w: %.3g in channel %d at %.2f ms after it; raise the DRR or the T60", ErrPeak, v, c, at)
}

// pulseGrid holds the pulses that every band of one channel shares: their
// positions after the direct path and the gain that keeps the mean power of
// the carrier at 1 where the grid is thinned.
type pulseGrid struct {
	positions []int
	gains     []float64
}

// grid returns the pulse grid of channel c. The grid of the noise tail is
// every sample from the gap on, that of the velvet tail a velvet-noise
// sequence of VelvetDensity (dsp/signal.VelvetNoisePulses) moved so that its
// first point falls on the gap. Before the mixing time a grid point at t
// from the direct path is kept with the probability p = (t/t_mix)² and
// then carries the gain 1/√p, so that every point keeps the mean power 1.
// No point is kept for certain: the first reflection is the first point
// kept, at or after the gap.
func (cfg *config) grid(c int) (pulseGrid, error) {
	span := cfg.render - cfg.gap

	var positions []int

	if cfg.tail == TailVelvet {
		p, err := cfg.generator(seedVelvet, c, 0).VelvetNoisePulses(VelvetDensity, span)
		if err != nil {
			return pulseGrid{}, fmt.Errorf("synth: velvet noise: %w", err)
		}

		positions = p.Positions
		if len(positions) > 0 {
			shift := cfg.gap - positions[0]
			for i := range positions {
				positions[i] += shift
			}
		}
	} else {
		positions = make([]int, span)
		for i := range positions {
			positions[i] = cfg.gap + i
		}
	}

	if len(positions) == 0 {
		// A velvet span shorter than one grid period: no pulse at all.
		return pulseGrid{}, nil
	}

	draws, err := cfg.generator(seedThinning, c, 0).WhiteNoise(1, len(positions))
	if err != nil {
		return pulseGrid{}, fmt.Errorf("synth: thinning: %w", err)
	}

	g := pulseGrid{positions: positions[:0], gains: make([]float64, 0, len(positions))}
	mix := float64(cfg.mix)

	for i, n := range positions {
		prob := math.Min(1, (float64(n)/mix)*(float64(n)/mix))
		// draws[i] is uniform in [−1, 1).
		if (draws[i]+1)/2 >= prob {
			continue
		}

		g.positions = append(g.positions, n)
		g.gains = append(g.gains, 1/math.Sqrt(prob))
	}

	return g, nil
}

// fillCarrier fills x with the carrier of band b in channel c: zero except at
// the points of the grid, where it holds an amplitude of its own, independent
// of the other bands and channels, scaled so that the mean power of the
// carrier is 1. The amplitudes of the noise tail are uniform, those of the
// velvet tail a sign.
func (cfg *config) fillCarrier(x []float64, g pulseGrid, c, b int) error {
	clear(x)

	if len(g.positions) == 0 {
		return nil
	}

	u, err := cfg.generator(seedBand, c, b).WhiteNoise(1, len(g.positions))
	if err != nil {
		return fmt.Errorf("synth: carrier of band %d: %w", b, err)
	}

	if cfg.tail == TailVelvet {
		// One pulse per grid period of fs/VelvetDensity samples.
		scale := math.Sqrt(cfg.fs / VelvetDensity)
		for i, n := range g.positions {
			x[n] = math.Copysign(scale*g.gains[i], u[i])
		}

		return nil
	}

	// Uniform noise in [−1, 1] has the power 1/3.
	for i, n := range g.positions {
		x[n] = math.Sqrt(3) * g.gains[i] * u[i]
	}

	return nil
}

// equalise divides x from sample from on by its RMS over a centred window of
// the given length and multiplies it by √power, so that its short-time power
// is power. The window is shortened at the ends of x. prefix is a workspace
// of len(x) + 1 values.
func equalise(x, prefix []float64, from, window int, power float64) {
	n := len(x)
	if from >= n {
		return
	}

	prefix[0] = 0
	for i, v := range x {
		prefix[i+1] = prefix[i] + v*v
	}

	half := window / 2
	scale := math.Sqrt(power)

	for i := from; i < n; i++ {
		lo, hi := max(0, i-half), min(n, i+half+1)
		if ms := (prefix[hi] - prefix[lo]) / float64(hi-lo); ms > 0 {
			x[i] *= scale / math.Sqrt(ms)
		}
	}
}

// The purposes a seed is derived for.
const (
	seedVelvet = iota + 1
	seedThinning
	seedBand
)

// generator returns a signal generator whose seed is derived from the seed
// of the options, the purpose, the channel and the band.
func (cfg *config) generator(purpose, c, b int) *signal.Generator {
	return signal.NewGeneratorWithOptions(
		[]core.ProcessorOption{core.WithSampleRate(cfg.fs)},
		signal.WithSeed(deriveSeed(cfg.seed, purpose, c, b)),
	)
}

// deriveSeed mixes the seed with the purpose, the channel and the band by the
// finaliser of SplitMix64 (Steele, Lea, Flood 2014), so that neighbouring
// inputs give unrelated seeds.
func deriveSeed(seed int64, parts ...int) int64 {
	z := uint64(seed)
	for _, p := range parts {
		z += 0x9e3779b97f4a7c15 * (uint64(p) + 1)
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z ^= z >> 31
	}

	return int64(z)
}

// energy returns the sum of squares of x.
func energy(x []float64) float64 {
	e := 0.0
	for _, v := range x {
		e += v * v
	}

	return e
}
