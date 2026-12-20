package bench

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

// truthEstimator returns the ground truth itself: the ceiling of every
// score. It is a fixture of these tests, not an estimator of the bench.
type truthEstimator struct{}

func (truthEstimator) Name() string { return "truth" }

func (truthEstimator) Estimate(c *Case) (*metrics.Estimate, error) {
	return &metrics.Estimate{S: c.S, H: c.H.Channels, PreDelay: c.H.PreDelay}, nil
}

// shiftedTruth returns the ground truth with k samples of delay moved from
// the impulse responses into the dry signal. It fails on a case whose direct
// path comes earlier than sample k.
type shiftedTruth struct{ k int }

func (e shiftedTruth) Name() string { return fmt.Sprintf("truth-shifted-%d", e.k) }

func (e shiftedTruth) Estimate(c *Case) (*metrics.Estimate, error) {
	est := &metrics.Estimate{S: append(make([]float64, e.k), c.S...)}

	for ch, h := range c.H.Channels {
		if c.H.PreDelay[ch] < e.k {
			return nil, fmt.Errorf("the pre-delay of %d samples leaves no room for a shift by %d", c.H.PreDelay[ch], e.k)
		}

		est.H = append(est.H, h[e.k:])
		est.PreDelay = append(est.PreDelay, c.H.PreDelay[ch]-e.k)
	}

	return est, nil
}

// monoTruth returns the ground truth of channel 0 only, which is not an
// estimate of a stereo case.
type monoTruth struct{}

func (monoTruth) Name() string { return "truth-mono" }

func (monoTruth) Estimate(c *Case) (*metrics.Estimate, error) {
	return &metrics.Estimate{S: c.S, H: c.H.Channels[:1], PreDelay: c.H.PreDelay[:1]}, nil
}

// noEstimate returns neither an estimate nor an error.
type noEstimate struct{}

func (noEstimate) Name() string { return "nothing" }

func (noEstimate) Estimate(*Case) (*metrics.Estimate, error) { return nil, nil } //nolint:nilnil // the misbehaviour under test

// caseRecorder is the truth estimator, and remembers the case it was given
// for each scenario.
type caseRecorder struct {
	name string
	mu   sync.Mutex
	seen map[string]*Case
}

func (e *caseRecorder) Name() string { return e.name }

func (e *caseRecorder) Estimate(c *Case) (*metrics.Estimate, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.seen == nil {
		e.seen = map[string]*Case{}
	}

	if e.seen[c.Scenario.Name] != nil {
		return nil, errors.New("the scenario was estimated twice")
	}

	e.seen[c.Scenario.Name] = c

	return truthEstimator{}.Estimate(c)
}

// smallScenarios returns a handful of quick scenarios: two tails, the dry
// control and a stereo room.
func smallScenarios(t *testing.T) []Scenario {
	t.Helper()

	impulses := tailScenario(DryImpulses, 30)
	impulses.Name = "tail-impulses"

	notes := tailScenario(DryNotesHard, 20)
	notes.Name = "tail-notes"

	control := tailScenario(DryChirps, 40)
	control.Name, control.Tail = "control", nil

	for _, sc := range Grid() {
		if sc.Room != nil && len(sc.Room.Receivers) == 2 {
			// A copy of the room with few rays, which renders quickly.
			room := *sc.Room
			room.Rays = 200

			sc.Name, sc.Room = "room-stereo", &room
			sc.Dry.Duration = 0.5

			return []Scenario{impulses, notes, control, sc}
		}
	}

	t.Fatal("the grid has no stereo room")

	return nil
}

