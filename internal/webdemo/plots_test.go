package webdemo

import (
	"errors"
	"math"
	"slices"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
)

func plot(t *testing.T, rec Recording, res *deconvolve.Result, truth *Truth) *Plots {
	t.Helper()

	p, err := Plot(rec, res, truth)
	if err != nil {
		t.Fatal(err)
	}

	return p
}

// dry returns the split of rec that takes no room out.
func dry(rec Recording) *deconvolve.Result {
	return &deconvolve.Result{SampleRate: rec.SampleRate, Direct: rec.Channels[0], DRR: math.Inf(1)}
}

// finite reports whether every number of x is finite and between lo and hi.
func finite(x []float64, lo, hi float64) bool {
	return !slices.ContainsFunc(x, func(v float64) bool { return !(v >= lo && v <= hi) })
}

func checkSignal(t *testing.T, p *Plots, s Signal, samples int) {
	t.Helper()

	if len(s.Min) != min(samples, waveColumns) || len(s.Max) != len(s.Min) || len(s.Levels) != p.Grid.Columns*p.Grid.Rows {
		t.Errorf("%d, %d and %d numbers for %d samples and the grid %+v",
			len(s.Min), len(s.Max), len(s.Levels), samples, p.Grid)
	}

	if !finite(s.Min, -p.Peak, p.Peak) || !finite(s.Max, -p.Peak, p.Peak) || !finite(s.Levels, -p.Grid.RangeDB, 0) {
		t.Error("a number is out of range")
	}
}

func TestExampleTruth(t *testing.T) {
	t.Parallel()

	for channels := 1; channels <= 2; channels++ {
		truth, err := ExampleTruth(example(t, channels))
		if err != nil {
			t.Fatal(err)
		}

		if len(truth.IR) != channels || len(truth.PreDelay) != channels || !slices.Equal(truth.T60, exampleT60()) {
			t.Fatalf("%d channels: %d responses, T60 %v", channels, len(truth.IR), truth.T60)
		}

		for c, h := range truth.IR {
			if h[truth.PreDelay[c]] != 1 {
				t.Errorf("channel %d: no direct path at %d", c, truth.PreDelay[c])
			}
		}
	}

	// One sample, the sample rate, or everything is another.
	other := example(t, 2)
	other.Channels[1][5]++

	fast := example(t, 2)
	fast.SampleRate++

	for name, rec := range map[string]Recording{
		"sample": other, "rate": fast, "length": {exampleRate, [][]float64{{1, 2}}},
	} {
		truth, err := ExampleTruth(rec)
		if truth != nil || !errors.Is(err, ErrTruth) {
			t.Errorf("%s: %v, %v", name, truth, err)
		}
	}
}

// TestPlotOfExample compares the plots of the built-in recording with the split and
// with the room that it was made in.
func TestPlotOfExample(t *testing.T) {
	t.Parallel()

	for channels := 1; channels <= 2; channels++ {
		rec := example(t, channels)
		out := split(t, rec)

		truth, err := ExampleTruth(rec)
		if err != nil {
			t.Fatal(err)
		}

		p := plot(t, rec, out.Split, truth)

		if p.Seconds != exampleSeconds || len(p.Recording) != channels || p.Direct == nil ||
			len(p.Estimate) != channels || len(p.Truth) != channels {
			t.Fatalf("%d channels: %g s, %d recordings, %d and %d responses",
				channels, p.Seconds, len(p.Recording), len(p.Estimate), len(p.Truth))
		}

		peak := slices.Max(out.Split.Direct)
		for _, x := range append(slices.Clone(rec.Channels), out.Split.Direct) {
			peak = max(peak, slices.Max(x), -slices.Min(x))
		}

		if p.Peak != peak {
			t.Errorf("the level axis ends at %g, the largest sample is %g", p.Peak, peak)
		}

		// Each plot is that of its own signal.
		for i, s := range append(slices.Clone(p.Recording), *p.Direct) {
			x := append(slices.Clone(rec.Channels), out.Split.Direct)[i]
			checkSignal(t, p, s, len(x))

			if lo, hi := envelope(x, waveColumns); !slices.Equal(s.Min, lo) || !slices.Equal(s.Max, hi) {
				t.Errorf("waveform %d is that of something else", i)
			}
		}

		if slices.Equal(p.Direct.Levels, p.Recording[0].Levels) {
			t.Error("the spectrogram of the direct sound is that of the recording")
		}

		// The page says that 0 dB is the loudest spot of the recording.
		loudest := math.Inf(-1)
		for _, s := range p.Recording {
			loudest = max(loudest, slices.Max(s.Levels))
		}

		if loudest != 0 {
			t.Errorf("the loudest spot of the recording has %g dB", loudest)
		}

		for c := range channels {
			checkDecay(t, p, c)
		}

		// Without the truth the rest stays what it is, but for the common time axis.
		alone := plot(t, rec, out.Split, nil)
		if alone.Truth != nil || !slices.Equal(alone.Direct.Levels, p.Direct.Levels) {
			t.Error("a plot without a truth differs in more than the truth")
		}
	}
}

