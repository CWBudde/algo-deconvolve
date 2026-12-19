package bench

import (
	"errors"
	"fmt"
	"math"
	"math/rand"

	"github.com/cwbudde/algo-dsp/dsp/core"
	"github.com/cwbudde/algo-dsp/dsp/signal"
)

// DryPeak is the peak magnitude of every signal returned by Dry.
const DryPeak = 0.5

// DryKind selects a synthetic dry signal. The kinds are ordered from sparse to
// sustained: the further down the list, the less often the room is heard
// decaying on its own.
type DryKind int

const (
	// DryImpulses is a train of single-sample clicks of random sign and level.
	DryImpulses DryKind = iota
	// DryChirps is a train of logarithmic sweeps of 60 to 150 ms, or of half
	// a slot where that is shorter (above 3 sweeps per second).
	DryChirps
	// DryNotesHard is a sequence of harmonic notes that stop within 2 ms and,
	// at rates below 50 notes per second, leave exact silence before the next
	// note.
	DryNotesHard
	// DryNotesSoft is the same sequence with an exponential release (60 dB in
	// 0.4 s), so the source itself decays after each note.
	DryNotesSoft
	// DryPlucked is a sequence of harmonic tones that decay from their onset,
	// the higher partials faster, and overlap.
	DryPlucked
	// DrySustained is a legato sequence of three-note chords without gaps.
	DrySustained
)

// DryKinds returns all kinds, from sparse to sustained.
func DryKinds() []DryKind {
	return []DryKind{DryImpulses, DryChirps, DryNotesHard, DryNotesSoft, DryPlucked, DrySustained}
}

// String returns a short name usable in scenario names.
func (k DryKind) String() string {
	switch k {
	case DryImpulses:
		return "impulses"
	case DryChirps:
		return "chirps"
	case DryNotesHard:
		return "notes-hard"
	case DryNotesSoft:
		return "notes-soft"
	case DryPlucked:
		return "plucked"
	case DrySustained:
		return "sustained"
	default:
		return fmt.Sprintf("DryKind(%d)", int(k))
	}
}

// defaultRate returns the number of events per second used when
// DryConfig.Rate is zero.
func (k DryKind) defaultRate() float64 {
	switch k {
	case DryChirps, DrySustained:
		return 1
	default:
		return 2
	}
}

// DryConfig describes a synthetic dry signal.
type DryConfig struct {
	Kind       DryKind
	SampleRate int
	// Duration is the length in seconds.
	Duration float64
	// Rate is the number of events (clicks, sweeps, notes, chords) per
	// second. Zero selects 2 per second, or 1 for chirps and sustained tones.
	Rate float64
	Seed int64
}

const (
	// releaseFloor is the amplitude at which a decaying note is cut (−140 dB).
	releaseFloor = 1e-7
	// softReleaseTau is the time constant of the release of DryNotesSoft.
	softReleaseTau = 0.06
	// maxPartials limits the number of harmonics of a note.
	maxPartials = 12
)

// Dry returns a synthetic dry signal with peak magnitude DryPeak. Equal
// configurations give equal samples.
//
// Events sit on a jittered grid: event k starts in the first 30 % of the slot
// [k/Rate, (k+1)/Rate). The chords of DrySustained are the exception: they
// start exactly at k/Rate. Notes take their pitch from a pentatonic scale between
// 110 Hz and 880 Hz and have harmonics with amplitude 1/k.
func Dry(cfg DryConfig) ([]float64, error) {
	rate := cfg.Rate
	if rate == 0 {
		rate = cfg.Kind.defaultRate()
	}

	switch {
	case cfg.SampleRate <= 0:
		return nil, errors.New("bench: sample rate must be positive")
	case !(cfg.Duration > 0) || math.IsInf(cfg.Duration, 0):
		return nil, errors.New("bench: duration must be positive and finite")
	case !(rate > 0) || math.IsInf(rate, 0):
		return nil, errors.New("bench: rate must be positive and finite")
	case rate > float64(cfg.SampleRate)/4:
		return nil, errors.New("bench: rate must not exceed a quarter of the sample rate")
	}

	d := dryRenderer{
		fs:   float64(cfg.SampleRate),
		rate: rate,
		rng:  rand.New(rand.NewSource(cfg.Seed)), //nolint:gosec // reproducible test signals, not security randomness
		out:  make([]float64, int(math.Round(cfg.Duration*float64(cfg.SampleRate)))),
	}

	if len(d.out) == 0 {
		return nil, errors.New("bench: duration is shorter than one sample")
	}

	var err error

	switch cfg.Kind {
	case DryImpulses:
		d.impulses()
	case DryChirps:
		err = d.chirps()
	case DryNotesHard:
		d.notes(false)
	case DryNotesSoft:
		d.notes(true)
	case DryPlucked:
		d.plucked()
	case DrySustained:
		d.sustained()
	default:
		return nil, fmt.Errorf("bench: unknown dry kind %d", int(cfg.Kind))
	}

	if err != nil {
		return nil, err
	}

	peak := math.Abs(d.out[peakIndex(d.out, 0, len(d.out))])
	if peak == 0 {
		return nil, errors.New("bench: the dry signal is silent; raise the duration or the rate")
	}

	for i := range d.out {
		d.out[i] *= DryPeak / peak
	}

	return d.out, nil
}

type dryRenderer struct {
	fs, rate float64
	rng      *rand.Rand
	out      []float64
}

// slots returns the number of event slots that start inside the signal.
func (d *dryRenderer) slots() int {
	return int(math.Ceil(float64(len(d.out)) / d.fs * d.rate))
}

