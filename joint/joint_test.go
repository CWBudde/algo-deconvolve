package joint

import (
	"errors"
	"math"
	"math/rand"
	"slices"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-deconvolve/synth"
	"github.com/cwbudde/algo-dsp/dsp/conv"
)

const testRate = 24000

// bursts returns bursts of white noise of 30 to 200 ms with pauses of 0.3 to 0.7 s.
func bursts(seconds float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))

	for at := testRate / 10; at < len(x); {
		n := int((0.03 + 0.17*rng.Float64()) * testRate)
		level := 0.1 + 0.3*rng.Float64()

		for i := at; i < min(len(x), at+n); i++ {
			x[i] = level * rng.NormFloat64()
		}

		at += n + int((0.3+0.4*rng.Float64())*testRate)
	}

	return x
}

// tail returns a noise that decays with t60 seconds from the sample after the direct path on, with the
// energy over that of the direct path that energy gives each frequency. The direct path is 1.
func tail(t60 float64, energy func(f float64) float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	n := int(1.2 * t60 * testRate)
	white := make([]float64, n)
	sum := 0.0

	for i := range white {
		e := math.Exp(-3 * math.Ln10 * float64(i) / testRate / t60)
		white[i] = rng.NormFloat64() * e
		sum += e * e
	}

	// The gains per frequency as a short filter without delay, by the sum of its cosines.
	const taps = 256

	filter := make([]float64, 2*taps+1)
	for k := range taps {
		f := (float64(k) + 0.5) * testRate / 2 / taps
		for i := range filter {
			d := float64(i - taps)
			w := 0.5 + 0.5*math.Cos(math.Pi*d/(taps+1))
			filter[i] += w * math.Sqrt(energy(f)) * math.Cos(2*math.Pi*f*d/testRate) / taps
		}
	}

	shaped, err := conv.Convolve(white, filter)
	if err != nil {
		panic(err)
	}

	h := make([]float64, n+1)
	h[0] = 1

	for i := 1; i <= n; i++ {
		h[i] = shaped[i+taps-1] / math.Sqrt(sum)
	}

	return h
}

// record returns s in the room h with a noise 50 dB below it.
func record(t *testing.T, s, h []float64) []float64 {
	t.Helper()

	y, err := conv.Convolve(s, h)
	if err != nil {
		t.Fatal(err)
	}

	y = y[:len(s)]
	rng := rand.New(rand.NewSource(99)) //nolint:gosec // reproducible test signals
	level := math.Sqrt(energyOf(y)/float64(len(y))) * math.Pow(10, -50.0/20)

	for i := range y {
		y[i] += level * rng.NormFloat64()
	}

	return y
}

func energyOf(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}

	return sum
}

// example returns a recording of one channel and its room estimate: bursts in a tail of 0.6 s with as
// much energy as the direct sound.
func example(t *testing.T) ([][]float64, *params.RoomEstimate) {
	t.Helper()

	y := [][]float64{record(t, bursts(5, 1), tail(0.6, func(float64) float64 { return 1 }, 2))}

	room, err := params.EstimateRoom(y, testRate, params.T60Options{})
	if err != nil {
		t.Fatal(err)
	}

	if room.Status != params.StatusOK {
		t.Fatalf("no room estimate: %v", room.Status)
	}

	return y, room
}

