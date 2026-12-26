package bench

import (
	"errors"
	"fmt"
	"math"
	"math/rand"

	"github.com/cwbudde/algo-dsp/dsp/filter/biquad"
	"github.com/cwbudde/algo-dsp/dsp/filter/design"
)

// VoiceConfig describes a synthetic dry voice.
type VoiceConfig struct {
	SampleRate int
	// Duration is the length in seconds.
	Duration float64
	// Seed selects the speaker (pitch, length of the vocal tract, pace) and
	// everything that is said.
	Seed int64
}

// voiceEnd is the way a syllable ends.
type voiceEnd int

const (
	// endStop closes the vocal tract within 5 to 15 ms.
	endStop voiceEnd = iota
	// endFade lets the voice die away over 60 to 300 ms.
	endFade
	// endBreath goes over into a breath that dies away over 80 to 350 ms.
	endBreath
	voiceEnds
)

const (
	// voiceStep is the time in seconds after which the formants and the pitch
	// are set anew.
	voiceStep = 0.001
	// voiceLead is the largest pause in seconds before the first syllable.
	voiceLead = 0.3
	// voiceMinRate is the lowest sample rate in Hz: the band up to 4 kHz holds
	// the first three formants of every speaker.
	voiceMinRate = 8000
)

// vowels holds the first three formants in Hz of ten vowels, the means of the 33
// men of Peterson and Barney (1952).
var vowels = [][3]float64{
	{270, 2290, 3010},
	{390, 1990, 2550},
	{530, 1840, 2480},
	{660, 1720, 2410},
	{730, 1090, 2440},
	{570, 840, 2410},
	{440, 1020, 2240},
	{300, 870, 2240},
	{640, 1190, 2390},
	{490, 1350, 1690},
}

// Voice returns a synthetic dry voice with peak magnitude DryPeak. Equal
// configurations give equal samples. It is a source for tests and no speech:
// nothing it says is a word.
//
// It is a source of glottal pulses through a cascade of moving resonances, after
// the formant synthesiser of Klatt (1980):
//
//   - Source. The pulse of Rosenberg (1971), open for 0.4 and closing for 0.16
//     of a period, differentiated for the radiation of the lips, with a breath
//     noise about 16 dB below it. The pitch of the speaker lies between 85 and
//     240 Hz; it starts a syllable up to 20 % above or below that and glides by
//     up to 25 %, with a jitter of 1 % from period to period.
//   - Vocal tract. Five resonances: the first three glide between two of ten
//     vowels of Peterson and Barney (1952), the upper two stay at 3.3 and
//     3.75 kHz, all scaled by the length of the vocal tract of the speaker (1 to
//     1.2). Their bandwidths are 60, 90, 130, 200 and 250 Hz, so the voice rings
//     for less than 40 ms (60 dB) once the source stops.
//   - Syllables of 80 to 350 ms, spread evenly on a logarithmic scale. Three in five
//     start with a consonant without voice of 20 to 130 ms: noise through a
//     band-pass at 1.8 to 7 kHz, 3 to 20 dB below the vowel. They follow
//     each other at once or after a pause: 45 % within 30 ms, 25 % after 30 to
//     200 ms, 20 % after 0.2 to 0.6 s and 10 % after 0.6 to 1.4 s, after
//     the three groups of short, medium and long pauses that Campione and
//     Véronis (2002) find in speech.
//   - Ends. An estimator of decays reads the ends of the syllables, so they
//     differ: a stop (5 to 15 ms), a fade (60 to 300 ms), or a breath, noise
//     through the same resonances that dies away over 80 to 350 ms.
//     The level in a fade and a breath falls to nothing at the end along a
//     curve between a straight line and a cube, and not along an exponential.
//   - Level. The syllables scatter by ±6 dB, and within a phrase, up to the next
//     pause above 0.2 s, the level falls by up to 6 dB.
//
// The figures without a source are choices that sound like a voice, not
// measurements.
//
// It returns an error for a sample rate below 8 kHz and for a duration that is
// not positive and finite or in which nothing is said.
func Voice(cfg VoiceConfig) ([]float64, error) {
	switch {
	case cfg.SampleRate < voiceMinRate:
		return nil, fmt.Errorf("bench: a voice needs a sample rate of %d Hz or more", voiceMinRate)
	case !(cfg.Duration > 0) || math.IsInf(cfg.Duration, 0):
		return nil, errors.New("bench: duration must be positive and finite")
	}

	v := newVoiceRenderer(cfg)
	v.speak()

	if len(v.out) == 0 {
		return nil, errors.New("bench: duration is shorter than one sample")
	}

	peak := math.Abs(v.out[peakIndex(v.out, 0, len(v.out))])
	if peak == 0 {
		return nil, errors.New("bench: the voice is silent; raise the duration")
	}

	for i := range v.out {
		v.out[i] *= DryPeak / peak
	}

	return v.out, nil
}