// checkDecay compares the curves of the estimate with those of the truth from 0 to
// −30 dB. Measured: they differ by up to 3.3 dB at 63 Hz and 3.0 dB at 250 Hz, because
// a low band holds few independent values of a noise, and by up to 2.3 dB from 500 Hz.
func checkDecay(t *testing.T, p *Plots, c int) {
	t.Helper()

	if len(p.Estimate[c].Decay) != 8 || len(p.Truth[c].Decay) != 8 {
		t.Fatalf("%d and %d bands", len(p.Estimate[c].Decay), len(p.Truth[c].Decay))
	}

	for b, curve := range p.Truth[c].Decay {
		largest := 0.0

		for k, v := range curve {
			if v < -30 {
				break
			}

			largest = max(largest, math.Abs(v-p.Estimate[c].Decay[b][k]))
		}

		t.Logf("%d channels, channel %d, band %d: the decay curves differ by up to %.2f dB", len(p.Truth), c, b, largest)

		if largest > 4 {
			t.Errorf("channel %d, band %d: the decay curves differ by %.2f dB", c, b, largest)
		}
	}
}

// TestWaveformKeepsExtremes puts one large sample of each sign at places that the ends
// of the columns could miss.
func TestWaveformKeepsExtremes(t *testing.T) {
	t.Parallel()

	for _, n := range []int{1, 2, 1199, 1200, 1201, 2399, 99991} {
		for _, at := range []int{0, n / 3, n / 2, n - 2, n - 1} {
			at = max(at, 0)
			x := make([]float64, n)
			x[at] = 5
			lo, hi := envelope(x, waveColumns)
			x[at] = -5
			mirrored, _ := envelope(x, waveColumns)

			// Column k stands for the time from k/n to (k+1)/n.
			k := slices.Index(hi, 5)
			if k < 0 || slices.Index(mirrored, -5) != k || slices.Min(lo) < 0 {
				t.Fatalf("%d samples: the one at %d is lost", n, at)
			}

			from, to := float64(k)/float64(len(hi)), float64(k+1)/float64(len(hi))
			if place := (float64(at) + 0.5) / float64(n); place < from-1/float64(n) || place > to+1/float64(n) {
				t.Errorf("%d samples: the one at %d is in column %d of %d", n, at, k, len(hi))
			}
		}
	}
}

// sine adds a sine of the given frequency and amplitude to x from the time from to the
// time to, in seconds.
func sine(x []float64, fs, hz, amplitude, from, to float64) {
	for i := int(from * fs); i < int(to*fs); i++ {
		x[i] += amplitude * math.Sin(2*math.Pi*hz*float64(i)/fs)
	}
}

