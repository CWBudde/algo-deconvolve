package synth

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-dsp/dsp/conv"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
	algofft "github.com/cwbudde/algo-fft"
)

const testRate = 48000

// tilted is the profile of the tilted tail of bench.Grid, 63 Hz to 8 kHz.
var tilted = []float64{0.72, 0.69, 0.66, 0.6, 0.57, 0.54, 0.48, 0.42}

// synthesize calls Synthesize and fails the test on an error.
func synthesize(t *testing.T, p Params, o Options) *IR {
	t.Helper()

	h, err := Synthesize(p, o)
	if err != nil {
		t.Fatalf("Synthesize(%+v, %+v): %v", p, o, err)
	}

	return h
}

// measureT60 returns the reverberation time per octave band of Bands of a
// response that starts at its direct path, by metrics.Measure with its
// default options, the reading that defines Params.T60: the
// noise-compensated T30 of measure/ir, else T20, NaN where there is
// neither.
func measureT60(h []float64, fs int) []float64 {
	m, err := metrics.Measure(h, 0, fs, metrics.Options{})
	out := make([]float64, len(Bands(fs)))

	for i := range out {
		out[i] = math.NaN()
		if err == nil && i < len(m.Bands) {
			out[i] = m.Bands[i].T60
		}
	}

	return out
}

// parallel runs f(i) for i in [0, n) on all processors.
func parallel(n int, f func(i int)) {
	var wg sync.WaitGroup

	slots := make(chan struct{}, runtime.GOMAXPROCS(0))

	for i := range n {
		slots <- struct{}{}

		wg.Go(func() {
			defer func() { <-slots }()
			f(i)
		})
	}

	wg.Wait()
}

func TestBands(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		fs   int
		want int
	}{{48000, 8}, {44100, 8}, {16000, 7}, {8000, 6}, {178, 0}, {0, 0}, {-1, 0}} {
		got := Bands(tc.fs)
		if len(got) != tc.want {
			t.Errorf("Bands(%d): %d bands %v, want %d", tc.fs, len(got), got, tc.want)
		}

		if len(got) > 0 && (math.Abs(got[0]-63.0957) > 1e-3 || !slices.IsSorted(got)) {
			t.Errorf("Bands(%d) = %v, want rising from 63.0957 Hz", tc.fs, got)
		}
	}
}

// TestNormalisation checks definition A in every channel: 1.0 exactly at
// the pre-delay, exact zeros before it, finite samples, and every later
// sample below 1 in magnitude, for both tails and both carriers.
func TestNormalisation(t *testing.T) {
	t.Parallel()

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		for _, carrier := range []Carrier{CarrierEqualised, CarrierPlain} {
			for _, channels := range []int{1, 2} {
				for _, p := range []Params{
					{SampleRate: testRate, T60: []float64{0.3}, DRR: 0, PreDelay: 0},
					{SampleRate: testRate, T60: []float64{2}, DRR: -10, PreDelay: 1},
					{SampleRate: testRate, T60: tilted, DRR: 0, PreDelay: 237},
					{SampleRate: 16000, T60: []float64{1.2}, DRR: 10, PreDelay: 5},
				} {
					o := Options{Tail: tail, Carrier: carrier, Channels: channels, Seed: 7}
					h := synthesize(t, p, o)
					checkNormalisation(t, fmt.Sprintf("%v/%v/%d channels/%+v", tail, carrier, channels, p), h, p, channels)
				}
			}
		}
	}
}

func checkNormalisation(t *testing.T, name string, h *IR, p Params, channels int) {
	t.Helper()

	if len(h.Channels) != channels || h.PreDelay != p.PreDelay || h.SampleRate != p.SampleRate {
		t.Fatalf("%s: %d channels, pre-delay %d, %d Hz", name, len(h.Channels), h.PreDelay, h.SampleRate)
	}

	for c, x := range h.Channels {
		if len(x) != len(h.Channels[0]) {
			t.Errorf("%s, channel %d: %d samples, channel 0 has %d", name, c, len(x), len(h.Channels[0]))
		}

		if x[p.PreDelay] != 1 {
			t.Errorf("%s, channel %d: direct path %v, want exactly 1", name, c, x[p.PreDelay])
		}

		for n, v := range x {
			switch {
			case math.IsNaN(v) || math.IsInf(v, 0):
				t.Fatalf("%s, channel %d: sample %d is %v", name, c, n, v)
			case n < p.PreDelay && v != 0:
				t.Fatalf("%s, channel %d: sample %d before the direct path is %v", name, c, n, v)
			case n > p.PreDelay && !(math.Abs(v) < 1):
				t.Fatalf("%s, channel %d: sample %d after the direct path is %v", name, c, n, v)
			}
		}
	}
}

// TestPeakError checks that a response whose tail would reach the direct
// path is refused, not clipped, with an error that names the parameters.
func TestPeakError(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		p    Params
		o    Options
		want string
	}{
		// A short, loud tail with almost no early part: dense samples of
		// the tail reach 1.
		{Params{SampleRate: testRate, T60: []float64{0.05}, DRR: -25}, Options{Gap: 0.003, MixingTime: 0.00302}, "raise the DRR or the T60"},
		// Loud early pulses: a pulse kept at t carries 1/√p with
		// p = (t/t_mix)², and t_mix is long.
		{Params{SampleRate: testRate, T60: []float64{2}, DRR: -25}, Options{MixingTime: 0.2, Gap: 0.01}, "lower the mixing time or raise the gap"},
	} {
		h, err := Synthesize(tc.p, tc.o)
		if h != nil || !errors.Is(err, ErrPeak) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v %+v: response %v, error %v; want ErrPeak naming %q", tc.p, tc.o, h != nil, err, tc.want)
		}

		t.Logf("%v", err)
	}
}

