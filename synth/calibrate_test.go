package synth

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
)

// TestThirdOctaveTiling checks that the third-octave bands of the synthesis
// tile the octave bands of Bands exactly: three per octave band, the outer
// edges of the first and the last equal to those of the octave bands, each
// band starting where the one below it ends, so that none is missing or
// double, and the middle band of each octave at its centre.
func TestThirdOctaveTiling(t *testing.T) {
	t.Parallel()

	const tol = 1e-9 // relative; the edges come from other products of powers of G

	near := func(a, b float64) bool { return math.Abs(a-b) <= tol*math.Abs(b) }

	for _, tc := range []struct {
		fs    int
		bands int
		lo    float64 // centre of the lowest band, Hz
		hi    float64 // centre of the highest band, Hz
	}{{48000, 24, 50.12, 10000}, {44100, 24, 50.12, 10000}, {16000, 21, 50.12, 5012}} {
		thirds, err := thirdOctaves(float64(tc.fs))
		if err != nil {
			t.Fatal(err)
		}

		oct, third := octaves(float64(tc.fs)).Bands(), thirds.Bands()
		if len(third) != tc.bands || len(third) != thirdsPerOctave*len(oct) {
			t.Fatalf("%d Hz: %d third-octave bands for %d octave bands, want %d", tc.fs, len(third), len(oct), tc.bands)
		}

		if math.Abs(third[0].CenterFreq-tc.lo) > 0.01 || math.Abs(third[len(third)-1].CenterFreq-tc.hi) > 1 {
			t.Errorf("%d Hz: centres %.2f … %.2f Hz, want %g … %g", tc.fs, third[0].CenterFreq, third[len(third)-1].CenterFreq, tc.lo, tc.hi)
		}

		for j := 1; j < len(third); j++ {
			if !near(third[j].LowCutoff, third[j-1].HighCutoff) {
				t.Errorf("%d Hz: band %d starts at %.6f Hz, band %d ends at %.6f Hz", tc.fs, j, third[j].LowCutoff, j-1, third[j-1].HighCutoff)
			}
		}

		for i, o := range oct {
			lo, mid, hi := third[3*i], third[3*i+1], third[3*i+2]
			if !near(lo.LowCutoff, o.LowCutoff) || !near(hi.HighCutoff, o.HighCutoff) || !near(mid.CenterFreq, o.CenterFreq) {
				t.Errorf("%d Hz, octave %.0f Hz (%.4f–%.4f): third-octave bands %.4f–%.4f, centre %.4f",
					tc.fs, o.CenterFreq, o.LowCutoff, o.HighCutoff, lo.LowCutoff, hi.HighCutoff, mid.CenterFreq)
			}
		}

		t.Logf("%d Hz: %d bands, edges %.3f … %.2f Hz, octave edges %.3f … %.2f Hz", tc.fs, len(third),
			third[0].LowCutoff, third[len(third)-1].HighCutoff, oct[0].LowCutoff, oct[len(oct)-1].HighCutoff)
	}
}

