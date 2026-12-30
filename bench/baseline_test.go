package bench

import (
	"bytes"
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
)

// baselines returns the three estimators of docs/decisions.md item 1.3: the floor, the
// ceiling of a method told the source, and the ceiling of a parametric
// method told the room.
func baselines() []Estimator {
	return []Estimator{TrivialSplit{}, OracleSource{}, OracleParams{}}
}

// baselineGrid is the table of both baselines on every scenario of Grid.
type baselineGrid struct {
	// Table has the rows in the order of Run: scenario by scenario, the
	// estimators in the order of baselines.
	Table *metrics.Table
	// Wall is the wall time of estimating and scoring, without rendering.
	Wall time.Duration
	// byName maps estimator and scenario to the row.
	byName map[string]map[string]*metrics.Row
}

var (
	baselineOnce   sync.Once
	baselineScored *baselineGrid
)

// baselineRows scores both baselines on the shared cases of gridCases, once
// per test binary, the way Run does (scoreEstimator with the default
// options), as many at a time as there are processors. Every test that
// reads the scores of the baselines on Grid reads this one table.
func baselineRows(t *testing.T) *baselineGrid {
	t.Helper()

	cases := gridCases(t)

	baselineOnce.Do(func() {
		estimators := baselines()
		rows := make([]metrics.Row, len(cases)*len(estimators))
		slots := make(chan struct{}, runtime.GOMAXPROCS(0))
		start := time.Now()

		var wg sync.WaitGroup

		for i := range cases {
			for j, e := range estimators {
				slots <- struct{}{}

				wg.Go(func() {
					defer func() { <-slots }()

					g := &cases[i]
					row := metrics.Row{Estimator: e.Name(), Scenario: g.Scenario.Name}

					report, err := scoreEstimator(e, g.Case, g.Case.Truth())
					if err != nil {
						row.Err = err.Error()
					} else {
						row.Report = report
					}

					rows[i*len(estimators)+j] = row
				})
			}
		}

		wg.Wait()

		scored := &baselineGrid{Table: &metrics.Table{Rows: rows}, Wall: time.Since(start), byName: map[string]map[string]*metrics.Row{}}

		for i := range rows {
			r := &rows[i]
			if scored.byName[r.Estimator] == nil {
				scored.byName[r.Estimator] = map[string]*metrics.Row{}
			}

			scored.byName[r.Estimator][r.Scenario] = r
		}

		baselineScored = scored
	})

	return baselineScored
}

// report returns the report of an estimator on a scenario and fails the
// test if the row holds an error.
func (b *baselineGrid) report(t *testing.T, estimator, scenario string) *metrics.Report {
	t.Helper()

	row := b.byName[estimator][scenario]
	if row == nil {
		t.Fatalf("no row for %s on %s", estimator, scenario)
	}

	if row.Report == nil {
		t.Fatalf("%s on %s: %s", estimator, scenario, row.Err)
	}

	return row.Report
}

// condition returns the name of the scenario without its dry kind: the six
// scenarios of a condition share their impulse response.
func condition(sc Scenario) string {
	return strings.TrimSuffix(sc.Name, "_"+sc.Dry.Kind.String())
}

// scenarioClass groups the conditions of Grid.
func scenarioClass(sc Scenario) string {
	switch {
	case sc.Room != nil && len(sc.Room.Receivers) == 2:
		return "room-stereo"
	case sc.Room != nil:
		return "room-mono"
	case sc.Tail == nil:
		return "control"
	case sc.SNR != gridSNR:
		return fmt.Sprintf("tail-snr%g", sc.SNR)
	default:
		return "tail"
	}
}

// meanAbsT60Error returns the mean magnitude of the finite T60 errors of the
// bands, in %, and the number of bands it is taken over.
func meanAbsT60Error(ch metrics.ChannelReport) (float64, int) {
	sum, n := 0.0, 0

	for _, b := range ch.Bands {
		if isFinite(b.T60.Error) {
			sum += math.Abs(b.T60.Error)
			n++
		}
	}

	if n == 0 {
		return math.NaN(), 0
	}

	return sum / float64(n), n
}

// span collects values and prints their range.
type span []float64

func (s *span) add(v float64) { *s = append(*s, v) }

func (s span) String() string {
	finite := make([]float64, 0, len(s))
	for _, v := range s {
		if isFinite(v) {
			finite = append(finite, v)
		}
	}

	switch {
	case len(s) == 0:
		return "-"
	case len(finite) == 0:
		return fmt.Sprintf("%g", s[0])
	case len(finite) < len(s):
		return fmt.Sprintf("%.2f…%.2f (+%d not finite)", slices.Min(finite), slices.Max(finite), len(s)-len(finite))
	default:
		return fmt.Sprintf("%.2f…%.2f", slices.Min(finite), slices.Max(finite))
	}
}

