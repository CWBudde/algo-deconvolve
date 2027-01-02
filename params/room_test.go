package params

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/internal/eventfit"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/synth"
)

// gates returns seconds of white noise in bursts of random length and level
// with silence between them, a source that stops at once.
func gates(seconds float64, seed uint64) []float64 {
	rng := rand.New(rand.NewPCG(seed, 23)) //nolint:gosec // reproducible test signals
	x := gaussian(int(seconds*testRate), seed)
	level, at := 0.0, 0

	for i := range x {
		if i == at {
			if level == 0 {
				level = 0.1 + 0.4*rng.Float64()
				at += int((0.05 + 0.3*rng.Float64()) * testRate)
			} else {
				level = 0
				at += int((0.2 + 0.3*rng.Float64()) * testRate)
			}
		}

		x[i] *= level
	}

	return x
}

// tones returns a harmonic tone of twelve partials with the amplitudes 1/p every
// half second. Each is held for held seconds and then falls by 60 dB in t60
// seconds, partial p faster by the factor 1 + tilt·(p−1): notes with a
// release, or plucked strings with held = 0.
func tones(seconds, held, t60, tilt float64) []float64 {
	x := make([]float64, int(seconds*testRate))

	for k := 0; k*testRate/2 < len(x); k++ {
		start := k * testRate / 2
		freq := 110 * math.Pow(2, float64((7*k)%24)/12)

		for i := start; i < len(x); i++ {
			at := float64(i-start) / testRate
			for p := 1.0; p <= 12; p++ {
				fall := 3 * math.Ln10 / t60 * (1 + tilt*(p-1)) * math.Max(0, at-held)
				x[i] += 0.1 / p * math.Exp(-fall) * math.Sin(2*math.Pi*freq*p*at)
			}
		}
	}

	return x
}

// tailOf returns a synthesised response of the given T60, DRR and seed with
// one or two channels.
func tailOf(t *testing.T, t60, drr float64, channels int, seed int64) [][]float64 {
	t.Helper()

	values := make([]float64, len(synth.Bands(testRate)))
	for i := range values {
		values[i] = t60
	}

	h, err := synth.Synthesize(
		synth.Params{SampleRate: testRate, T60: values, DRR: drr},
		synth.Options{Channels: channels, Seed: seed, Calibration: synth.NoCalibration},
	)
	if err != nil {
		t.Fatal(err)
	}

	return h.Channels
}

// played returns the source through every channel of the response, with white
// noise 40 dB below it.
func played(t *testing.T, s []float64, h [][]float64) [][]float64 {
	t.Helper()

	y := make([][]float64, len(h))
	for c := range h {
		y[c] = convolve(t, s, h[c])[:len(s)]
		addNoise(y[c], 40, uint64(900+c))
	}

	return y
}