// TestInterpolation checks the T60 of every synthesis band: at the centre of
// an octave band the octave value exactly, between the centres the linear
// interpolation in log T60 over log frequency, computed here from the
// centre frequencies of the bands, below the lowest and above the highest
// centre the outer octave value, and for the lowpass and the highpass the
// outer octave values. ResolutionOctave gives every octave band its own
// value, a staircase.
func TestInterpolation(t *testing.T) {
	t.Parallel()

	t60 := []float64{0.9, 0.3, 1.2, 1.1, 2.4, 0.6, 0.45, 0.2}

	for _, res := range []Resolution{ResolutionThirdOctave, ResolutionOctave} {
		cfg, err := resolve(Params{SampleRate: testRate, T60: t60, DRR: 0}, Options{Resolution: res})
		if err != nil {
			t.Fatal(err)
		}

		bands, err := cfg.filterBands()
		if err != nil {
			t.Fatal(err)
		}

		oct := octaves(testRate).Bands()
		inner := oct

		if res == ResolutionThirdOctave {
			thirds, err := thirdOctaves(testRate)
			if err != nil {
				t.Fatal(err)
			}

			inner = thirds.Bands()
		}

		if len(bands) != len(inner)+2 {
			t.Fatalf("%v: %d synthesis bands, want %d", res, len(bands), len(inner)+2)
		}

		if got := bands[0].t60.at(t60); got != t60[0] {
			t.Errorf("%v, lowpass: T60 %v, want %v", res, got, t60[0])
		}

		if got := bands[len(bands)-1].t60.at(t60); got != t60[len(t60)-1] {
			t.Errorf("%v, highpass: T60 %v, want %v", res, got, t60[len(t60)-1])
		}

		line := fmt.Sprintf("%v T60 per band:", res)

		for j, b := range inner {
			got := bands[j+1].t60.at(t60)
			want := logInterpolate(b.CenterFreq, oct, t60)
			line += fmt.Sprintf(" %.0f Hz %.3f", b.CenterFreq, got)

			atCentre := slices.ContainsFunc(oct, func(o bank.Band) bool { return math.Abs(o.CenterFreq/b.CenterFreq-1) < 1e-9 })
			outside := b.CenterFreq < oct[0].CenterFreq || b.CenterFreq > oct[len(oct)-1].CenterFreq

			switch {
			case (atCentre || outside) && got != want:
				t.Errorf("%v, band %.1f Hz: T60 %v, want exactly %v", res, b.CenterFreq, got, want)
			case !(math.Abs(got/want-1) < 1e-12):
				t.Errorf("%v, band %.1f Hz: T60 %.15g, want %.15g", res, b.CenterFreq, got, want)
			}
		}

		t.Log(line)
	}
}

// logInterpolate returns the T60 at the frequency f from the octave values
// t60 at the centres of oct: linear in log T60 over log frequency between
// the two centres around f, the outer value outside them, and the octave
// value itself at a centre.
func logInterpolate(f float64, oct []bank.Band, t60 []float64) float64 {
	last := len(oct) - 1

	switch {
	case f <= oct[0].CenterFreq*(1+1e-9):
		return t60[0]
	case f >= oct[last].CenterFreq*(1-1e-9):
		return t60[last]
	}

	for i := range last {
		lo, hi := oct[i].CenterFreq, oct[i+1].CenterFreq

		switch {
		case math.Abs(f/lo-1) < 1e-9:
			return t60[i]
		case f < hi*(1-1e-9):
			w := math.Log(f/lo) / math.Log(hi/lo)

			return math.Exp((1-w)*math.Log(t60[i]) + w*math.Log(t60[i+1]))
		}
	}

	return t60[last]
}

// TestCalibrationOff checks that with NoCalibration the response is the
// first synthesis, sample for sample, made from Params.T60 with no pass,
// and that the default calibration changes it.
func TestCalibrationOff(t *testing.T) {
	t.Parallel()

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		p := Params{SampleRate: testRate, T60: tilted, DRR: 0, PreDelay: 31}
		o := Options{Tail: tail, Channels: 2, Seed: 4, Calibration: NoCalibration}
		off := synthesize(t, p, o)

		first := firstPass(t, p, o)
		for c := range off.Channels {
			if !slices.Equal(off.Channels[c], first[c]) {
				t.Errorf("%v, channel %d: the response without calibration is not the first synthesis", tail, c)
			}

			if off.Passes[c] != 0 || !slices.Equal(off.T60[c], tilted) {
				t.Errorf("%v, channel %d: %d passes, T60 %v; want 0 passes and %v", tail, c, off.Passes[c], off.T60[c], tilted)
			}
		}

		// The first pass of a calibrated synthesis is the same synthesis over
		// a longer span (twice the length): it differs from the response
		// without calibration only in the scale to the DRR, by the energy
		// beyond the shorter end, and in the last half window of the
		// equaliser before that end.
		o.Calibration = 0
		long := firstPass(t, p, o)

		for c := range off.Channels {
			end := len(off.Channels[c]) - testRate/10
			k := off.Channels[c][end-1] / long[c][end-1]
			worst := 0.0

			for i := p.PreDelay + 1; i < end; i++ {
				worst = math.Max(worst, math.Abs(off.Channels[c][i]-k*long[c][i]))
			}

			t.Logf("%v, channel %d: scale %.9f against the first calibrated pass, largest difference after scaling %.3g up to 0.1 s before the end", tail, c, k, worst)

			if !(math.Abs(k-1) < 1e-4) || !(worst < 1e-12) {
				t.Errorf("%v, channel %d: scale %v and difference %v against the first calibrated pass", tail, c, k, worst)
			}
		}

		on := synthesize(t, p, o)

		for c := range on.Channels {
			if on.Passes[c] != DefaultCalibrationPasses || slices.Equal(on.T60[c], tilted) {
				t.Errorf("%v, channel %d: %d passes with the default and T60 %v; want %d passes and calibrated values",
					tail, c, on.Passes[c], on.T60[c], DefaultCalibrationPasses)
			}
		}
	}
}

