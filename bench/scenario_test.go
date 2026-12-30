package bench

import (
	"math"
	"sync"
	"testing"
)

// convolveDirect is the defining sum of a convolution, as a reference that
// shares no code with the generator.
func convolveDirect(a, b []float64) []float64 {
	out := make([]float64, len(a)+len(b)-1)

	for i, x := range a {
		if x == 0 {
			continue
		}

		for j, y := range b {
			out[i+j] += x * y
		}
	}

	return out
}

func tailScenario(kind DryKind, snr float64) Scenario {
	return Scenario{
		Name: "test",
		Dry:  DryConfig{Kind: kind, SampleRate: testRate, Duration: 0.5, Rate: 8, Seed: 2},
		Tail: &TailConfig{SampleRate: testRate, T60: []float64{0.3}, DRR: 0, PreDelay: 48, Seed: 3},
		SNR:  snr,
		Seed: 4,
	}
}

func TestGenerateIsConvolutionPlusNoise(t *testing.T) {
	t.Parallel()

	for _, snr := range []float64{10, 35, 60} {
		c, err := tailScenario(DryNotesHard, snr).Generate()
		if err != nil {
			t.Fatal(err)
		}

		if len(c.Y) != 1 || len(c.Noise) != 1 {
			t.Fatalf("got %d observed and %d noise channels, want 1 and 1", len(c.Y), len(c.Noise))
		}

		want := convolveDirect(c.S, c.H.Channels[0])
		if len(c.Y[0]) != len(want) || len(c.Noise[0]) != len(want) {
			t.Fatalf("len(Y) = %d, len(Noise) = %d, want %d", len(c.Y[0]), len(c.Noise[0]), len(want))
		}

		worst, signal, noise := 0.0, 0.0, 0.0

		for i, w := range want {
			worst = math.Max(worst, math.Abs(c.Y[0][i]-c.Noise[0][i]-w))
			signal += w * w
			noise += c.Noise[0][i] * c.Noise[0][i]
		}

		measured := 10 * math.Log10(signal/noise)
		t.Logf("SNR %g dB: largest deviation of y − v from s * h is %.2e; measured SNR %.4f dB", snr, worst, measured)

		// The dry signal peaks at 0.5; 1e-12 is far below one LSB of 24 bit.
		if worst > 1e-12 {
			t.Errorf("SNR %g dB: y − v deviates from s * h by %.2e, want at most 1e-12", snr, worst)
		}

		if math.Abs(measured-snr) > 0.1 {
			t.Errorf("measured SNR = %.3f dB, want %g ± 0.1", measured, snr)
		}
	}
}

func TestGenerateWithoutNoise(t *testing.T) {
	t.Parallel()

	c, err := tailScenario(DryImpulses, math.Inf(1)).Generate()
	if err != nil {
		t.Fatal(err)
	}

	for i, v := range c.Noise[0] {
		if v != 0 {
			t.Fatalf("noise sample %d is %g, want 0 at infinite SNR", i, v)
		}
	}
}

func TestGenerateDryControl(t *testing.T) {
	t.Parallel()

	sc := tailScenario(DryPlucked, math.Inf(1))
	sc.Tail = nil

	c, err := sc.Generate()
	if err != nil {
		t.Fatal(err)
	}

	if c.H.Len() != 1 || c.H.Channels[0][0] != 1 || c.H.PreDelay[0] != 0 {
		t.Fatalf("control IR = %v with pre-delay %v, want a unit impulse", c.H.Channels[0], c.H.PreDelay)
	}

	if !equalSamples(c.Y[0], c.S) {
		t.Fatal("without a room and without noise, y must equal s")
	}
}

