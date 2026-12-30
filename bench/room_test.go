package bench

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const speedOfSound = 343.0

// testRoom is a small furnished room with the microphone dist metres from the
// source.
func testRoom(dist, absorption float64) RoomConfig {
	return RoomConfig{
		SampleRate: testRate,
		Size:       [3]float64{6, 4.5, 2.8},
		Absorption: []float64{absorption},
		Scattering: 0.1,
		Source:     [3]float64{1.2, 1.0, 1.2},
		Receivers:  [][3]float64{{1.2 + dist, 1.0, 1.2}},
		Rays:       2000,
		Seed:       1,
	}
}

func TestRoomIRNormalisation(t *testing.T) {
	t.Parallel()

	h, err := RoomIR(testRoom(2, 0.3))
	if err != nil {
		t.Fatal(err)
	}

	if len(h.Channels) != 1 {
		t.Fatalf("got %d channels, want 1", len(h.Channels))
	}

	x, pre := h.Channels[0], h.PreDelay[0]

	if want := int(math.Round(2 / speedOfSound * testRate)); absInt(pre-want) > 1 {
		t.Errorf("PreDelay = %d, want %d ± 1 (2 m at %g m/s)", pre, want, speedOfSound)
	}

	if x[pre] != 1 {
		t.Errorf("direct path = %g, want exactly 1", x[pre])
	}

	for i, v := range x[:pre] {
		if v != 0 {
			t.Fatalf("sample %d before the direct path is %g, want 0", i, v)
		}
	}

	if p := peakIndex(x, 0, len(x)); p != pre {
		t.Errorf("largest sample is at %d, want the direct path at %d", p, pre)
	}

	if last := x[len(x)-1]; last == 0 {
		t.Error("the IR ends in a zero: it is not trimmed")
	}
}

func TestRoomIREchoesMatchTheSamples(t *testing.T) {
	t.Parallel()

	h, err := RoomIR(testRoom(2, 0.3))
	if err != nil {
		t.Fatal(err)
	}

	echoes := h.Echoes[0]
	if len(echoes) < 4 {
		t.Fatalf("got %d echoes, want at least the direct path and 3 reflections", len(echoes))
	}

	if e := echoes[0]; math.Abs(e.Delay*testRate-float64(h.PreDelay[0])) > 0.5 || math.Abs(e.Gain-1) > 1e-9 {
		t.Errorf("first echo = %+v, want the direct path with gain 1 at sample %d", e, h.PreDelay[0])
	}

	// The first reflections of this room do not overlap, so each is one
	// sample of the IR with the gain of its image source.
	for i, e := range echoes[1:4] {
		if e.Delay <= echoes[i].Delay {
			t.Errorf("echo %d at %g s is not after echo %d at %g s", i+1, e.Delay, i, echoes[i].Delay)
		}

		at := int(math.Round(e.Delay * testRate))
		if got := h.Channels[0][at]; math.Abs(got-e.Gain) > 0.02*math.Abs(e.Gain) {
			t.Errorf("echo %d: sample %d is %.4f, want the image-source gain %.4f", i+1, at, got, e.Gain)
		}
	}
}

func TestRoomIRHasNoStepAtTheMixingTime(t *testing.T) {
	t.Parallel()

	for _, absorption := range []float64{0.15, 0.3} {
		cfg := testRoom(2, absorption)

		h, err := RoomIR(cfg)
		if err != nil {
			t.Fatal(err)
		}

		// Mean level in the 20 ms before and after the mixing time. The
		// crossfade of 10 ms around it is left out.
		mix := int(defaultMixingTime * testRate)
		gap, span := testRate/100, testRate/50
		x := h.Channels[0]
		before := 10 * math.Log10(energy(x[mix-gap-span:mix-gap]))
		after := 10 * math.Log10(energy(x[mix+gap:mix+gap+span]))

		m, err := mir.NewAnalyzer(testRate).Analyze(x)
		if err != nil {
			t.Fatal(err)
		}

		// The windows are 40 ms apart, centre to centre.
		decay := -60 * 0.04 / m.T30

		t.Logf("absorption %.2f: %.1f dB before, %.1f dB after the mixing time; T30 %.2f s gives %.1f dB",
			absorption, before, after, m.T30, decay)

		if d := after - before; math.Abs(d-decay) > 3 {
			t.Errorf("absorption %.2f: level changes by %+.1f dB across the mixing time, want the decay of %.1f ± 3 dB",
				absorption, d, decay)
		}
	}
}

