package dereverb

import (
	"errors"
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/conv"
	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
	"github.com/cwbudde/algo-dsp/dsp/stft"
)

const testRate = 16000

// bursts returns white Gaussian noise of level 0.1 in the given spans of
// seconds and silence elsewhere.
func bursts(seconds float64, seed int64, spans ...[2]float64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))

	for _, s := range spans {
		for i := int(s[0] * testRate); i < int(s[1]*testRate); i++ {
			x[i] = 0.1 * rng.NormFloat64()
		}
	}

	return x
}

// tail returns Gaussian noise under the envelope of t60, white at its start,
// from the direct path on, with the energy that drr asks for: the model of the
// package, without the direct path.
func tail(t60, drr float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	h := make([]float64, int(1.2*t60*testRate))
	sum := 0.0

	for i := 1; i < len(h); i++ {
		h[i] = rng.NormFloat64() * math.Exp(-3*math.Ln10*float64(i)/(t60*testRate))
		sum += h[i] * h[i]
	}

	for i := range h {
		h[i] *= math.Sqrt(math.Pow(10, -drr/10) / sum)
	}

	return h
}

// reverberate returns the direct sound s plus its reverberation, and the
// reverberation alone, both of the length of s.
func reverberate(t *testing.T, s, h []float64) (y, late []float64) {
	t.Helper()

	r, err := conv.Convolve(s, h)
	if err != nil {
		t.Fatal(err)
	}

	late = r[:len(s)]
	y = slices.Clone(s)

	for i, v := range late {
		y[i] += v
	}

	return y, late
}

func suppress(t *testing.T, x []float64, r Room, o Options) []float64 {
	t.Helper()

	y, err := Suppress(x, r, o)
	if err != nil {
		t.Fatal(err)
	}

	if len(y) != len(x) {
		t.Fatalf("%d samples for %d", len(y), len(x))
	}

	return y
}

// energy returns the sum of squares of x.
func energy(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}

	return sum
}

func levelDB(a, b float64) float64 { return 10 * math.Log10(a/b) }

// TestLatePSDFollowsTruth plays a noise burst of 0.8 s in rooms of known T60 and
// DRR and compares the estimate with the power of the reverberation alone, as
// the mean over 20 seeds and the bins from 100 Hz to 7 kHz. After the burst the
// two are the same quantity. In the steady part the estimate leaves out the
// reverberation of the frame itself, so it is the share 1 − c₀ of the truth.
//
// Measured: within 0.02 dB in the steady part and 0.09 dB in the decay. The limit
// of 0.3 dB leaves room for other seeds.
func TestLatePSDFollowsTruth(t *testing.T) {
	t.Parallel()

	const (
		nfft, hop = 1024, 256
		seeds     = 20
	)

	for _, room := range []struct{ t60, drr float64 }{{0.4, 0}, {0.8, 0}, {0.8, -6}, {0.8, 6}, {1.6, 0}} {
		transform, err := stft.New(nfft, hop)
		if err != nil {
			t.Fatal(err)
		}

		var truth, estimate []float64

		for seed := range int64(seeds) {
			s := bursts(2, seed, [2]float64{0.2, 1})
			y, late := reverberate(t, s, tail(room.t60, room.drr, 100+seed))

			psd, err := NewLatePSD(Room{SampleRate: testRate, T60: []float64{room.t60}, DRR: room.drr}, ModelEnergy, nfft, hop)
			if err != nil {
				t.Fatal(err)
			}

			frames := transform.FrameCount(len(y))
			if truth == nil {
				truth, estimate = make([]float64, frames), make([]float64, frames)
			}

			bins, of := make([]complex128, nfft/2+1), make([]complex128, nfft/2+1)
			p, l := make([]float64, len(bins)), make([]float64, len(bins))

			for frame := range frames {
				if transform.FrameInto(bins, y, frame) != nil || transform.FrameInto(of, late, frame) != nil {
					t.Fatal("frame")
				}

				for k, b := range bins {
					p[k] = real(b)*real(b) + imag(b)*imag(b)
				}

				err = psd.Update(l, p)
				if err != nil {
					t.Fatal(err)
				}

				for k := 7; k < 448; k++ {
					truth[frame] += real(of[k])*real(of[k]) + imag(of[k])*imag(of[k])
					estimate[frame] += l[k]
				}
			}
		}

		at := func(seconds float64) int { return int(seconds * testRate / hop) }
		ratio := func(from, to float64) float64 {
			a, b := 0.0, 0.0
			for f := at(from); f < at(to); f++ {
				a, b = a+estimate[f], b+truth[f]
			}

			return levelDB(a, b)
		}

		x := 6 * math.Ln10 / room.t60 * hop / testRate
		c0 := 1 - (1-math.Exp(-x))/x
		steady := ratio(0.6, 0.95) - 10*math.Log10(1-c0)
		early, later := ratio(1.05, 1.15), ratio(1.15, 1.35)
		t.Logf("T60 %.1f s, DRR %+.0f dB: steady %+.2f dB, decay %+.2f and %+.2f dB from the truth", room.t60, room.drr, steady, early, later)

		if math.Abs(steady) > 0.3 || math.Abs(early) > 0.3 || math.Abs(later) > 0.3 {
			t.Errorf("T60 %.1f s, DRR %+.0f dB: the estimate does not follow the truth", room.t60, room.drr)
		}
	}
}