func TestGenerateStereoRoom(t *testing.T) {
	t.Parallel()

	room := testRoom(2, 0.3)
	room.Receivers = [][3]float64{{3.2, 1.0, 1.2}, {3.2, 1.6, 1.2}}

	sc := Scenario{
		Name: "stereo",
		Dry:  DryConfig{Kind: DryChirps, SampleRate: testRate, Duration: 1, Seed: 2},
		Room: &room,
		SNR:  30,
		Seed: 9,
	}

	c, err := sc.Generate()
	if err != nil {
		t.Fatal(err)
	}

	if len(c.Y) != 2 || len(c.Y[0]) != len(c.Y[1]) {
		t.Fatalf("got %d observed channels, want 2 of equal length", len(c.Y))
	}

	if equalSamples(c.Noise[0], c.Noise[1]) {
		t.Error("both channels carry the same noise")
	}

	// The SNR is defined on channel 0, and both microphones have the same
	// noise power.
	reverberant := 0.0
	for i := range c.Y[0] {
		d := c.Y[0][i] - c.Noise[0][i]
		reverberant += d * d
	}

	if snr := 10 * math.Log10(reverberant/energy(c.Noise[0])); math.Abs(snr-30) > 0.1 {
		t.Errorf("SNR of channel 0 = %.3f dB, want 30 ± 0.1", snr)
	}

	if r := energy(c.Noise[1]) / energy(c.Noise[0]); math.Abs(r-1) > 1e-9 {
		t.Errorf("noise power ratio between the channels = %g, want 1", r)
	}
}

func TestGenerateIsDeterministic(t *testing.T) {
	t.Parallel()

	a, err := tailScenario(DrySustained, 20).Generate()
	if err != nil {
		t.Fatal(err)
	}

	b, err := tailScenario(DrySustained, 20).Generate()
	if err != nil {
		t.Fatal(err)
	}

	if !equalSamples(a.Y[0], b.Y[0]) || !equalSamples(a.S, b.S) || !equalSamples(a.H.Channels[0], b.H.Channels[0]) {
		t.Fatal("equal scenarios gave different samples")
	}

	other := tailScenario(DrySustained, 20)
	other.Seed++

	c, err := other.Generate()
	if err != nil {
		t.Fatal(err)
	}

	if equalSamples(a.Noise[0], c.Noise[0]) {
		t.Fatal("different seeds gave the same noise")
	}

	if !equalSamples(a.S, c.S) || !equalSamples(a.H.Channels[0], c.H.Channels[0]) {
		t.Fatal("the scenario seed must change the noise only")
	}
}

func TestGenerateRejectsBadScenario(t *testing.T) {
	t.Parallel()

	both := tailScenario(DryImpulses, 20)
	room := testRoom(2, 0.3)
	both.Room = &room

	rate := tailScenario(DryImpulses, 20)
	rate.Dry.SampleRate = 44100

	nan := tailScenario(DryImpulses, math.NaN())
	negInf := tailScenario(DryImpulses, math.Inf(-1))

	for i, sc := range []Scenario{both, rate, nan, negInf} {
		if _, err := sc.Generate(); err == nil {
			t.Errorf("scenario %d: no error", i)
		}
	}
}