// sameValue reports whether a and b are the same number, infinities
// included, or both NaN.
func sameValue(a, b float64) bool {
	return a == b || math.IsNaN(a) && math.IsNaN(b)
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// checkTruthAgainstItself checks the report of the true pair (s, h) scored
// against itself: every error that exists is exactly 0, what does not exist
// does not exist on both sides, and a decay time is marked as limited by the
// octave filter on both sides or on neither. It returns the names of the
// values that are not finite and of the bands whose T60 is a T20, and the
// names of the marked decay times, for the summary.
func checkTruthAgainstItself(t *testing.T, c *Case, r *metrics.Report) (undefined, marked []string) {
	t.Helper()

	note := func(name string, v float64) {
		if !isFinite(v) {
			undefined = append(undefined, fmt.Sprintf("%s %g", name, v))
		}
	}

	pair := func(name string, p metrics.Pair) {
		if !sameValue(p.True, p.Estimate) {
			t.Errorf("%s: the truth reads %g and the same response as the estimate %g", name, p.True, p.Estimate)
		}

		switch {
		case isFinite(p.True) && p.Error != 0:
			t.Errorf("%s: error = %g, want exactly 0", name, p.Error)
		case !isFinite(p.True) && !math.IsNaN(p.Error):
			t.Errorf("%s: error = %g for the value %g, want NaN", name, p.Error, p.True)
		}

		note(name, p.True)
	}

	if r.SampleRate != c.SampleRate || len(r.Channels) != len(c.Y) {
		t.Fatalf("report for %d Hz and %d channels, want %d Hz and %d", r.SampleRate, len(r.Channels), c.SampleRate, len(c.Y))
	}

	if !(r.SISDR > 200) {
		t.Errorf("SI-SDR = %g dB, want +Inf or above 200 dB", r.SISDR)
	}

	for i, ch := range r.Channels {
		prefix := ""
		if i > 0 {
			prefix = fmt.Sprintf("ch%d ", i)
		}

		if ch.PreDelayError != 0 || ch.PreDelayErrorMs != 0 {
			t.Errorf("channel %d: pre-delay error = %d samples, %g ms, want 0", i, ch.PreDelayError, ch.PreDelayErrorMs)
		}

		if !(ch.NPM < -200) {
			t.Errorf("channel %d: NPM = %g dB, want below −200 dB", i, ch.NPM)
		}

		if len(ch.Bands) != len(TailBands()) {
			t.Errorf("channel %d: %d bands, want %d", i, len(ch.Bands), len(TailBands()))
		}

		for _, b := range ch.Bands {
			pair(fmt.Sprintf("%sT60 %.0f Hz", prefix, b.CenterFreq), b.T60)
			pair(fmt.Sprintf("%sEDT %.0f Hz", prefix, b.CenterFreq), b.EDT)

			if b.T60TrueFrom != b.T60EstimateFrom || (b.T60TrueFrom == metrics.DecayNone) != math.IsNaN(b.T60.True) {
				t.Errorf("channel %d, %.0f Hz: T60 = %g s taken from %q and %q", i, b.CenterFreq, b.T60.True, b.T60TrueFrom, b.T60EstimateFrom)
			}

			if b.T60TrueFrom == metrics.DecayT20 {
				undefined = append(undefined, fmt.Sprintf("%sT60 %.0f Hz from T20", prefix, b.CenterFreq))
			}

			for _, m := range []struct {
				name  string
				marks metrics.Marks
				value float64
			}{{"T60", b.T60FilterLimited, b.T60.True}, {"EDT", b.EDTFilterLimited, b.EDT.True}} {
				if m.marks.True != m.marks.Estimate {
					t.Errorf("channel %d, %.0f Hz: %s marks %+v for the same response on both sides", i, b.CenterFreq, m.name, m.marks)
				}

				if m.marks.True {
					marked = append(marked, fmt.Sprintf("%s%s %.0f Hz (%.4f s, filter %.4f s)", prefix, m.name, b.CenterFreq, m.value, b.FilterT60))
				}
			}
		}

		pair(prefix+"DRR", ch.DRR)
		pair(prefix+"C50", ch.C50)
		pair(prefix+"C80", ch.C80)

		for _, d := range []struct {
			name  string
			value float64
		}{{"EDC distance", ch.EDCDistance}, {"early LSD", ch.LSDEarly}, {"late LSD", ch.LSDLate}} {
			if d.value != 0 && !math.IsNaN(d.value) {
				t.Errorf("channel %d: %s = %g dB, want exactly 0 or NaN", i, d.name, d.value)
			}

			note(prefix+d.name, d.value)
		}

		for _, d := range []struct {
			name  string
			value float64
		}{{"smoothed early LSD", ch.LSDEarlySmoothed}, {"smoothed late LSD", ch.LSDLateSmoothed}} {
			if d.value != 0 && !math.IsNaN(d.value) {
				t.Errorf("channel %d: %s = %g dB, want exactly 0 or NaN", i, d.name, d.value)
			}

			note(prefix+d.name, d.value)
		}

		// With the true pair, what the re-synthesis leaves is the noise.
		// Without noise it leaves the rounding of two convolutions, which
		// TestScoreTruthWithoutNoise checks.
		want := 10 * math.Log10(energy(c.Noise[i])/energy(c.Y[i]))
		if energy(c.Noise[i]) > 0 && !(math.Abs(ch.Resynthesis-want) <= 0.01) {
			t.Errorf("channel %d: re-synthesis error = %.4f dB, want the noise level %.4f dB ± 0.01", i, ch.Resynthesis, want)
		}
	}

	return undefined, marked
}

// TestScoreTruthOnGrid scores the truth against itself on every scenario of
// the grid. Like TestGridGenerates it renders the whole grid, so it is
// skipped with -short.
func TestScoreTruthOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders the whole grid")
	}

	type result struct {
		condition string
		snr       float64
		resyn     float64
		undefined string
		marked    string
		closest   float64
		closestAt string
	}

	var (
		mu      sync.Mutex
		results []result
	)

	cases := gridCases(t)

	// The group returns when its parallel subtests are done.
	t.Run("grid", func(t *testing.T) {
		for i := range cases {
			g := &cases[i]
			sc, c := g.Scenario, g.Case

			t.Run(sc.Name, func(t *testing.T) {
				t.Parallel()
				defer g.checkUnchanged(t)

				estimate, err := truthEstimator{}.Estimate(c)
				if err != nil {
					t.Fatal(err)
				}

				r, err := metrics.Score(c.Truth(), estimate, metrics.Options{})
				if err != nil {
					t.Fatal(err)
				}

				undefined, marked := checkTruthAgainstItself(t, c, r)

				// The tails of the grid decay from 0.3 s on, 4.5 times the
				// slowest filter (0.066 s at 63 Hz): no band is marked.
				if sc.Tail != nil && len(marked) > 0 {
					t.Errorf("Polack tail: marked as limited by the octave filter: %s", strings.Join(marked, ", "))
				}

				// The decay time closest to the filter's, in filter T60s.
				closest, at := math.Inf(1), ""

				for c, ch := range r.Channels {
					for _, b := range ch.Bands {
						for name, v := range map[string]float64{"T60": b.T60.True, "EDT": b.EDT.True} {
							if ratio := v / b.FilterT60; ratio < closest {
								closest, at = ratio, fmt.Sprintf("channel %d, %s %.0f Hz", c, name, b.CenterFreq)
							}
						}
					}
				}

				mu.Lock()
				defer mu.Unlock()

				results = append(results, result{
					closest:   closest,
					closestAt: at,
					condition: strings.TrimSuffix(sc.Name, "_"+sc.Dry.Kind.String()),
					snr:       sc.SNR,
					resyn:     r.Channels[0].Resynthesis,
					undefined: strings.Join(undefined, ", "),
					marked:    strings.Join(marked, ", "),
				})
			})
		}
	})

	if len(results) != len(Grid()) {
		t.Fatalf("scored %d scenarios, want %d", len(results), len(Grid()))
	}

	// The re-synthesis error of the true pair per SNR of the grid. SNR is
	// the power of the reverberant signal x over that of the noise v, and
	// the error is ‖v‖/‖y‖ with y = x + v, so it reads
	// −10·log10(1 + 10^(SNR/10)) and not −SNR: 0.41 dB less at 10 dB.
	bySNR := map[float64][]float64{}
	for _, r := range results {
		bySNR[r.snr] = append(bySNR[r.snr], r.resyn)
	}

	snrs := make([]float64, 0, len(bySNR))
	for snr := range bySNR {
		snrs = append(snrs, snr)
	}

	sort.Float64s(snrs)

	for _, snr := range snrs {
		values := bySNR[snr]
		model := -10 * math.Log10(1+math.Pow(10, snr/10))
		sum := 0.0

		for _, v := range values {
			sum += v
		}

		t.Logf("SNR %2g dB, %3d scenarios: re-synthesis error of channel 0 %.4f … %.4f dB, mean %.4f dB; −SNR = %g dB; −10·log10(1 + 10^(SNR/10)) = %.4f dB",
			snr, len(values), slices.Min(values), slices.Max(values), sum/float64(len(values)), -snr, model)

		if lo, hi := slices.Min(values), slices.Max(values); math.Abs(lo-model) > 0.05 || math.Abs(hi-model) > 0.05 {
			t.Errorf("SNR %g dB: re-synthesis error %.4f … %.4f dB, want %.4f ± 0.05", snr, lo, hi, model)
		}
	}

	// What does not exist, per condition of the grid (the six dry signals of
	// a condition share one impulse response).
	byCondition := map[string]map[string]int{}
	for _, r := range results {
		if byCondition[r.condition] == nil {
			byCondition[r.condition] = map[string]int{}
		}

		byCondition[r.condition][r.undefined]++
	}

	conditions := make([]string, 0, len(byCondition))
	for name := range byCondition {
		conditions = append(conditions, name)
	}

	sort.Strings(conditions)

	for _, name := range conditions {
		for undefined, n := range byCondition[name] {
			if undefined == "" {
				undefined = "nothing"
			}

			t.Logf("%-32s %d scenarios, not finite or not T30: %s", name, n, undefined)
		}
	}

	// The margin of the mark: the decay time of the grid closest to that of
	// the octave filter.
	closest := results[0]
	for _, r := range results {
		if r.closest < closest.closest {
			closest = r
		}
	}

	t.Logf("closest to the octave filter: %s, %s, %.2f filter T60s (the mark is below %g)",
		closest.condition, closest.closestAt, closest.closest, metrics.FilterLimitFactor)

	// What is marked as limited by the octave filter, per condition.
	marks := map[string]map[string]int{}
	for _, r := range results {
		if marks[r.condition] == nil {
			marks[r.condition] = map[string]int{}
		}

		marks[r.condition][r.marked]++
	}

	for _, name := range conditions {
		for marked, n := range marks[name] {
			if marked == "" {
				marked = "nothing"
			}

			t.Logf("%-32s %d scenarios, limited by the octave filter: %s", name, n, marked)
		}
	}
}