func TestRoomIRFollowsDistanceAndAbsorption(t *testing.T) {
	t.Parallel()

	an := mir.NewAnalyzer(testRate)

	measure := func(cfg RoomConfig) (drr, t30 float64) {
		h, err := RoomIR(cfg)
		if err != nil {
			t.Fatal(err)
		}

		drr, err = an.DRR(h.Channels[0], mir.DefaultDRRWindowMs)
		if err != nil {
			t.Fatal(err)
		}

		// The fifth band of 63 Hz … 8 kHz is the 1 kHz octave.
		bands, err := an.AnalyzeBands(h.Channels[0], bank.Octave(1, testRate, bank.WithFrequencyRange(63, 8000)))
		if err != nil || len(bands) != 8 || bands[4].DecayErr != nil {
			t.Fatalf("analyse the 1 kHz band: %v, %d bands", err, len(bands))
		}

		return drr, bands[4].Decay.T30
	}

	nearDRR, nearT30 := measure(testRoom(0.4, 0.3))
	farDRR, farT30 := measure(testRoom(2.5, 0.3))
	_, liveT30 := measure(testRoom(2.5, 0.1))

	t.Logf("0.4 m: DRR %+.1f dB, T30 %.2f s; 2.5 m: DRR %+.1f dB, T30 %.2f s; absorption 0.1: T30 %.2f s",
		nearDRR, nearT30, farDRR, farT30, liveT30)

	// The direct sound gains 20·log10(2.5/0.4) = 15.9 dB; the reverberant
	// level hardly changes.
	if d := nearDRR - farDRR; d < 12 || d > 20 {
		t.Errorf("DRR rises by %.1f dB from 2.5 m to 0.4 m, want 12 to 20 dB", d)
	}

	if math.Abs(nearT30/farT30-1) > 0.15 {
		t.Errorf("T30 is %.2f s near and %.2f s far, want within 15 %%", nearT30, farT30)
	}

	if liveT30 < 1.5*farT30 {
		t.Errorf("T30 is %.2f s at absorption 0.1 and %.2f s at 0.3, want at least 1.5 times longer", liveT30, farT30)
	}
}

func TestRoomIRStereoPair(t *testing.T) {
	t.Parallel()

	cfg := testRoom(2, 0.3)
	cfg.Receivers = [][3]float64{{3.2, 1.0, 1.2}, {3.2, 1.6, 1.2}}

	h, err := RoomIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if len(h.Channels) != 2 || len(h.Channels[0]) != len(h.Channels[1]) {
		t.Fatalf("got %d channels of %d and %d samples, want 2 of equal length",
			len(h.Channels), len(h.Channels[0]), len(h.Channels[1]))
	}

	// The second microphone is √(2² + 0.6²) m from the source.
	second := math.Hypot(2, 0.6)

	if want := int(math.Round(second / speedOfSound * testRate)); absInt(h.PreDelay[1]-want) > 1 {
		t.Errorf("PreDelay[1] = %d, want %d ± 1", h.PreDelay[1], want)
	}

	if h.Channels[0][h.PreDelay[0]] != 1 {
		t.Errorf("direct path of channel 0 = %g, want exactly 1", h.Channels[0][h.PreDelay[0]])
	}

	// Channel 1 keeps its level relative to channel 0: 1/r.
	if got, want := h.Channels[1][h.PreDelay[1]], 2/second; math.Abs(got-want) > 0.01 {
		t.Errorf("direct path of channel 1 = %.4f, want %.4f", got, want)
	}

	if equalSamples(h.Channels[0], h.Channels[1]) {
		t.Error("both channels are equal")
	}
}