// TestBaselineTableOnGrid scores both baselines on every scenario of Grid,
// checks that no row holds an error and that no case was changed, and logs
// the table and its summary per scenario class and dry kind. Like
// TestScoreTruthOnGrid it is skipped with -short.
func TestBaselineTableOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	for i := range cases {
		cases[i].checkUnchanged(t)
	}

	if want := len(cases) * len(baselines()); len(b.Table.Rows) != want {
		t.Fatalf("%d rows, want %d", len(b.Table.Rows), want)
	}

	for _, row := range b.Table.Rows {
		if row.Err != "" || row.Report == nil {
			t.Errorf("%s on %s: %q", row.Estimator, row.Scenario, row.Err)
		}
	}

	t.Logf("%d baselines on %d scenarios: %.1f s wall time to estimate and score", len(baselines()), len(cases), b.Wall.Seconds())

	var text bytes.Buffer

	err := b.Table.WriteText(&text)
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("\n%s", text.String())

	type key struct{ estimator, class, kind string }

	type stats struct {
		npm, t60, drr, lsdE, lsdL, lsdES, lsdLS, sisdr, resyn span
	}

	all := map[key]*stats{}

	for i := range cases {
		sc := cases[i].Scenario

		for _, e := range baselines() {
			r := b.report(t, e.Name(), sc.Name)
			k := key{e.Name(), scenarioClass(sc), sc.Dry.Kind.String()}

			if all[k] == nil {
				all[k] = &stats{}
			}

			s := all[k]

			for _, ch := range r.Channels {
				t60, _ := meanAbsT60Error(ch)
				s.npm.add(ch.NPM)
				s.t60.add(t60)
				s.drr.add(ch.DRR.Error)
				s.lsdE.add(ch.LSDEarly)
				s.lsdL.add(ch.LSDLate)
				s.lsdES.add(ch.LSDEarlySmoothed)
				s.lsdLS.add(ch.LSDLateSmoothed)
				s.resyn.add(ch.Resynthesis)
			}

			s.sisdr.add(r.SISDR)
		}
	}

	keys := make([]key, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.estimator != b.estimator {
			return a.estimator > b.estimator
		}

		if a.class != b.class {
			return a.class < b.class
		}

		return a.kind < b.kind
	})

	for _, k := range keys {
		s := all[k]
		t.Logf("%-13s %-12s %-10s NPM %s | |T60 err| %s %% | DRR err %s | LSD early %s, late %s | smoothed early %s, late %s | SI-SDR %s | resyn %s",
			k.estimator, k.class, k.kind, s.npm, s.t60, s.drr, s.lsdE, s.lsdL, s.lsdES, s.lsdLS, s.sisdr, s.resyn)
	}
}

// npmOfDelta returns the NPM in dB that a unit impulse aligned with the
// direct path of h reads: the projection of h on it keeps h[pre], so
// 10·log10(1 − h[pre]²/‖h‖²).
func npmOfDelta(h []float64, pre int) float64 {
	return 10 * math.Log10(1-h[pre]*h[pre]/energy(h))
}

// errorLevel returns 10·log10(‖a − b‖²/‖a‖²), the shorter signal continued
// by zeros.
func errorLevel(a, b []float64) float64 {
	d := 0.0

	for i := range max(len(a), len(b)) {
		var x, y float64
		if i < len(a) {
			x = a[i]
		}

		if i < len(b) {
			y = b[i]
		}

		d += (x - y) * (x - y)
	}

	return 10 * math.Log10(d/energy(a))
}