// longTilted is a hall whose T60 falls from 3 s at 63 Hz to 1.2 s at 8 kHz.
var longTilted = []float64{3, 2.8, 2.6, 2.4, 2.2, 2, 1.6, 1.2}

// TestDRR checks that measure/ir.Analyzer.DRR with its default window reads
// the DRR of the parameters, and that +Inf gives the unit impulse. The
// decays are long enough for a DRR of −10 dB: with a T60 below 1 s the
// early pulses of the velvet tail reach the direct path there (ErrPeak).
func TestDRR(t *testing.T) {
	t.Parallel()

	an := mir.NewAnalyzer(testRate)
	worst := 0.0

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		for _, drr := range []float64{-10, -5, 0, 5, 10, 20} {
			for _, t60 := range [][]float64{{2}, longTilted} {
				p := Params{SampleRate: testRate, T60: t60, DRR: drr, PreDelay: 480}
				h := synthesize(t, p, Options{Tail: tail, Channels: 2, Seed: int64(drr) + 100})

				for c, x := range h.Channels {
					got, err := an.DRR(x, mir.DefaultDRRWindowMs)
					if err != nil {
						t.Fatal(err)
					}

					worst = math.Max(worst, math.Abs(got-drr))

					if !(math.Abs(got-drr) < 1e-9) {
						t.Errorf("%v, DRR %g dB, T60 %v, channel %d: measure/ir reads %.12f dB", tail, drr, t60, c, got)
					}
				}
			}
		}
	}

	t.Logf("largest |DRR error| %.3g dB", worst)

	h := synthesize(t, Params{SampleRate: testRate, T60: []float64{1}, DRR: math.Inf(1), PreDelay: 3}, Options{Channels: 2})
	for c, x := range h.Channels {
		if !slices.Equal(x, []float64{0, 0, 0, 1}) {
			t.Errorf("DRR +Inf, channel %d: %v, want the unit impulse alone", c, x)
		}
	}
}

// t60Row is one row of the table of TestT60: a sample rate, a tail and a
// profile, and the largest |error| and the largest |median| per band that
// it allows.
type t60Row struct {
	fs     int
	tail   Tail
	name   string
	t60    []float64
	limit  []float64 // largest |error| per band, in %
	median []float64 // largest |median| per band, in %
}

// t60Errors synthesises the row for seeds 1 to seeds at a DRR of 0 dB with
// the default options and returns the errors of the measured T60 per band,
// in % of the target.
func t60Errors(t *testing.T, row t60Row, seeds int, carrier Carrier) [][]float64 {
	t.Helper()

	bands := len(Bands(row.fs))
	errs := make([][]float64, seeds)

	parallel(seeds, func(s int) {
		p := Params{SampleRate: row.fs, T60: row.t60, DRR: 0, PreDelay: 0}

		h, err := Synthesize(p, Options{Tail: row.tail, Carrier: carrier, Seed: int64(s + 1)})
		if err != nil {
			t.Error(err)

			return
		}

		got := measureT60(h.Channels[0], row.fs)
		errs[s] = make([]float64, bands)

		for b := range got {
			errs[s][b] = 100 * (got[b]/row.t60[min(b, len(row.t60)-1)] - 1)
		}
	})

	return errs
}

// bandStats returns the median, the largest |error| and the share within
// 5 % of band b over the seeds; a NaN counts as outside and as an infinite
// error.
func bandStats(errs [][]float64, b int) (median, worst, within float64) {
	vals := make([]float64, 0, len(errs))
	in := 0

	for _, e := range errs {
		v := e[b]
		if math.IsNaN(v) {
			worst = math.Inf(1)

			continue
		}

		vals = append(vals, v)
		worst = math.Max(worst, math.Abs(v))

		if math.Abs(v) <= 5 {
			in++
		}
	}

	sort.Float64s(vals)

	median = math.NaN()
	if len(vals) > 0 {
		median = vals[len(vals)/2]
	}

	return median, worst, float64(in) / float64(len(errs))
}

// t60Seeds is the number of seeds per row of TestT60.
const t60Seeds = 20

// TestT60 measures the T60 per octave band of the synthesised responses
// with metrics.Measure, the reading that defines Params.T60, against the
// target, over t60Seeds seeds per row with the default options (third-octave
// bands, two calibration passes), and holds the median and the largest
// |error| per band. The criterion of docs/decisions.md item 2.4 is a median within 5 %
// and a largest |error| within 15 %; it is asserted where the measurement
// holds it with room (see t60Rows), and elsewhere the measured value is
// pinned: in the 63 Hz band of the decays of 0.3 s, where a decaying noise
// in a narrow band has few independent values and its reading jumps
// between passes, and in the band of a step between neighbours (0.3 s at
// 8 kHz under 0.6 s, 0.3 s at 63 Hz under 0.6 s), where the octave filter of
// the analysis passes the slower neighbour and the reading does not follow
// the envelope (see the package comment).
func TestT60(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("synthesises and analyses 320 responses, three times each")
	}

	for _, row := range t60Rows() {
		errs := t60Errors(t, row, t60Seeds, CarrierEqualised)
		line := fmt.Sprintf("%5d Hz %-6v %-6s", row.fs, row.tail, row.name)

		for b := range row.limit {
			median, worst, within := bandStats(errs, b)
			line += fmt.Sprintf(" | %+5.1f %5.1f %3.0f%%", median, worst, 100*within)

			if !(worst <= row.limit[b]) {
				t.Errorf("%d Hz, %v, T60 %s, band %d: largest |error| %.2f %%, want at most %g %%", row.fs, row.tail, row.name, b, worst, row.limit[b])
			}

			if !(math.Abs(median) <= row.median[b]) {
				t.Errorf("%d Hz, %v, T60 %s, band %d: median error %+.2f %%, want within %g %%", row.fs, row.tail, row.name, b, median, row.median[b])
			}
		}

		t.Log(line)
	}
}