// TestRoomIRDirectPathNearTwoWalls puts the source and the microphone 5 cm
// from two walls. The first reflections off both walls have equal paths, so
// they arrive together, one sample after the direct path, and their sum
// exceeds it: the direct path is not the largest sample near its arrival.
func TestRoomIRDirectPathNearTwoWalls(t *testing.T) {
	t.Parallel()

	for _, dist := range []float64{1, 0.7} {
		cfg := testRoom(2, 0.1)
		cfg.Source = [3]float64{0.05, 0.05, 1}
		cfg.Receivers = [][3]float64{{0.05, 0.05, 1 + dist}}

		h, err := RoomIR(cfg)
		if err != nil {
			t.Errorf("%g m: %v", dist, err)

			continue
		}

		x, pre, echoes := h.Channels[0], h.PreDelay[0], h.Echoes[0]

		// The renderer puts an image source on the sample nearest to its
		// arrival time.
		if want := int(math.Round(dist / speedOfSound * testRate)); pre != want {
			t.Errorf("%g m: PreDelay = %d, want %d (%g m at %g m/s)", dist, pre, want, dist, speedOfSound)
		}

		if x[pre] != 1 {
			t.Errorf("%g m: direct path = %g, want exactly 1", dist, x[pre])
		}

		for i, v := range x[:pre] {
			if v != 0 {
				t.Fatalf("%g m: sample %d before the direct path is %g, want 0", dist, i, v)
			}
		}

		if e := echoes[0]; int(math.Round(e.Delay*testRate)) != pre || math.Abs(e.Gain-1) > 1e-9 {
			t.Errorf("%g m: first echo = %+v, want the direct path with gain 1 at sample %d", dist, e, pre)
		}

		// The test is only worth something if a reflection is louder than the
		// direct path within a millisecond of it.
		peak := peakIndex(x, pre-testRate/1000, pre+testRate/1000+1)
		if peak == pre {
			t.Errorf("%g m: the direct path is the largest sample around it; the geometry does not test anything", dist)
		}

		// Each of the next samples is the sum of the image sources that are
		// rendered to it.
		for at := pre + 1; at <= pre+2; at++ {
			want := 0.0

			for _, e := range echoes {
				if int(math.Round(e.Delay*testRate)) == at {
					want += e.Gain
				}
			}

			if math.Abs(x[at]-want) > 1e-6 {
				t.Errorf("%g m: sample %d is %.6f, want the image sources' %.6f", dist, at, x[at], want)
			}
		}

		t.Logf("%g m: direct path at %d, largest sample %.3f at %d", dist, pre, x[peak], peak)
	}
}