func TestTrivialSplitEstimate(t *testing.T) {
	t.Parallel()

	for _, sc := range smallScenarios(t) {
		c, err := sc.Generate()
		if err != nil {
			t.Fatal(err)
		}

		before := fingerprint(c)

		est, err := TrivialSplit{}.Estimate(c)
		if err != nil {
			t.Fatal(err)
		}

		// It reads c.Y and c.SampleRate only.
		only, err := TrivialSplit{}.Estimate(&Case{SampleRate: c.SampleRate, Y: c.Y})
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(only.S, est.S) || !slices.Equal(only.PreDelay, est.PreDelay) || len(only.H) != len(est.H) {
			t.Errorf("%s: the estimate depends on more than c.Y and c.SampleRate", sc.Name)
		}

		if &est.S[0] != &c.Y[0][0] || len(est.S) != len(c.Y[0]) {
			t.Errorf("%s: ŝ is not y of channel 0", sc.Name)
		}

		if len(est.H) != len(c.Y) || len(est.PreDelay) != len(c.Y) {
			t.Fatalf("%s: %d responses and %d pre-delays for %d channels", sc.Name, len(est.H), len(est.PreDelay), len(c.Y))
		}

		for ch, h := range est.H {
			if len(h) != c.SampleRate || h[0] != 1 || energy(h) != 1 || est.PreDelay[ch] != 0 {
				t.Errorf("%s, channel %d: ĥ of %d samples, h[0] = %g, energy %g, pre-delay %d; want a unit impulse at 0 in %d samples",
					sc.Name, ch, len(h), h[0], energy(h), est.PreDelay[ch], c.SampleRate)
			}
		}

		r, err := metrics.Score(c.Truth(), est, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		if fingerprint(c) != before {
			t.Errorf("%s: the case was changed", sc.Name)
		}

		// ŝ * δ is y itself: the convolution leaves its rounding.
		if !(r.Channels[0].Resynthesis < -250) {
			t.Errorf("%s: re-synthesis error %g dB, want below −250 dB", sc.Name, r.Channels[0].Resynthesis)
		}

		for ch, cr := range r.Channels {
			h, pre := c.H.Channels[ch], c.H.PreDelay[ch]

			if cr.PreDelayError != -pre {
				t.Errorf("%s, channel %d: pre-delay error %d, want %d", sc.Name, ch, cr.PreDelayError, -pre)
			}

			want := npmOfDelta(h, pre)
			if !(math.Abs(cr.NPM-want) < 1e-9) && !(math.IsInf(want, -1) && math.IsInf(cr.NPM, -1)) {
				t.Errorf("%s, channel %d: NPM %g dB, want 10·log10(1 − h[pre]²/‖h‖²) = %g dB", sc.Name, ch, cr.NPM, want)
			}

			// The decay times of ĥ are those of the octave filter, and
			// they are marked; those of a true response are not.
			for _, b := range cr.Bands {
				if b.T60.Estimate != b.FilterT60 || !b.T60FilterLimited.Estimate || !b.EDTFilterLimited.Estimate {
					t.Errorf("%s, channel %d, %.0f Hz: T60 of ĥ %g s against the filter's %g s, marks %v and %v; want equal and marked",
						sc.Name, ch, b.CenterFreq, b.T60.Estimate, b.FilterT60, b.T60FilterLimited, b.EDTFilterLimited)
				}
			}

			if !math.IsNaN(cr.LSDLate) || !math.IsNaN(cr.LSDLateSmoothed) {
				t.Errorf("%s, channel %d: late LSD %g and %g dB, want NaN: δ has no late part", sc.Name, ch, cr.LSDLate, cr.LSDLateSmoothed)
			}
		}

		// Channel 1 of a stereo case: its re-synthesis is y of channel 0
		// against y of channel 1.
		if len(c.Y) == 2 {
			want := errorLevel(c.Y[1], c.Y[0])
			got := r.Channels[1].Resynthesis

			t.Logf("%s, channel 1: re-synthesis error %.4f dB (y of channel 0 against y of channel 1: %.4f dB), NPM %.3f dB, pre-delay error %d",
				sc.Name, got, want, r.Channels[1].NPM, r.Channels[1].PreDelayError)

			if !(math.Abs(got-want) < 1e-6) {
				t.Errorf("%s, channel 1: re-synthesis error %g dB, want %g dB", sc.Name, got, want)
			}
		}
	}
}

func TestTrivialSplitRejects(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		c    *Case
		want string
	}{
		"nil case":       {nil, "the case is nil"},
		"no observation": {&Case{SampleRate: testRate}, "no observation"},
		"empty channel":  {&Case{SampleRate: testRate, Y: [][]float64{{}}}, "no observation"},
		"no sample rate": {&Case{Y: [][]float64{{1}}}, "sample rate 0"},
	} {
		est, err := (TrivialSplit{}).Estimate(tc.c)
		if err == nil || est != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: estimate %v and error %v, want an error about %q", name, est, err, tc.want)
		}
	}
}

func TestOracleSourceEstimate(t *testing.T) {
	t.Parallel()

	for _, sc := range smallScenarios(t) {
		c, err := sc.Generate()
		if err != nil {
			t.Fatal(err)
		}

		before := fingerprint(c)

		est, err := OracleSource{}.Estimate(c)
		if err != nil {
			t.Fatal(err)
		}

		// It reads c.S, c.Y and c.Noise, not c.H.
		blind := *c
		blind.H = nil

		again, err := OracleSource{}.Estimate(&blind)
		if err != nil {
			t.Fatal(err)
		}

		if &est.S[0] != &c.S[0] || len(est.S) != len(c.S) {
			t.Errorf("%s: ŝ is not s", sc.Name)
		}

		if len(est.H) != len(c.Y) || len(est.PreDelay) != len(c.Y) {
			t.Fatalf("%s: %d responses and %d pre-delays for %d channels", sc.Name, len(est.H), len(est.PreDelay), len(c.Y))
		}

		for ch, h := range est.H {
			if !slices.Equal(h, again.H[ch]) || est.PreDelay[ch] != again.PreDelay[ch] {
				t.Errorf("%s, channel %d: the estimate depends on c.H", sc.Name, ch)
			}

			// The length conv.Deconvolve returns, len(y) − len(s) + 1, is
			// that of h in the bench, and the largest sample is the direct
			// path.
			if len(h) != c.H.Len() || est.PreDelay[ch] != c.H.PreDelay[ch] {
				t.Errorf("%s, channel %d: ĥ of %d samples with the pre-delay %d, want %d and %d",
					sc.Name, ch, len(h), est.PreDelay[ch], c.H.Len(), c.H.PreDelay[ch])
			}
		}

		if fingerprint(c) != before {
			t.Errorf("%s: the case was changed", sc.Name)
		}
	}
}