// step8k and step63 are the profiles of TestT60 with a step between
// neighbouring bands.
var (
	step8k = []float64{0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.3}
	step63 = []float64{0.3, 0.6, 0.6, 0.6, 0.6, 0.6, 0.6, 0.6}
)

// t60Rows returns the rows of TestT60: the five flat profiles, the tilted
// one of bench.Grid and the two steps for both tails at 48 kHz, and one row
// each at 16 kHz and 44.1 kHz. The limits pin the measured value (in the
// comments, per band from 63 Hz up) times 1.2 plus 1 point for the largest
// |error| and plus 0.5 points for the median, rounded up. Where a limit is
// at most 15 % (largest) and 5 % (median), the criterion of docs/decisions.md item 2.4
// holds there; it holds in every band of every row except the band of the
// step, 8 kHz of step8k and 63 Hz of step63, where it is missed.
func t60Rows() []t60Row {
	return []t60Row{
		// 4.7 8.1 6.4 2.4 1.2 1.6 0.7 0.3; median +0.2 +0.1 +0.3 -0.2 +0.5 +0.1 -0.0 +0.0
		{testRate, TailNoise, "0.3", []float64{0.3}, []float64{7, 11, 9, 4, 3, 3, 2, 2}, []float64{1, 1, 1, 1, 2, 1, 1, 1}},
		// 7.2 3.0 2.8 1.2 0.9 0.6 0.6 0.2; median +0.3 +0.1 +0.8 +0.1 -0.1 +0.1 +0.0 -0.0
		{testRate, TailNoise, "0.6", []float64{0.6}, []float64{10, 5, 5, 3, 3, 2, 2, 2}, []float64{1, 1, 2, 1, 1, 1, 1, 1}},
		// 5.1 2.3 1.3 0.7 1.1 0.7 0.4 0.1; median +0.1 +0.1 +0.0 +0.2 -0.0 -0.1 +0.1 -0.0
		{testRate, TailNoise, "1.2", []float64{1.2}, []float64{8, 4, 3, 2, 3, 2, 2, 2}, []float64{1, 1, 1, 1, 1, 1, 1, 1}},
		// 1.4 2.0 1.1 0.8 0.8 0.6 0.4 0.1; median +0.1 +0.1 -0.1 +0.1 +0.0 -0.0 +0.0 +0.0
		{testRate, TailNoise, "2", []float64{2}, []float64{3, 4, 3, 3, 3, 2, 2, 2}, []float64{1, 1, 1, 1, 1, 1, 1, 1}},
		// 1.0 1.2 0.7 0.7 0.5 0.3 0.2 0.1; median +0.0 +0.3 -0.2 +0.1 +0.1 -0.0 +0.0 +0.0
		{testRate, TailNoise, "3", []float64{3}, []float64{3, 3, 2, 2, 2, 2, 2, 2}, []float64{1, 1, 1, 1, 1, 1, 1, 1}},
		// 5.5 3.8 2.4 2.2 1.1 0.7 0.8 0.3; median +0.3 -0.6 +0.4 +0.3 -0.1 -0.1 +0.2 +0.1
		{testRate, TailNoise, "tilted", tilted, []float64{8, 6, 4, 4, 3, 2, 3, 2}, []float64{1, 2, 2, 1, 1, 1, 1, 1}},
		// 6.9 3.6 1.9 1.2 1.2 1.2 1.1 80.8; median +0.6 -0.2 +0.5 -0.0 -0.3 +0.5 +0.7 +72.6
		{testRate, TailNoise, "step8k", step8k, []float64{10, 6, 4, 3, 3, 3, 3, 99}, []float64{2, 1, 2, 1, 1, 2, 2, 88}},
		// 113.2 3.1 3.4 1.3 0.9 0.6 0.6 0.2; median +81.8 +0.2 +0.5 +0.1 -0.1 +0.1 +0.0 -0.0
		{testRate, TailNoise, "step63", step63, []float64{137, 5, 6, 3, 3, 2, 2, 2}, []float64{99, 1, 2, 1, 1, 1, 1, 1}},
		// 8.6 4.4 2.8 3.3 2.0 1.8 0.7 0.4; median +0.5 -0.2 +1.0 -0.4 +0.2 +0.2 -0.1 +0.0
		{testRate, TailVelvet, "0.3", []float64{0.3}, []float64{12, 7, 5, 6, 4, 4, 2, 2}, []float64{2, 1, 2, 2, 1, 1, 1, 1}},
		// 4.6 2.9 2.7 1.4 1.0 0.6 0.7 0.2; median +0.1 +0.5 +0.0 +0.2 -0.1 +0.0 +0.1 -0.0
		{testRate, TailVelvet, "0.6", []float64{0.6}, []float64{7, 5, 5, 3, 3, 2, 2, 2}, []float64{1, 2, 1, 1, 1, 1, 1, 1}},
		// 4.2 2.6 1.5 0.7 0.6 0.4 0.3 0.1; median +0.3 -0.2 +0.4 -0.2 +0.1 +0.0 -0.0 +0.0
		{testRate, TailVelvet, "1.2", []float64{1.2}, []float64{7, 5, 3, 2, 2, 2, 2, 2}, []float64{1, 1, 2, 1, 1, 1, 1, 1}},
		// 3.9 1.9 1.5 0.9 0.7 0.5 0.3 0.1; median +0.2 +0.1 +0.3 -0.2 +0.2 -0.1 +0.1 -0.0
		{testRate, TailVelvet, "2", []float64{2}, []float64{6, 4, 3, 3, 2, 2, 2, 2}, []float64{1, 1, 1, 1, 1, 1, 1, 1}},
		// 0.7 1.5 1.1 0.8 0.5 0.3 0.2 0.1; median +0.2 -0.1 -0.1 +0.1 +0.0 +0.0 +0.0 +0.0
		{testRate, TailVelvet, "3", []float64{3}, []float64{2, 3, 3, 3, 2, 2, 2, 2}, []float64{1, 1, 1, 1, 1, 1, 1, 1}},
		// 3.0 3.3 1.9 3.1 1.0 0.7 1.0 0.4; median +0.5 +0.4 -0.3 +0.4 -0.1 -0.1 +0.2 +0.1
		{testRate, TailVelvet, "tilted", tilted, []float64{5, 6, 4, 5, 3, 2, 3, 2}, []float64{2, 2, 1, 2, 1, 1, 1, 1}},
		// 3.5 3.9 2.1 1.6 1.2 1.1 1.2 79.0; median +0.6 +0.6 +0.1 +0.2 -0.4 +0.5 +0.6 +73.4
		{testRate, TailVelvet, "step8k", step8k, []float64{6, 6, 4, 3, 3, 3, 3, 96}, []float64{2, 2, 1, 1, 2, 2, 2, 89}},
		// 108.7 3.6 3.1 1.2 1.0 0.6 0.7 0.2; median +84.4 +0.2 +0.1 +0.2 -0.1 +0.0 +0.1 -0.0
		{testRate, TailVelvet, "step63", step63, []float64{132, 6, 5, 3, 3, 2, 2, 2}, []float64{102, 1, 1, 1, 1, 1, 1, 1}},
		// 7.9 3.3 2.6 1.8 1.2 0.7 0.2; median +0.5 -0.6 +0.3 +0.2 -0.2 +0.1 -0.0
		{16000, TailNoise, "0.6", []float64{0.6}, []float64{11, 6, 5, 4, 3, 2, 2}, []float64{2, 2, 1, 1, 1, 1, 1}},
		// 6.7 3.2 3.2 1.9 1.1 0.7 0.5 0.2; median +0.1 +0.0 +0.2 +0.1 +0.0 +0.0 +0.0 -0.0
		{44100, TailNoise, "0.6", []float64{0.6}, []float64{10, 5, 5, 4, 3, 2, 2, 2}, []float64{1, 1, 1, 1, 1, 1, 1, 1}},
	}
}

