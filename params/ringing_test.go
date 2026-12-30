package params

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"slices"
	"testing"
)

// ringingStrings returns seconds of a plucked instrument with three strings: a note every
// 0.15 to 1.2 s that rings on until its string is played again. Every partial is a
// pair of modes, one per direction in which the string vibrates, whose
// frequencies differ by up to beat Hz and of which the second decays half as fast.
func ringingStrings(seconds, beat float64, seed uint64) []float64 {
	rng := rand.New(rand.NewPCG(seed, 41)) //nolint:gosec // reproducible test signals
	between := func(lo, hi float64) float64 { return lo + (hi-lo)*rng.Float64() }
	x := make([]float64, int(seconds*testRate))

	type stroke struct{ at, choir int }

	var strokes []stroke
	for at := between(0, 0.2); at < seconds; at += between(0.15, 1.2) {
		strokes = append(strokes, stroke{int(at * testRate), rng.IntN(3)})
	}

	const damped, attack = 0.02 * testRate, 0.002

	for n, s := range strokes {
		end := len(x)

		for _, next := range strokes[n+1:] {
			if next.choir == s.choir {
				end = next.at + damped

				break
			}
		}

		pitch := []float64{110, 165, 247}[s.choir] * math.Pow(2, float64(rng.IntN(13))/12)
		t60, gain := between(1, 3), 0.1*math.Pow(10, -between(0, 0.5))

		for p := 1.0; p <= 15 && p*pitch < 7000; p++ {
			for mode := range 2 {
				decay := 3 * math.Ln10 * (1 + 0.1*(p-1)) / (t60 * between(0.7, 1.3))
				freq, level := p*pitch, gain/p

				if mode == 1 {
					decay /= 2
					freq += between(-beat, beat)
					level *= between(0.3, 1)
				}

				phase := 2 * math.Pi * rng.Float64()

				for i := s.at; i < min(len(x), end); i++ {
					at := float64(i-s.at) / testRate
					fade := math.Min(1, at/attack) * math.Min(1, float64(end-i)/damped)
					x[i] += level * fade * math.Exp(-decay*at) * math.Sin(2*math.Pi*freq*at+phase)
				}
			}
		}
	}

	return x
}

// stringSeeds are seeds of ringingStrings(8, 4, seed). Of the first 32, 16 had an
// estimate before the check of docs/decisions.md item 2.8, and none has one with it.
func stringSeeds() []uint64 { return []uint64{3, 7, 28} }