// TestOracleSourceWithoutNoise checks the noise floor of the Wiener filter:
// without noise, deconvolution by the true s recovers h up to the rounding,
// also where s is band limited and its spectrum is tiny but not zero.
func TestOracleSourceWithoutNoise(t *testing.T) {
	t.Parallel()

	for _, kind := range DryKinds() {
		sc := tailScenario(kind, math.Inf(1))

		c, err := sc.Generate()
		if err != nil {
			t.Fatal(err)
		}

		est, err := OracleSource{}.Estimate(c)
		if err != nil {
			t.Fatal(err)
		}

		r, err := metrics.Score(c.Truth(), est, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		t.Logf("%-10s without noise: NPM %.1f dB, direct sample %.6f", kind, r.Channels[0].NPM, est.H[0][est.PreDelay[0]])

		// Measured: −300.7 dB for the impulses, −170.1 to −168.3 dB for
		// notes and chirps, whose spectrum is smallest outside their band,
		// and −267.0 to −262.2 dB for the rest.
		if !(r.Channels[0].NPM < -150) {
			t.Errorf("%s without noise: NPM %g dB, want below −150 dB", kind, r.Channels[0].NPM)
		}
	}
}

func TestOracleSourceRejects(t *testing.T) {
	t.Parallel()

	quiet := [][]float64{{0, 0}}

	for name, tc := range map[string]struct {
		c    *Case
		want string
	}{
		"nil case":          {nil, "the case is nil"},
		"no dry signal":     {&Case{Y: [][]float64{{1, 2}}, Noise: quiet}, "no dry signal"},
		"no observation":    {&Case{S: []float64{1}}, "no observation"},
		"noise channels":    {&Case{S: []float64{1}, Y: [][]float64{{1, 2}}}, "0 noise channels and 1 observed"},
		"silent source":     {&Case{S: []float64{0, 0}, Y: [][]float64{{1, 2}}, Noise: quiet}, "has the energy 0"},
		"source not finite": {&Case{S: []float64{math.NaN()}, Y: [][]float64{{1, 2}}, Noise: quiet}, "has the energy NaN"},
		"short y":           {&Case{S: []float64{1, 1, 1}, Y: [][]float64{{1, 2}}, Noise: quiet}, "fewer than the 3 of s"},
		"all noise":         {&Case{S: []float64{1}, Y: [][]float64{{1, 2}}, Noise: [][]float64{{1, 2}}}, "no energy above its noise"},
		"silent y":          {&Case{S: []float64{1}, Y: [][]float64{{0, 0}}, Noise: quiet}, "no energy above its noise"},
	} {
		est, err := (OracleSource{}).Estimate(tc.c)
		if err == nil || est != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: estimate %v and error %v, want an error about %q", name, est, err, tc.want)
		}
	}
}

// TestOracleSourceWienerConstant checks that the Wiener constant of the
// formula sits near the optimum: a tenth of it or ten times it gives a worse
// NPM on the impulse train, which excites every frequency, at every SNR of
// Grid. Measured with λ/10, λ and 10·λ: −9.96, −10.83 and −8.55 dB at 10 dB
// SNR, −34.99, −36.08 and −33.26 dB at 40 dB, and −54.38, −54.45 and
// −53.93 dB at 60 dB, where the noise matters least.
func TestOracleSourceWienerConstant(t *testing.T) {
	t.Parallel()

	for _, snr := range []float64{10, 20, 40, 60} {
		c, err := tailScenario(DryImpulses, snr).Generate()
		if err != nil {
			t.Fatal(err)
		}

		npm := map[float64]float64{}

		for _, scale := range []float64{0.1, 1, 10} {
			est, err := oracleEstimate(c, scale)
			if err != nil {
				t.Fatal(err)
			}

			r, err := metrics.Score(c.Truth(), est, metrics.Options{})
			if err != nil {
				t.Fatal(err)
			}

			npm[scale] = r.Channels[0].NPM
		}

		t.Logf("SNR %2g dB: NPM %.2f dB with λ/10, %.2f dB with λ, %.2f dB with 10·λ", snr, npm[0.1], npm[1], npm[10])

		if !(npm[1] < npm[0.1]) || !(npm[1] < npm[10]) {
			t.Errorf("SNR %g dB: NPM %.2f dB with λ, %.2f and %.2f dB with λ/10 and 10·λ; want the lowest with λ", snr, npm[1], npm[0.1], npm[10])
		}
	}
}