// TestT60Carriers compares the two carriers on the table of TestT60 at
// 48 kHz: the default, CarrierEqualised, has the smaller largest |error|
// over both tails, which is the rule by which it is the default. Per tail
// it logs both.
func TestT60Carriers(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("synthesises and analyses 480 responses")
	}

	overall := map[Carrier]float64{}

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		worst := map[Carrier]float64{}

		for _, carrier := range []Carrier{CarrierEqualised, CarrierPlain} {
			for _, row := range t60Rows() {
				// The steps are not compared: in the band of the step the
				// reading does not follow the envelope with either carrier
				// (see TestT60).
				if row.fs != testRate || row.tail != tail || strings.HasPrefix(row.name, "step") {
					continue
				}

				errs := t60Errors(t, row, t60Seeds, carrier)
				for b := range Bands(row.fs) {
					_, w, _ := bandStats(errs, b)
					worst[carrier] = math.Max(worst[carrier], w)
				}
			}
		}

		t.Logf("%v tail: largest |T60 error| %.2f %% equalised, %.2f %% plain", tail, worst[CarrierEqualised], worst[CarrierPlain])

		for c, w := range worst {
			overall[c] = math.Max(overall[c], w)
		}
	}

	t.Logf("both tails: largest |T60 error| %.2f %% equalised, %.2f %% plain", overall[CarrierEqualised], overall[CarrierPlain])

	if !(overall[CarrierEqualised] < overall[CarrierPlain]) {
		t.Errorf("largest |T60 error| over both tails %.2f %% equalised against %.2f %% plain; want the equalised smaller",
			overall[CarrierEqualised], overall[CarrierPlain])
	}
}

// octaveEdges returns the lower and upper edges in Hz of the octave bands of
// Bands at the sample rate fs.
func octaveEdges(fs int) (lo, hi []float64) {
	for _, b := range octaves(float64(fs)).Bands() {
		lo = append(lo, b.LowCutoff)
		hi = append(hi, b.HighCutoff)
	}

	return lo, hi
}