// TestRoomIRNearTwoWallsWithBandAbsorption pins the open finding of PLAN
// item 0.12: the geometries of TestRoomIRDirectPathNearTwoWalls and
// TestRoomIRReflectionOnTheDirectSample fail once the absorption depends on
// frequency. The first reflections graze the two walls and arrive within a
// millisecond of the direct path; algo-acoustics renders each through
// zero-phase band filters, and with band gains that differ (and change sign)
// the half of that pulse ahead of the reflection lies before the direct
// path, 14 dB to 30 dB below it. RoomIR reports this and does not cut it.
func TestRoomIRNearTwoWallsWithBandAbsorption(t *testing.T) {
	t.Parallel()

	damped := []float64{0.2, 0.22, 0.25, 0.3, 0.32, 0.35, 0.38, 0.4}

	for _, g := range []struct {
		source, receiver [3]float64
	}{
		{[3]float64{0.05, 0.05, 1}, [3]float64{0.05, 0.05, 2}},
		{[3]float64{0.05, 0.05, 1}, [3]float64{0.05, 0.05, 1.7}},
		{[3]float64{0.05, 0.05, 0.5}, [3]float64{0.05, 0.05, 2.5}},
	} {
		cfg := testRoom(2, 0.1)
		cfg.Absorption = damped
		cfg.Source, cfg.Receivers = g.source, [][3]float64{g.receiver}

		h, err := RoomIR(cfg)
		if err == nil {
			t.Errorf("%v → %v: an IR of %d samples, want the error of the pre-ringing guard; has the rendering in algo-acoustics changed?",
				g.source, g.receiver, h.Len())

			continue
		}

		t.Logf("%v → %v: %v", g.source, g.receiver, err)

		for _, want := range []string{"microphone 0 has", "above -60 dB of its direct path", "the first reflection arrives", "times the gain of the direct image source", "zero-phase band filters"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v → %v: error %q does not say %q", g.source, g.receiver, err, want)
			}
		}

		// The largest sample before the direct path, as the message gives it.
		var level float64
		if _, scanErr := fmt.Sscanf(err.Error()[strings.Index(err.Error(), "the largest is at ")+len("the largest is at "):], "%f dB", &level); scanErr != nil {
			t.Fatalf("no level in %q: %v", err, scanErr)
		}

		if !(level > -35 && level < -10) {
			t.Errorf("%v → %v: the largest sample before the direct path is at %.1f dB, want −35 to −10 dB", g.source, g.receiver, level)
		}
	}
}

// TestRoomIRReflectionOnTheDirectSample puts the two 2 m apart and 5 cm from
// two walls. The first reflections are 2.5 mm longer than the direct path, a
// third of a sample, so they are rendered to the sample of the direct path.
// That sample is still PreDelay and still 1, and the scale of the IR is set
// by the three image sources on it: the direct one is 0.618 of the sample,
// so the IR is 4.2 dB lower than if the direct path alone were 1.0. That is
// the documented normalisation (see RoomIR); dividing by the gain of the
// direct image source instead would change definition A for these cases and
// was not chosen (docs/decisions.md item 1.4).
func TestRoomIRReflectionOnTheDirectSample(t *testing.T) {
	t.Parallel()

	cfg := testRoom(2, 0.1)
	cfg.Source = [3]float64{0.05, 0.05, 0.5}
	cfg.Receivers = [][3]float64{{0.05, 0.05, 2.5}}

	h, err := RoomIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	x, pre, echoes := h.Channels[0], h.PreDelay[0], h.Echoes[0]

	if want := int(math.Round(2 / speedOfSound * testRate)); pre != want {
		t.Errorf("PreDelay = %d, want %d (2 m at %g m/s)", pre, want, speedOfSound)
	}

	if x[pre] != 1 {
		t.Errorf("direct path = %g, want exactly 1", x[pre])
	}

	count, sum := 0, 0.0

	for _, e := range echoes {
		if int(math.Round(e.Delay*testRate)) == pre {
			count++
			sum += e.Gain
		}
	}

	// The direct path and the first reflection off each of the two walls.
	if count != 3 || math.Abs(sum-1) > 1e-6 {
		t.Errorf("%d image sources with a sum of %.6f on the direct sample, want 3 with a sum of 1", count, sum)
	}

	// The sample is 1, so the direct image source alone is not.
	if g := echoes[0].Gain; !(g > 0) || math.Abs(g-1) < 0.1 {
		t.Errorf("gain of the direct image source = %g, want a share of its sample that is clearly not 1", g)
	}

	t.Logf("direct image source %.3f of the direct sample: the IR is %.2f dB below a scale by the direct path alone",
		echoes[0].Gain, 20*math.Log10(echoes[0].Gain))
}