// TestStringRefused checks that a string whose partials beat has no estimate, and
// that it is the check for ringing sources that refuses it; and that the same string
// in a tail of 0 dB and less keeps its estimate. With partials that do not beat
// sourceDecays refuses it already. The last part pins a limit: in a tail of 0.5 s
// strings that ring for longer are refused as well. The T60 that is read there
// is that of the strings, so the estimate that is lost was wrong.
//
// Measured: residual −30.7 to −28.8 dB and undershoot 0.23 to 0.30 dry, −18.7 to
// −17.4 dB and 0.000 to 0.027 in the tail of 1.2 s, undershoot 0.15 in that of 0.5 s,
// where a T60 of 2.6 s is read at 1 kHz.
func TestStringRefused(t *testing.T) {
	t.Parallel()

	for _, seed := range stringSeeds() {
		s := ringingStrings(8, 4, seed)
		x := slices.Clone(s)
		addNoise(x, 40, seed)

		before := slices.Clone(x)
		est := roomOf(t, [][]float64{x})
		t.Logf("seed %d, dry: %v, agreement %.2f, rest %.2f, residual %.1f dB, undershoot %.3f",
			seed, est.Status, est.Agreement, est.Rest, est.ModeResidual, est.Undershoot)

		if est.Status != StatusSourceDecay || len(est.Band.Intervals) != 0 {
			t.Errorf("seed %d: a dry string reads as a room: %v, DRR %+v", seed, est.Status, est.DRR)
		}

		// The older check lets it pass, so nothing else refuses it.
		if !borneOut(est.Agreement, est.Rest) || !decaysAlike(est.T60) && math.IsNaN(est.Agreement) {
			t.Errorf("seed %d: agreement %v and rest %v refuse it already", seed, est.Agreement, est.Rest)
		}

		if !(est.ModeResidual < maxResidualDB-3 && est.Undershoot > 2*minUndershoot) {
			t.Errorf("seed %d: residual %.1f dB, undershoot %.3f", seed, est.ModeResidual, est.Undershoot)
		}

		if !slices.Equal(x, before) {
			t.Error("the recording was changed")
		}

		again := roomOf(t, [][]float64{x})
		if again.Status != est.Status || again.ModeResidual != est.ModeResidual || again.Undershoot != est.Undershoot {
			t.Errorf("seed %d: two calls differ", seed)
		}

		for _, drr := range []float64{0, -5} {
			wet := roomOf(t, played(t, s, tailOf(t, 1.2, drr, 1, 61)))
			t.Logf("seed %d, DRR %g dB: %v, %.1f dB, residual %.1f dB, undershoot %.3f",
				seed, drr, wet.Status, wet.DRR.Value, wet.ModeResidual, wet.Undershoot)

			if wet.Status != StatusOK {
				t.Errorf("seed %d in a tail of %g dB: %v", seed, drr, wet.Status)
			}
		}
	}

	short := roomOf(t, played(t, ringingStrings(8, 4, stringSeeds()[0]), tailOf(t, 0.5, 0, 1, 61)))
	t.Logf("T60 0.5 s: %v, read as %.1f s at 1 kHz, undershoot %.3f", short.Status, short.T60[0].T60s()[4], short.Undershoot)

	if short.Status != StatusSourceDecay {
		t.Errorf("in a tail of 0.5 s: %v; the limit named in the package comment is gone, correct it", short.Status)
	}
}

// TestStringChannels checks the pairs: a mono recording on two channels, also with
// a delay, reads as the one channel does; two microphones that hear the same sound
// at different times have no estimate; a silent channel changes nothing.
func TestStringChannels(t *testing.T) {
	t.Parallel()

	const lag = 20

	late := func(x []float64) []float64 { return append(make([]float64, lag), x[:len(x)-lag]...) }
	noisy := func(x []float64, seed uint64) []float64 {
		y := slices.Clone(x)
		addNoise(y, 40, seed)

		return y
	}

	inverted := func(x []float64) []float64 {
		for i := range x {
			x[i] = -x[i]
		}

		return x
	}

	s := ringingStrings(8, 4, 3)
	reverberant := convolve(t, s, tailOf(t, 1.2, 0, 1, 61)[0])[:len(s)]

	check := func(t *testing.T, clean []float64) {
		t.Helper()

		x := noisy(clean, 1)
		one := roomOf(t, [][]float64{x})
		silent := make([]float64, len(x))

		for _, tc := range []struct {
			name string
			y    [][]float64
			same bool
		}{
			{"copy", [][]float64{x, x}, true},
			{"late copy", [][]float64{x, late(x)}, true},
			{"noise of its own, no delay", [][]float64{x, noisy(clean, 2)}, true},
			{"noise of its own, no delay, inverted", [][]float64{x, noisy(inverted(slices.Clone(clean)), 2)}, true},
			{"channel 1 silent", [][]float64{x, silent}, true},
			{"channel 0 silent", [][]float64{silent, x}, true},
			{"noise of its own, late", [][]float64{x, noisy(late(clean), 2)}, false},
			{"noise of its own, early", [][]float64{noisy(late(clean), 2), x}, false},
			{"noise of its own, late, inverted", [][]float64{x, noisy(inverted(late(clean)), 2)}, false},
		} {
			est := roomOf(t, tc.y)
			t.Logf("%s: %v, DRR %.2f dB", tc.name, est.Status, est.DRR.Value)

			want := one.Status
			if !tc.same {
				// The coherence says that nothing reverberates: one signal at two places.
				want = StatusSourceDecay
			}

			if est.Status != want {
				t.Errorf("%s: %v, want %v", tc.name, est.Status, want)
			}

			if est.Status == StatusOK && !near(est.DRR, one.DRR, 1) {
				t.Errorf("%s: DRR %+v, alone %+v", tc.name, est.DRR, one.DRR)
			}
		}
	}

	for name, clean := range map[string][]float64{"dry": s, "reverberant": reverberant} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			check(t, clean)
		})
	}

	// A real pair in a room, as two independent tails, is no pair of copies and
	// keeps its estimate.
	h := tailOf(t, 1.2, 0, 2, 62)
	if est := roomOf(t, played(t, s, h)); est.Status != StatusOK || !math.IsNaN(est.ModeResidual) {
		t.Errorf("a pair in a room: %v, residual %v", est.Status, est.ModeResidual)
	}
}