// powerDensities returns the power per Hz of x in the ranges between the
// given edges, from the bins of one FFT of x padded to a power of two.
func powerDensities(t *testing.T, x []float64, fs int, edges []float64) []float64 {
	t.Helper()

	n := 2
	for n < len(x) {
		n *= 2
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		t.Fatal(err)
	}

	buf := make([]float64, n)
	copy(buf, x)

	bins := make([]complex128, plan.SpectrumLen())
	if err := plan.Forward(bins, buf); err != nil {
		t.Fatal(err)
	}

	out := make([]float64, len(edges)-1)

	for i := range out {
		sum, count := 0.0, 0

		for k := range bins {
			f := float64(k) * float64(fs) / float64(n)
			if f >= edges[i] && f < edges[i+1] {
				sum += real(bins[k])*real(bins[k]) + imag(bins[k])*imag(bins[k])
				count++
			}
		}

		out[i] = sum / float64(count)
	}

	return out
}

// TestWhiteStart checks that the tail is white at its start: the power per
// Hz in each octave band of Bands, below the 63 Hz band and above the
// highest band is the same. It is measured on the first 200 ms after the
// direct path of responses with a flat T60 of 3 s, summed over 10 seeds and
// both channels.
func TestWhiteStart(t *testing.T) {
	t.Parallel()

	lo, hi := octaveEdges(testRate)
	edges := append([]float64{1}, lo...)
	edges = append(edges, hi[len(hi)-1], testRate/2)

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		for _, carrier := range []Carrier{CarrierEqualised, CarrierPlain} {
			sum := make([]float64, len(edges)-1)

			for seed := range 10 {
				h := synthesize(t, Params{SampleRate: testRate, T60: []float64{3}, DRR: 0}, Options{Tail: tail, Carrier: carrier, Channels: 2, Seed: int64(seed)})

				for _, x := range h.Channels {
					d := powerDensities(t, x[1:testRate/5], testRate, edges)
					for i := range sum {
						sum[i] += d[i]
					}
				}
			}

			mean := 0.0
			for _, v := range sum {
				mean += v / float64(len(sum))
			}

			worst := 0.0
			line := fmt.Sprintf("%-6v %-9v power per Hz against the mean, dB:", tail, carrier)

			for i, v := range sum {
				db := 10 * math.Log10(v/mean)
				worst = math.Max(worst, math.Abs(db))
				line += fmt.Sprintf(" %.0f–%.0f Hz %+.2f", edges[i], edges[i+1], db)
			}

			t.Log(line)

			// Measured within 0.40 dB (noise) and 0.27 dB (velvet), the most
			// in the narrow low bands, which hold few bins.
			if !(worst < 0.75) {
				t.Errorf("%v, %v: a band is %.2f dB off the mean power per Hz", tail, carrier, worst)
			}
		}
	}
}

// TestCrossfade checks the transition at the mixing time. The pulses of the
// carrier before it are sparse: in every millisecond up to 40 ms at most
// twice the number that the density (t/t_mix)² of the full grid gives, plus
// 3, and from the mixing time on the full grid. The band filters ring, so
// no sample of the response is exactly zero once a pulse has passed; the
// pulses are counted where they are made. And the short-time energy of
// every octave band, divided by its envelope, does not step at the mixing
// time: the energy of the 20 ms after it over that of the 20 ms before it,
// pooled over energySeeds seeds and two channels, is within 1 dB of 0 dB.
func TestCrossfade(t *testing.T) {
	t.Parallel()

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		checkPulseDensity(t, tail)
		checkEnergyStep(t, tail)
	}
}