// TestFindEnergies checks that the energies per band of a room are read from a recording that is made
// from the model: a reverberation that is 5 dB stronger than expected below 700 Hz and 3 dB weaker above.
// Told the decay and the wrong energy, the bands move towards the truth, in the high ones by nearly all
// of it and in the low ones, which hold fewer independent values, by half.
func TestFindEnergies(t *testing.T) {
	t.Parallel()

	truth := func(f float64) float64 {
		switch {
		case f < 700:
			return math.Pow(10, 0.5)
		default:
			return math.Pow(10, -0.3)
		}
	}
	y := record(t, bursts(12, 3), tail(0.6, truth, 4))
	room := dereverb.Room{SampleRate: testRate, T60: []float64{0.6}, DRR: 0}
	centres := thirdOctaves(testRate)
	expected := expectedEnergies(room, 0, centres)

	found, err := findEnergies(y, room, centres, expected)
	if err != nil {
		t.Fatal(err)
	}

	var before, after []float64

	for b, f := range centres {
		if math.Abs(expected[b]-1) > 1e-9 {
			t.Fatalf("%.0f Hz: expected %g with a flat T60 and a ratio of 0 dB, want 1", f, expected[b])
		}

		// The lowest bands hold few independent values, and the step is not sharp.
		if f < 150 || f > 560 && f < 900 || f > 8000 {
			continue
		}

		want := 10 * math.Log10(truth(f))
		got := 10 * math.Log10(found[b])
		t.Logf("%6.0f Hz: %+.1f dB, true %+.1f dB", f, got, want)
		before, after = append(before, math.Abs(want)), append(after, math.Abs(got-want))
	}

	if b, a := median(before), median(after); !(a < b/2) {
		t.Errorf("the median error is %.2f dB, %.2f dB before", a, b)
	}
}

// TestFindEnergiesTop checks that the end of a response is found: a reverberation that stops at 9 kHz, under a
// source that does not.
func TestFindEnergiesTop(t *testing.T) {
	t.Parallel()

	truth := func(f float64) float64 {
		if f > 8900 {
			return 1e-6
		}

		return 1
	}
	y := record(t, bursts(12, 3), tail(0.6, truth, 4))
	room := dereverb.Room{SampleRate: testRate, T60: []float64{0.6}, DRR: 0}
	centres := thirdOctaves(testRate)

	found, err := findEnergies(y, room, centres, expectedEnergies(room, 0, centres))
	if err != nil {
		t.Fatal(err)
	}

	top := len(centres) - 1
	above, below := 10*math.Log10(found[top]), 10*math.Log10(found[top-2])
	t.Logf("%.0f Hz: %.1f dB, %.0f Hz: %.1f dB", centres[top], above, centres[top-2], below)

	// Measured: -12.4 and -1.3 dB; with the octaves alone -2.2 and -1.7 dB.
	if above > -8 || below < -3 {
		t.Errorf("%.0f Hz: %.1f dB, %.0f Hz: %.1f dB", centres[top], above, centres[top-2], below)
	}
}

func median(v []float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)

	return (s[(len(s)-1)/2] + s[len(s)/2]) / 2
}

// TestRoomFilter checks the values of the filter against their definition, and that adjoint is the
// adjoint of forward.
func TestRoomFilter(t *testing.T) {
	t.Parallel()

	const nfft, hop, frames = 64, 16, 40

	room := dereverb.Room{SampleRate: 8000, T60: []float64{0.05}, DRR: 0}
	f := newRoomFilter(room, []float64{2}, make([]int, nfft/2+1), nfft, hop)
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // reproducible test signals
	x, v, g, q := matrix(frames, nfft/2+1), matrix(frames, nfft/2+1), matrix(frames, nfft/2+1), matrix(frames, nfft/2+1)

	// The energy behind the direct path is that asked for.
	if sum := f.now[3] + f.next[3]/(1-f.decay[3]); math.Abs(sum-3) > 1e-12 {
		t.Errorf("the filter holds %g, want 1 + 2", sum)
	}

	x[5][3] = 1
	f.forward(v, x, make([]float64, nfft/2+1))

	for l, want := range []float64{0, f.now[3], f.next[3], f.next[3] * f.decay[3]} {
		if got := v[4+l][3]; math.Abs(got-want) > 1e-15 {
			t.Errorf("lag %d: %g, want %g", l-1, got, want)
		}
	}

	for l := range frames {
		for k := range x[l] {
			x[l][k], q[l][k] = rng.Float64(), rng.Float64()
		}
	}

	f.forward(v, x, make([]float64, nfft/2+1))
	f.adjoint(g, q)

	a, b := 0.0, 0.0

	for l := range frames {
		for k := range x[l] {
			a += v[l][k] * q[l][k]
			b += x[l][k] * g[l][k]
		}
	}

	if math.Abs(a-b) > 1e-12*a {
		t.Errorf("⟨Hx, q⟩ = %g and ⟨x, Hᵀq⟩ = %g", a, b)
	}
}