// TestBaselinesInRun runs both baselines through Run, which calls them
// concurrently, on the small scenarios.
func TestBaselinesInRun(t *testing.T) {
	t.Parallel()

	scenarios := smallScenarios(t)

	table, err := Run(baselines(), scenarios)
	if err != nil {
		t.Fatal(err)
	}

	if len(table.Rows) != len(scenarios)*len(baselines()) {
		t.Fatalf("%d rows, want %d", len(table.Rows), len(scenarios)*len(baselines()))
	}

	for _, row := range table.Rows {
		if row.Report == nil {
			t.Errorf("%s on %s: %s", row.Estimator, row.Scenario, row.Err)
		}
	}
}

// TestTrivialSplitOnGrid pins the scores of the floor on Grid. They follow
// from ĥ = δ and ŝ = y with no room for chance: the re-synthesis is exact,
// the NPM is that of a unit impulse against h, and the decay times are those
// of the octave filter.
func TestTrivialSplitOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	sisdr := map[string]*span{}
	conditions := []string{}
	worstModel := 0.0

	var bandErrors span

	for i := range cases {
		c, sc := cases[i].Case, cases[i].Scenario
		r := b.report(t, TrivialSplit{}.Name(), sc.Name)

		// ŝ * δ is y: what is left is the rounding of the FFT convolution.
		// Measured −308.93 … −308.45 dB.
		if !(r.Channels[0].Resynthesis < -300) {
			t.Errorf("%s: re-synthesis error %g dB, want below −300 dB", sc.Name, r.Channels[0].Resynthesis)
		}

		for ch, cr := range r.Channels {
			h, pre := c.H.Channels[ch], c.H.PreDelay[ch]

			if cr.PreDelayError != -pre {
				t.Errorf("%s, channel %d: pre-delay error %d, want %d", sc.Name, ch, cr.PreDelayError, -pre)
			}

			if want := npmOfDelta(h, pre); !(math.Abs(cr.NPM-want) < 1e-9) && !(math.IsInf(want, -1) && math.IsInf(cr.NPM, -1)) {
				t.Errorf("%s, channel %d: NPM %g dB, want 10·log10(1 − h[pre]²/‖h‖²) = %g dB", sc.Name, ch, cr.NPM, want)
			}

			// Every decay time of ĥ is that of the octave filter and
			// marked as such; no true decay time of Grid is marked
			// (docs/decisions.md item 1.4 b). Per band the T60 error reads −99.98 … −80.10 %,
			// the highest at 63 Hz on the tail of 0.3 s, where the filter
			// decays in 0.066 s.
			for _, band := range cr.Bands {
				if band.T60.Estimate != band.FilterT60 || !band.T60FilterLimited.Estimate || !band.EDTFilterLimited.Estimate ||
					band.T60FilterLimited.True || band.EDTFilterLimited.True {
					t.Errorf("%s, channel %d, %.0f Hz: T60 of ĥ %g s against the filter's %g s, marks %+v and %+v",
						sc.Name, ch, band.CenterFreq, band.T60.Estimate, band.FilterT60, band.T60FilterLimited, band.EDTFilterLimited)
				}

				bandErrors.add(band.T60.Error)

				if isFinite(band.T60.True) && !(band.T60.Error < -75) {
					t.Errorf("%s, channel %d, %.0f Hz: T60 error %.2f %%, want below −75 %%", sc.Name, ch, band.CenterFreq, band.T60.Error)
				}
			}

			// A unit impulse has nothing after its direct window.
			if !math.IsInf(cr.DRR.Estimate, 1) || !math.IsNaN(cr.LSDLate) || !math.IsNaN(cr.LSDLateSmoothed) {
				t.Errorf("%s, channel %d: DRR of ĥ %g dB, late LSD %g and %g dB; want +Inf and NaN", sc.Name, ch, cr.DRR.Estimate, cr.LSDLate, cr.LSDLateSmoothed)
			}
		}

		// The SI-SDR of y against s. For the impulse train, whose clicks
		// barely correlate with each other at the lags of h, the projection
		// of y on s keeps the direct path: the SI-SDR is about the energy
		// of the direct sound over that of the rest of y, reverberation and
		// noise.
		if sc.Dry.Kind == DryImpulses {
			rest := slices.Clone(c.Y[0])
			for k, v := range c.S {
				rest[k+c.H.PreDelay[0]] -= v
			}

			model := 10 * math.Log10(energy(c.S)/energy(rest))
			worstModel = math.Max(worstModel, math.Abs(r.SISDR-model))

			// Measured within 0.025 dB (in the rooms; 0.003 dB on the tails).
			if !(math.Abs(r.SISDR-model) < 0.05) {
				t.Errorf("%s: SI-SDR %.3f dB, want %.3f dB ± 0.05, the direct sound over the rest of y", sc.Name, r.SISDR, model)
			}
		}

		name := condition(sc)
		if sisdr[name] == nil {
			sisdr[name] = &span{}
			conditions = append(conditions, name)
		}

		sisdr[name].add(r.SISDR)
	}

	t.Logf("impulse train: SI-SDR within %.3f dB of the direct sound over the rest of y", worstModel)
	t.Logf("T60 error per band: %s %%", bandErrors)

	// The SI-SDR of y against s per condition, over the six dry kinds.
	for _, name := range conditions {
		lo, hi := slices.Min(*sisdr[name]), slices.Max(*sisdr[name])
		want, ok := trivialSISDR[name]

		t.Logf("%-38s SI-SDR of y %.2f … %.2f dB", name, lo, hi)

		if !ok {
			t.Errorf("%s: no SI-SDR of y on record", name)

			continue
		}

		if !(math.Abs(lo-want[0]) < 0.1) || !(math.Abs(hi-want[1]) < 0.1) {
			t.Errorf("%s: SI-SDR of y %.2f … %.2f dB, want %.2f … %.2f dB ± 0.1", name, lo, hi, want[0], want[1])
		}
	}
}