// checkPulseDensity counts the pulses of the carrier per millisecond.
func checkPulseDensity(t *testing.T, tail Tail) {
	t.Helper()

	cfg, err := resolve(Params{SampleRate: testRate, T60: []float64{1}, DRR: 0}, Options{Tail: tail, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}

	g, err := cfg.grid(0)
	if err != nil {
		t.Fatal(err)
	}

	ms := testRate / 1000
	counts := make([]int, cfg.render/ms+1)

	for _, n := range g.positions {
		counts[n/ms]++
	}

	full := float64(ms) // pulses per ms of the full grid
	if tail == TailVelvet {
		full = VelvetDensity / 1000
	}

	line := fmt.Sprintf("%v: pulses per ms at", tail)
	for _, at := range []int{5, 10, 20, 30, 40, 49, 50, 60, 100} {
		line += fmt.Sprintf(" %d ms %d,", at, counts[at])
	}

	t.Log(line)

	for k := 5; k < 100; k++ {
		expected := full * math.Min(1, math.Pow((float64(k)+0.5)/(1000*DefaultMixingTime), 2))

		switch {
		case k < 40 && !(float64(counts[k]) <= 2*expected+3):
			t.Errorf("%v: %d pulses in ms %d, want sparse: at most %.1f", tail, counts[k], k, 2*expected+3)
		case k >= 50 && tail == TailNoise && counts[k] != ms:
			t.Errorf("%v: %d pulses in ms %d, want every sample", tail, counts[k], k)
		case k >= 50 && tail == TailVelvet && math.Abs(float64(counts[k])-full) > 1:
			t.Errorf("%v: %d pulses in ms %d, want %g ± 1", tail, counts[k], k, full)
		}
	}
}

// energySeeds is the number of seeds over which checkEnergyStep pools the
// energy. In the 63 Hz band 20 ms hold about one independent value per
// seed, and the step pooled over 40 seeds scatters with a standard
// deviation of 0.55 dB between groups of seeds, for octave and for
// third-octave bands alike (10 groups of 40 seeds, NoCalibration, in a
// probe outside this repository): before the third-octave bands it read
// +0.30 dB (noise) and +0.47 dB (velvet) over seeds 0 to 39 but up to
// 1.45 dB in another group; over 400 seeds it reads +0.44 dB and +0.55 dB
// with octave bands and +0.78 dB and +0.87 dB with third-octave bands, whose
// narrower filters build up more slowly in the sparse early part. Seeds 0
// to 39 alone read +1.34 dB with third-octave bands.
const energySeeds = 400

// checkEnergyStep compares the short-time energy of every octave band in
// the 20 ms before and after the mixing time, each sample divided by the
// energy envelope of its band, summed over energySeeds seeds and both
// channels.
func checkEnergyStep(t *testing.T, tail Tail) {
	t.Helper()

	const window = 0.02

	t60 := 1.0
	mix := int(DefaultMixingTime * testRate)
	w := int(window * testRate)
	bands := octaves(testRate).NumBands()
	before := make([][]float64, energySeeds)
	after := make([][]float64, energySeeds)

	parallel(energySeeds, func(seed int) {
		h, err := Synthesize(Params{SampleRate: testRate, T60: []float64{t60}, DRR: 0}, Options{Tail: tail, Channels: 2, Seed: int64(seed)})
		if err != nil {
			t.Error(err)

			return
		}

		octave := octaves(testRate)
		before[seed], after[seed] = make([]float64, bands), make([]float64, bands)

		for _, x := range h.Channels {
			for b, y := range octave.ProcessBlock(x) {
				for n := mix - w; n < mix+w; n++ {
					e := y[n] * y[n] * math.Exp(6*math.Ln10*float64(n)/(t60*testRate))
					if n < mix {
						before[seed][b] += e
					} else {
						after[seed][b] += e
					}
				}
			}

			octave.Reset()
		}
	})

	if t.Failed() {
		return
	}

	line := fmt.Sprintf("%v: energy after/before the mixing time over %d seeds, dB:", tail, energySeeds)
	worst := 0.0

	for b := range bands {
		sb, sa := 0.0, 0.0
		for seed := range energySeeds {
			sb += before[seed][b]
			sa += after[seed][b]
		}

		db := 10 * math.Log10(sa/sb)
		worst = math.Max(worst, math.Abs(db))
		line += fmt.Sprintf(" %+.2f", db)
	}

	t.Log(line)

	// See energySeeds for what was measured.
	if !(worst < 1) {
		t.Errorf("%v: the energy of a band steps by %.2f dB at the mixing time", tail, worst)
	}
}

// TestStereo checks that both channels of a stereo response meet the
// normalisation and the DRR, and that their tails are decorrelated: the
// largest normalised cross-correlation over all lags is small.
func TestStereo(t *testing.T) {
	t.Parallel()

	an := mir.NewAnalyzer(testRate)

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		p := Params{SampleRate: testRate, T60: []float64{1}, DRR: 3, PreDelay: 100}
		h := synthesize(t, p, Options{Tail: tail, Channels: 2, Seed: 11})
		checkNormalisation(t, fmt.Sprintf("stereo %v", tail), h, p, 2)

		for c, x := range h.Channels {
			got, err := an.DRR(x, mir.DefaultDRRWindowMs)
			if err != nil || math.Abs(got-p.DRR) > 1e-9 {
				t.Errorf("stereo %v, channel %d: DRR %v dB, error %v", tail, c, got, err)
			}
		}

		for _, part := range []struct {
			name  string
			from  int
			limit float64
		}{
			// Measured 0.0432 (noise) and 0.0424 (velvet).
			{"tails from the mixing time on", p.PreDelay + int(DefaultMixingTime*testRate), 0.06},
			// Measured 0.0375 and 0.0857: the sparse early pulses carry
			// much energy in few samples, the more so for the velvet grid.
			{"responses after the direct path", p.PreDelay + 1, 0.12},
		} {
			peak, at := crossCorrelationPeak(t, h.Channels[0][part.from:], h.Channels[1][part.from:])
			t.Logf("stereo %v, %s: largest |normalised cross-correlation| %.4f at lag %d", tail, part.name, peak, at)

			if !(peak < part.limit) {
				t.Errorf("stereo %v, %s: correlate by %.4f at lag %d, want below %g", tail, part.name, peak, at, part.limit)
			}
		}
	}
}

// crossCorrelationPeak returns the largest magnitude of the normalised
// cross-correlation of a and b over all lags, and its lag.
func crossCorrelationPeak(t *testing.T, a, b []float64) (float64, int) {
	t.Helper()

	r, err := conv.CorrelateNormalized(a, b)
	if err != nil {
		t.Fatal(err)
	}

	peak, at := 0.0, 0

	for i, v := range r {
		if math.Abs(v) > peak {
			peak, at = math.Abs(v), i-(len(b)-1)
		}
	}

	return peak, at
}