// modelled returns the power of a source of two spectra that play in turn, and of that source in a room.
func modelled(room *roomFilter, frames, bins int) (source, recording [][]float64) {
	source, recording = matrix(frames, bins), matrix(frames, bins)

	for l := range frames {
		if l%20 >= 5 {
			continue
		}

		for k := range bins {
			if k%8 == (l/20%2)*4 {
				source[l][k] = 1 + 0.1*float64(k%3)
			}
		}
	}

	room.forward(recording, source, make([]float64, bins))

	return source, recording
}

// TestFitRecoversSource checks the fit on a recording that is made from the model: each form finds the
// share of the direct sound, and the cost falls.
func TestFitRecoversSource(t *testing.T) {
	t.Parallel()

	const nfft, hop, frames = 256, 64, 160

	room := newRoomFilter(dereverb.Room{SampleRate: 8000, T60: []float64{0.3}, DRR: 0}, []float64{2}, make([]int, nfft/2+1), nfft, hop)
	source, power := modelled(room, frames, nfft/2+1)
	silent := make([]float64, nfft/2+1)

	for name, opts := range map[string]Options{
		"integrated": {Components: 2}, "weighted": {Components: 2, Weight: 0.3}, "free": {Components: FreeSource},
	} {
		opts.Iterations = 60

		opts, err := opts.resolve()
		if err != nil {
			t.Fatal(err)
		}

		x, v, err := fitBlock(power, room, silent, opts)
		if err != nil {
			t.Fatal(err)
		}

		worst, energy, residue := 0.0, 0.0, 0.0

		for l, row := range source {
			for k, want := range row {
				if want > 0 {
					worst = math.Max(worst, math.Abs(x[l][k]/v[l][k]-want/power[l][k]))
				} else {
					residue += x[l][k]
				}

				energy += want
			}
		}

		t.Logf("%s: the share of the direct sound is off by at most %.3f; %.2f %% of the energy lies in the pauses", name, worst, 100*residue/energy)

		if worst > 0.1 || residue > 0.05*energy {
			t.Errorf("%s: share off by %.3f, %.2f %% of the energy in the pauses", name, worst, 100*residue/energy)
		}

		start, end := newFit(power, room, silent), newFit(power, room, silent)
		end.x = x

		if a, b := start.cost(), end.cost(); !(b < a/20) {
			t.Errorf("%s: the cost went from %g to %g", name, a, b)
		}
	}
}

// TestFitCarriesReverberation checks that a block knows what the one before left: a block that starts in
// the decay of an earlier sound holds no direct sound.
func TestFitCarriesReverberation(t *testing.T) {
	t.Parallel()

	const nfft, hop, frames, from = 256, 64, 60, 8

	room := newRoomFilter(dereverb.Room{SampleRate: 8000, T60: []float64{0.3}, DRR: 0}, []float64{2}, make([]int, nfft/2+1), nfft, hop)
	source, power := modelled(room, frames, nfft/2+1)
	carried := make([]float64, nfft/2+1)

	for l := range from {
		room.advance(carried, source[l])
	}

	for _, tc := range []struct {
		name    string
		carried []float64
		low     bool
	}{{"with what was before", carried, true}, {"without", make([]float64, nfft/2+1), false}} {
		x, v, err := fitBlock(power[from:], room, tc.carried, Options{Components: FreeSource, Iterations: 30})
		if err != nil {
			t.Fatal(err)
		}

		if share := x[0][0] / v[0][0]; (share < 0.05) != tc.low {
			t.Errorf("%s: %.3f of the first frame is direct sound", tc.name, share)
		}
	}
}