// roomOf runs EstimateRoom and checks what holds for every result.
func roomOf(t *testing.T, y [][]float64) *RoomEstimate {
	t.Helper()

	est, err := EstimateRoom(y, testRate, T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	checkRoom(t, est, len(y))

	return est
}

// checkRoom checks that the intervals are ordered around their values, or
// all NaN together with a status.
func checkRoom(t *testing.T, est *RoomEstimate, channels int) {
	t.Helper()

	if len(est.T60) != channels {
		t.Errorf("%d T60 estimates for %d channels", len(est.T60), channels)
	}

	intervals := map[string]Interval{"DRR": est.DRR, "EnergyRatio": est.EnergyRatio, "Gap": est.Gap}

	// A channel without a T60 is left out, and with it the delay.
	heard := 0

	for _, e := range est.T60 {
		if _, ok := fillMissing(e.T60s()); ok {
			heard++
		}
	}

	if heard == 2 && est.Status == StatusOK {
		intervals["ChannelDelay"] = est.ChannelDelay
	} else if !math.IsNaN(est.ChannelDelay.Value) {
		t.Errorf("a delay of %v s without two channels or an estimate", est.ChannelDelay.Value)
	}

	for name, i := range intervals {
		if est.Status == StatusOK {
			if !(i.Low <= i.Value && i.Value <= i.High) || math.IsInf(i.Low, 0) || math.IsInf(i.High, 0) {
				t.Errorf("%s: %v does not lie in [%v, %v]", name, i.Value, i.Low, i.High)
			}
		} else if !math.IsNaN(i.Value) || !math.IsNaN(i.Low) || !math.IsNaN(i.High) {
			t.Errorf("%s: %+v with status %v, want NaN", name, i, est.Status)
		}
	}

	if (est.Status == StatusOK) == math.IsNaN(est.Spread) {
		t.Errorf("spread %v with status %v", est.Spread, est.Status)
	}
}

// TestRoomFollowsDRR checks that the estimate follows the DRR of a tail over
// the whole range, for one channel and for two with independent tails, on
// noise bursts whose response is known.
func TestRoomFollowsDRR(t *testing.T) {
	t.Parallel()

	s := gates(10, 5)

	for _, channels := range []int{1, 2} {
		last := math.Inf(-1)

		for _, drr := range []float64{-9, -4.5, 0, 4.5, 9} {
			est := roomOf(t, played(t, s, tailOf(t, 0.6, drr, channels, 40)))

			t.Logf("%d channel(s), DRR %+5.1f dB: %+6.2f dB [%.2f, %.2f], energy ratio %+6.2f dB, spread %.2f dB, band share %.2f",
				channels, drr, est.DRR.Value, est.DRR.Low, est.DRR.High, est.EnergyRatio.Value, est.Spread, est.Band.Share)

			if est.Status != StatusOK {
				t.Fatalf("%d channel(s), DRR %g dB: %v", channels, drr, est.Status)
			}

			// Measured: within 3.0 dB for one channel, 0.35 dB for two. A
			// step of 4.5 dB shows as 1.6 to 7.0 dB and 3.9 to 4.7 dB.
			limit, step := 4.0, 1.0
			if channels == 2 {
				limit, step = 1.0, 3.5
			}

			if !(math.Abs(est.DRR.Value-drr) <= limit) {
				t.Errorf("%d channel(s), DRR %g dB: read %.2f dB, want within %g dB", channels, drr, est.DRR.Value, limit)
			}

			if !est.DRR.Contains(drr) {
				t.Errorf("%d channel(s), DRR %g dB: outside [%.2f, %.2f]", channels, drr, est.DRR.Low, est.DRR.High)
			}

			if !(est.DRR.Value >= last+step) {
				t.Errorf("%d channel(s), DRR %g dB: read %.2f dB after %.2f dB one step below", channels, drr, est.DRR.Value, last)
			}

			last = est.DRR.Value
		}
	}
}

// TestRoomNarrowBand checks that DRR is the reading of metrics.DRRBand and
// not the ratio of the energies: on a source limited to a few octaves the
// score reads the same response lower.
func TestRoomNarrowBand(t *testing.T) {
	t.Parallel()

	s := gates(10, 6)

	bands := octaves(testRate).ProcessBlock(s)
	for i := range s {
		s[i] = bands[3][i] + bands[4][i]
	}

	h := tailOf(t, 0.6, 3, 2, 41)
	est := roomOf(t, played(t, s, h))

	report, err := metrics.Score(
		&metrics.Truth{SampleRate: testRate, S: s, H: h, PreDelay: []int{0, 0}, Y: [][]float64{s, s}},
		&metrics.Estimate{S: s, H: h, PreDelay: []int{0, 0}}, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	truth := (report.Channels[0].DRRBand.True + report.Channels[1].DRRBand.True) / 2
	t.Logf("two octaves: DRRBand %.2f dB (whole band 3 dB), read %.2f dB [%.2f, %.2f], energy ratio %.2f dB",
		truth, est.DRR.Value, est.DRR.Low, est.DRR.High, est.EnergyRatio.Value)

	if !(math.Abs(est.DRR.Value-truth) <= 1.5) || !est.DRR.Contains(truth) {
		t.Errorf("read %.2f dB [%.2f, %.2f], want %.2f dB", est.DRR.Value, est.DRR.Low, est.DRR.High, truth)
	}

	if !(est.EnergyRatio.Value >= est.DRR.Value+1) {
		t.Errorf("the energy ratio %.2f dB is not above the reading %.2f dB in a narrow band", est.EnergyRatio.Value, est.DRR.Value)
	}

	if share := est.Band.Share; !(share > 0 && share < 0.5) {
		t.Errorf("the band covers a share of %.2f, want that of about two octaves", share)
	}
}

// near reports whether two intervals agree within tol.
func near(a, b Interval, tol float64) bool {
	return math.Abs(a.Value-b.Value) <= tol && math.Abs(a.Low-b.Low) <= tol && math.Abs(a.High-b.High) <= tol
}

// TestRoomInvariance checks that the level of the recording does not matter,
// that exchanging the channels only turns the sign of their delay, that equal
// input gives equal output, and that the input is not changed.
func TestRoomInvariance(t *testing.T) {
	t.Parallel()

	const lag = 17

	h := tailOf(t, 0.7, -2, 2, 42)
	h[1] = append(make([]float64, lag), h[1][:len(h[1])-lag]...)
	y := played(t, gates(8, 7), h)
	before := [][]float64{slices.Clone(y[0]), slices.Clone(y[1])}
	est := roomOf(t, y)

	for c := range y {
		if !slices.Equal(y[c], before[c]) {
			t.Errorf("channel %d was changed", c)
		}
	}

	if est.Status != StatusOK {
		t.Fatal(est.Status)
	}

	want := float64(lag) / testRate
	t.Logf("DRR %.2f dB, delay %.3f ms [%.3f, %.3f], want %.3f ms", est.DRR.Value,
		1000*est.ChannelDelay.Value, 1000*est.ChannelDelay.Low, 1000*est.ChannelDelay.High, 1000*want)

	if !(math.Abs(est.ChannelDelay.Value-want) <= 0.5/testRate) || !est.ChannelDelay.Contains(want) {
		t.Errorf("delay %.4g s, want %.4g s", est.ChannelDelay.Value, want)
	}

	again := roomOf(t, y)
	if again.DRR != est.DRR || again.Gap != est.Gap || again.ChannelDelay != est.ChannelDelay || again.EnergyRatio != est.EnergyRatio {
		t.Errorf("a second call gave %+v, the first %+v", again.DRR, est.DRR)
	}

	swapped := roomOf(t, [][]float64{y[1], y[0]})
	if !near(swapped.DRR, est.DRR, 0.05) {
		t.Errorf("DRR %+v with exchanged channels, %+v without", swapped.DRR, est.DRR)
	}

	if !(math.Abs(swapped.ChannelDelay.Value+est.ChannelDelay.Value) <= 0.5/testRate) {
		t.Errorf("delay %.4g s with exchanged channels, %.4g s without", swapped.ChannelDelay.Value, est.ChannelDelay.Value)
	}

	for _, gain := range []float64{1e-3, 1e3} {
		louder := [][]float64{slices.Clone(y[0]), slices.Clone(y[1])}
		for c := range louder {
			for i := range louder[c] {
				louder[c][i] *= gain
			}
		}

		if got := roomOf(t, louder); !near(got.DRR, est.DRR, 0.2) || !near(got.Gap, est.Gap, 1e-9) {
			t.Errorf("gain %g: DRR %+v, want %+v", gain, got.DRR, est.DRR)
		} else {
			t.Logf("gain %g: DRR %.4f dB, %.4f dB without it", gain, got.DRR.Value, est.DRR.Value)
		}
	}
}

// TestRoomLevelOneChannel checks that the level of a recording of one channel
// matters little. Without the scaling in prepare the onsets, and with them the
// DRR of this case, move by 2.6 dB. The 0.4 dB that remain are not zero, so the
// bound lies between the two.
func TestRoomLevelOneChannel(t *testing.T) {
	t.Parallel()

	y := played(t, gates(8, 5), tailOf(t, 0.8, -3, 1, 77))
	est := roomOf(t, y)

	if est.Status != StatusOK {
		t.Fatal(est.Status)
	}

	for _, gain := range []float64{1e-3, 1e3} {
		scaled := slices.Clone(y[0])
		for i := range scaled {
			scaled[i] *= gain
		}

		got := roomOf(t, [][]float64{scaled})
		t.Logf("gain %g: DRR %.2f dB, %.2f dB without it", gain, got.DRR.Value, est.DRR.Value)

		if !(math.Abs(got.DRR.Value-est.DRR.Value) <= 1) {
			t.Errorf("gain %g: DRR %.2f dB, want %.2f ± 1 dB", gain, got.DRR.Value, est.DRR.Value)
		}
	}
}

// TestRoomEqualChannels checks that a mono recording stored in two channels
// is read as the mono recording: its channels are fully coherent, which must
// not count as the absence of reverberation.
func TestRoomEqualChannels(t *testing.T) {
	t.Parallel()

	y := played(t, gates(8, 8), tailOf(t, 0.7, -3, 1, 43))
	panned := slices.Clone(y[0])

	for i := range panned {
		panned[i] *= 0.6
	}

	mono := roomOf(t, y)
	pair := roomOf(t, [][]float64{y[0], panned})
	t.Logf("DRR −3 dB: one channel %.2f dB, the same in two channels %.2f dB", mono.DRR.Value, pair.DRR.Value)

	if mono.Status != StatusOK || pair.Status != StatusOK {
		t.Fatal(mono.Status, pair.Status)
	}

	if !near(mono.DRR, pair.DRR, 0.01) {
		t.Errorf("DRR %+v for two equal channels, %+v for one", pair.DRR, mono.DRR)
	}

	if pair.ChannelDelay.Value != 0 {
		t.Errorf("delay %v s between equal channels", pair.ChannelDelay.Value)
	}
}

// TestRoomNoEstimate checks that recordings without a room give NaN with a
// status: silence, steady sounds, dry sources that stop, and dry sources that
// decay on their own, whose T60 both estimators read with a high confidence.
// The last holds for tones only: see TestRoomFadedNoise.
func TestRoomNoEstimate(t *testing.T) {
	t.Parallel()

	const seconds = 8

	n := seconds * testRate

	tone := make([]float64, n)
	for i := range tone {
		tone[i] = 0.3 * math.Sin(2*math.Pi*440*float64(i)/testRate)
	}

	steady := gaussian(n, 10)
	stops := gates(seconds, 9)

	for _, tc := range []struct {
		name    string
		x       []float64
		noise   bool
		allowed []Status
	}{
		{"silence", make([]float64, n), false, []Status{StatusNoEnergy}},
		{"steady noise", steady, false, []Status{StatusNoEnergy, StatusNoDecay}},
		{"steady tone", tone, true, []Status{StatusNoEnergy, StatusNoDecay}},
		{"dry noise bursts", stops, true, []Status{StatusNoDecay}},
		{"dry released notes", tones(seconds, 0.2, 0.4, 0), true, []Status{StatusSourceDecay}},
		{"dry plucked tones", tones(seconds, 0, 1, 0.3), true, []Status{StatusSourceDecay}},
	} {
		x := slices.Clone(tc.x)
		if tc.noise {
			addNoise(x, 45, 77)
		}

		second := slices.Clone(tc.x)
		if tc.noise {
			addNoise(second, 45, 78)
		}

		for _, y := range [][][]float64{{x}, {x, second}} {
			est := roomOf(t, y)
			t.Logf("%s, %d channel(s): %v", tc.name, len(y), est.Status)

			if !slices.Contains(tc.allowed, est.Status) {
				t.Errorf("%s, %d channel(s): %v (DRR %.1f dB), want one of %v", tc.name, len(y), est.Status, est.DRR.Value, tc.allowed)
			}
		}
	}
}

// TestRoomDecayingSourceInRoom is the other side of the check for a source
// that decays on its own: the same notes in a reverberant room have an
// estimate.
func TestRoomDecayingSourceInRoom(t *testing.T) {
	t.Parallel()

	for name, s := range map[string][]float64{"released notes": tones(8, 0.2, 0.4, 0), "plucked tones": tones(8, 0, 1, 0.3)} {
		est := roomOf(t, played(t, s, tailOf(t, 1.0, 0, 1, 44)))
		t.Logf("%s, DRR 0 dB over the whole band: %v, %.2f dB [%.2f, %.2f], energy ratio %.2f dB [%.2f, %.2f]", name, est.Status,
			est.DRR.Value, est.DRR.Low, est.DRR.High, est.EnergyRatio.Value, est.EnergyRatio.Low, est.EnergyRatio.High)

		if est.Status != StatusOK || !est.EnergyRatio.Contains(0) {
			t.Errorf("%s: %v, %+v, want 0 dB inside", name, est.Status, est.EnergyRatio)
		}
	}
}

// TestRoomFadedNoise pins a limit: a dry noise that fades out has the decay of
// a room, a noise under an exponential, so nothing in one channel tells the
// two apart, and it reads as a room. Two channels with the same source are
// read as one.
func TestRoomFadedNoise(t *testing.T) {
	t.Parallel()

	x := releasedNotes(8, 0.5, 0.2, 0.4, 3)
	addNoise(x, 45, 77)

	est := roomOf(t, [][]float64{x})
	t.Logf("dry noise with a release of 0.4 s: %v, T60 at 1 kHz %.3f s, DRR %.2f dB [%.2f, %.2f]",
		est.Status, est.T60[0].T60s()[4], est.DRR.Value, est.DRR.Low, est.DRR.High)

	if est.Status != StatusOK {
		t.Errorf("%v: the limit named in the package comment is gone; correct the comment", est.Status)
	}
}

// TestRoomGap checks the two forms of the gap: a strong first reflection of a
// broadband source is read from the recording, and without one the interval is
// that of the plausible rooms.
func TestRoomGap(t *testing.T) {
	t.Parallel()

	const reflection = 0.0062

	h := tailOf(t, 0.5, 6, 1, 45)
	s := gates(8, 11)
	without := roomOf(t, played(t, s, h))

	at := int(math.Round(reflection * testRate))
	h[0][at] += 0.35

	with := roomOf(t, played(t, s, h))
	t.Logf("no reflection: %.2f ms [%.2f, %.2f]; reflection at %.2f ms: %.2f ms [%.2f, %.2f]",
		1000*without.Gap.Value, 1000*without.Gap.Low, 1000*without.Gap.High, 1000*reflection,
		1000*with.Gap.Value, 1000*with.Gap.Low, 1000*with.Gap.High)

	if without.GapHeard || without.Gap != (Interval{Value: gapTypical, Low: gapLow, High: gapHigh}) {
		t.Errorf("without a reflection: %+v, heard %v, want the plausible range", without.Gap, without.GapHeard)
	}

	if !with.GapHeard || !(math.Abs(with.Gap.Value-reflection) <= 1e-4) || !with.Gap.Contains(reflection) || !(with.Gap.High < 0.007) {
		t.Errorf("with a reflection at %g s: %+v, heard %v", reflection, with.Gap, with.GapHeard)
	}
}

// TestRoomSampleRates checks that the estimate does not hang on 48 kHz: the
// same scene rendered at other rates by taking every third sample of a
// band-limited recording, and the relabelled one at 44.1 kHz.
func TestRoomSampleRates(t *testing.T) {
	t.Parallel()

	y := played(t, gates(8, 12), tailOf(t, 0.6, 0, 1, 46))[0]

	same, err := EstimateRoom([][]float64{y}, 44100, T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	checkRoom(t, same, 1)
	t.Logf("read at 44.1 kHz: %v, %.2f dB, T60 at 1 kHz %.3f s", same.Status, same.DRR.Value, same.T60[0].T60s()[4])

	if same.Status != StatusOK || !same.DRR.Contains(0) {
		t.Errorf("at 44.1 kHz: %v, %+v, want 0 dB inside", same.Status, same.DRR)
	}

	// Below 5.6 kHz of the signal, then a third of the rate.
	bands := octaves(testRate).ProcessBlock(y)
	low := make([]float64, len(y)/3)

	for i := range low {
		for _, b := range bands[:7] {
			low[i] += b[3*i]
		}
	}

	third, err := EstimateRoom([][]float64{low}, testRate/3, T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	checkRoom(t, third, 1)
	t.Logf("read at 16 kHz: %v, %.2f dB [%.2f, %.2f]", third.Status, third.DRR.Value, third.DRR.Low, third.DRR.High)

	if third.Status != StatusOK || !third.DRR.Contains(0) {
		t.Errorf("at 16 kHz: %v, %+v, want 0 dB inside", third.Status, third.DRR)
	}
}

// TestRoomErrors checks the errors for bad input.
func TestRoomErrors(t *testing.T) {
	t.Parallel()

	x := gates(1, 1)
	bad := slices.Clone(x)
	bad[100] = math.NaN()

	for _, tc := range []struct {
		name string
		y    [][]float64
		rate int
		opts T60Options
		want error
	}{
		{"no channel", nil, testRate, T60Options{}, ErrChannels},
		{"three channels", [][]float64{x, x, x}, testRate, T60Options{}, ErrChannels},
		{"unequal channels", [][]float64{x, x[:len(x)-1]}, testRate, T60Options{}, ErrChannels},
		{"empty", [][]float64{{}}, testRate, T60Options{}, ErrEmpty},
		{"two empty channels", [][]float64{{}, {}}, testRate, T60Options{}, ErrEmpty},
		{"NaN", [][]float64{bad}, testRate, T60Options{}, ErrNonFinite},
		{"NaN in channel 1", [][]float64{x, bad}, testRate, T60Options{}, ErrNonFinite},
		{"sample rate", [][]float64{x}, 0, T60Options{}, ErrSampleRate},
		{"low sample rate", [][]float64{x}, 100, T60Options{}, ErrNoBands},
		{"short", [][]float64{x[:1000]}, testRate, T60Options{}, ErrTooShort},
		{"option", [][]float64{x}, testRate, T60Options{MinDecays: -1}, ErrOption},
	} {
		est, err := EstimateRoom(tc.y, tc.rate, tc.opts)
		if !errors.Is(err, tc.want) || est != nil {
			t.Errorf("%s: %v, %v, want no result and %v", tc.name, est, err, tc.want)
		}
	}
}

// TestRoomShort checks that a recording of a few frames gives no panic and
// ordered intervals or none, at every sample rate that has a band.
func TestRoomShort(t *testing.T) {
	t.Parallel()

	x := gates(2.1, 13)

	for _, rate := range []int{200, 1000, 8000, 16000, 44100, testRate, 96000} {
		for _, n := range []int{8192, 10000, 20000, 96000} {
			for _, y := range [][][]float64{{x[:n]}, {x[:n], x[1 : n+1]}} {
				est, err := EstimateRoom(y, rate, T60Options{})
				if errors.Is(err, ErrTooShort) {
					continue
				}

				if err != nil {
					t.Fatalf("%d Hz, %d samples: %v", rate, n, err)
				}

				checkRoom(t, est, len(y))
			}
		}
	}
}

// BenchmarkRoom measures EstimateRoom on 10 s at 48 kHz.
func BenchmarkRoom(b *testing.B) {
	x, z := bursts(10, 0.5, []float64{0.6}, 3), bursts(10, 0.5, []float64{0.6}, 4)
	addNoise(x, 40, 4)
	addNoise(z, 40, 5)

	for name, y := range map[string][][]float64{"mono": {x}, "stereo": {x, z}} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := EstimateRoom(y, testRate, T60Options{})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestRoomChannelCases checks pairs that are not two plain microphones: one
// channel inverted, one silent, one far quieter, copies with a delay, and a
// mean that is not zero.
func TestRoomChannelCases(t *testing.T) {
	t.Parallel()

	s := gates(8, 14)
	pair := played(t, s, tailOf(t, 0.6, 3, 2, 47))
	want := roomOf(t, pair)
	mono := roomOf(t, pair[:1])

	changed := func(x []float64, f func(v float64) float64) []float64 {
		out := make([]float64, len(x))
		for i, v := range x {
			out[i] = f(v)
		}

		return out
	}
	inverted := func(v float64) float64 { return -v }
	constant := make([]float64, len(s))
	for i := range constant {
		constant[i] = 0.1 // its mean is rounded
	}

	late := append(make([]float64, 60), pair[0][:len(s)-60]...)
	silent := make([]float64, len(s))

	for _, tc := range []struct {
		name string
		y    [][]float64
		want *RoomEstimate
		tol  float64
	}{
		{"channel 1 inverted", [][]float64{pair[0], changed(pair[1], inverted)}, want, 0.01},
		{"channel 1 at −40 dB", [][]float64{pair[0], changed(pair[1], func(v float64) float64 { return 0.01 * v })}, want, 0.05},
		{"offset of 0.3", [][]float64{changed(pair[0], func(v float64) float64 { return v + 0.3 }), pair[1]}, want, 0.3},
		{"channel 1 silent", [][]float64{pair[0], silent}, mono, 1e-9},
		{"channel 0 silent", [][]float64{silent, pair[0]}, mono, 1e-9},
		{"channel 1 constant", [][]float64{pair[0], constant}, mono, 1e-9},
		{"channel 0 constant", [][]float64{constant, pair[0]}, mono, 1e-9},
		{"channel 1 noise only", [][]float64{pair[0], changed(gaussian(len(s), 60), func(v float64) float64 { return 1e-3 * v })}, mono, 1e-9},
		{"inverted copy", [][]float64{pair[0], changed(pair[0], inverted)}, mono, 0.01},
		{"copy 1.25 ms late", [][]float64{pair[0], late}, mono, 0.1},
	} {
		est, err := EstimateRoom(tc.y, testRate, T60Options{})
		if err != nil {
			t.Fatal(err)
		}

		t.Logf("%-22s %v, DRR %.2f dB [%.2f, %.2f], delay %.3f ms, want DRR %.2f dB", tc.name, est.Status,
			est.DRR.Value, est.DRR.Low, est.DRR.High, 1000*est.ChannelDelay.Value, tc.want.DRR.Value)

		if est.Status != StatusOK || !near(est.DRR, tc.want.DRR, tc.tol) {
			t.Errorf("%s: %v, DRR %+v, want %+v", tc.name, est.Status, est.DRR, tc.want.DRR)
		}

		// One channel is left: the plain one alone, or the one with a sound.
		alone := tc.tol == 1e-9
		if alone != math.IsNaN(est.ChannelDelay.Value) {
			t.Errorf("%s: delay %v s", tc.name, est.ChannelDelay.Value)
		}
	}

	if !(math.Abs(want.DRR.Value-3) <= 1) {
		t.Errorf("the plain pair reads %.2f dB, want 3 dB", want.DRR.Value)
	}
}

// TestRoomCommonNoise checks a band-limited source in a delayed pair whose
// channels share their noise: the bands that hold the noise only must not
// tell the delay.
func TestRoomCommonNoise(t *testing.T) {
	t.Parallel()

	const lag = 48

	s := gates(8, 26)

	bands := octaves(testRate).ProcessBlock(s)
	for i := range s {
		s[i] = bands[2][i] + bands[3][i] + bands[4][i]
	}

	h := tailOf(t, 0.6, 3, 2, 50)
	h[1] = append(make([]float64, lag), h[1][:len(h[1])-lag]...)

	y := [][]float64{convolve(t, s, h[0])[:len(s)], convolve(t, s, h[1])[:len(s)]}
	addNoise(y[0], 30, 61)
	addNoise(y[1], 30, 61)

	est := roomOf(t, y)
	t.Logf("common noise: %v, energy ratio %.2f dB [%.2f, %.2f], delay %.3f ms", est.Status,
		est.EnergyRatio.Value, est.EnergyRatio.Low, est.EnergyRatio.High, 1000*est.ChannelDelay.Value)

	if !(math.Abs(est.ChannelDelay.Value-float64(lag)/testRate) <= 1.0/testRate) {
		t.Errorf("delay %v s, want %v s", est.ChannelDelay.Value, float64(lag)/testRate)
	}

	if !est.EnergyRatio.Contains(3) {
		t.Errorf("energy ratio %+v, want 3 dB inside", est.EnergyRatio)
	}
}

// TestRoomNearlyDry checks a reverberation 26 dB below the direct sound: it
// reads high and with a wide interval (measured 16 dB and ±10 dB: the prior
// holds the estimate where the recording says little), for one channel and
// for two, whose coherence of 0.9975 counts as that of copies. A ratio above
// 20 dB is not reported.
func TestRoomNearlyDry(t *testing.T) {
	t.Parallel()

	y := played(t, gates(8, 15), tailOf(t, 0.8, 26, 2, 48))
	for c := range y {
		est := roomOf(t, y[:c+1])
		t.Logf("DRR 26 dB, %d channel(s): %v, %+v", c+1, est.Status, est.DRR)

		if est.Status == StatusOK && !(est.DRR.Value >= 12 && est.DRR.High >= 20) {
			t.Errorf("%d channel(s): DRR %+v, want 12 dB or more", c+1, est.DRR)
		}
	}

	e := newBandEvidence(bandEdges(testRate), []float64{1, 1, 1, 1, 1, 1, 1, 1})
	r := make([]float64, len(e.cost))

	for _, tc := range []struct {
		ratio  float64
		status Status
	}{{19, StatusOK}, {21, StatusNoDecay}} {
		for b := range r {
			r[b] = math.Pow(10, -tc.ratio/10)
		}

		est := &RoomEstimate{SampleRate: testRate, Status: StatusOK, DRR: noInterval()}

		err := est.reading(y[:1], e, r, 1)
		if err != nil {
			t.Fatal(err)
		}

		if est.Status != tc.status || math.IsNaN(est.DRR.Value) == (tc.status == StatusOK) {
			t.Errorf("ratio %g dB: %v, DRR %+v, want %v", tc.ratio, est.Status, est.DRR, tc.status)
		}
	}
}

// TestRoomPitchIsNoReflection checks that the period of a pitched source is not
// read as a reflection.
func TestRoomPitchIsNoReflection(t *testing.T) {
	t.Parallel()

	for _, pitch := range []float64{100, 300, 400} {
		s := gates(8, 16)
		gate := slices.Clone(s)
		period := int(testRate / pitch)

		for i := range s {
			s[i] *= 0.05
			if i%period == 0 && gate[i] != 0 {
				s[i] += 0.5
			}
		}

		est := roomOf(t, played(t, s, tailOf(t, 0.5, 6, 1, 49)))
		t.Logf("pulses at %g Hz: %v, band share %.2f, gap %+v, heard %v", pitch, est.Status, est.Band.Share, est.Gap, est.GapHeard)

		if est.Status == StatusOK && !est.Gap.Contains(synth.DefaultGap) {
			t.Errorf("pulses at %g Hz: the gap %+v does not hold %g s", pitch, est.Gap, synth.DefaultGap)
		}
	}
}

// TestRoomFrameDrift checks sample rates at which a frame of 10 ms is not a
// whole number of samples: the frames and the onsets must not drift apart
// over a long recording, nor the last onset fall behind its end.
func TestRoomFrameDrift(t *testing.T) {
	t.Parallel()

	const rate, seconds, period = 22050, 180.3, 0.5

	x := make([]float64, int(seconds*rate))
	carrier := gaussian(len(x), 17)

	for i := range x {
		since := math.Mod(float64(i)/rate, period)
		x[i] = 0.3 * carrier[i] * math.Exp(-3*math.Ln10*since/0.5)
	}

	onsets, err := onsetFrames(x, rate)
	if err != nil {
		t.Fatal(err)
	}

	edges := bandEdges(rate)

	energies, err := frameEnergies(x, rate, edges)
	if err != nil {
		t.Fatal(err)
	}

	p := energies[5]
	half := len(onsets) / 2
	early, late := 0, 0

	for i, at := range onsets {
		start, ok := eventfit.Start(p, at)
		if ok && p[start] > 10*p[start-1] {
			if i < half {
				early++
			} else {
				late++
			}
		}
	}

	t.Logf("%d onsets in %d frames; events found at their start: %d in the first half, %d in the second", len(onsets), len(p), early, late)

	if late < early*9/10 {
		t.Errorf("the second half finds %d events, the first %d", late, early)
	}

	floors, err := noiseFloor(energies, frameTime(rate))
	if err != nil {
		t.Fatal(err)
	}

	curves := eventCurves(p, floors[5], onsets, 0.5, edges[6]-edges[5], frameTime(rate))
	if len(curves) < half {
		t.Errorf("%d events of %d onsets", len(curves), len(onsets))
	}
}

// TestSourceBandCorrection checks that the band of the source is found under a
// reverberation that is far stronger at low frequencies, and that it is
// lost without the correction.
func TestSourceBandCorrection(t *testing.T) {
	t.Parallel()

	// A white source; the reverberation adds 36 dB in the lowest four
	// octaves.
	x := gaussian(4*testRate, 18)
	bands := octaves(testRate).ProcessBlock(x)
	y := slices.Clone(x)

	for i := range y {
		for _, b := range bands[:4] {
			y[i] += 63 * b[i]
		}
	}

	edges := bandEdges(testRate)
	r := make([]float64, len(edges)-1)

	for b := range 4 {
		r[b] = 64*64 - 1
	}

	corrected, err := sourceBand([][]float64{y}, testRate, edges, r)
	if err != nil {
		t.Fatal(err)
	}

	plain, err := metrics.ExcitedBand(y, testRate, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("share of the band of a white source: %.2f corrected, %.2f as recorded", corrected.Share, plain.Share)

	if !(corrected.Share > 0.95) || !(plain.Share < 0.3) {
		t.Errorf("share %.2f corrected and %.2f as recorded, want more than 0.95 and less than 0.3", corrected.Share, plain.Share)
	}
}

// TestEvidenceOffsets checks that the ratio of a band without evidence follows
// the common level by its T60: ten times the decay time at the same level at
// its start holds ten times the energy.
func TestEvidenceOffsets(t *testing.T) {
	t.Parallel()

	e := newBandEvidence([]float64{100, 200, 400, 800}, []float64{0.3, 3, 0.3})

	// The first and the last band say 0 dB, the one between says nothing.
	for _, b := range []int{0, 2} {
		for g := range e.cost[b] {
			e.cost[b][g] = ratioAt(g) * ratioAt(g)
		}
	}

	r, spread := e.ratios()
	t.Logf("reverberant over direct energy: %.2f dB at 0.3 s, %.2f dB at 3 s; spread %.2f dB", dB(r[0]), dB(r[1]), spread)

	if d := dB(r[1] / r[0]); !(math.Abs(d-10) <= 1) {
		t.Errorf("the band of 3 s lies %.2f dB above that of 0.3 s, want 10 dB", d)
	}
}

// TestEventCurves checks the event model alone, in one band without noise:
// events of three shapes with a known ratio have their least cost there, and
// a pair of channels counts its events once.
func TestEventCurves(t *testing.T) {
	t.Parallel()

	const dt, t60 = 0.01, 0.6

	kernel := eventfit.NewKernel(ln10e6/t60, dt)

	for _, ratio := range []float64{-8, 0, 8} {
		p := make([]float64, 300)
		s := make([]float64, 300)
		s[20] = 5

		for i := 90; i < 105; i++ {
			s[i] = 1
		}

		for i := 180; i < 200; i++ {
			s[i] = math.Exp(-0.08 * float64(i-180))
		}

		kernel.Apply(p, s)

		for i := range p {
			p[i] = 1e-9 + s[i] + p[i]*math.Pow(10, -ratio/10)
		}

		curves := eventCurves(p, 1e-9, []int{20, 90, 180}, t60, 700, dt)
		if len(curves) != 3 {
			t.Fatalf("%d curves for 3 events", len(curves))
		}

		sum := eventfit.Sum([][]curve{curves})
		best := 0

		for g := range sum {
			if sum[g] < sum[best] {
				best = g
			}
		}

		t.Logf("ratio %+g dB: least cost at %+g dB", ratio, ratioAt(best))

		if !(math.Abs(ratioAt(best)-ratio) <= ratioStep) {
			t.Errorf("ratio %g dB: least cost at %g dB", ratio, ratioAt(best))
		}

		one, two := newBandEvidence([]float64{1, 2}, []float64{t60}), newBandEvidence([]float64{1, 2}, []float64{t60})
		one.addEvents([][][]curve{{curves}}, 1)
		two.addEvents([][][]curve{{curves}}, 2)
		two.addEvents([][][]curve{{curves}}, 2)

		for g := range one.cost[0] {
			if math.Abs(one.cost[0][g]-two.cost[0][g]) > 1e-9 {
				t.Fatalf("grid value %d: cost %g for one channel, %g for a pair of the same", g, one.cost[0][g], two.cost[0][g])
			}
		}
	}
}

// TestCoherence checks the coherence of a pair of known composition, that
// stationary noise is taken off, and that a band with noise only is not heard.
func TestCoherence(t *testing.T) {
	t.Parallel()

	const n = 6 * testRate

	gate := gates(6, 19)
	direct, a, b := gaussian(n, 20), gaussian(n, 21), gaussian(n, 22)
	edges := bandEdges(testRate)

	mix := func(reverberant, noise float64) [][]float64 {
		y := [][]float64{make([]float64, n), make([]float64, n)}
		na, nb := gaussian(n, 23), gaussian(n, 24)

		for i := range direct {
			if gate[i] != 0 {
				y[0][i] = direct[i] + reverberant*a[i]
				y[1][i] = direct[i] + reverberant*b[i]
			}

			y[0][i] += noise * na[i]
			y[1][i] += noise * nb[i]
		}

		return y
	}

	for _, tc := range []struct {
		reverberant, noise, want, tol float64
	}{
		{1, 0, 0.5, 0.03},
		{0.5, 0, 0.8, 0.03},
		{0, 0, 1, 1e-9},
		{0, 0.2, 1, 0.05}, // without the subtraction 0.92 or less
	} {
		y := mix(tc.reverberant, tc.noise)

		c, err := measureCoherence(y[0], y[1], testRate, edges)
		if err != nil {
			t.Fatal(err)
		}

		t.Logf("reverberation %g, noise %g: coherence %.3f, want %.3f", tc.reverberant, tc.noise, c.median(), tc.want)

		if !(math.Abs(c.median()-tc.want) <= tc.tol) {
			t.Errorf("reverberation %g, noise %g: coherence %.3f, want %.3f", tc.reverberant, tc.noise, c.median(), tc.want)
		}
	}

	// The same source in both channels below 700 Hz, independent noise 60 dB
	// down everywhere.
	y := mix(0, 0)
	for c := range y {
		bands := octaves(testRate).ProcessBlock(y[c])
		noise := gaussian(n, uint64(25+c))

		for i := range y[c] {
			y[c][i] = bands[1][i] + bands[2][i] + 1e-4*noise[i]
		}
	}

	c, err := measureCoherence(y[0], y[1], testRate, edges)
	if err != nil {
		t.Fatal(err)
	}

	if !c.heard(1) || !c.heard(2) || c.heard(7) {
		t.Errorf("heard: %v at 125 Hz, %v at 250 Hz, %v at 8 kHz, want true, true, false", c.heard(1), c.heard(2), c.heard(7))
	}
}