// TestGap checks that the response is zero between the direct path and the
// gap, and logs when the first reflection, the first sample that is not
// zero, arrives.
func TestGap(t *testing.T) {
	t.Parallel()

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		for _, gap := range []float64{0, 0.0026, 0.02} {
			var first []float64

			for seed := range 20 {
				p := Params{SampleRate: testRate, T60: []float64{1}, DRR: 0, PreDelay: 50}
				h := synthesize(t, p, Options{Tail: tail, Gap: gap, Seed: int64(seed)})
				x := h.Channels[0]

				want := DefaultGap
				if gap != 0 {
					want = gap
				}

				g := int(math.Round(want * testRate))
				for n := p.PreDelay + 1; n < p.PreDelay+g; n++ {
					if x[n] != 0 {
						t.Fatalf("%v, gap %g s, seed %d: sample %d after the direct path is %v, want 0 before the gap", tail, want, seed, n-p.PreDelay, x[n])
					}
				}

				n := p.PreDelay + g
				for n < len(x) && x[n] == 0 {
					n++
				}

				first = append(first, 1000*float64(n-p.PreDelay-g)/testRate)
			}

			t.Logf("%v, gap %g s: first reflection %.2f … %.2f ms after the gap, median %.2f ms (20 seeds)",
				tail, gap, slices.Min(first), slices.Max(first), median(first))
		}
	}
}

// median returns the median of x.
func median(x []float64) float64 {
	s := slices.Clone(x)
	sort.Float64s(s)

	return s[len(s)/2]
}

// TestReproducible checks that equal inputs give equal samples and another
// seed other samples.
func TestReproducible(t *testing.T) {
	t.Parallel()

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		p := Params{SampleRate: testRate, T60: tilted, DRR: 0, PreDelay: 10}
		o := Options{Tail: tail, Channels: 2, Seed: 5}
		a, b := synthesize(t, p, o), synthesize(t, p, o)
		o.Seed = 6
		c := synthesize(t, p, o)

		for ch := range a.Channels {
			if !slices.Equal(a.Channels[ch], b.Channels[ch]) {
				t.Errorf("%v, channel %d: equal inputs give other samples", tail, ch)
			}

			if slices.Equal(a.Channels[ch][11:], c.Channels[ch][11:]) {
				t.Errorf("%v, channel %d: another seed gives the same samples", tail, ch)
			}
		}

		if slices.Equal(a.Channels[0][11:], a.Channels[1][11:]) {
			t.Errorf("%v: both channels are equal", tail)
		}
	}
}

// TestRejects checks that every invalid parameter and option is an error
// that names it.
func TestRejects(t *testing.T) {
	t.Parallel()

	ok := Params{SampleRate: testRate, T60: []float64{1}, DRR: 0}
	with := func(f func(p *Params)) Params {
		p := ok
		p.T60 = slices.Clone(ok.T60)
		f(&p)

		return p
	}

	for name, tc := range map[string]struct {
		p    Params
		o    Options
		want string
	}{
		"sample rate zero":     {with(func(p *Params) { p.SampleRate = 0 }), Options{}, "sample rate 0 Hz"},
		"sample rate negative": {with(func(p *Params) { p.SampleRate = -48000 }), Options{}, "sample rate -48000 Hz"},
		"sample rate too low":  {with(func(p *Params) { p.SampleRate = 170 }), Options{}, "no octave band"},
		"no T60":               {with(func(p *Params) { p.T60 = nil }), Options{}, "T60 needs 1 or 8 values"},
		"T60 count":            {with(func(p *Params) { p.T60 = []float64{1, 2} }), Options{}, "T60 needs 1 or 8 values at 48000 Hz, got 2"},
		"T60 zero":             {with(func(p *Params) { p.T60 = []float64{0} }), Options{}, "T60 of 0 s in band 0"},
		"T60 negative":         {with(func(p *Params) { p.T60 = []float64{1, 1, 1, -1, 1, 1, 1, 1} }), Options{}, "T60 of -1 s in band 3"},
		"T60 NaN":              {with(func(p *Params) { p.T60 = []float64{math.NaN()} }), Options{}, "T60 of NaN s"},
		"T60 infinite":         {with(func(p *Params) { p.T60 = []float64{math.Inf(1)} }), Options{}, "T60 of +Inf s"},
		"T60 too long":         {with(func(p *Params) { p.T60 = []float64{61} }), Options{}, "longer than the 60 s"},
		"DRR NaN":              {with(func(p *Params) { p.DRR = math.NaN() }), Options{}, "DRR of NaN dB"},
		"DRR −Inf":             {with(func(p *Params) { p.DRR = math.Inf(-1) }), Options{}, "DRR of -Inf dB"},
		"pre-delay":            {with(func(p *Params) { p.PreDelay = -1 }), Options{}, "pre-delay of -1 samples"},
		"pre-delay too long":   {with(func(p *Params) { p.PreDelay = 61 * testRate }), Options{}, "pre-delay of 2928000 samples is longer"},
		"T60 below a sample":   {with(func(p *Params) { p.T60 = []float64{1e-6} }), Options{}, "T60 of 1e-06 s in band 0 is shorter than one sample"},
		"DRR too large":        {with(func(p *Params) { p.DRR = 4000 }), Options{}, "DRR of 4000 dB leaves no tail"},
		"velvet at 4 kHz":      {Params{SampleRate: 4000, T60: []float64{1}}, Options{Tail: TailVelvet}, "needs a sample rate of at least 5000 Hz, got 4000 Hz"},
		"tail":                 {ok, Options{Tail: 2}, "tail 2 is not a Tail"},
		"carrier":              {ok, Options{Carrier: -1}, "carrier -1 is not a Carrier"},
		"resolution":           {ok, Options{Resolution: 2}, "resolution 2 is not a Resolution"},
		"calibration negative": {ok, Options{Calibration: -2}, "-2 calibration passes, want 1 to 16, 0 for the default or -1 for none"},
		"calibration too many": {ok, Options{Calibration: 17}, "17 calibration passes"},
		"channels negative":    {ok, Options{Channels: -1}, "-1 channels"},
		"channels three":       {ok, Options{Channels: 3}, "3 channels"},
		"gap negative":         {ok, Options{Gap: -0.001}, "gap of -0.001 s"},
		"gap NaN":              {ok, Options{Gap: math.NaN()}, "gap of NaN s"},
		"gap infinite":         {ok, Options{Gap: math.Inf(1)}, "gap of +Inf s"},
		"gap in the window":    {ok, Options{Gap: 0.0025}, "gap of 0.0025 s is 120 samples, not more than the 120 samples"},
		"gap too long":         {ok, Options{Gap: 100}, "gap of 100 s"},
		"mixing time negative": {ok, Options{MixingTime: -1}, "mixing time of -1 s"},
		"mixing time NaN":      {ok, Options{MixingTime: math.NaN()}, "mixing time of NaN s"},
		"mixing time too long": {ok, Options{MixingTime: 100}, "mixing time of 100 s"},
		"mixing before gap":    {ok, Options{MixingTime: 0.004, Gap: 0.005}, "mixing time of 0.004 s must be later than the gap of 0.005 s"},
		"decay negative":       {ok, Options{DecayDB: -60}, "decay of -60 dB"},
		"decay infinite":       {ok, Options{DecayDB: math.Inf(1)}, "decay of +Inf dB"},
		"decay too long":       {ok, Options{DecayDB: 4000}, "decay of 4000 dB"},
	} {
		h, err := Synthesize(tc.p, tc.o)
		if h != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: response %v, error %v; want an error containing %q", name, h != nil, err, tc.want)
		}
	}
}

