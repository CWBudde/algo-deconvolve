package params

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// mumble returns seconds of a source that stops like a voice: harmonic
// syllables and noises of random length and level whose ends last 5 to 300 ms
// and bend at random, with pauses of 0 to 0.7 s.
func mumble(seconds float64, seed uint64) []float64 {
	rng := rand.New(rand.NewPCG(seed, 31)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))
	between := func(lo, hi float64) float64 { return lo + (hi-lo)*rng.Float64() }

	for at := between(0, 0.2); at < seconds; {
		held, end := between(0.08, 0.35), 0.005*math.Pow(60, rng.Float64())
		level, bend, noisy := between(0.05, 0.4), between(1, 3), between(0, 0.3)
		pitch := between(90, 240)

		for i := int(at * testRate); i < min(len(x), int((at+held+end)*testRate)); i++ {
			since := float64(i)/testRate - at
			gain := level * math.Min(1, since/0.01)

			if since > held {
				gain *= math.Pow(math.Max(0, 1-(since-held)/end), bend)
			}

			v := noisy * rng.NormFloat64()
			for p := 1.0; p <= 20; p++ {
				v += math.Sin(2*math.Pi*pitch*p*since+p*p) / p
			}

			x[i] += gain * v
		}

		at += held + end + between(0, 0.7)*rng.Float64()
	}

	return x
}

// chanceSeeds are seeds of mumble(8, seed) that have a ratio fitted without a
// room, at 30 dB SNR: 22 of the first 199 do, and all 22 are refused. Only the
// check of Agreement and Rest keeps them from reading as a room.
func chanceSeeds() []uint64 { return []uint64{11, 37, 139} }

// TestRestRefusesDrySource checks that a dry source with chance decays has no
// estimate, in one channel, in two and next to a silent one, and that the same
// source in a tail has one.
func TestRestRefusesDrySource(t *testing.T) {
	t.Parallel()

	for _, seed := range chanceSeeds() {
		s := mumble(8, seed)
		x, z := slices.Clone(s), slices.Clone(s)
		addNoise(x, 30, seed)
		addNoise(z, 30, seed+1000)

		before := slices.Clone(x)
		first := roomOf(t, [][]float64{x})

		if !slices.Equal(x, before) {
			t.Error("the recording was changed")
		}

		if again := roomOf(t, [][]float64{x}); again.Rest != first.Rest || again.Status != first.Status {
			t.Errorf("seed %d: rest %v and %v in two calls", seed, first.Rest, again.Rest)
		}

		// Measured: rest −0.26, −0.11 and −0.03, of at least 0.06.
		if math.IsNaN(first.Rest) || !(first.Rest < 0.03) {
			t.Errorf("seed %d: rest %v, want a ratio that is not borne out", seed, first.Rest)
		}

		for name, y := range map[string][][]float64{
			"one channel": {x}, "two channels": {x, z}, "channel 1 silent": {x, make([]float64, len(x))}, "channel 0 silent": {make([]float64, len(x)), x},
		} {
			est := roomOf(t, y)
			t.Logf("seed %d, %s: %v, agreement %.3f, rest %.3f", seed, name, est.Status, est.Agreement, est.Rest)

			if est.Status == StatusOK || len(est.Band.Intervals) != 0 {
				t.Errorf("seed %d, %s: %v, DRR %+v", seed, name, est.Status, est.DRR)
			}
		}

		// Measured: agreement 0.67 to 0.96, rest 0.79 and more.
		est := roomOf(t, played(t, s, tailOf(t, 0.6, 3, 1, 51)))
		t.Logf("seed %d, in a tail: %v, DRR %.1f dB, agreement %.3f, rest %.3f", seed, est.Status, est.DRR.Value, est.Agreement, est.Rest)

		if est.Status != StatusOK || !(est.Rest > 0.5) || !(est.Agreement > 0.5) {
			t.Errorf("seed %d, in a tail: %v, agreement %.3f, rest %.3f", seed, est.Status, est.Agreement, est.Rest)
		}
	}
}

// TestRestSpecialSignals checks the readings where there is little to read:
// silence has none, digital silence in the pauses makes a room no less of one and
// a dry source no more, and one octave is enough for a room.
func TestRestSpecialSignals(t *testing.T) {
	t.Parallel()

	silent := roomOf(t, [][]float64{make([]float64, 4*testRate)})
	if silent.Status != StatusNoEnergy || !math.IsNaN(silent.Rest) || !math.IsNaN(silent.Agreement) {
		t.Errorf("silence: %v, agreement %v, rest %v", silent.Status, silent.Agreement, silent.Rest)
	}

	for _, seed := range chanceSeeds() {
		if est := roomOf(t, [][]float64{mumble(8, seed)}); est.Status == StatusOK {
			t.Errorf("seed %d with digital silence: DRR %+v, rest %.3f", seed, est.DRR, est.Rest)
		}
	}

	s := gates(8, 5)
	h := tailOf(t, 0.6, 0, 1, 52)

	clean := roomOf(t, [][]float64{convolve(t, s, h[0])[:len(s)]})
	narrow := roomOf(t, played(t, octaves(testRate).ProcessBlock(s)[4], h))

	// A file filled up with zeros. Without restRangeDB the prediction decays on
	// below them, and rest falls from 0.73 and 0.72 to 0.00 and −0.04.
	padded := func(seed uint64) *RoomEstimate {
		y := played(t, gates(8, seed), tailOf(t, 0.8, 0, 1, 53))

		return roomOf(t, [][]float64{append(y[0], make([]float64, 20*testRate)...)})
	}

	for name, est := range map[string]*RoomEstimate{
		"no noise": clean, "one octave": narrow, "20 s of zeros, seed 1": padded(1), "20 s of zeros, seed 3": padded(3),
	} {
		t.Logf("%s: %v, agreement %.3f, rest %.3f", name, est.Status, est.Agreement, est.Rest)

		if est.Status != StatusOK {
			t.Errorf("a tail, %s: %v", name, est.Status)
		}
	}
}