// TestStringSpecialSignals checks that the readings do not refuse a string in a
// tail because the recording holds digital silence or one octave only.
func TestStringSpecialSignals(t *testing.T) {
	t.Parallel()

	s := ringingStrings(8, 4, 3)
	h := tailOf(t, 1.2, -5, 1, 63)
	wet := played(t, s, h)[0]

	for name, y := range map[string][]float64{
		"no noise":       convolve(t, s, h[0])[:len(s)],
		"8 s of zeros":   append(slices.Clone(wet), make([]float64, 8*testRate)...),
		"one octave":     played(t, octaves(testRate).ProcessBlock(s)[3], h)[0],
		"zeros at first": append(make([]float64, 4*testRate), wet...),
	} {
		est := roomOf(t, [][]float64{y})
		t.Logf("%s: %v, residual %.1f dB, undershoot %.3f", name, est.Status, est.ModeResidual, est.Undershoot)

		if est.Status != StatusOK {
			t.Errorf("a string in a tail, %s: %v", name, est.Status)
		}
	}

	silent := roomOf(t, [][]float64{make([]float64, 4*testRate)})
	if !math.IsNaN(silent.ModeResidual) || !math.IsNaN(silent.Undershoot) {
		t.Errorf("silence: residual %v, undershoot %v, want NaN", silent.ModeResidual, silent.Undershoot)
	}

	short, err := newSpectrogram(make([]float64, 100), testRate)
	if err != nil {
		t.Fatal(err)
	}

	share, err := short.undershoot([]float64{1, 1, 1, 1, 1, 1, 1}, 1)
	if err != nil || share != 0 || !math.IsNaN(short.modeResidual()) || short.sourceDecays() {
		t.Errorf("100 samples: residual %v, undershoot %v, %v", short.modeResidual(), share, err)
	}
}

// TestTwoModeResidual checks the fit alone: one mode and two modes are explained,
// three are explained in part, a decaying noise is not.
func TestTwoModeResidual(t *testing.T) {
	t.Parallel()

	const frames = 24

	of := func(modes ...complex128) []complex128 {
		z := make([]complex128, frames)

		for n := range z {
			for k, m := range modes {
				z[n] += cmplx.Exp(m*complex(float64(n), 0)) * cmplx.Rect(1, float64(k))
			}
		}

		return z
	}

	rng := rand.New(rand.NewPCG(5, 6)) //nolint:gosec // reproducible test signals

	noise := make([]complex128, frames)
	for n := range noise {
		noise[n] = complex(rng.NormFloat64(), rng.NormFloat64()) * complex(math.Exp(-0.1*float64(n)), 0)
	}

	for _, tc := range []struct {
		name   string
		z      []complex128
		lo, hi float64
	}{
		{"one mode", of(-0.1 + 0.5i), math.Inf(-1), -100},
		{"two modes", of(-0.1+0.5i, -0.05+0.7i), math.Inf(-1), -100},
		{"three modes", of(-0.1+0.5i, -0.05+0.9i, -0.07-0.4i), -40, -3},
		{"noise", noise, -4, 0},
	} {
		before := slices.Clone(tc.z)
		got := twoModeResidual(tc.z)
		t.Logf("%s: %.1f dB", tc.name, got)

		if !(got >= tc.lo && got <= tc.hi) {
			t.Errorf("%s: %.1f dB, want %g to %g", tc.name, got, tc.lo, tc.hi)
		}

		if !slices.Equal(before, tc.z) {
			t.Errorf("%s: the values were changed", tc.name)
		}
	}
}