// TestLatePSDTilt checks D(f) = D·⟨T60⟩/T60(f): in steady noise the late power
// over the direct one is proportional to the T60 of the bin, and its mean over
// Band is 1/D.
func TestLatePSDTilt(t *testing.T) {
	t.Parallel()

	bands := synth.Bands(testRate)
	t60 := make([]float64, len(bands))

	for b := range t60 {
		t60[b] = 1.4 - 0.15*float64(b)
	}

	band := metrics.Band{Intervals: []metrics.Interval{{LowHz: 1000, HighHz: 3000}}}
	psd, err := NewLatePSD(Room{SampleRate: testRate, T60: t60, DRR: 3, Band: band}, ModelEnergy, 1024, 256)
	if err != nil {
		t.Fatal(err)
	}

	p, l := make([]float64, 513), make([]float64, 513)
	for k := range p {
		p[k] = 1
	}

	for range 2000 {
		err = psd.Update(l, p)
		if err != nil {
			t.Fatal(err)
		}
	}

	mean, n := 0.0, 0.0

	for k := 64; k <= 192; k++ {
		mean += psd.reverb[k] / psd.direct[k]
		n++
	}

	if got, want := mean/n, math.Pow(10, -0.3); math.Abs(got/want-1) > 1e-9 {
		t.Errorf("mean of Λ/S over the band %.6f, want %.6f", got, want)
	}

	low, high := psd.reverb[8]/psd.direct[8], psd.reverb[256]/psd.direct[256]
	if got, want := low/high, 1.25/0.5; math.Abs(got/want-1) > 0.05 {
		t.Errorf("Λ/S at 125 Hz over 4 kHz %.3f, want about %.3f", got, want)
	}
}

// removed returns how far the pauses of the output lie below those of the
// input, in dB.
func removed(x, y []float64) float64 {
	from, to := int(1.05*testRate), int(1.5*testRate)

	return levelDB(energy(x[from:to]), energy(y[from:to]))
}