// TestSpectrogramOfSines puts two sines into two signals and looks for them where
// their frequency, time and level say.
func TestSpectrogramOfSines(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		fs      int
		seconds float64
	}{{48000, 3}, {44100, 40}, {8000, 90}, {3000, 1}, {192000, 2}} {
		fs := float64(tc.fs)
		low, high := 100.0, fs/3
		third := tc.seconds / 3

		// The first is loud and low in the first third, the second 26 dB below it and
		// high in the last third.
		a, b := make([]float64, int(tc.seconds*fs)), make([]float64, int(tc.seconds*fs))
		sine(a, fs, low, 0.8, 0, third)
		sine(b, fs, high, 0.04, 2*third, tc.seconds)

		rec := Recording{tc.fs, [][]float64{a, b}}
		p := plot(t, rec, dry(rec), nil)

		if p.Direct != nil || p.Estimate != nil {
			t.Fatal("a direct sound or a response without a room")
		}

		cell := func(c int, seconds, hz float64) float64 {
			// The definition of the grid, written down a second time.
			column := int(seconds / p.Grid.Step)
			row := int(float64(p.Grid.Rows) * math.Log(hz/p.Grid.LowHz) / math.Log(p.Grid.HighHz/p.Grid.LowHz))

			return p.Recording[c].Levels[column*p.Grid.Rows+row]
		}

		if p.Grid.HighHz != fs/2 || p.Grid.LowHz >= 63 || p.Grid.Columns > spectrogramColumns ||
			math.Abs(float64(p.Grid.Columns)*p.Grid.Step-tc.seconds) > p.Grid.Step {
			t.Errorf("%d Hz: the grid is %+v", tc.fs, p.Grid)
		}

		for _, at := range []struct {
			name             string
			c                int
			seconds, hz      float64
			lowest, greatest float64
		}{
			// Between two bins the Hann window loses up to 1.4 dB. The reference is
			// the low sine itself where it reads loudest.
			{"low sine", 0, third / 2, low, -1.5, 0},
			{"high sine", 1, 2.5 * third, high, -27.5, -24.5},
			{"an octave above", 0, third / 2, 2 * low, -80, -60},
			{"an octave below", 1, 2.5 * third, high / 2, -80, -80},
			{"after the low sine", 0, 1.5 * third, low, -80, -80},
			{"before the high sine", 1, 1.5 * third, high, -80, -80},
			{"low sine, other channel", 1, third / 2, low, -80, -80},
		} {
			if v := cell(at.c, at.seconds, at.hz); !(v >= at.lowest && v <= at.greatest) {
				t.Errorf("%d Hz, %s: %.1f dB, want %g to %g", tc.fs, at.name, v, at.lowest, at.greatest)
			}
		}

		// The loudest row, to half a bin, and the end of the sine in time, to a frame.
		column := p.Recording[0].Levels[p.Grid.Rows*int(third/2/p.Grid.Step):][:p.Grid.Rows]
		row := slices.Index(column, slices.Max(column))
		edge := func(r int) float64 {
			return p.Grid.LowHz * math.Pow(p.Grid.HighHz/p.Grid.LowHz, float64(r)/float64(p.Grid.Rows))
		}

		if edge(row)-maxBinHz/2 > low || edge(row+1)+maxBinHz/2 < low {
			t.Errorf("%d Hz: the sine of %g Hz is in the row from %.0f to %.0f Hz", tc.fs, low, edge(row), edge(row+1))
		}

		if before, after := cell(0, third-0.15-p.Grid.Step, low), cell(0, third+0.15+p.Grid.Step, low); before < -3 || after > -60 {
			t.Errorf("%d Hz: %.1f dB before the end of the sine and %.1f dB after it", tc.fs, before, after)
		}
	}
}

// TestSpectrogramMissesNothing shows that a click is seen wherever it is, also in a long
// recording, of which a column is longer than a frame.
func TestSpectrogramMissesNothing(t *testing.T) {
	t.Parallel()

	const fs = 8000

	// The lengths move the end of the signal against the frames.
	for n := 960000; n < 960000+4096; n += 341 {
		s, err := newSpectrogram(n, fs)
		if err != nil {
			t.Fatal(err)
		}

		if s.perColumn < 2 {
			t.Fatalf("%d frame per column shows nothing", s.perColumn)
		}

		// A click at the centre of a frame, which all others are compared with. The
		// smallest share is that of the window at a quarter of its length, 0.25 of the
		// power. A last column of fewer frames reads higher.
		centre := 0.0

		for _, at := range []int{s.t.Hop(), 0, 1, 777, 12345, n / 2, n - 2, n - 1} {
			x := make([]float64, n)
			x[at] = 1

			cells, err := s.power(x)
			if err != nil {
				t.Fatal(err)
			}

			largest := slices.Max(cells)
			if centre == 0 {
				centre = largest
			}

			loudest := slices.Index(cells, largest) / s.grid.Rows
			if want := at / (s.perColumn * 2 * s.t.Hop()); loudest < want-1 || loudest > want+1 {
				t.Errorf("%d samples: the click at %d is in column %d, want %d", n, at, loudest, want)
			}

			if largest < 0.2*centre {
				t.Errorf("%d samples: the click at %d has %.2g of the power of another", n, at, largest/centre)
			}
		}
	}
}