// firstPass returns the first synthesis of every channel, made from
// Params.T60 directly, without the calibration loop, at the length that the
// calibration measures (cfg.render; that of the response without
// calibration).
func firstPass(t *testing.T, p Params, o Options) [][]float64 {
	t.Helper()

	cfg, err := resolve(p, o)
	if err != nil {
		t.Fatal(err)
	}

	bands, err := cfg.filterBands()
	if err != nil {
		t.Fatal(err)
	}

	out := make([][]float64, cfg.channels)

	for c := range out {
		g, err := cfg.grid(c)
		if err != nil {
			t.Fatal(err)
		}

		out[c], err = cfg.channel(cfg.newBandSignals(bands, g, c, false), cfg.t60, cfg.render)
		if err != nil {
			t.Fatal(err)
		}
	}

	return out
}

// TestCalibrationPass checks one calibration pass, channel by channel: the
// T60 asked of every octave band is the target times the target over the
// reading of metrics.Measure in that band of that channel's first
// synthesis, bounded to 0.5 … 2 times the target, unchanged where the
// reading is not usable, and the response is the first synthesis with those
// envelopes: the same carriers. The channels of a stereo response are
// calibrated each from its own reading.
func TestCalibrationPass(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		tail Tail
		t60  []float64
	}{
		{TailNoise, tilted},
		{TailVelvet, tilted},
		// The 8 kHz band under slower neighbours: its reading is long, and
		// the bound holds the value asked of it.
		{TailNoise, []float64{0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.3}},
	} {
		p := Params{SampleRate: testRate, T60: tc.t60, DRR: 0, PreDelay: 7}
		o := Options{Tail: tc.tail, Channels: 2, Seed: 9, Calibration: 1}
		h := synthesize(t, p, o)
		first := firstPass(t, p, o)

		cfg, err := resolve(p, o)
		if err != nil {
			t.Fatal(err)
		}

		bands, err := cfg.filterBands()
		if err != nil {
			t.Fatal(err)
		}

		for c := range h.Channels {
			m, err := metrics.Measure(first[c], p.PreDelay, p.SampleRate, metrics.Options{})
			if err != nil {
				t.Fatal(err)
			}

			line := fmt.Sprintf("%v, T60 %v, channel %d: factor per band", tc.tail, tc.t60, c)

			for k, b := range m.Bands {
				want := tc.t60[k]
				if b.T60 > 0 && !math.IsInf(b.T60, 1) && !b.T60FilterLimited {
					want = math.Min(math.Max(tc.t60[k]*tc.t60[k]/b.T60, 0.5*tc.t60[k]), 2*tc.t60[k])
				}

				line += fmt.Sprintf(" %.3f", h.T60[c][k]/tc.t60[k])

				if h.T60[c][k] != want {
					t.Errorf("%v, channel %d, band %d: asked %v after one pass, want %v (reading %v of %v)", tc.tail, c, k, h.T60[c][k], want, b.T60, tc.t60[k])
				}
			}

			t.Log(line)

			g, err := cfg.grid(c)
			if err != nil {
				t.Fatal(err)
			}

			again, err := cfg.channel(cfg.newBandSignals(bands, g, c, false), h.T60[c], len(h.Channels[c])-p.PreDelay)
			if err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(again, h.Channels[c]) {
				t.Errorf("%v, channel %d: the calibrated response is not the first synthesis with the calibrated envelopes", tc.tail, c)
			}
		}

		if slices.Equal(h.T60[0], h.T60[1]) {
			t.Errorf("%v: both channels were asked the same T60 %v", tc.tail, h.T60[0])
		}
	}
}