// trivialSISDR holds the SI-SDR of y against s in dB, lowest and highest
// over the six dry kinds of each condition of Grid, as measured. For the
// impulse train it is the energy of the direct sound over the rest of y; a
// tonal signal correlates with its own reverberation, so part of that counts
// as s, and part of s counts as distortion. The spread over the dry kinds of
// one condition is up to 12.4 dB in the rooms of 1.1 (the far microphone in
// the live room) and 25.7 dB in the hall of 1.2 s.
var trivialSISDR = map[string][2]float64{
	"tail_t60-0.3s_drr+0dB_snr40dB":   {-3.09, -0.00},
	"tail_t60-0.6s_drr+0dB_snr40dB":   {-4.70, -0.00},
	"tail_t60-1.2s_drr+0dB_snr40dB":   {-3.12, 0.00},
	"tail_t60-2s_drr+0dB_snr40dB":     {-3.89, 0.00},
	"tail_t60-3s_drr+0dB_snr40dB":     {-5.81, -0.00},
	"tail_t60-0.6s_drr-5dB_snr40dB":   {-13.81, -5.00},
	"tail_t60-0.6s_drr+5dB_snr40dB":   {1.73, 5.00},
	"tail_t60-0.6s_drr+10dB_snr40dB":  {6.78, 10.00},
	"tail_t60-0.6s_drr+0dB_snr10dB":   {-4.77, -0.79},
	"tail_t60-0.6s_drr+0dB_snr20dB":   {-3.80, -0.09},
	"tail_t60-0.6s_drr+0dB_snr30dB":   {-6.97, -0.01},
	"tail_t60-0.6s_drr+0dB_snr60dB":   {-2.85, 0.00},
	"tail_t60-tilted_drr+0dB_snr40dB": {-5.67, -0.00},
	"control_snr40dB":                 {40.00, 40.00},
	"room-damped_near-mono_snr40dB":   {3.72, 7.93},
	"room-damped_far-mono_snr40dB":    {-14.95, -5.37},
	"room-damped_far-stereo_snr40dB":  {-9.03, -5.44},
	"room-live_near-mono_snr40dB":     {-3.96, 2.59},
	"room-live_far-mono_snr40dB":      {-22.82, -10.44},
	"room-live_far-stereo_snr40dB":    {-17.06, -11.53},
	"room-t60-1.2s_far-mono_snr40dB":  {-36.58, -10.90},
	"room-t60-2s_far-mono_snr40dB":    {-20.67, -9.53},
	"room-t60-3s_far-mono_snr40dB":    {-22.78, -7.42},
}