// exponential returns the split into a direct path at sample at and a tail of sines, one
// at the centre of each octave band, that decay with the T60 of the band.
func exponential(fs int, at int, t60 []float64, seconds float64) []float64 {
	h := make([]float64, at+int(seconds*float64(fs)))
	for i := range h[at:] {
		s := float64(i) / float64(fs)
		for b, v := range t60 {
			// 6·ln 10 = 13.8 is the decay of the energy over the T60.
			h[at+i] += 0.1 * math.Exp(-3*math.Ln10*s/v) * math.Sin(2*math.Pi*63.0957*math.Pow(10, 0.3*float64(b))*s)
		}
	}

	return h
}

// TestDecayOfExponential reads the slope of the decay curves of ideal exponentials.
// Measured: within 0.6 % of the T60 they were made with.
func TestDecayOfExponential(t *testing.T) {
	t.Parallel()

	// Neighbours decay alike, because a filter lets some of the next band through.
	t60 := []float64{1.2, 1.15, 1.1, 1.05, 1.0, 0.95, 0.9, 0.85}
	h := exponential(48000, 480, t60, 2)
	rec := Recording{48000, [][]float64{make([]float64, 48000)}}
	res := &deconvolve.Result{
		SampleRate: 48000, Direct: rec.Channels[0], IR: [][]float64{h}, PreDelay: []int{480}, DRR: 0,
	}

	p := plot(t, rec, res, nil)
	if p.ResponseSeconds != 2 || len(p.Estimate[0].Decay) != len(t60) {
		t.Fatalf("%g s and %d bands", p.ResponseSeconds, len(p.Estimate[0].Decay))
	}

	measured, err := metrics.Measure(h, 480, 48000, metrics.Options{})
	if err != nil {
		t.Fatal(err)
	}

	for b, curve := range p.Estimate[0].Decay {
		if points := math.Ceil(p.ResponseSeconds / p.DecayStep); curve[0] != 0 || float64(len(curve)) != points {
			t.Errorf("band %d starts at %g dB and has %d points, want %g", b, curve[0], len(curve), points)
		}

		// Between two times, not two levels.
		from, to := int(0.1/p.DecayStep), int(0.6/p.DecayStep)
		slope := (curve[to] - curve[from]) / (float64(to-from) * p.DecayStep)
		read := -60 / slope
		t.Logf("band %d: %.4f s of %g s", b, read, t60[b])

		if math.Abs(read/t60[b]-1) > 0.02 {
			t.Errorf("band %d: the curve falls with a T60 of %.3f s, the exponential with %g s", b, read, t60[b])
		}

		if math.Abs(read/measured.Bands[b].T60-1) > 0.02 {
			t.Errorf("band %d: metrics reads %.3f s and the curve %.3f s", b, measured.Bands[b].T60, read)
		}
	}
}

// TestResponseAlignment shows that time 0 is the direct path of every response, that a
// level is relative to 1.0, and that a shorter response ends earlier.
func TestResponseAlignment(t *testing.T) {
	t.Parallel()

	const fs = 48000

	response := func(n, direct int, level float64, echo int) []float64 {
		h := make([]float64, n)
		h[direct], h[direct+echo] = level, 0.01

		return h
	}

	rec := Recording{fs, [][]float64{make([]float64, fs), make([]float64, fs)}}
	res := &deconvolve.Result{
		SampleRate: fs, Direct: rec.Channels[0], DRR: 0, PreDelay: []int{0, 70},
		IR: [][]float64{response(28070, 0, 1, 14000), response(28070, 70, 2, 14000)},
	}
	truth := &Truth{PreDelay: []int{500, 600}, IR: [][]float64{response(14600, 500, 1, 14000), response(56600, 600, 2, 14000)}}
	p := plot(t, rec, res, truth)

	if p.ResponseSeconds != 56000.0/fs {
		t.Errorf("the responses are %g s long", p.ResponseSeconds)
	}

	echo := int(14000.0 / fs / p.LevelStep)

	for name, r := range map[string][]Response{"estimate": p.Estimate, "truth": p.Truth} {
		for c, want := range []float64{0, 20 * math.Log10(2)} {
			levels := r[c].Levels
			if levels[0] != want || levels[echo] != -40 || levels[echo-1] != ResponseFloorDB || !finite(levels, ResponseFloorDB, want) {
				t.Errorf("%s, channel %d: %g dB at the direct path, %g dB at the echo", name, c, levels[0], levels[echo])
			}
		}
	}

	if got := float64(len(p.Truth[0].Levels)) * p.LevelStep; math.Abs(got-14100.0/fs) > p.LevelStep {
		t.Errorf("a truth of %g s ends at %g s", 14100.0/fs, got)
	}

	for _, bad := range []*Truth{{}, {IR: truth.IR, PreDelay: []int{0}}, {IR: truth.IR[:1], PreDelay: []int{0}}} {
		_, err := Plot(rec, res, bad)
		if !errors.Is(err, ErrTruth) {
			t.Errorf("a truth of %d channels: %v", len(bad.IR), err)
		}
	}
}