func TestRoomIRIsDeterministic(t *testing.T) {
	t.Parallel()

	cfg := testRoom(1, 0.3)

	a, err := RoomIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	b, err := RoomIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if !equalSamples(a.Channels[0], b.Channels[0]) {
		t.Fatal("equal seeds gave different samples")
	}

	cfg.Seed = 2

	c, err := RoomIR(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if equalSamples(a.Channels[0], c.Channels[0]) {
		t.Fatal("different seeds gave equal samples")
	}

	// The seed changes the late noise only, never the image sources.
	mix := int((defaultMixingTime - 0.01) * testRate)
	if !equalSamples(a.Channels[0][:mix], c.Channels[0][:mix]) {
		t.Error("the part before the mixing time depends on the seed")
	}
}

func TestRoomIRRejectsBadConfig(t *testing.T) {
	t.Parallel()

	mutate := func(change func(*RoomConfig)) RoomConfig {
		cfg := testRoom(2, 0.3)
		change(&cfg)

		return cfg
	}

	bad := []RoomConfig{
		mutate(func(c *RoomConfig) { c.SampleRate = 0 }),
		mutate(func(c *RoomConfig) { c.Size[2] = 0 }),
		mutate(func(c *RoomConfig) { c.Absorption = nil }),
		mutate(func(c *RoomConfig) { c.Absorption = []float64{1.5} }),
		mutate(func(c *RoomConfig) { c.Absorption = []float64{0.1, 0.2} }),
		mutate(func(c *RoomConfig) { c.Receivers = nil }),
		mutate(func(c *RoomConfig) { c.Receivers = [][3]float64{{1, 1, 1}, {2, 1, 1}, {3, 1, 1}} }),
		mutate(func(c *RoomConfig) { c.Receivers = [][3]float64{{7, 1, 1}} }),
		mutate(func(c *RoomConfig) { c.Source = [3]float64{0, 1, 1} }),
		mutate(func(c *RoomConfig) { c.Receivers = [][3]float64{c.Source} }),
		mutate(func(c *RoomConfig) { c.Rays = -1 }),
		mutate(func(c *RoomConfig) { c.Scattering = 2 }),
		// Image sources of order 124: too slow to be useful.
		mutate(func(c *RoomConfig) { c.MixingTime = 1 }),
	}

	for i, cfg := range bad {
		if _, err := RoomIR(cfg); err == nil {
			t.Errorf("config %d: no error", i)
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}

	return v
}

func TestTrimIRCutsAt100dB(t *testing.T) {
	t.Parallel()

	full := make([]float64, 8000)
	for i := range full {
		full[i] = math.Exp(-float64(i) / 200)
	}

	h := &IR{SampleRate: testRate, Channels: [][]float64{append([]float64(nil), full...)}, PreDelay: []int{0}}
	trimIR(h)

	keep := h.Len()
	limit := energy(full) * 1e-10

	if keep == len(full) {
		t.Fatal("nothing was cut")
	}

	// What was cut holds less than −100 dB of the energy; one sample more
	// would not.
	if cut := energy(full[keep:]); cut >= limit {
		t.Errorf("the cut part holds %.2e of the energy, want less than %.2e", cut, limit)
	}

	if cut := energy(full[keep-1:]); cut < limit {
		t.Errorf("the cut could have been one sample earlier (%.2e < %.2e)", cut, limit)
	}
}

func TestClearBeforeDirect(t *testing.T) {
	t.Parallel()

	// Channel 1 is 20 dB quieter than channel 0. The limit of −60 dB is
	// relative to each channel's own direct path.
	build := func(before float64) *IR {
		return &IR{
			SampleRate: testRate,
			Channels:   [][]float64{{1e-5, 1, 0.3}, {before, 0.1, 0.03}},
			PreDelay:   []int{1, 1},
		}
	}

	quiet := build(5e-5)
	if err := clearBeforeDirect(quiet); err != nil {
		t.Fatalf("ringing 66 dB below the direct path: %v", err)
	}

	if quiet.Channels[0][0] != 0 || quiet.Channels[1][0] != 0 {
		t.Errorf("samples before the direct paths are %g and %g, want 0", quiet.Channels[0][0], quiet.Channels[1][0])
	}

	// 2e-4 is 54 dB below the direct path of channel 1, although it is 74 dB
	// below that of channel 0.
	if err := clearBeforeDirect(build(2e-4)); err == nil {
		t.Error("sound 54 dB below the direct path of its channel: no error")
	}
}