// TestSuppressMonotone checks that a larger T60, a lower DRR and a larger
// Amount remove more, without the limit on the attenuation in the way.
func TestSuppressMonotone(t *testing.T) {
	t.Parallel()

	y, _ := reverberate(t, bursts(2, 1, [2]float64{0.2, 1}), tail(0.8, 0, 2))
	last := func(name string, rooms []Room, amounts []float64) {
		before := 0.0

		for i, r := range rooms {
			amount := amounts[i]
			out := suppress(t, y, r, Options{Amount: &amount, MaxAttenuationDB: 60})

			got := removed(y, out)
			t.Logf("%s, step %d: %.2f dB removed from the pause", name, i, got)

			if !(got > before+0.3) {
				t.Errorf("%s, step %d: %.2f dB removed after %.2f dB", name, i, got, before)
			}

			before = got
		}
	}

	room := func(t60, drr float64) Room { return Room{SampleRate: testRate, T60: []float64{t60}, DRR: drr} }

	last("T60", []Room{room(0.2, 0), room(0.4, 0), room(0.8, 0)}, []float64{1, 1, 1})
	last("DRR", []Room{room(0.8, 12), room(0.8, 6), room(0.8, 0)}, []float64{1, 1, 1})
	last("amount", []Room{room(0.8, 0), room(0.8, 0), room(0.8, 0), room(0.8, 0)}, []float64{0.25, 0.5, 0.75, 1})
}

func TestSuppressImproves(t *testing.T) {
	t.Parallel()

	s := bursts(4, 3, [2]float64{0.2, 0.4}, [2]float64{1, 1.3}, [2]float64{2, 2.1}, [2]float64{3, 3.2})
	y, _ := reverberate(t, s, tail(0.8, 0, 4))
	distance := func(x []float64) float64 {
		d := make([]float64, len(x))
		for i := range x {
			d[i] = x[i] - s[i]
		}

		return levelDB(energy(d), energy(s))
	}

	out := suppress(t, y, Room{SampleRate: testRate, T60: []float64{0.8}}, Options{})
	before, after := distance(y), distance(out)
	t.Logf("error against the direct sound: %.2f dB before, %.2f dB after", before, after)

	if !(after < before-1.5) {
		t.Errorf("error %.2f dB after %.2f dB", after, before)
	}
}

func TestSuppressAmountZero(t *testing.T) {
	t.Parallel()

	zero := 0.0
	x := bursts(1, 5, [2]float64{0.1, 0.5})
	r := Room{SampleRate: testRate, T60: []float64{0.8}}

	if out := suppress(t, x, r, Options{Amount: &zero}); !slices.Equal(out, x) || &out[0] == &x[0] {
		t.Error("amount 0 does not return a copy of the input")
	}

	if slices.Equal(suppress(t, x, r, Options{}), x) {
		t.Error("no amount set returns the input: nil must mean 1")
	}

	r.DRR = math.Inf(1)
	if out := suppress(t, x, r, Options{}); !slices.Equal(out, x) {
		t.Error("a DRR of +Inf changes the input")
	}
}