// TestCalibrationBound checks the bound of the calibrated values over every
// pass that Options.Calibration accepts. In the 8 kHz band of a 0.3 s decay
// under neighbours of 0.6 s the reading does not follow the envelope: it
// rises as the value asked falls. Without the bound the value fell to 0.05
// of the target after four passes (20 seeds); with it the value stays at
// half the target and every synthesis succeeds.
func TestCalibrationBound(t *testing.T) {
	t.Parallel()

	step := []float64{0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.3}
	h := synthesize(t, Params{SampleRate: testRate, T60: step, DRR: 0}, Options{Seed: 1, Calibration: MaxCalibrationPasses})

	if h.Passes[0] != MaxCalibrationPasses {
		t.Errorf("%d passes, want %d", h.Passes[0], MaxCalibrationPasses)
	}

	for k, v := range h.T60[0] {
		if !(v >= minAskedRatio*step[k] && v <= maxAskedRatio*step[k]) {
			t.Errorf("band %d: asked %v, outside %g … %g times %v", k, v, minAskedRatio, maxAskedRatio, step[k])
		}
	}

	if got := h.T60[0][7]; got != minAskedRatio*step[7] {
		t.Errorf("8 kHz: asked %v after %d passes, want the bound %v", got, MaxCalibrationPasses, minAskedRatio*step[7])
	}

	t.Logf("asked / target after %d passes: %.3f", MaxCalibrationPasses, ratios(h.T60[0], step))
}

func ratios(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] / b[i]
	}

	return out
}

// TestCalibrationPeak checks that a pass that would make a sample reach the
// direct path ends the calibration with the T60 of the pass before, and
// says so in IR.Passes, where the first synthesis succeeds. The cases were
// found by a search over short decays and low DRR (T60 0.05 … 0.3 s flat or
// with one band at 0.05 s, DRR −30 … −5 dB in steps of 0.5 dB, 6 seeds,
// three pairs of mixing time and gap; 6426 parameter sets): three of them
// fall back, each after no pass, and in none did the calibrated synthesis
// fail where the first one succeeded.
func TestCalibrationPeak(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		p      Params
		o      Options
		passes int
	}{
		{Params{SampleRate: testRate, T60: []float64{0.05}, DRR: -10}, Options{Seed: 3}, 0},
		{Params{SampleRate: testRate, T60: []float64{0.1}, DRR: -8}, Options{Seed: 0}, 0},
	} {
		h := synthesize(t, tc.p, tc.o)
		if h.Passes[0] != tc.passes {
			t.Fatalf("%+v %+v: %d passes, want %d", tc.p, tc.o, h.Passes[0], tc.passes)
		}

		o := tc.o
		o.Calibration = max(tc.passes, 1)

		want := synthesize(t, tc.p, o)
		if !slices.Equal(h.T60[0], want.T60[0]) || (tc.passes > 0 && !slices.Equal(h.Channels[0], want.Channels[0])) {
			t.Errorf("%+v %+v: the response is not that of %d passes", tc.p, tc.o, tc.passes)
		}

		if tc.passes == 0 && slices.ContainsFunc(h.T60[0], func(v float64) bool { return v != tc.p.T60[0] }) {
			t.Errorf("%+v %+v: T60 %v after no pass, want the target", tc.p, tc.o, h.T60[0])
		}

		// The next pass reaches the direct path.
		cfg, err := resolve(tc.p, o)
		if err != nil {
			t.Fatal(err)
		}

		bands, err := cfg.filterBands()
		if err != nil {
			t.Fatal(err)
		}

		g, err := cfg.grid(0)
		if err != nil {
			t.Fatal(err)
		}

		sig := cfg.newBandSignals(bands, g, 0, false)

		again, err := cfg.channel(sig, h.T60[0], len(h.Channels[0])-tc.p.PreDelay)
		if err != nil || !slices.Equal(again, h.Channels[0]) {
			t.Errorf("%+v %+v: the response is not the band signals with the T60 of pass %d (%v)", tc.p, tc.o, tc.passes, err)
		}

		// The pass after it, from the reading of the response at the length
		// that the calibration measures.
		x, err := cfg.channel(sig, h.T60[0], cfg.render)
		if err != nil {
			t.Fatal(err)
		}

		m, err := metrics.Measure(x, tc.p.PreDelay, tc.p.SampleRate, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		cal := &calibration{target: cfg.t60, asked: h.T60[0]}

		next, err := cal.step(m)
		if err != nil {
			t.Fatal(err)
		}

		_, err = cfg.channel(sig, next, cfg.render)
		if !errors.Is(err, ErrPeak) {
			t.Errorf("%+v %+v: pass %d gives %v, want ErrPeak", tc.p, tc.o, tc.passes+1, err)
		}
	}
}