// TestUndershoot checks the comparison alone on noise bursts in a room: with its
// own T60 and ratio nothing lies below the prediction for long, and with a T60
// that is three times as long the room itself falls too fast.
func TestUndershoot(t *testing.T) {
	t.Parallel()

	y := played(t, gates(8, 5), tailOf(t, 0.6, 0, 1, 64))[0]

	s, err := newSpectrogram(y, testRate)
	if err != nil {
		t.Fatal(err)
	}

	bands := len(octaves(testRate).Bands())

	for _, tc := range []struct{ t60, lo, hi float64 }{{0.6, 0, 0.02}, {1.8, 0.1, 1}} {
		share, err := s.undershoot(slices.Repeat([]float64{tc.t60}, bands), 1)
		if err != nil {
			t.Fatal(err)
		}

		t.Logf("T60 %g s for 0.6 s: undershoot %.4f", tc.t60, share)

		if !(share >= tc.lo && share <= tc.hi) {
			t.Errorf("T60 %g s: undershoot %.4f, want %g to %g", tc.t60, share, tc.lo, tc.hi)
		}
	}
}

// TestUndershootDigitalSilence checks that stretches cut out of a recording do not count
// as a fall below the reverberation: the same room with 0.25 s of zeros in every second
// reads 0.001, and 0.05 and more if they are not left out.
func TestUndershootDigitalSilence(t *testing.T) {
	t.Parallel()

	y := played(t, gates(8, 5), tailOf(t, 0.6, 0, 1, 64))[0]
	for i := range y {
		if i%testRate >= testRate*3/4 {
			y[i] = 0
		}
	}

	s, err := newSpectrogram(y, testRate)
	if err != nil {
		t.Fatal(err)
	}

	t60 := slices.Repeat([]float64{0.6}, len(octaves(testRate).Bands()))

	left, err := s.undershoot(t60, 1)
	if err != nil {
		t.Fatal(err)
	}

	clear(s.cut)

	counted, err := s.undershoot(t60, 1)
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("undershoot %.4f without the silence, %.4f with it", left, counted)

	if !(left <= 0.01 && counted > 0.03) {
		t.Errorf("undershoot %.4f without the silence, %.4f with it", left, counted)
	}
}

// TestSourceRings checks the decision: a string rings, but not next to a channel that
// does not; and a noise in a room does not, although it falls faster than a T60 that is
// read three times too long (undershoot 0.17), because no two modes explain it.
func TestSourceRings(t *testing.T) {
	t.Parallel()

	x := ringingStrings(8, 4, 3)
	addNoise(x, 40, 3)

	var spectra []*spectrogram

	for _, y := range [][]float64{x, played(t, gates(8, 5), tailOf(t, 0.6, 0, 1, 64))[0]} {
		s, err := newSpectrogram(y, testRate)
		if err != nil {
			t.Fatal(err)
		}

		spectra = append(spectra, s)
	}

	long := channelEnergies{t60: slices.Repeat([]float64{1.8}, len(octaves(testRate).Bands()))}
	str, noise := spectra[0], spectra[1]

	for _, tc := range []struct {
		name    string
		spectra []*spectrogram
		want    bool
	}{
		{"string", []*spectrogram{str}, true},
		{"string twice", []*spectrogram{str, str}, true},
		{"noise in a room", []*spectrogram{noise}, false},
		{"string and noise", []*spectrogram{str, noise}, false},
	} {
		est := &RoomEstimate{}

		got, err := est.sourceRings([]channelEnergies{long, long}, tc.spectra, 1)
		if err != nil {
			t.Fatal(err)
		}

		t.Logf("%s: %v, residual %.1f dB, undershoot %.3f", tc.name, got, est.ModeResidual, est.Undershoot)

		if got != tc.want || !(est.Undershoot > minUndershoot) {
			t.Errorf("%s: %v, residual %.1f dB, undershoot %.3f, want %v", tc.name, got, est.ModeResidual, est.Undershoot, tc.want)
		}
	}
}