// voiceRenderer holds the speaker and the signal.
type voiceRenderer struct {
	fs  float64
	rng *rand.Rand
	out []float64
	// pitch is the mean pitch in Hz and tract the factor of the formants.
	pitch, tract float64
}

func newVoiceRenderer(cfg VoiceConfig) *voiceRenderer {
	v := &voiceRenderer{
		fs:  float64(cfg.SampleRate),
		rng: rand.New(rand.NewSource(cfg.Seed)), //nolint:gosec // reproducible test signals, not security randomness
		out: make([]float64, int(math.Round(cfg.Duration*float64(cfg.SampleRate)))),
	}

	// A short vocal tract goes with a high voice, but not strictly.
	high := v.rng.Float64()
	v.pitch = 85 * math.Pow(240.0/85, high)
	v.tract = 1 + 0.15*high + v.between(0, 0.05)

	return v
}

// between draws a value between lo and hi.
func (v *voiceRenderer) between(lo, hi float64) float64 { return lo + (hi-lo)*v.rng.Float64() }

// samples returns the number of samples in a time in seconds.
func (v *voiceRenderer) samples(seconds float64) int { return int(seconds * v.fs) }

// speak fills the signal with syllables.
func (v *voiceRenderer) speak() {
	level := 1.0

	for at := v.samples(v.between(0, voiceLead)); at < len(v.out); {
		gain := level * math.Pow(10, v.between(-6, 6)/20)

		if v.rng.Float64() < 0.6 {
			at += v.consonant(at, gain)
		}

		at += v.syllable(at, gain)

		pause := v.pause()
		at += v.samples(pause)

		if level *= math.Pow(10, -v.between(0, 2)/20); pause > 0.2 || level < 0.5 {
			level = 1
		}
	}
}

// pause draws the time in seconds between two syllables.
func (v *voiceRenderer) pause() float64 {
	switch u := v.rng.Float64(); {
	case u < 0.45:
		return v.between(0, 0.03)
	case u < 0.7:
		return v.between(0.03, 0.2)
	case u < 0.9:
		return v.between(0.2, 0.6)
	default:
		return v.between(0.6, 1.4)
	}
}

// consonant adds a noise burst without voice at sample at and returns its
// length in samples.
func (v *voiceRenderer) consonant(at int, gain float64) int {
	count := v.samples(v.between(0.02, 0.13))
	centre := math.Min(1800*math.Pow(7000.0/1800, v.rng.Float64()), 0.4*v.fs)
	filter := biquad.NewSection(design.Bandpass(centre, v.between(0.8, 3), v.fs))
	attack := v.samples(v.between(0.002, 0.04))
	release := v.samples(0.01)
	noise := make([]float64, count)

	for i := range noise {
		noise[i] = filter.ProcessSample(v.rng.NormFloat64()) * edge(i, attack) * edge(count-1-i, release)
	}

	v.add(at, noise, gain*math.Pow(10, -v.between(3, 20)/20))

	return count
}