// TestLargestAttenuation applies the gain stage to an interference of the power
// of the frame, which asks for a gain of 0 in every bin: with a gain that is
// the same everywhere the output is the input at the floor.
func TestLargestAttenuation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ limit, amount, want float64 }{{6, 1, 6}, {10, 1, 10}, {20, 1, 20}, {20, 0.5, 10}} {
		cfg, err := Options{MaxAttenuationDB: tc.limit, Amount: &tc.amount}.resolve(testRate)
		if err != nil {
			t.Fatal(err)
		}

		x := bursts(1, 6, [2]float64{0, 1})
		y := slices.Clone(x)

		err = cfg.apply(y, func(late, power []float64) error {
			copy(late, power)

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		// The gains fall at once, so every frame is at the floor.
		for i := range x {
			if want := x[i] * math.Pow(10, -tc.want/20); math.Abs(y[i]-want) > 1e-12 {
				t.Fatalf("limit %g dB, amount %g: sample %d is %g, want %g", tc.limit, tc.amount, i, y[i], want)
			}
		}
	}

	// In a room that asks for more, the pause is not lowered by more either.
	y, _ := reverberate(t, bursts(2, 1, [2]float64{0.2, 1}), tail(0.8, 0, 2))
	out := suppress(t, y, Room{SampleRate: testRate, T60: []float64{3}, DRR: -20}, Options{MaxAttenuationDB: 6})

	if got := removed(y, out); !(got > 3.5 && got <= 6.05) {
		t.Errorf("%.2f dB removed with a limit of 6 dB", got)
	}
}

// TestSteadyNoise pins what the package comment says of stationary noise: a
// gain that does not move, below 1, and lower for a lower DRR.
func TestSteadyNoise(t *testing.T) {
	t.Parallel()

	x := bursts(6, 7, [2]float64{0, 6})

	for _, tc := range []struct{ drr, want float64 }{{6, -1.62}, {0, -3.35}, {-6, -4.84}} {
		y := suppress(t, x, Room{SampleRate: testRate, T60: []float64{0.8}, DRR: tc.drr}, Options{})

		for at := testRate; at < 6*testRate; at += testRate / 2 {
			got := levelDB(energy(y[at:at+testRate/2]), energy(x[at:at+testRate/2]))
			if math.Abs(got-tc.want) > 0.3 {
				t.Errorf("DRR %+g dB: a gain of %.2f dB at %g s, measured %.2f dB", tc.drr, got, float64(at)/testRate, tc.want)
			}
		}
	}
}

// TestLatePSDStable: the recursion settles in every room that is accepted, also
// where a hop is a tiny part of the decay and the DRR absurdly low.
func TestLatePSDStable(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		t60, drr float64
		hop      int
	}{{10, -200, 1}, {10, -300, 4}, {0.8, -300, 1024}, {0.001, -300, 1024}, {60, 300, 1}} {
		psd, err := NewLatePSD(Room{SampleRate: testRate, T60: []float64{tc.t60}, DRR: tc.drr}, ModelEnergy, 8, tc.hop)
		if err != nil {
			t.Fatal(err)
		}

		p, l := []float64{1, 1, 1, 1, 1}, make([]float64, 5)

		for range 400000 {
			err = psd.Update(l, p)
			if err != nil {
				t.Fatal(err)
			}

			if !(l[2] <= 3) {
				t.Fatalf("%+v: a late power of %g for a power of 1", tc, l[2])
			}
		}
	}
}

func TestSuppressEdgeCases(t *testing.T) {
	t.Parallel()

	r := Room{SampleRate: testRate, T60: []float64{0.8}}

	if out := suppress(t, make([]float64, 5000), r, Options{}); energy(out) != 0 {
		t.Error("silence does not stay silence")
	}

	for _, n := range []int{1, 2, 255, 256, 257, 1023, 1025} {
		out := suppress(t, bursts(1, 8, [2]float64{0, 1})[:n], r, Options{})
		for i, v := range out {
			if math.IsNaN(v) || math.Abs(v) > 1 {
				t.Fatalf("%d samples: sample %d is %g", n, i, v)
			}
		}
	}

	x, _ := reverberate(t, bursts(1, 9, [2]float64{0.1, 0.3}), tail(0.8, 0, 2))
	before := slices.Clone(x)
	want := suppress(t, x, r, Options{})

	if !slices.Equal(x, before) {
		t.Error("the input was changed")
	}

	if !slices.Equal(suppress(t, x, r, Options{}), want) {
		t.Error("equal input gives another output")
	}

	for _, exponent := range []int{-900, -20, 20, 900} {
		scaled := slices.Clone(x)
		for i := range scaled {
			scaled[i] = math.Ldexp(scaled[i], exponent)
		}

		got := suppress(t, scaled, r, Options{})
		for i := range got {
			if math.Ldexp(got[i], -exponent) != want[i] {
				t.Fatalf("scaled by 2^%d: sample %d differs", exponent, i)
			}
		}
	}
}