// TestOracleSourceOnGrid pins the scores of the ceiling on Grid by dry kind
// and SNR. The impulse train excites every frequency, and the oracle
// recovers h up to the noise. Every other dry signal of Grid is band limited
// (chirps from 100–300 Hz to 3–8 kHz, notes up to 12 harmonics of at most
// 880 Hz), and deconvolution recovers h only in that band: the decay times
// come out right, but the NPM, the DRR and the spectra miss the rest.
func TestOracleSourceOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	// Upper bounds by SNR. The measured values are in the comments.
	type bounds struct {
		npm     float64 // impulse train: NPM of every channel
		t60     float64 // impulse train: mean |T60 error| over the bands, in %
		lsd     float64 // impulse train: smoothed early and late LSD
		lsdBand [2]float64
	}

	bySNR := map[float64]bounds{
		10: {npm: -16, lsd: 2.2, lsdBand: [2]float64{21, 19}},           // −17.82 dB; LSD 1.93, 1.72; band limited 20.16, 18.53
		20: {npm: -24, t60: 3.5, lsd: 0.5, lsdBand: [2]float64{16, 15}}, // −25.44 dB; 3.03 %; 0.35, 0.33; 15.32, 14.46
		30: {npm: -32, t60: 3.5, lsd: 0.2, lsdBand: [2]float64{12, 12}}, // −33.64 dB; 3.06 %; 0.05, 0.05; 11.30, 11.08
		40: {npm: -36, t60: 1, lsd: 0.2, lsdBand: [2]float64{10, 9}},    // −36.99 (the hall of 3 s) … −45.34 dB; 0.82 %; 0.01, 0.17; 9.56, 8.59
		60: {npm: -58, t60: 0.5, lsd: 0.1, lsdBand: [2]float64{5, 5}},   // −61.28 dB; 0.04 %; 0.00, 0.00; 4.71, 4.66
	}

	marked := 0

	defer func() {
		// No decay time of ĥ is marked as limited by the octave filter.
		if marked != 0 {
			t.Errorf("%d bands of ĥ carry the mark of the octave filter, want none", marked)
		}
	}()

	for i := range cases {
		sc := cases[i].Scenario
		r := b.report(t, OracleSource{}.Name(), sc.Name)
		bound, ok := bySNR[sc.SNR]

		if !ok {
			t.Fatalf("%s: no bounds for %g dB SNR", sc.Name, sc.SNR)
		}

		// ŝ = s.
		if !(r.SISDR > 200) {
			t.Errorf("%s: SI-SDR %g dB, want +Inf", sc.Name, r.SISDR)
		}

		if sc.Tail == nil && sc.Room == nil {
			checkOracleControl(t, sc, r)

			continue
		}

		for ch, cr := range r.Channels {
			// The largest sample of ĥ is the direct path in every channel
			// of Grid, so reading the true pre-delay would change nothing.
			if cr.PreDelayError != 0 {
				t.Errorf("%s, channel %d: pre-delay error %d", sc.Name, ch, cr.PreDelayError)
			}

			t60, n := meanAbsT60Error(cr)

			for _, band := range cr.Bands {
				if band.T60FilterLimited.Estimate || band.EDTFilterLimited.Estimate {
					marked++
				}
			}

			if sc.Dry.Kind == DryImpulses {
				checkOracleImpulses(t, sc, ch, cr, t60, n, bound.npm, bound.t60, bound.lsd)

				continue
			}

			// Band limited: the NPM stays within −5.23 … −0.51 dB at
			// every SNR, and the DRR reads −8.05 … −3.86 dB low. The
			// direct impulse of h spreads its energy evenly up to half
			// the sample rate, the reverberation of Grid less so (the
			// tails stop at 11.3 kHz, the walls of the rooms absorb more
			// at high frequencies), so the band that s excites holds a
			// smaller share of the direct sound than of the rest.
			if !(cr.NPM > -5.7 && cr.NPM < 0) {
				t.Errorf("%s, channel %d: NPM %.2f dB, want within −5.7 … 0 dB", sc.Name, ch, cr.NPM)
			}

			if !(cr.DRR.Error > -8.5 && cr.DRR.Error < -3.5) {
				t.Errorf("%s, channel %d: DRR error %.2f dB, want within −8.5 … −3.5 dB", sc.Name, ch, cr.DRR.Error)
			}

			if !(cr.LSDEarlySmoothed < bound.lsdBand[0]) || !(cr.LSDLateSmoothed < bound.lsdBand[1]) {
				t.Errorf("%s, channel %d: smoothed LSD %.2f and %.2f dB, want below %g and %g dB",
					sc.Name, ch, cr.LSDEarlySmoothed, cr.LSDLateSmoothed, bound.lsdBand[0], bound.lsdBand[1])
			}

			// The decay times. At 10 dB SNR the noise in ĥ leaves no
			// band with a decay to measure, except for the chirps (one
			// condition, 4.71 %); the sustained chords lose it at 20 dB.
			// From 30 dB on the mean error is below 6.73 % on the tails
			// and up to 14.50 % in the rooms (the soft notes near the
			// source in the damped room; 9.98 % with algo-acoustics
			// v0.2.0), except for the sustained chords in a room
			// (19.15 %; 21.90 % with v0.2.0).
			limit := 7.5

			switch {
			case sc.SNR == 10 && sc.Dry.Kind != DryChirps, sc.SNR == 20 && sc.Dry.Kind == DrySustained:
				if n != 0 {
					t.Errorf("%s, channel %d: %d bands with a T60, want none", sc.Name, ch, n)
				}

				continue
			case sc.SNR <= 20:
				limit = 5 // 4.77 %
			case sc.Room != nil && sc.Dry.Kind == DrySustained:
				limit = 25
			case sc.Room != nil:
				limit = 16
			}

			if !(t60 < limit) {
				t.Errorf("%s, channel %d: mean |T60 error| %.2f %% over %d bands, want below %g %%", sc.Name, ch, t60, n, limit)
			}
		}
	}
}