// blockSetup returns the recording of example four times in a row, 20 s in two blocks, with what directShares
// needs, and the frame at which the second block starts.
func blockSetup(t *testing.T) (x []float64, shares func(x []float64) [][]float32, second int) {
	t.Helper()

	y, room := example(t)
	parameters, _ := dereverb.FromEstimate(room)
	centres := thirdOctaves(testRate)

	opts, err := Options{}.resolve()
	if err != nil {
		t.Fatal(err)
	}

	stage := testStage(t)
	filter := newRoomFilter(parameters, expectedEnergies(parameters, 0, centres), bandOfBins(stage.NFFT, testRate, len(centres)), stage.NFFT, stage.Hop)

	shares = func(x []float64) [][]float32 {
		out, err := directShares(x, stage, filter, testRate, opts)
		if err != nil {
			t.Fatal(err)
		}

		return out
	}
	x = slices.Concat(y[0], y[0], y[0], y[0])

	transform, err := stage.Transform()
	if err != nil {
		t.Fatal(err)
	}

	return x, shares, transform.FrameCount(len(x)) / 2
}

// TestBlocksReadAhead checks how far a block looks: the first one depends on the 2 s after it and on nothing
// behind them.
func TestBlocksReadAhead(t *testing.T) {
	t.Parallel()

	x, shares, second := blockSetup(t)
	all := shares(x)

	for _, tc := range []struct {
		name string
		from float64
		same bool
	}{{"what follows 13 s", 13, true}, {"what follows 10.3 s", 10.3, false}} {
		changed := slices.Clone(x)
		clear(changed[int(tc.from*testRate):])

		if got := slices.EqualFunc(all[:second-1], shares(changed)[:second-1], slices.Equal[[]float32]); got != tc.same {
			t.Errorf("without %s the first block is the same: %v, want %v", tc.name, got, tc.same)
		}
	}
}

// TestBlocksCarryReverberation checks that a block takes the reverberation of a sound before it for what it
// is: after a burst that ends right before the second block, that block starts with little direct sound.
func TestBlocksCarryReverberation(t *testing.T) {
	t.Parallel()

	x, shares, second := blockSetup(t)
	at := second * testStage(t).Hop
	quiet := slices.Clone(x)
	h := tail(0.6, func(float64) float64 { return 1 }, 2)
	burst := make([]float64, testRate/4)

	rng := rand.New(rand.NewSource(8)) //nolint:gosec // reproducible test signals
	for i := range burst {
		burst[i] = 0.3 * rng.NormFloat64()
	}

	wet, err := conv.Convolve(burst, h)
	if err != nil {
		t.Fatal(err)
	}

	// Half a second without a sound on either side, but for the burst.
	from := at - len(burst) - 2048
	clear(quiet[from-testRate/2 : at+testRate/2])
	copy(quiet[from:at+testRate/2], wet)

	sum, n := 0.0, 0

	for _, row := range shares(quiet)[second+1 : second+5] {
		for _, v := range row[20:200] {
			sum += float64(v)
			n++
		}
	}

	t.Logf("%.3f of the sound after the start of the block is taken for direct", sum/float64(n))

	// Measured: 0.007 with what the first block leaves, and 0.257 if it is dropped.
	if sum/float64(n) > 0.05 {
		t.Errorf("%.3f of the decay is taken for direct sound", sum/float64(n))
	}
}

