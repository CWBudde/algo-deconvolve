package synth

import (
	"fmt"
	"math"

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
// Otherwise every channel holds p.PreDelay + 1 + round(DecayDB/60 · max T60
// · fs) samples, at least up to the mixing time.
//
// A second channel (Options.Channels = 2) has the same parameters and the
// direct path 1.0 at the same sample, and early part and tail of its own,
// independent of the first.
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

	for c := range cfg.channels {
		x, err := cfg.channel(bands, c)
		if err != nil {
			return nil, err
		}

		h.Channels = append(h.Channels, x)
	}

	return h, nil
}

// filterBand is one band of the synthesis: a band filter and the decay in it.
type filterBand struct {
	lp, hp *biquad.Chain // nil passes the signal unchanged
	t60    float64
	// power is the power at the output of the band filter for white noise of
	// unit power at its input: the energy of its impulse response.
	power float64
	// window is the length in samples of the sliding window of
	// CarrierEqualised.
	window int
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
// the lower edge of the lowest octave band, the octave bands of Bands, and a
// highpass at the upper edge of the highest octave band, so that the bands
// cover 0 Hz to half the sample rate and meet at their −3 dB points. The
// two outer bands take the T60 of their neighbour.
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

	bands := make([]filterBand, 0, len(octave)+2)
	centres := make([]float64, 0, len(octave)+2)

	bands = append(bands, filterBand{lp: biquad.NewChain(lowpass), t60: cfg.t60[0]})
	centres = append(centres, octave[0].LowCutoff)

	for i, o := range octave {
		bands = append(bands, filterBand{lp: o.LP, hp: o.HP, t60: cfg.t60[i]})
		centres = append(centres, o.CenterFreq)
	}

	bands = append(bands, filterBand{hp: biquad.NewChain(highpass), t60: cfg.t60[last]})
	centres = append(centres, octave[last].HighCutoff)

	grid := 1.0
	if cfg.tail == TailVelvet {
		grid = cfg.fs / VelvetDensity
	}

	// One second holds the impulse response of every band filter down to
	// the rounding: the slowest, the lowpass at 44.7 Hz, decays by 60 dB in
	// well under 0.1 s.
	probe := make([]float64, int(cfg.fs))

	for i := range bands {
		clear(probe)
		probe[0] = 1
		bands[i].filter(probe)
		bands[i].power = energy(probe)
		bands[i].window = int(math.Ceil(math.Max(equaliserPeriods*cfg.fs/centres[i], equaliserPulses*grid)))
	}

	return bands, nil
}

// channel synthesises channel c: per band the carrier, the band filter, the
// equaliser and the envelope, summed over the bands, scaled to the DRR and
// placed after the direct path.
func (cfg *config) channel(bands []filterBand, c int) ([]float64, error) {
	grid, err := cfg.grid(c)
	if err != nil {
		return nil, err
	}

	tail := make([]float64, cfg.length)
	buf := make([]float64, cfg.length)

	var prefix []float64
	if cfg.carrier == CarrierEqualised {
		prefix = make([]float64, cfg.length+1)
	}

	for b := range bands {
		err = cfg.fillCarrier(buf, grid, c, b)
		if err != nil {
			return nil, err
		}

		band := &bands[b]
		band.filter(buf)

		if cfg.carrier == CarrierEqualised {
			equalise(buf, prefix, cfg.mix, band.window, band.power)
		}

		// The envelope exp(−6·ln10·t/T60) in energy, t from the direct path.
		decay := 3 * math.Ln10 / (band.t60 * cfg.fs)
		for n, v := range buf {
			tail[n] += v * math.Exp(-decay*float64(n))
		}
	}

	e := energy(tail)
	if !(e > 0) || math.IsInf(e, 1) {
		return nil, fmt.Errorf("synth: the tail of channel %d has the energy %g", c, e)
	}

	gain := math.Sqrt(math.Pow(10, -cfg.drr/10) / e)
	if !(gain > 0) {
		return nil, fmt.Errorf("synth: a DRR of %g dB leaves no tail in float64; use +Inf for the unit impulse alone", cfg.drr)
	}

	x := make([]float64, cfg.pre+cfg.length)
	x[cfg.pre] = 1

	// The carrier is zero before the gap, and the band filters are causal.
	for n := cfg.gap; n < cfg.length; n++ {
		v := gain * tail[n]
		if math.Abs(v) >= 1 || math.IsNaN(v) {
			return nil, cfg.peakError(c, n, v)
		}

		x[cfg.pre+n] = v
	}

	return x, nil
}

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
	span := cfg.length - cfg.gap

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