// TestDecaysAlike checks the rule for an estimate without a band that both
// estimators read.
func TestDecaysAlike(t *testing.T) {
	t.Parallel()

	of := func(t60s ...float64) *FusedT60 {
		e := &FusedT60{Bands: make([]FusedBand, 8)}
		for i := range e.Bands {
			e.Bands[i] = FusedBand{Status: StatusNoDecay, T60: math.NaN()}
			if i < len(t60s) {
				e.Bands[i] = FusedBand{Status: StatusOK, T60: t60s[i]}
			}
		}

		return e
	}

	for _, tc := range []struct {
		name string
		t60s []*FusedT60
		want bool
	}{
		{"seven bands that differ", []*FusedT60{of(1, 4, 1, 4, 1, 4, 1)}, true},
		{"six that differ by two octaves", []*FusedT60{of(1, 4, 1, 4, 1, 4)}, false},
		{"six that fall smoothly", []*FusedT60{of(3, 2.8, 2.5, 2.2, 1.9, 1.5)}, true},
		{"five equal ones", []*FusedT60{of(2, 2, 2, 2, 2)}, true},
		{"one channel of two", []*FusedT60{of(1, 4, 1, 4, 1), of(2, 2, 2, 2, 2)}, true},
		{"a channel with one band", []*FusedT60{of(1, 4, 1, 4, 1), of(2)}, false},
		{"a channel without any", []*FusedT60{of(1, 4, 1, 4, 1), of()}, false},
		{"none", nil, false},
	} {
		if got := decaysAlike(tc.t60s); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestConfirmScatter checks that confirm asks decaysAlike where no band has two
// readings, and only there: a recording made of the model itself, whose Rest bears
// it out, stands with a T60 that varies smoothly over six bands and not with one that
// jumps by two octaves, unless a band confirms it or the coherence proves the room.
func TestConfirmScatter(t *testing.T) {
	t.Parallel()

	const (
		frames, floor = 1000, 1e-6
		dt            = 0.01
	)

	silent, err := newSpectrogram(make([]float64, 100), testRate)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		t60        []float64
		confidence float64
		spectra    []*spectrogram
		want       bool
	}{
		{"smooth", []float64{1, 1, 0.9, 0.9, 0.8, 0.8}, 0, []*spectrogram{silent}, true},
		{"jumps", []float64{0.5, 2, 0.5, 2, 0.5, 2}, 0, []*spectrogram{silent}, false},
		{"jumps, confirmed", []float64{0.5, 2, 0.5, 2, 0.5, 2}, 0.9, []*spectrogram{silent}, true},
		{"jumps, coherence proves the room", []float64{0.5, 2, 0.5, 2, 0.5, 2}, 0, nil, true},
	} {
		e := &FusedT60{Bands: make([]FusedBand, 8)}
		c := channelEnergies{t60: tc.t60}

		for b := range e.Bands {
			e.Bands[b] = FusedBand{Status: StatusNoDecay, T60: math.NaN()}
			if b >= len(tc.t60) {
				continue
			}

			e.Bands[b] = FusedBand{Status: StatusOK, T60: tc.t60[b], Confidence: tc.confidence}
			decay := math.Exp(-ln10e6 / tc.t60[b] * dt)
			p, reverb := make([]float64, frames), 0.0

			for i := range p {
				direct := 0.0
				if i/50%2 == 0 {
					direct = 1
				}

				p[i] = direct + reverb + floor
				reverb = decay*reverb + (1-decay)*direct
			}

			c.p, c.floors = append(c.p, p), append(c.floors, floor)
		}

		est := &RoomEstimate{SampleRate: testRate, Status: StatusOK}

		got, err := est.confirm([]*FusedT60{e}, []channelEnergies{c}, tc.spectra, false)
		if err != nil {
			t.Fatal(err)
		}

		if got != tc.want || (est.Status == StatusOK) != tc.want {
			t.Errorf("%s: %v with %v, rest %.2f, want %v", tc.name, got, est.Status, est.Rest, tc.want)
		}
	}
}