// TestScoreTruthWithoutNoise checks the limit of the re-synthesis error: on
// a case without noise the true pair leaves the rounding of two
// convolutions, or nothing.
func TestScoreTruthWithoutNoise(t *testing.T) {
	t.Parallel()

	for _, sc := range []Scenario{tailScenario(DryNotesHard, math.Inf(1)), tailScenario(DryChirps, math.Inf(1))} {
		if sc.Dry.Kind == DryChirps {
			sc.Tail = nil
		}

		c, err := sc.Generate()
		if err != nil {
			t.Fatal(err)
		}

		estimate, err := truthEstimator{}.Estimate(c)
		if err != nil {
			t.Fatal(err)
		}

		r, err := metrics.Score(c.Truth(), estimate, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		_, _ = checkTruthAgainstItself(t, c, r)
		t.Logf("%s, impulse response of %d samples: re-synthesis error %g dB", sc.Dry.Kind, c.H.Len(), r.Channels[0].Resynthesis)

		if energy(c.Noise[0]) != 0 {
			t.Fatalf("the case has noise of energy %g", energy(c.Noise[0]))
		}

		// The dry control is one tap, which both sides multiply exactly.
		if sc.Tail == nil && !math.IsInf(r.Channels[0].Resynthesis, -1) {
			t.Errorf("dry control: re-synthesis error = %g dB, want −Inf", r.Channels[0].Resynthesis)
		}

		if !(r.Channels[0].Resynthesis < -250) {
			t.Errorf("re-synthesis error = %g dB, want below −250 dB", r.Channels[0].Resynthesis)
		}
	}
}

func TestScoreTruthOfCase(t *testing.T) {
	t.Parallel()

	for _, sc := range smallScenarios(t) {
		c, err := sc.Generate()
		if err != nil {
			t.Fatal(err)
		}

		truth := c.Truth()

		if truth.SampleRate != c.SampleRate || len(truth.H) != len(c.H.Channels) || len(truth.Y) != len(c.Y) ||
			!slices.Equal(truth.PreDelay, c.H.PreDelay) {
			t.Fatalf("%s: the truth has %d Hz, %d responses, %d observations and the pre-delays %v", sc.Name,
				truth.SampleRate, len(truth.H), len(truth.Y), truth.PreDelay)
		}

		// The slices are those of the case.
		if &truth.S[0] != &c.S[0] {
			t.Errorf("%s: the dry signal was copied", sc.Name)
		}

		for ch := range c.Y {
			if &truth.H[ch][0] != &c.H.Channels[ch][0] || &truth.Y[ch][0] != &c.Y[ch][0] {
				t.Errorf("%s: channel %d was copied", sc.Name, ch)
			}
		}
	}
}

func TestRunFillsTheTable(t *testing.T) {
	t.Parallel()

	const shift = 16

	scenarios := smallScenarios(t)
	first, second := &caseRecorder{name: "recorder-1"}, &caseRecorder{name: "recorder-2"}
	estimators := []Estimator{truthEstimator{}, shiftedTruth{shift}, monoTruth{}, noEstimate{}, first, second}

	table, err := Run(estimators, scenarios)
	if err != nil {
		t.Fatal(err)
	}

	// One row per scenario and estimator: scenario by scenario, and within
	// each the estimators in their order.
	if len(table.Rows) != len(scenarios)*len(estimators) {
		t.Fatalf("got %d rows, want %d", len(table.Rows), len(scenarios)*len(estimators))
	}

	for i, row := range table.Rows {
		sc, e := scenarios[i/len(estimators)], estimators[i%len(estimators)]
		if row.Scenario != sc.Name || row.Estimator != e.Name() {
			t.Fatalf("row %d is %q on %q, want %q on %q", i, row.Estimator, row.Scenario, e.Name(), sc.Name)
		}

		// A row has a report or an error, never both and never neither.
		if (row.Report == nil) == (row.Err == "") {
			t.Fatalf("row %d (%s on %s): report %v, error %q", i, row.Estimator, row.Scenario, row.Report != nil, row.Err)
		}

		stereo, control := sc.Room != nil && len(sc.Room.Receivers) == 2, sc.Tail == nil && sc.Room == nil
		wantErr := ""

		switch {
		case row.Estimator == "nothing":
			wantErr = "estimate: the estimator returned no estimate"
		case row.Estimator == "truth-mono" && stereo:
			wantErr = "score: metrics: the estimate has 1 impulse responses, the truth has 2"
		case strings.HasPrefix(row.Estimator, "truth-shifted") && control:
			wantErr = "estimate: the pre-delay of 0 samples leaves no room"
		}

		if wantErr != "" {
			if !strings.HasPrefix(row.Err, wantErr) {
				t.Errorf("row %d (%s on %s): error %q, want one that starts with %q", i, row.Estimator, row.Scenario, row.Err, wantErr)
			}

			continue
		}

		if row.Report == nil {
			t.Errorf("row %d (%s on %s): error %q, want a report", i, row.Estimator, row.Scenario, row.Err)

			continue
		}

		wantChannels, wantShift := 1, 0
		if stereo {
			wantChannels = 2
		}

		if strings.HasPrefix(row.Estimator, "truth-shifted") {
			wantShift = -shift
		}

		if len(row.Report.Channels) != wantChannels {
			t.Errorf("row %d (%s on %s): %d channels, want %d", i, row.Estimator, row.Scenario, len(row.Report.Channels), wantChannels)
		}

		// Every working estimator here returns the truth, moved or not.
		for c, ch := range row.Report.Channels {
			if ch.PreDelayError != wantShift || !(ch.NPM < -200) || !(row.Report.SISDR > 200) || ch.EDCDistance != 0 {
				t.Errorf("row %d (%s on %s), channel %d: pre-delay error %d, NPM %g dB, SI-SDR %g dB, EDC distance %g dB; want %d, below −200, above 200, 0",
					i, row.Estimator, row.Scenario, c, ch.PreDelayError, ch.NPM, row.Report.SISDR, ch.EDCDistance, wantShift)
			}
		}
	}

	// Every scenario is generated once: the estimators see the same case.
	for _, sc := range scenarios {
		if first.seen[sc.Name] == nil || first.seen[sc.Name] != second.seen[sc.Name] {
			t.Errorf("%s: the two recorders were given the cases %p and %p", sc.Name, first.seen[sc.Name], second.seen[sc.Name])
		}
	}

	// A second run gives the same table and the same bytes.
	again, err := Run([]Estimator{truthEstimator{}, shiftedTruth{shift}, monoTruth{}, noEstimate{}, &caseRecorder{name: "recorder-1"}, &caseRecorder{name: "recorder-2"}}, scenarios)
	if err != nil {
		t.Fatal(err)
	}

	if !table.Equal(again) {
		t.Error("two runs give different tables")
	}

	var text, text2, js, js2 bytes.Buffer

	for _, w := range []struct {
		table *metrics.Table
		text  *bytes.Buffer
		js    *bytes.Buffer
	}{{table, &text, &js}, {again, &text2, &js2}} {
		err = w.table.WriteText(w.text)
		if err != nil {
			t.Fatal(err)
		}

		err = w.table.WriteJSON(w.js)
		if err != nil {
			t.Fatal(err)
		}
	}

	if !bytes.Equal(text.Bytes(), text2.Bytes()) || !bytes.Equal(js.Bytes(), js2.Bytes()) {
		t.Error("two runs give different text or JSON")
	}

	t.Logf("\n%s", text.String())
}

func TestRunRejectsBadArguments(t *testing.T) {
	t.Parallel()

	scenarios := smallScenarios(t)[:2]

	empty, err := Run(nil, nil)
	if err != nil || empty == nil || len(empty.Rows) != 0 {
		t.Errorf("no estimators and no scenarios: table %v and error %v, want an empty table", empty, err)
	}

	both := tailScenario(DryImpulses, 20)
	both.Name, both.Room = "broken", &RoomConfig{SampleRate: testRate}

	twice := []Scenario{scenarios[0], scenarios[0]}

	for name, args := range map[string]struct {
		estimators []Estimator
		scenarios  []Scenario
	}{
		"nil estimator":                     {[]Estimator{truthEstimator{}, nil}, scenarios},
		"two estimators of a name":          {[]Estimator{truthEstimator{}, truthEstimator{}}, scenarios},
		"two scenarios of a name":           {[]Estimator{truthEstimator{}}, twice},
		"scenario that cannot be generated": {[]Estimator{truthEstimator{}}, []Scenario{scenarios[0], both}},
	} {
		table, err := Run(args.estimators, args.scenarios)
		if err == nil || table != nil {
			t.Errorf("%s: table %v and error %v, want nil and an error", name, table != nil, err)
		}
	}
}

// TestScoreT60ErrorOnPolackTails holds the scorer to the tails of the bench:
// against a tail of 1.0 s, a tail of 1.2 s reads a T60 error of +20 % in every
// octave band, within 5 points. The two tails are different realisations in
// two of the three pairs, so the limit includes what one realisation of a
// stochastic tail differs from its nominal decay.
func TestScoreT60ErrorOnPolackTails(t *testing.T) {
	t.Parallel()

	const (
		fs     = 48000
		want   = 20.0
		within = 5.0
	)

	s := make([]float64, fs/10)
	s[0] = 1

	lowest, highest := math.Inf(1), math.Inf(-1)

	for _, seeds := range [][2]int64{{1, 1}, {1, 2}, {7, 11}} {
		h, err := PolackIR(TailConfig{SampleRate: fs, T60: []float64{1.0}, PreDelay: 100, Seed: seeds[0]})
		if err != nil {
			t.Fatal(err)
		}

		longer, err := PolackIR(TailConfig{SampleRate: fs, T60: []float64{1.2}, PreDelay: 100, Seed: seeds[1]})
		if err != nil {
			t.Fatal(err)
		}

		c, err := Mix(s, h, math.Inf(1), 0)
		if err != nil {
			t.Fatal(err)
		}

		estimate := &metrics.Estimate{S: s, H: longer.Channels, PreDelay: longer.PreDelay}

		report, err := metrics.Score(c.Truth(), estimate, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		bands := report.Channels[0].Bands
		if len(bands) != len(TailBands()) {
			t.Fatalf("seeds %v: %d bands, want %d", seeds, len(bands), len(TailBands()))
		}

		for _, band := range bands {
			lowest, highest = math.Min(lowest, band.T60.Error), math.Max(highest, band.T60.Error)

			if !(math.Abs(band.T60.Error-want) <= within) {
				t.Errorf("seeds %v, %.0f Hz: T60 %.3f s against %.3f s reads %+.1f %%, want %+.0f %% within %.0f points",
					seeds, band.CenterFreq, band.T60.Estimate, band.T60.True, band.T60.Error, want, within)
			}
		}
	}

	t.Logf("T60 error over 3 pairs of tails and %d bands: %+.1f … %+.1f %%", len(TailBands()), lowest, highest)
}