// TestSplit checks the result on a recording in a room: the direct sound is nearer to the source
// than the recording, the response is normalised, and its decay is that of deconvolve.Split.
func TestSplit(t *testing.T) {
	t.Parallel()

	y, room := example(t)
	before := slices.Clone(y[0])

	res, err := SplitRoom(y, testRate, room, Options{})
	if err != nil {
		t.Fatal(err)
	}

	split, err := deconvolve.SplitRoom(y, testRate, room, deconvolve.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(y[0], before) {
		t.Error("the recording was changed")
	}

	dry := bursts(5, 1)
	recording, direct, other := siSDR(dry, y[0]), siSDR(dry, res.Direct), siSDR(dry, split.Direct)
	t.Logf("SI-SDR: recording %.2f dB, joint %.2f dB, Split %.2f dB", recording, direct, other)

	// Measured: -0.07, 1.73 and 1.01 dB.
	if !(direct > recording+1.3 && direct > other+0.4) {
		t.Errorf("SI-SDR: recording %.2f dB, joint %.2f dB, Split %.2f dB", recording, direct, other)
	}

	if !res.Confirmed || res.Room != room || len(res.Direct) != len(y[0]) {
		t.Errorf("confirmed %v, %d samples", res.Confirmed, len(res.Direct))
	}

	h, hs := res.IR[0], split.IR[0]
	if res.PreDelay[0] != 0 || h[0] != 1 || len(h) != len(hs) {
		t.Fatalf("direct path %g at %d, %d samples; Split has %d", h[0], res.PreDelay[0], len(h), len(hs))
	}

	for i, v := range h[1:] {
		if math.Abs(v) >= 1 {
			t.Fatalf("sample %d of the response is %g", i+1, v)
		}
	}

	// The energies differ from those of the estimate, and the decay times do not follow.
	moved := 0.0
	for _, b := range res.Bands {
		moved = math.Max(moved, math.Abs(10*math.Log10(b.Energy/b.Expected)))
	}

	ours, theirs := measure(t, h), measure(t, hs)
	for b := range ours.Bands {
		if a, s := ours.Bands[b].T60, theirs.Bands[b].T60; !(math.Abs(a/s-1) < 0.03) {
			t.Errorf("band %d: T60 of %.3f s, %.3f s before the correction", b, a, s)
		}
	}

	if moved < 0.5 || slices.Equal(h, hs) {
		t.Errorf("no band moved by more than %.2f dB", moved)
	}
}

// TestMatchLevel checks that Direct is lowered until its convolution with IR has the energy of the recording,
// and that it is never raised.
func TestMatchLevel(t *testing.T) {
	t.Parallel()

	h := tail(0.3, func(float64) float64 { return 1 }, 6)
	direct := bursts(2, 7)

	for _, tc := range []struct{ recording, want float64 }{{0.5, 0.5}, {4, 1}} {
		z, err := conv.Convolve(centred(direct), h)
		if err != nil {
			t.Fatal(err)
		}

		// A recording with so many times the amplitude of the re-synthesis.
		recording := make([]float64, len(z))
		for i, v := range z {
			recording[i] = tc.recording * v
		}

		res := &Result{Direct: slices.Clone(direct), IR: [][]float64{h}, PreDelay: []int{0}}

		err = res.matchLevel(recording)
		if err != nil {
			t.Fatal(err)
		}

		if gain := res.Direct[testRate/10+5] / direct[testRate/10+5]; math.Abs(gain-tc.want) > 1e-3 {
			t.Errorf("a recording at %g of the level: Direct is scaled by %g, want %g", tc.recording, gain, tc.want)
		}
	}
}

// TestComponentsMatter checks that the model of the source is used, and the form that is asked for.
func TestComponentsMatter(t *testing.T) {
	t.Parallel()

	const nfft, hop, frames = 256, 64, 80

	room := newRoomFilter(dereverb.Room{SampleRate: 8000, T60: []float64{0.3}, DRR: 0}, []float64{2}, make([]int, nfft/2+1), nfft, hop)
	_, power := modelled(room, frames, nfft/2+1)
	rng := rand.New(rand.NewSource(3)) //nolint:gosec // reproducible test signals

	// The scatter of a noise, which no model of two spectra follows.
	for _, row := range power {
		for k := range row {
			row[k] *= rng.ExpFloat64()
		}
	}

	rank := func(opts Options) float64 {
		opts, err := opts.resolve()
		if err != nil {
			t.Fatal(err)
		}

		x, _, err := fitBlock(power, room, make([]float64, nfft/2+1), opts)
		if err != nil {
			t.Fatal(err)
		}

		// How far x is from a product of two spectra.
		m, err := newModel(x, 2, 200, 1)
		if err != nil {
			t.Fatal(err)
		}

		y := matrix(frames, nfft/2+1)
		m.into(y, 0)

		off, all := 0.0, 0.0

		for l, row := range x {
			for k, v := range row {
				off += math.Abs(v - y[l][k])
				all += v
			}
		}

		return off / all
	}

	model, weighted, free := rank(Options{Components: 2}), rank(Options{Components: 2, Weight: 0.5}), rank(Options{Components: FreeSource})
	t.Logf("distance from two spectra: integrated %.3f, weighted %.3f, free %.3f", model, weighted, free)

	if !(model < 0.05 && weighted > 2*model && free > 1.1*weighted) {
		t.Errorf("distance from two spectra: integrated %.3f, weighted %.3f, free %.3f", model, weighted, free)
	}
}

func siSDR(s, x []float64) float64 {
	sx, ss, xx := 0.0, energyOf(s), energyOf(x)
	for i := range s {
		sx += s[i] * x[i]
	}

	p := sx * sx / ss

	return 10 * math.Log10(p/(xx-p))
}

func measure(t *testing.T, h []float64) *metrics.Measurement {
	t.Helper()

	m, err := metrics.Measure(h, 0, testRate, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	return m
}

// TestScaleBands checks that a band of the response follows the energies that were found, in both
// channels, and that the rest of it stays.
func TestScaleBands(t *testing.T) {
	t.Parallel()

	ir, err := synth.Synthesize(synth.Params{SampleRate: testRate, T60: []float64{0.5}, DRR: 3}, synth.Options{Channels: 2, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}

	centres := thirdOctaves(testRate)
	made, found := make([]float64, len(centres)), make([]float64, len(centres))

	for b, f := range centres {
		made[b], found[b] = 1, 1
		if f < 900 {
			found[b] = math.Pow(10, 0.6)
		}
	}

	res := &Result{SampleRate: testRate, PreDelay: []int{7, 0}}

	for c, h := range ir.Channels {
		x := slices.Concat(make([]float64, res.PreDelay[c]), h, make([]float64, 7-res.PreDelay[c]))
		if c == 1 {
			for i := range x {
				x[i] *= 0.5
			}
		}

		res.IR = append(res.IR, x)
	}

	before := [][]float64{slices.Clone(res.IR[0]), slices.Clone(res.IR[1])}

	err = res.scaleBands(found, made)
	if err != nil {
		t.Fatal(err)
	}

	for c, pre := range res.PreDelay {
		x, old := res.IR[c], before[c]
		if !slices.Equal(x[:pre+1], old[:pre+1]) {
			t.Errorf("channel %d: the samples up to the direct path changed", c)
		}

		low, high := bandRatio(x[pre+1:], old[pre+1:], 200, 700), bandRatio(x[pre+1:], old[pre+1:], 1500, 8000)
		t.Logf("channel %d: %+.2f dB below 700 Hz, %+.2f dB above 1.5 kHz", c, low, high)

		if math.Abs(low-6) > 0.5 || math.Abs(high) > 0.3 {
			t.Errorf("channel %d: %+.2f dB below 700 Hz and %+.2f dB above 1.5 kHz, want 6 and 0", c, low, high)
		}
	}

	// A correction that would put a sample above the direct path is taken back.
	for b := range found {
		found[b] = 100
	}

	err = res.scaleBands(found, made)
	if err != nil {
		t.Fatal(err)
	}

	for i, v := range res.IR[0][8:] {
		if math.Abs(v) >= 1 {
			t.Fatalf("sample %d is %g", i+8, v)
		}
	}
}

// bandRatio returns the energy of x over that of y in dB at some frequencies from lo to hi.
func bandRatio(x, y []float64, lo, hi float64) float64 {
	power := func(x []float64) float64 {
		sum := 0.0

		for i := range 400 {
			w := 2 * math.Pi * (lo + (hi-lo)*float64(i)/400) / testRate
			re, im := 0.0, 0.0

			for n, v := range x {
				re += v * math.Cos(w*float64(n))
				im += v * math.Sin(w*float64(n))
			}

			sum += re*re + im*im
		}

		return sum
	}

	return 10 * math.Log10(power(x)/power(y))
}

// TestUnconfirmed checks the guard of held sounds: without two bands in which the estimators of the T60
// agree, the energies stay those of the estimate at the upper end of its interval and no bin falls by more
// than 12 dB.
func TestUnconfirmed(t *testing.T) {
	t.Parallel()

	y, room := example(t)
	doubt := *room
	t60 := *room.T60[0]
	t60.Bands = slices.Clone(t60.Bands)
	doubt.T60 = []*params.FusedT60{&t60}

	for b := range t60.Bands {
		if b != 4 {
			t60.Bands[b].Confidence = 0
		}
	}

	if t60.Bands[4].Confidence == 0 {
		t.Fatal("the band of this test is not confirmed")
	}

	res, err := SplitRoom(y, testRate, &doubt, Options{})
	if err != nil {
		t.Fatal(err)
	}

	sum := 0.0

	for _, b := range res.Bands {
		if b.Energy != b.Expected {
			t.Errorf("%.0f Hz: %g found, %g expected", b.Centre, b.Energy, b.Expected)
		}

		sum += b.Energy / float64(len(res.Bands))
	}

	// The limit of 12 dB holds although more is allowed, and with a confirmation it would not.
	limited := Options{MaxAttenuationDB: unconfirmedAttenuationDB}

	same, err := SplitRoom(y, testRate, &doubt, limited)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(res.Direct, same.Direct) {
		t.Error("a bin falls by more than 12 dB")
	}

	if high := -10 * math.Log10(sum); res.Confirmed || math.Abs(high-room.EnergyRatio.High) > 1.5 {
		t.Errorf("confirmed %v, a ratio of %.1f dB, the upper end is %.1f dB", res.Confirmed, high, room.EnergyRatio.High)
	}

	sure, err := SplitRoom(y, testRate, room, Options{})
	if err != nil {
		t.Fatal(err)
	}

	same, err = SplitRoom(y, testRate, room, limited)
	if err != nil {
		t.Fatal(err)
	}

	if !sure.Confirmed || slices.Equal(sure.Direct, same.Direct) {
		t.Errorf("confirmed %v, and the limit of 12 dB holds", sure.Confirmed)
	}
}

// TestNoRoom checks what has no room estimate: the recording comes back, with a unit impulse.
func TestNoRoom(t *testing.T) {
	t.Parallel()

	dry := bursts(3, 5)

	for name, y := range map[string][][]float64{
		"dry":     {dry},
		"silence": {make([]float64, testRate)},
		"two":     {make([]float64, testRate), make([]float64, testRate)},
	} {
		res, err := Split(y, testRate, Options{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if res.Room.Status == params.StatusOK || res.Confirmed || len(res.Bands) != 0 {
			t.Errorf("%s: %v, confirmed %v, %d bands", name, res.Room.Status, res.Confirmed, len(res.Bands))
		}

		if !slices.Equal(res.Direct, y[0]) || len(res.IR) != len(y) || !slices.Equal(res.IR[0], []float64{1}) || res.PreDelay[0] != 0 {
			t.Errorf("%s: not the recording and a unit impulse", name)
		}
	}
}

// TestSilentParts checks a recording that is silent for longer than a block, with the estimate of one that
// is not.
func TestSilentParts(t *testing.T) {
	t.Parallel()

	y, room := example(t)
	x := [][]float64{slices.Concat(y[0], make([]float64, 26*testRate))}

	res, err := SplitRoom(x, testRate, room, Options{})
	if err != nil {
		t.Fatal(err)
	}

	for i, v := range res.Direct {
		if math.IsNaN(v) || math.IsInf(v, 0) || i > len(y[0])+testRate && v != 0 {
			t.Fatalf("sample %d is %g", i, v)
		}
	}

	// A block so quiet that its power vanishes next to the rest.
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // reproducible test signals

	quiet := slices.Concat(y[0], make([]float64, 30*testRate), y[0])
	for i := len(y[0]); i < len(y[0])+30*testRate; i++ {
		quiet[i] = 1e-161 * rng.NormFloat64()
	}

	res, err = SplitRoom([][]float64{quiet}, testRate, room, Options{})
	if err != nil || slices.ContainsFunc(res.Direct, math.IsNaN) {
		t.Errorf("a quiet block: %v", err)
	}

	// A recording of silence, and one of a few samples, with an estimate of another one.
	for _, x := range [][]float64{make([]float64, testRate), y[0][:100], y[0][:1]} {
		res, err := SplitRoom([][]float64{x}, testRate, room, Options{})
		if err != nil {
			t.Fatalf("%d samples: %v", len(x), err)
		}

		if len(res.Direct) != len(x) || slices.ContainsFunc(res.Direct, math.IsNaN) {
			t.Errorf("%d samples: %v", len(x), res.Direct[:min(5, len(res.Direct))])
		}
	}
}

// TestErrors checks what is refused.
func TestErrors(t *testing.T) {
	t.Parallel()

	y, room := example(t)
	broken := slices.Clone(y[0])
	broken[100] = math.NaN()

	for name, tc := range map[string]struct {
		y    [][]float64
		room *params.RoomEstimate
		want error
	}{
		"NaN":           {[][]float64{broken}, room, params.ErrNonFinite},
		"no estimate":   {y, nil, deconvolve.ErrRoom},
		"two channels":  {[][]float64{y[0], y[0]}, room, deconvolve.ErrRoom},
		"no channel":    {nil, room, params.ErrChannels},
		"other lengths": {[][]float64{y[0], y[0][1:]}, room, params.ErrChannels},
	} {
		if _, err := SplitRoom(tc.y, testRate, tc.room, Options{}); err == nil || name != "NaN" && !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}

	if _, err := Split([][]float64{broken}, testRate, Options{}); !errors.Is(err, params.ErrNonFinite) {
		t.Errorf("NaN: %v", err)
	}

	if _, err := Split([][]float64{y[0][:100]}, testRate, Options{}); err == nil {
		t.Error("no error for 100 samples")
	}

	for _, o := range []Options{
		{Components: -2},
		{Components: maxComponents + 1},
		{Weight: -0.1},
		{Weight: 1},
		{Weight: math.NaN()},
		{Weight: 0.5, Components: FreeSource},
		{Iterations: -1},
		{MaxAttenuationDB: -1},
		{MaxAttenuationDB: math.NaN()},
	} {
		if _, err := SplitRoom(y, testRate, room, o); !errors.Is(err, ErrOption) {
			t.Errorf("%+v: %v", o, err)
		}

		// Before the estimate: the recording is not read.
		if _, err := Split(nil, testRate, o); !errors.Is(err, ErrOption) {
			t.Errorf("Split with %+v: %v", o, err)
		}
	}
}

// TestLevelAndOrder checks that the level of the recording changes the level of Direct alone, and that two
// runs give the same, in every form.
func TestLevelAndOrder(t *testing.T) {
	t.Parallel()

	y, room := example(t)

	for name, opts := range map[string]Options{
		"integrated": {}, "weighted": {Weight: 0.5}, "free": {Components: FreeSource}, "no limit": {MaxAttenuationDB: math.Inf(1)},
	} {
		want, err := SplitRoom(y, testRate, room, opts)
		if err != nil {
			t.Fatal(err)
		}

		again, err := SplitRoom(y, testRate, room, opts)
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(again.Direct, want.Direct) || !slices.Equal(again.IR[0], want.IR[0]) {
			t.Errorf("%s: two runs differ", name)
		}

		for _, exponent := range []int{-300, 200} {
			scaled := make([]float64, len(y[0]))
			for i, v := range y[0] {
				scaled[i] = math.Ldexp(v, exponent)
			}

			got, err := SplitRoom([][]float64{scaled}, testRate, room, opts)
			if err != nil {
				t.Fatal(err)
			}

			for i, v := range got.Direct {
				if d := math.Ldexp(v, -exponent) - want.Direct[i]; math.Abs(d) > 1e-12 {
					t.Fatalf("%s: 2^%d: sample %d differs by %g", name, exponent, i, d)
				}
			}

			if !slices.Equal(got.IR[0], want.IR[0]) {
				t.Errorf("%s: 2^%d: another response", name, exponent)
			}
		}
	}
}

// TestLambertExp checks z + ln z = q.
func TestLambertExp(t *testing.T) {
	t.Parallel()

	for _, q := range []float64{-700, -31, -29, -5, -1, 0, 0.5, 1, 1.001, 2, 10, 800, 1e6} {
		z := lambertExp(q)
		if !(z > 0) || math.Abs(z+math.Log(z)-q) > 1e-9*math.Max(1, math.Abs(q)) {
			t.Errorf("W(e^%g) = %g: z + ln z = %g", q, z, z+math.Log(z))
		}
	}
}