// TestKurtosis logs the excess kurtosis per octave band of the tail, for
// both tails and both carriers: each band signal of the response, divided
// by its envelope, from 0.1 s to 1.5 s after the direct path (T60 3 s, 10
// seeds pooled). Gaussian noise has 0, a sinusoid −1.5.
func TestKurtosis(t *testing.T) {
	t.Parallel()

	const t60 = 3.0

	octave := octaves(testRate)
	from, to := testRate/10, 3*testRate/2

	for _, tail := range []Tail{TailNoise, TailVelvet} {
		for _, carrier := range []Carrier{CarrierEqualised, CarrierPlain} {
			m2 := make([]float64, octave.NumBands())
			m4 := make([]float64, octave.NumBands())
			count := 0.0

			for seed := range 10 {
				h := synthesize(t, Params{SampleRate: testRate, T60: []float64{t60}, DRR: 0}, Options{Tail: tail, Carrier: carrier, Seed: int64(seed)})

				for b, y := range octave.ProcessBlock(h.Channels[0]) {
					for n := from; n < to; n++ {
						v := y[n] * math.Exp(3*math.Ln10*float64(n)/(t60*testRate))
						m2[b] += v * v
						m4[b] += v * v * v * v
					}
				}

				octave.Reset()

				count += float64(to - from)
			}

			line := fmt.Sprintf("%-6v %-9v excess kurtosis per band:", tail, carrier)

			for b := range m2 {
				v := m2[b] / count
				k := (m4[b]/count)/(v*v) - 3
				if math.IsNaN(k) {
					t.Errorf("%v, %v, band %d: kurtosis NaN", tail, carrier, b)
				}

				line += fmt.Sprintf(" %+.2f", k)
			}

			t.Log(line)
		}
	}
}

// TestCost logs the time and the allocations of one mono synthesis of 3 s
// at 48 kHz with the defaults, without calibration, and with octave bands
// and without calibration, the construction before the third-octave bands
// (see also BenchmarkSynthesize).
func TestCost(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}

	p := Params{SampleRate: testRate, T60: []float64{3}, DRR: 0}

	for _, o := range []Options{{}, {Calibration: NoCalibration}, {Resolution: ResolutionOctave, Calibration: NoCalibration}} {
		start := time.Now()
		allocs := testing.AllocsPerRun(3, func() {
			if _, err := Synthesize(p, o); err != nil {
				t.Fatal(err)
			}
		})

		t.Logf("one mono synthesis of 3 s at 48 kHz, %v bands, %d calibration passes: %.0f ms, %.0f allocations (4 runs)",
			o.Resolution, max(0, cmpOr(o.Calibration, DefaultCalibrationPasses)), float64(time.Since(start).Milliseconds())/4, allocs)
	}
}

// cmpOr returns v, or def where v is 0.
func cmpOr(v, def int) int {
	if v == 0 {
		return def
	}

	return v
}

func BenchmarkSynthesize(b *testing.B) {
	for _, tail := range []Tail{TailNoise, TailVelvet} {
		b.Run(tail.String(), func(b *testing.B) {
			p := Params{SampleRate: testRate, T60: []float64{3}, DRR: 0}
			b.ReportAllocs()

			for b.Loop() {
				if _, err := Synthesize(p, Options{Tail: tail}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	b.Run("noise/no-calibration", func(b *testing.B) {
		p := Params{SampleRate: testRate, T60: []float64{3}, DRR: 0}
		b.ReportAllocs()

		for b.Loop() {
			if _, err := Synthesize(p, Options{Calibration: NoCalibration}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