// TestPlotOfSilence covers what has no level and no energy.
func TestPlotOfSilence(t *testing.T) {
	t.Parallel()

	rec := Recording{3000, [][]float64{make([]float64, 300)}}
	for name, res := range map[string]*deconvolve.Result{
		"no room": dry(rec),
		"a silent response": {
			SampleRate: 3000, Direct: rec.Channels[0], DRR: 0, PreDelay: []int{0}, IR: [][]float64{make([]float64, 100)},
		},
	} {
		p := plot(t, rec, res, nil)
		checkSignal(t, p, p.Recording[0], 300)

		if p.Peak != 0 || !finite(p.Recording[0].Levels, -80, -80) {
			t.Errorf("%s: silence has a peak of %g", name, p.Peak)
		}

		for _, r := range p.Estimate {
			if !finite(r.Levels, ResponseFloorDB, ResponseFloorDB) || len(r.Decay) == 0 ||
				slices.ContainsFunc(r.Decay, func(curve []float64) bool { return len(curve) != 0 }) {
				t.Errorf("a silent response is %+v", r)
			}
		}
	}
}

// TestPlotKeepsItsInput shows that the split of the page stays that of Split.
func TestPlotKeepsItsInput(t *testing.T) {
	t.Parallel()

	rec := example(t, 2)
	out, again := split(t, rec), split(t, rec)

	truth, err := ExampleTruth(rec)
	if err != nil {
		t.Fatal(err)
	}

	h := slices.Clone(truth.IR[1])

	plot(t, rec, out.Split, truth)
	checkSameSplit(t, out.Split, again.Split)

	if !sameChannels(rec.Channels, example(t, 2).Channels) || !sameBits(truth.IR[1], h) {
		t.Error("Plot changes the recording or the truth")
	}
}

// TestTwoEstimates shows that the summary holds the estimates that a T60 comes from.
func TestTwoEstimates(t *testing.T) {
	t.Parallel()

	nan := math.NaN()
	band := func(fused, decays, distribution float64) params.FusedBand {
		return params.FusedBand{
			CenterFreq: 1000, T60: fused,
			Decays: params.BandT60{T60: decays}, Distribution: params.BandDistribution{T60: distribution},
		}
	}
	res := &deconvolve.Result{Room: &params.RoomEstimate{T60: []*params.FusedT60{
		{Bands: []params.FusedBand{band(2, 2, 3)}}, {Bands: []params.FusedBand{band(4, nan, 4)}},
	}}}

	b := summarise(res).Bands[0]
	if !sameBits(b.T60, []float64{2, 4}) || !sameBits(b.Decays, []float64{2, nan}) || !sameBits(b.Distribution, []float64{3, 4}) {
		t.Errorf("the band is %+v", b)
	}

	for _, b := range split(t, example(t, 2)).Summary.Bands {
		for c, v := range b.T60 {
			lo, hi := min(b.Decays[c], b.Distribution[c]), max(b.Decays[c], b.Distribution[c])
			if !math.IsNaN(lo) && !(lo <= v && v <= hi) {
				t.Errorf("%d Hz: %g s is not between %g and %g s", b.Hz, v, lo, hi)
			}
		}
	}
}