// checkOracleImpulses checks the oracle on a scenario with the impulse train.
func checkOracleImpulses(t *testing.T, sc Scenario, ch int, cr metrics.ChannelReport, t60 float64, n int, npm, t60Limit, lsd float64) {
	t.Helper()

	if !(cr.NPM < npm) {
		t.Errorf("%s, channel %d: NPM %.2f dB, want below %g dB", sc.Name, ch, cr.NPM, npm)
	}

	// Measured |DRR error| ≤ 0.16 dB, at 10 dB SNR.
	if !(math.Abs(cr.DRR.Error) < 0.2) {
		t.Errorf("%s, channel %d: DRR error %.3f dB, want within ±0.2 dB", sc.Name, ch, cr.DRR.Error)
	}

	if !(cr.LSDEarlySmoothed < lsd) || !(cr.LSDLateSmoothed < lsd) {
		t.Errorf("%s, channel %d: smoothed LSD %.3f and %.3f dB, want below %g dB", sc.Name, ch, cr.LSDEarlySmoothed, cr.LSDLateSmoothed, lsd)
	}

	// At 10 dB SNR no band has a decay to measure.
	if sc.SNR == 10 {
		if n != 0 {
			t.Errorf("%s, channel %d: %d bands with a T60, want none", sc.Name, ch, n)
		}

		return
	}

	if !(t60 < t60Limit) {
		t.Errorf("%s, channel %d: mean |T60 error| %.2f %% over %d bands, want below %g %%", sc.Name, ch, t60, n, t60Limit)
	}
}

// checkOracleControl checks the oracle on the dry control. There ĥ has one
// sample, len(y) − len(s) + 1, and conv.Deconvolve keeps the first sample of
// the band-limited impulse it computes: 1.0 for the impulse train, 0.21 to
// 0.31 for the band-limited signals. The NPM does not see the scale; the
// LSD and the re-synthesis do.
func checkOracleControl(t *testing.T, sc Scenario, r *metrics.Report) {
	t.Helper()

	cr := r.Channels[0]

	// Measured −346.79 … −323.36 dB.
	if !(cr.NPM < -300) {
		t.Errorf("%s: NPM %g dB, want below −300 dB", sc.Name, cr.NPM)
	}

	// Measured 0.01 dB for the impulse train and 10.08 … 13.62 dB for the
	// rest, where the re-synthesis error is −3.26 … −2.03 dB.
	if sc.Dry.Kind == DryImpulses {
		if !(cr.LSDEarly < 0.1) {
			t.Errorf("%s: early LSD %.3f dB, want below 0.1 dB", sc.Name, cr.LSDEarly)
		}
	} else if !(cr.LSDEarly > 9 && cr.LSDEarly < 15 && cr.Resynthesis > -4) {
		t.Errorf("%s: early LSD %.2f dB and re-synthesis error %.2f dB, want 9 … 15 dB and above −4 dB", sc.Name, cr.LSDEarly, cr.Resynthesis)
	}
}

// TestBaselineMargins pins how far the ceiling is above the floor on Grid,
// and where it is not.
func TestBaselineMargins(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	npmMargin, t60Margin := math.Inf(1), math.Inf(1)
	inverted := 0

	for i := range cases {
		sc := cases[i].Scenario
		if sc.Tail == nil && sc.Room == nil {
			continue
		}

		floor := b.report(t, TrivialSplit{}.Name(), sc.Name)
		ceiling := b.report(t, OracleSource{}.Name(), sc.Name)

		for ch := range floor.Channels {
			f, c := floor.Channels[ch], ceiling.Channels[ch]

			// On the impulse train the oracle is a ceiling of the NPM:
			// at least 14.81 dB below the floor (at 10 dB SNR).
			if sc.Dry.Kind == DryImpulses {
				npmMargin = math.Min(npmMargin, f.NPM-c.NPM)

				if !(f.NPM-c.NPM > 14) {
					t.Errorf("%s, channel %d: NPM %.2f dB against the floor's %.2f dB, want 14 dB below", sc.Name, ch, c.NPM, f.NPM)
				}
			}

			// On band-limited signals it is not: from DRR +5 dB on the
			// floor reads the lower NPM, because most of h is its direct
			// path, which δ has in full.
			if sc.Dry.Kind != DryImpulses && sc.Tail != nil && sc.Tail.DRR >= 5 {
				inverted++

				if !(f.NPM < c.NPM) {
					t.Errorf("%s, channel %d: NPM %.2f dB against the floor's %.2f dB, want the floor lower", sc.Name, ch, c.NPM, f.NPM)
				}
			}

			// The decay times separate the two wherever the oracle has
			// one: at least 77.61 points of mean |T60 error|.
			ft, _ := meanAbsT60Error(f)
			if ct, n := meanAbsT60Error(c); n > 0 {
				t60Margin = math.Min(t60Margin, ft-ct)

				if !(ft-ct > 70) {
					t.Errorf("%s, channel %d: mean |T60 error| %.2f %% against the floor's %.2f %%, want 70 points less", sc.Name, ch, ct, ft)
				}
			}
		}
	}

	t.Logf("impulse train: NPM at least %.2f dB below the floor; mean |T60 error| at least %.2f points below the floor; %d band-limited channels at DRR ≥ +5 dB where the floor has the lower NPM",
		npmMargin, t60Margin, inverted)
}