func TestSuppressErrors(t *testing.T) {
	t.Parallel()

	good := Room{SampleRate: testRate, T60: []float64{0.8}}
	x := []float64{1, 2, 3}
	number := func(v float64) *float64 { return &v }

	for name, tc := range map[string]struct {
		x    []float64
		r    Room
		o    Options
		want error
	}{
		"empty":            {nil, good, Options{}, ErrEmpty},
		"NaN":              {[]float64{0, math.NaN()}, good, Options{}, ErrNonFinite},
		"Inf":              {[]float64{math.Inf(-1)}, good, Options{}, ErrNonFinite},
		"rate 0":           {x, Room{T60: []float64{1}}, Options{}, ErrSampleRate},
		"rate 100":         {x, Room{SampleRate: 100, T60: []float64{1}}, Options{}, ErrSampleRate},
		"no T60":           {x, Room{SampleRate: testRate}, Options{}, ErrRoom},
		"T60 NaN":          {x, Room{SampleRate: testRate, T60: []float64{math.NaN()}}, Options{}, ErrRoom},
		"T60 subnormal":    {x, Room{SampleRate: testRate, T60: []float64{1e-310}}, Options{}, ErrRoom},
		"T60 0":            {x, Room{SampleRate: testRate, T60: []float64{0}}, Options{}, ErrRoom},
		"DRR NaN":          {x, Room{SampleRate: testRate, T60: []float64{1}, DRR: math.NaN()}, Options{}, ErrRoom},
		"DRR -Inf":         {x, Room{SampleRate: testRate, T60: []float64{1}, DRR: math.Inf(-1)}, Options{}, ErrRoom},
		"amount 1.1":       {x, good, Options{Amount: number(1.1)}, ErrOption},
		"amount NaN":       {x, good, Options{Amount: number(math.NaN())}, ErrOption},
		"attenuation -1":   {x, good, Options{MaxAttenuationDB: -1}, ErrOption},
		"model":            {x, good, Options{Model: 7}, ErrOption},
		"gate":             {x, good, Options{Rule: restoration.GainGate}, ErrOption},
		"frame of a day":   {x, good, Options{FrameSeconds: 86400}, ErrOption},
		"frame of NaN":     {x, good, Options{FrameSeconds: math.NaN()}, ErrOption},
		"neighbours 2":     {x, good, Options{NeighbourWeight: 2}, ErrOption},
		"rise of -2 s":     {x, good, Options{RiseSeconds: -2}, ErrOption},
		"rise of 1e300 s":  {x, good, Options{RiseSeconds: 1e300}, ErrOption},
		"T60 of two bands": {x, Room{SampleRate: testRate, T60: []float64{1, 1}}, Options{}, ErrRoom},
	} {
		_, err := Suppress(tc.x, tc.r, tc.o)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

func TestFromEstimate(t *testing.T) {
	t.Parallel()

	nan := math.NaN()
	bandsOf := func(confidence float64, t60 ...float64) *params.FusedT60 {
		f := &params.FusedT60{}
		for _, v := range t60 {
			f.Bands = append(f.Bands, params.FusedBand{T60: v, Confidence: confidence})
		}

		return f
	}

	est := &params.RoomEstimate{
		SampleRate:  testRate,
		Status:      params.StatusOK,
		EnergyRatio: params.Interval{Value: 1, Low: -4, High: 6},
		T60:         []*params.FusedT60{bandsOf(0.9, nan, 1, nan, 0.25, nan), bandsOf(0, nan, 4, nan, nan, nan)},
	}

	r, ok := FromEstimate(est)
	if !ok || r.DRR != 1 || r.SampleRate != testRate {
		t.Fatalf("%+v, %v", r, ok)
	}

	for b, want := range []float64{2, 2, math.Sqrt(0.5), 0.25, 0.25} {
		if math.Abs(r.T60[b]-want) > 1e-12 {
			t.Errorf("band %d: %g s, want %g s", b, r.T60[b], want)
		}
	}

	est.T60 = []*params.FusedT60{bandsOf(0, 1, 1, nan, 1, 1)}
	if r, ok = FromEstimate(est); !ok || r.DRR != 6 {
		t.Errorf("without a confirmed T60 the ratio is %g dB, want the upper end", r.DRR)
	}

	est.Status = params.StatusNoDecay
	if _, ok = FromEstimate(est); ok {
		t.Error("an estimate without a ratio gives parameters")
	}

	if _, ok = FromEstimate(nil); ok {
		t.Error("nil gives parameters")
	}
}