func TestGridCoversTheAxes(t *testing.T) {
	t.Parallel()

	grid := Grid()
	names := map[string]bool{}
	kinds := map[DryKind]bool{}

	var (
		minT60, maxT60 = math.Inf(1), math.Inf(-1)
		minDRR, maxDRR = math.Inf(1), math.Inf(-1)
		minSNR, maxSNR = math.Inf(1), math.Inf(-1)
		tilted         bool
		mono, stereo   int
		control        int
		roomT60        float64
	)

	for _, sc := range grid {
		if sc.Name == "" || names[sc.Name] {
			t.Errorf("scenario name %q is empty or not unique", sc.Name)
		}

		names[sc.Name] = true
		kinds[sc.Dry.Kind] = true
		minSNR, maxSNR = math.Min(minSNR, sc.SNR), math.Max(maxSNR, sc.SNR)

		switch {
		case sc.Tail != nil:
			for _, v := range sc.Tail.T60 {
				minT60, maxT60 = math.Min(minT60, v), math.Max(maxT60, v)
			}

			tilted = tilted || len(sc.Tail.T60) > 1
			minDRR, maxDRR = math.Min(minDRR, sc.Tail.DRR), math.Max(maxDRR, sc.Tail.DRR)
		case sc.Room != nil && len(sc.Room.Receivers) == 2:
			stereo++
		case sc.Room != nil:
			mono++
		default:
			control++
		}

		if sc.Room != nil {
			t60, err := sc.Room.EyringT60()
			if err != nil {
				t.Fatal(err)
			}

			roomT60 = math.Max(roomT60, (t60[3]+t60[4])/2)
		}
	}

	t.Logf("%d scenarios: T60 %g–%g s, DRR %g–%g dB, SNR %g–%g dB, %d mono rooms, %d stereo rooms, %d dry controls; the longest room has %.2f s at 500 Hz and 1 kHz by Eyring's formula",
		len(grid), minT60, maxT60, minDRR, maxDRR, minSNR, maxSNR, mono, stereo, control, roomT60)

	if len(grid) != 138 {
		t.Errorf("%d scenarios, want 138", len(grid))
	}

	// The rooms cover the T60 axis too (docs/decisions.md item 1.5).
	if roomT60 < 2.9 {
		t.Errorf("the longest room has %.2f s, want 3 s", roomT60)
	}

	if minT60 > 0.3 || maxT60 < 3 {
		t.Errorf("T60 spans %g to %g s, want 0.3 to 3 s", minT60, maxT60)
	}

	if minDRR > -5 || maxDRR < 10 {
		t.Errorf("DRR spans %g to %g dB, want −5 to +10 dB", minDRR, maxDRR)
	}

	if minSNR > 10 || maxSNR < 60 {
		t.Errorf("SNR spans %g to %g dB, want 10 to 60 dB", minSNR, maxSNR)
	}

	if len(kinds) != len(DryKinds()) {
		t.Errorf("the grid uses %d dry kinds, want all %d", len(kinds), len(DryKinds()))
	}

	if !tilted || mono == 0 || stereo == 0 || control == 0 {
		t.Errorf("tilted T60: %v, mono rooms: %d, stereo rooms: %d, dry controls: %d; want all present",
			tilted, mono, stereo, control)
	}
}

// TestGridGenerates checks every scenario of the grid, in the rendering it
// shares with TestScoreTruthOnGrid (gridCases). Rendering takes about a
// minute of CPU time, so it is skipped with -short.
func TestGridGenerates(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders the whole grid")
	}

	cases := gridCases(t)
	if len(cases) != len(Grid()) {
		t.Fatalf("%d rendered cases, the grid has %d scenarios", len(cases), len(Grid()))
	}

	// The worst case over the grid of y − v against s * h, relative to the
	// largest sample of y − v, and of the SNR against the one asked for.
	var (
		mu                  sync.Mutex
		worstConv, worstSNR float64
	)

	t.Cleanup(func() {
		t.Logf("%d cases: y − v equals s * h to %.1e of its largest sample; the SNR is met to %.5f dB", len(cases), worstConv, worstSNR)
	})

	for i := range cases {
		g := &cases[i]

		t.Run(g.Scenario.Name, func(t *testing.T) {
			t.Parallel()
			defer g.checkUnchanged(t)

			c := g.Case
			if c.Scenario.Name != g.Scenario.Name || c.Scenario.Name != Grid()[i].Name {
				t.Fatalf("the case is of scenario %q, want %q", c.Scenario.Name, Grid()[i].Name)
			}

			if want := len(c.S) + c.H.Len() - 1; len(c.Y[0]) != want {
				t.Fatalf("len(Y) = %d, want %d", len(c.Y[0]), want)
			}

			// The normalisation of docs/research.md §3, on every IR.
			if got := c.H.Channels[0][c.H.PreDelay[0]]; got != 1 {
				t.Errorf("direct path = %g, want exactly 1", got)
			}

			for ch, taps := range c.H.Channels {
				for i, v := range taps[:c.H.PreDelay[ch]] {
					if v != 0 {
						t.Fatalf("channel %d: sample %d before the direct path is %g, want 0", ch, i, v)
					}
				}
			}

			for ch, y := range c.Y {
				for i, v := range y {
					if math.IsNaN(v) || math.IsInf(v, 0) {
						t.Fatalf("channel %d is not finite at sample %d", ch, i)
					}
				}
			}

			conv, snr := checkMix(t, c)

			mu.Lock()
			worstConv, worstSNR = math.Max(worstConv, conv), math.Max(worstSNR, snr)
			mu.Unlock()
		})
	}
}