// TestRestCount checks the comparison alone, in one band: a source that stops at
// once, with the reverberation of the model, with less, and without any.
func TestRestCount(t *testing.T) {
	t.Parallel()

	const (
		dt, t60, ratio, floor = 0.01, 0.6, 2.0, 1e-6
		frames                = 400
	)

	decay := math.Exp(-ln10e6 / t60 * dt)
	energies := func(level float64) []float64 {
		p := make([]float64, frames)
		reverb := 0.0

		for i := range p {
			direct := 0.0
			if i%50 < 15 {
				direct = 1
			}

			p[i] = direct + level*reverb + floor
			reverb = decay*reverb + (1-decay)/ratio*direct
		}

		return p
	}

	for _, tc := range []struct {
		name         string
		p            []float64
		floor        float64
		lo, hi       float64
		wantNoFrames bool
	}{
		// While the source plays, the energy lies 6 dB or more above the
		// reverberation at first; the 35 of 50 frames without it lie on it.
		{"the reverberation of the model", energies(1), floor, 0.7, 1, false},
		{"without noise", energies(1), 0, 0.7, 1, false},
		{"3 dB less", energies(0.5), floor, 0.7, 1, false},
		{"none", energies(0), floor, -1, -0.3, false},
		{"none and no noise", energies(0), 0, -1, -0.3, false},
		{"silence", make([]float64, frames), 0, 0, 0, true},
		{"all below the noise", energies(1), 10, 0, 0, true},
		{"too short", []float64{1, 1}, 0, 0, 0, true},
		{"empty", nil, 0, 0, 0, true},
	} {
		var c restCount

		c.add(tc.p, tc.floor, t60, ratio, dt)
		t.Logf("%s: %+v, share %.3f", tc.name, c, c.share())

		if v := c.share(); !(v >= tc.lo && v <= tc.hi) || (c.all == 0) != tc.wantNoFrames {
			t.Errorf("%s: share %.3f of %d frames, want %g to %g", tc.name, v, c.all, tc.lo, tc.hi)
		}
	}
}

// TestRestStable: a recording made of the model itself bears its room out, also
// for a short T60 with a low ratio, where a prediction that counts the whole
// reverberation of a frame in the next one swings with growing errors. That form
// read −0.61 in the first case. Measured: 0.44, 0.54, 0.51, 0.99 and 0.98.
func TestRestStable(t *testing.T) {
	t.Parallel()

	const dt, floor = 0.01, 1e-6

	for _, room := range []struct{ t60, ratioDB float64 }{
		{0.1, -15.2}, {0.1, -12}, {0.2, -15.2}, {0.3, -10}, {0.5, -10},
	} {
		ratio := math.Pow(10, room.ratioDB/10)
		decay := math.Exp(-ln10e6 / room.t60 * dt)
		p := make([]float64, 1000)
		reverb := 0.0

		for i := range p {
			direct := 0.0
			if i/50%2 == 0 {
				direct = 1
			}

			p[i] = direct + reverb + floor
			reverb = decay*reverb + (1-decay)/ratio*direct
		}

		var c restCount

		c.add(p, floor, room.t60, ratio, dt)
		t.Logf("T60 %g s, ratio %g dB: %+v, share %.3f", room.t60, room.ratioDB, c, c.share())

		if !(c.share() >= 0.35) {
			t.Errorf("T60 %g s, ratio %g dB: share %.3f, want at least 0.35", room.t60, room.ratioDB, c.share())
		}
	}
}

// TestAgreement checks the mean and the rule that joins the two readings.
func TestAgreement(t *testing.T) {
	t.Parallel()

	of := func(confidence ...float64) *FusedT60 {
		e := &FusedT60{}
		for _, c := range confidence {
			e.Bands = append(e.Bands, FusedBand{Confidence: c})
		}

		return e
	}

	if got := agreement([]*FusedT60{of(1, 0, 0.25), of(0, 0.5, 0.5)}); math.Abs(got-0.5) > 1e-12 {
		t.Errorf("agreement %v, want 0.5", got)
	}

	if got := agreement([]*FusedT60{of(0, 0)}); !math.IsNaN(got) {
		t.Errorf("agreement %v without a band with two readings, want NaN", got)
	}

	for _, tc := range []struct {
		agreement, rest float64
		want            bool
	}{
		{1, 0.07, true},
		{1, 0.05, false},
		{1, 0, false},
		{1, -0.5, false},
		{math.NaN(), 0.07, true},
		{math.NaN(), 0.05, false},
		{0.3, 0.07, false},
		{0.3, 0.09, true},
		{0.2, 0.9, false},
	} {
		if got := borneOut(tc.agreement, tc.rest); got != tc.want {
			t.Errorf("agreement %g and rest %g: %v, want %v", tc.agreement, tc.rest, got, tc.want)
		}
	}
}