// onset returns the first sample of event k.
func (d *dryRenderer) onset(k int) int {
	return int((float64(k) + 0.3*d.rng.Float64()) / d.rate * d.fs)
}

func (d *dryRenderer) impulses() {
	for k := range d.slots() {
		at := d.onset(k)
		level := 0.5 + 0.5*d.rng.Float64()

		if d.rng.Intn(2) == 0 {
			level = -level
		}

		if at < len(d.out) {
			d.out[at] = level
		}
	}
}

func (d *dryRenderer) chirps() error {
	gen := signal.NewGenerator(core.WithSampleRate(d.fs))

	for k := range d.slots() {
		at := d.onset(k)
		seconds := math.Min(0.06+0.09*d.rng.Float64(), 0.5/d.rate)
		from := 100 + 200*d.rng.Float64()
		to := math.Min(3000+5000*d.rng.Float64(), 0.4*d.fs)
		count := int(seconds * d.fs)

		if count < 2 || at >= len(d.out) {
			continue
		}

		sweep, err := gen.LogSweep(from, to, 1, count)
		if err != nil {
			return fmt.Errorf("bench: generate chirp: %w", err)
		}

		fade := min(int(0.005*d.fs), count/2)

		for i, v := range sweep {
			if at+i >= len(d.out) {
				break
			}

			d.out[at+i] += v * edge(i, fade) * edge(count-1-i, fade)
		}
	}

	return nil
}

// notes renders harmonic notes with a 5 ms attack. A hard note is released
// within 2 ms; a soft note decays exponentially after its end.
func (d *dryRenderer) notes(soft bool) {
	attack := int(0.005 * d.fs)
	hardRelease := max(int(0.002*d.fs), 1)

	for k := range d.slots() {
		at := d.onset(k)
		held := int((0.35 + 0.25*d.rng.Float64()) / d.rate * d.fs)
		freq := d.pitch()

		total := held + hardRelease
		if soft {
			total = held + int(-math.Log(releaseFloor)*softReleaseTau*d.fs)
		}

		d.addHarmonic(at, total, freq, 0, func(i int) float64 {
			gain := edge(i, attack)

			switch {
			case i < held:
				return gain
			case soft:
				return gain * math.Exp(-float64(i-held)/(softReleaseTau*d.fs))
			default:
				return gain * edge(total-1-i, hardRelease)
			}
		})
	}
}

// plucked renders tones whose partials decay from the onset: partial k has
// the decay time T60/(1 + 0.3·(k−1)), with T60 between 0.6 and 1.5 s.
func (d *dryRenderer) plucked() {
	attack := int(0.002 * d.fs)

	for k := range d.slots() {
		at := d.onset(k)
		t60 := 0.6 + 0.9*d.rng.Float64()
		freq := d.pitch()
		total := int(t60 * d.fs * -20 * math.Log10(releaseFloor) / 60)

		d.addHarmonic(at, total, freq, t60, func(i int) float64 { return edge(i, attack) })
	}
}

// sustained renders one three-note chord per slot, crossfaded over 30 ms with
// its neighbours.
func (d *dryRenderer) sustained() {
	fade := int(0.03 * d.fs)
	slot := d.fs / d.rate

	for k := range d.slots() {
		at := int(float64(k) * slot)
		total := int(float64(k+1)*slot) - at + fade

		for range 3 {
			d.addHarmonic(at, total, d.pitch(), 0, func(i int) float64 {
				return edge(i, fade) * edge(total-1-i, fade)
			})
		}
	}
}

// pitch draws a note of the major pentatonic scale on A between 110 Hz and
// 880 Hz.
func (d *dryRenderer) pitch() float64 {
	steps := [...]int{0, 2, 4, 7, 9}
	semitone := steps[d.rng.Intn(len(steps))] + 12*d.rng.Intn(3)

	return 110 * math.Pow(2, float64(semitone)/12)
}

// addHarmonic adds count samples of a harmonic tone at sample at, shaped by
// env. With t60 > 0, partial k also decays by 60 dB in t60/(1 + 0.3·(k−1))
// seconds. Each partial is a damped two-pole resonator, y[n] = 2r·cos(ω)·y[n−1]
// − r²·y[n−2], which costs two multiplications per sample.
func (d *dryRenderer) addHarmonic(at, count int, freq, t60 float64, env func(i int) float64) {
	count = min(count, len(d.out)-at)
	if count <= 0 {
		return
	}

	tone := make([]float64, count)

	for k := 1; k <= maxPartials && float64(k)*freq < 0.4*d.fs; k++ {
		omega := 2 * math.Pi * float64(k) * freq / d.fs
		r := 1.0

		if t60 > 0 {
			r = math.Pow(10, -3*(1+0.3*float64(k-1))/(t60*d.fs))
		}

		// y[n] = r^n · sin(ω·n) / k.
		a1, a2 := 2*r*math.Cos(omega), r*r
		y1, y2 := 0.0, -math.Sin(omega)/(r*float64(k))

		for i := range tone {
			y := a1*y1 - a2*y2
			tone[i] += y1
			y1, y2 = y, y1
		}
	}

	for i, v := range tone {
		d.out[at+i] += v * env(i)
	}
}

// edge is a raised-cosine fade: 0 at i = 0, 1 from i = length on.
func edge(i, length int) float64 {
	if i >= length || length <= 0 {
		return 1
	}

	return 0.5 - 0.5*math.Cos(math.Pi*float64(i)/float64(length))
}