// mixProbes is the number of samples of each channel at which checkMix
// compares y − v with a direct sum of s * h.
const mixProbes = 32

// checkMix checks the observation of a case: y − v equals s * h, by a direct
// sum at mixProbes samples spread over each channel and at its largest
// sample, and the SNR is the one
// of the scenario, with the same noise power in every channel. It returns
// the largest deviation of y − v, relative to the largest sample of y − v,
// and the largest SNR error in dB.
func checkMix(t *testing.T, c *Case) (float64, float64) {
	t.Helper()

	worst, snrErr := 0.0, 0.0
	noise0 := energy(c.Noise[0])

	for ch, h := range c.H.Channels {
		y, v := c.Y[ch], c.Noise[ch]
		peak, top := 0.0, 0

		for i := range y {
			if d := math.Abs(y[i] - v[i]); d > peak {
				peak, top = d, i
			}
		}

		// The probes, and the largest sample of y − v, where an error of
		// the convolution is not hidden by a small reference.
		probes := make([]int, 0, mixProbes+1)
		for p := range mixProbes {
			probes = append(probes, (2*p+1)*len(y)/(2*mixProbes))
		}

		for _, n := range append(probes, top) {
			want := 0.0

			for k := max(0, n-len(c.S)+1); k <= min(n, len(h)-1); k++ {
				want += c.S[n-k] * h[k]
			}

			worst = math.Max(worst, math.Abs(y[n]-v[n]-want)/peak)
		}

		if math.IsInf(c.Scenario.SNR, 1) {
			continue
		}

		// Every channel has the noise power of channel 0.
		if d := math.Abs(energy(v)/noise0 - 1); d > 1e-9 {
			t.Errorf("channel %d: noise energy differs from channel 0 by %.2e", ch, d)
		}

		if ch == 0 {
			signal := 0.0
			for i := range y {
				signal += (y[i] - v[i]) * (y[i] - v[i])
			}

			snrErr = math.Abs(10*math.Log10(signal/noise0) - c.Scenario.SNR)
		}
	}

	// Measured on Grid: 3.3e-14 and 0.00000 dB (see the log of
	// TestGridGenerates).
	if worst > 1e-12 {
		t.Errorf("y − v deviates from s * h by %.2e of its largest sample, want at most 1e-12", worst)
	}

	if snrErr > 1e-3 {
		t.Errorf("SNR is %.5f dB off %g dB, want within 0.001 dB", snrErr, c.Scenario.SNR)
	}

	return worst, snrErr
}

func TestMixNoiseIsIndependentAcrossSeedsAndChannels(t *testing.T) {
	t.Parallel()

	s, err := Dry(DryConfig{Kind: DryChirps, SampleRate: testRate, Duration: 0.5, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}

	h := &IR{SampleRate: testRate, Channels: [][]float64{{1, 0.5}, {1, 0.5}}, PreDelay: []int{0, 0}}

	var noises [][]float64

	// Neighbouring seeds, as Grid hands them out.
	for seed := int64(5); seed <= 7; seed++ {
		c, err := Mix(s, h, 20, seed)
		if err != nil {
			t.Fatal(err)
		}

		noises = append(noises, c.Noise...)
	}

	for i := range noises {
		for j := i + 1; j < len(noises); j++ {
			if equalSamples(noises[i], noises[j]) {
				t.Errorf("noise %d and noise %d (seed·2 + channel order) are equal", i, j)
			}
		}
	}
}