// TestThirdOctaveGain checks the gain of the third-octave bands: the three
// bands of every octave band together pass the white-noise power of the
// octave band, so that the tail starts as white as with octave bands (see
// TestWhiteStart). The outer bands keep the gain 1.
func TestThirdOctaveGain(t *testing.T) {
	t.Parallel()

	for _, fs := range []int{48000, 44100, 16000} {
		p := Params{SampleRate: fs, T60: []float64{1}, DRR: 0}

		cfg, err := resolve(p, Options{})
		if err != nil {
			t.Fatal(err)
		}

		bands, err := cfg.filterBands()
		if err != nil {
			t.Fatal(err)
		}

		ref, err := resolve(p, Options{Resolution: ResolutionOctave})
		if err != nil {
			t.Fatal(err)
		}

		octBands, err := ref.filterBands()
		if err != nil {
			t.Fatal(err)
		}

		line := fmt.Sprintf("%d Hz: power of three third-octave bands over that of their octave band without the gain, dB:", fs)

		for i := range octaves(float64(fs)).Bands() {
			sum, raw := 0.0, 0.0

			for j := range thirdsPerOctave {
				b := bands[1+thirdsPerOctave*i+j]
				sum += b.gain * b.gain * b.power
				raw += b.power
			}

			want := octBands[1+i].power
			if !(math.Abs(sum/want-1) < 1e-12) {
				t.Errorf("%d Hz, octave band %d: the third-octave bands pass %v, the octave band %v", fs, i, sum, want)
			}

			line += fmt.Sprintf(" %+.2f", 10*math.Log10(raw/want))
		}

		t.Log(line)

		if bands[0].gain != 1 || bands[len(bands)-1].gain != 1 {
			t.Errorf("%d Hz, outer bands: gain %v and %v, want 1", fs, bands[0].gain, bands[len(bands)-1].gain)
		}
	}
}

// TestCalibrationBands checks that a reading whose bands are not the octave
// bands of the T60 is an error, not a calibration of some bands.
func TestCalibrationBands(t *testing.T) {
	t.Parallel()

	cal := newCalibration([]float64{1, 1, 1})

	_, err := cal.step(&metrics.Measurement{Bands: make([]metrics.BandMeasurement, 2)})
	if err == nil {
		t.Error("a reading of 2 bands for 3 T60 gives no error")
	}
}