// syllable adds a voiced syllable at sample at and returns its length in samples
// up to the end of what is held; a fade or a breath reaches past it, and the
// next syllable can start in it.
func (v *voiceRenderer) syllable(at int, gain float64) int {
	held := v.samples(0.08 * math.Pow(0.35/0.08, v.rng.Float64()))
	attack := v.samples(v.between(0.005, 0.04))
	end := voiceEnd(v.rng.Intn(int(voiceEnds)))
	shape := v.between(1, 3)

	release := map[voiceEnd]float64{
		endStop:   v.between(0.005, 0.015),
		endFade:   v.between(0.06, 0.3),
		endBreath: v.between(0.08, 0.35),
	}[end]
	total := held + v.samples(release)

	// The level of the voice and that of the breath noise.
	falling := func(i int) float64 {
		if i < held {
			return edge(i, attack)
		}

		return edge(i, attack) * math.Pow(1-float64(i-held)/float64(total-held), shape)
	}
	voiced, breath := falling, func(i int) float64 { return 0.05 * falling(i) }

	if end == endBreath {
		over := v.samples(0.03)
		loud := v.between(0.1, 0.4)
		voiced = func(i int) float64 { return falling(i) * edge(held-1-i, over) * boolean(i < held) }
		breath = func(i int) float64 {
			return falling(i) * (0.05 + (loud-0.05)*(1-edge(held-1-i, over)*boolean(i < held)))
		}
	}

	// Room for the resonances to ring out.
	tone := make([]float64, total+v.samples(0.05))
	v.excite(tone[:total], voiced, breath)
	v.resonate(tone, total)
	v.add(at, tone, gain)

	return held
}

// boolean returns 1 for true and 0 for false.
func boolean(b bool) float64 {
	if b {
		return 1
	}

	return 0
}

// excite writes the source of a syllable: glottal pulses with the level voiced
// and noise with the level breath.
func (v *voiceRenderer) excite(out []float64, voiced, breath func(i int) float64) {
	from := v.pitch * v.between(0.8, 1.2)
	to := from * v.between(0.75, 1.25)
	phase, jitter, before := 0.0, 1.0, 0.0

	for i := range out {
		flow := glottalFlow(phase)
		// The slope of the flow, scaled to about 1 at its largest whatever the pitch.
		slope := (flow - before) * v.fs / (from * 10)
		before = flow

		out[i] = slope*voiced(i) + breath(i)*v.rng.NormFloat64()

		phase += jitter * (from + (to-from)*float64(i)/float64(len(out))) / v.fs
		if phase >= 1 {
			phase--
			jitter = 1 + 0.01*v.rng.NormFloat64()
		}
	}
}

// glottalFlow is the pulse of Rosenberg (1971) over one period, phase in [0, 1).
func glottalFlow(phase float64) float64 {
	const opening, closing = 0.4, 0.16

	switch {
	case phase < opening:
		return 0.5 - 0.5*math.Cos(math.Pi*phase/opening)
	case phase < opening+closing:
		return math.Cos(math.Pi / 2 * (phase - opening) / closing)
	default:
		return 0
	}
}

// resonate filters x with the resonances of a vocal tract that moves from one
// vowel to another over the first total samples.
func (v *voiceRenderer) resonate(x []float64, total int) {
	from, to := vowels[v.rng.Intn(len(vowels))], vowels[v.rng.Intn(len(vowels))]
	bandwidths := []float64{60, 90, 130, 200, 250}
	step := max(1, v.samples(voiceStep))
	chain := make([]*biquad.Section, len(bandwidths))

	for k := range chain {
		chain[k] = biquad.NewSection(biquad.Identity())
	}

	for at := 0; at < len(x); at += step {
		way := math.Min(1, float64(at)/float64(total))

		for k, section := range chain {
			f := []float64{0, 0, 0, 3300, 3750}[k]
			if k < len(from) {
				f = from[k] + (to[k]-from[k])*way
			}

			section.Coefficients = resonance(math.Min(f*v.tract, 0.45*v.fs), bandwidths[k], v.fs)
		}

		block := x[at:min(at+step, len(x))]
		for _, section := range chain {
			section.ProcessBlock(block)
		}
	}
}

// resonance returns the digital resonator of Klatt (1980) with the centre f and
// the bandwidth b in Hz and a gain of 1 at 0 Hz.
func resonance(f, b, fs float64) biquad.Coefficients {
	r := math.Exp(-math.Pi * b / fs)
	a1, a2 := -2*r*math.Cos(2*math.Pi*f/fs), r*r

	return biquad.Coefficients{B0: 1 + a1 + a2, A1: a1, A2: a2}
}

// add adds x, scaled to a root mean square of gain over its own length, at
// sample at.
func (v *voiceRenderer) add(at int, x []float64, gain float64) {
	e := energy(x)
	if e == 0 {
		return
	}

	scale := gain / math.Sqrt(e/float64(len(x)))
	for i, s := range x[:max(0, min(len(x), len(v.out)-at))] {
		v.out[at+i] += scale * s
	}
}
