package bench

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

func TestOracleParamsEstimate(t *testing.T) {
	t.Parallel()

	for _, sc := range smallScenarios(t) {
		c, err := sc.Generate()
		if err != nil {
			t.Fatal(err)
		}

		before := fingerprint(c)

		est, err := OracleParams{}.Estimate(c)
		if err != nil {
			t.Fatal(err)
		}

		// It reads c.H, c.Y, c.SampleRate and the name, not c.S or c.Noise.
		blind := *c
		blind.S, blind.Noise = nil, nil

		again, err := OracleParams{}.Estimate(&blind)
		if err != nil {
			t.Fatal(err)
		}

		if &est.S[0] != &c.Y[0][0] || len(est.S) != len(c.Y[0]) {
			t.Errorf("%s: ŝ is not y of channel 0", sc.Name)
		}

		if len(est.H) != len(c.Y) || len(est.PreDelay) != len(c.Y) {
			t.Fatalf("%s: %d responses and %d pre-delays for %d channels", sc.Name, len(est.H), len(est.PreDelay), len(c.Y))
		}

		r, err := metrics.Score(c.Truth(), est, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		for ch, h := range est.H {
			pre, truth := c.H.PreDelay[ch], c.H.Channels[ch]

			if !slices.Equal(h, again.H[ch]) || est.PreDelay[ch] != again.PreDelay[ch] {
				t.Errorf("%s, channel %d: the estimate depends on c.S or c.Noise, or is not deterministic", sc.Name, ch)
			}

			// The true pre-delay, the true level of the direct path (1.0 in
			// channel 0), zeros before it.
			if est.PreDelay[ch] != pre || h[pre] != truth[pre] || slices.ContainsFunc(h[:pre], func(v float64) bool { return v != 0 }) {
				t.Errorf("%s, channel %d: pre-delay %d, direct path %v; want %d and %v with zeros before",
					sc.Name, ch, est.PreDelay[ch], h[pre], pre, truth[pre])
			}

			cr := r.Channels[ch]
			t.Logf("%s, channel %d: direct path %.4f, NPM %.2f dB, DRR error %.4f dB, %d samples against %d",
				sc.Name, ch, h[pre], cr.NPM, cr.DRR.Error, len(h), len(truth))

			if sc.Tail == nil && sc.Room == nil {
				// The dry control: the unit impulse followed by one second.
				if len(h) != pre+c.SampleRate || energy(h) != 1 {
					t.Errorf("%s: ĥ of %d samples and energy %v, want a unit impulse followed by one second of zeros", sc.Name, len(h), energy(h))
				}

				continue
			}

			// A synthesised tail shares no sample with the true one: ĥ is
			// not h, and its NPM is far from −Inf.
			if !(cr.NPM > -10) {
				t.Errorf("%s, channel %d: NPM %.2f dB, want far from −Inf", sc.Name, ch, cr.NPM)
			}
		}

		// The channels of a stereo case are synthesised with seeds of their
		// own: the correlation of their responses after the direct path is
		// small. With one seed for both it reads close to 1, since only the
		// envelopes differ.
		if len(est.H) == 2 {
			a, b := est.H[0][est.PreDelay[0]+1:], est.H[1][est.PreDelay[1]+1:]
			n := min(len(a), len(b))
			rho := dotOf(a[:n], b[:n]) / math.Sqrt(dotOf(a[:n], a[:n])*dotOf(b[:n], b[:n]))

			t.Logf("%s: correlation of the two channels after the direct path %.4f", sc.Name, rho)

			if !(math.Abs(rho) < 0.2) {
				t.Errorf("%s: the two channels correlate by %.4f, want independent tails", sc.Name, rho)
			}
		}

		if fingerprint(c) != before {
			t.Errorf("%s: the case was changed", sc.Name)
		}
	}
}

func TestOracleParamsRejects(t *testing.T) {
	t.Parallel()

	h := &IR{SampleRate: testRate, Channels: [][]float64{{1, 0.5}}, PreDelay: []int{0}}

	for name, tc := range map[string]struct {
		c    *Case
		want string
	}{
		"nil case":         {nil, "the case is nil"},
		"no observation":   {&Case{SampleRate: testRate, H: h}, "no observation"},
		"empty channel":    {&Case{SampleRate: testRate, H: h, Y: [][]float64{{}}}, "no observation"},
		"no sample rate":   {&Case{H: h, Y: [][]float64{{1}}}, "sample rate 0"},
		"no response":      {&Case{SampleRate: testRate, Y: [][]float64{{1}}}, "1 observed channels and no impulse response"},
		"channel count":    {&Case{SampleRate: testRate, H: h, Y: [][]float64{{1}, {1}}}, "2 observed channels"},
		"pre-delay":        {&Case{SampleRate: testRate, H: &IR{Channels: [][]float64{{1}}, PreDelay: []int{3}}, Y: [][]float64{{1}}}, "pre-delay 3 is outside"},
		"zero direct path": {&Case{SampleRate: testRate, H: &IR{Channels: [][]float64{{0, 0.5, 0.25}}, PreDelay: []int{0}}, Y: [][]float64{{1}}}, "direct path is 0"},
		"no direct sound":  {&Case{SampleRate: testRate, H: &IR{Channels: [][]float64{append(make([]float64, 200), 0.5, 0.25)}, PreDelay: []int{0}}, Y: [][]float64{{1}}}, "the true DRR is -Inf dB"},
	} {
		est, err := (OracleParams{}).Estimate(tc.c)
		if err == nil || est != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: estimate %v and error %v, want an error about %q", name, est, err, tc.want)
		}
	}
}

// TestOracleParamsT60Fill checks the rule for bands without a true T60: the
// nearest band that has one, the lower on a tie, and none if no band has
// one.
func TestOracleParamsT60Fill(t *testing.T) {
	t.Parallel()

	nan := math.NaN()
	m := func(v ...float64) *metrics.Measurement {
		out := &metrics.Measurement{}
		for _, x := range v {
			out.Bands = append(out.Bands, metrics.BandMeasurement{T60: x})
		}

		return out
	}

	for _, tc := range []struct {
		in   *metrics.Measurement
		want []float64
	}{
		{m(1, 2, 3), []float64{1, 2, 3}},
		{m(nan, nan, 2, nan, nan, nan, 4, nan), []float64{2, 2, 2, 2, 2, 4, 4, 4}},
		{m(nan, 1, nan, 3), []float64{1, 1, 1, 3}},
		{m(nan, nan), nil},
		{m(), nil},
	} {
		got, ok := oracleT60(tc.in)
		if ok != (tc.want != nil) || !slices.Equal(got, tc.want) {
			t.Errorf("%v: got %v, %v; want %v", tc.in.Bands, got, ok, tc.want)
		}
	}
}

// classBand keys the statistics of TestOracleParamsDoneWhen.
type classBand struct {
	class string
	band  int
}

// TestOracleParamsDoneWhen is the criterion of docs/decisions.md item 2.4, as revised
// on 2026-12-21: with oracle parameters, on every scenario of Grid that has
// a tail or a room, in every channel, per class of scenario and octave
// band, the median of the T60 error of the synthesised response is within
// doneWhenMedian and its largest |error| within doneWhenLargest, in every
// band where both sides have a T60; and the DRR is within 1 dB of the
// target.
func TestOracleParamsDoneWhen(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	t60 := map[classBand][]float64{}
	worstAt := map[classBand]string{}
	limited := map[classBand][]float64{}
	drr := map[string][]float64{}
	classes := []string{}

	for i := range cases {
		sc := cases[i].Scenario
		if sc.Tail == nil && sc.Room == nil {
			continue
		}

		class := scenarioClass(sc)
		if _, ok := drr[class]; !ok {
			classes = append(classes, class)
		}

		r := b.report(t, OracleParams{}.Name(), sc.Name)

		for ch, cr := range r.Channels {
			drr[class] = append(drr[class], cr.DRR.Error)

			for k, band := range cr.Bands {
				if !isFinite(band.T60.Error) {
					continue
				}

				key := classBand{class, k}
				if band.T60FilterLimited.True || band.T60FilterLimited.Estimate {
					limited[key] = append(limited[key], band.T60.Error)

					continue
				}

				if math.Abs(band.T60.Error) > largestAbs(t60[key]) || len(t60[key]) == 0 {
					worstAt[key] = fmt.Sprintf("%s ch %d (true %.3f s, estimate %.3f s)", sc.Name, ch, band.T60.True, band.T60.Estimate)
				}

				t60[key] = append(t60[key], band.T60.Error)
			}
		}
	}

	centres := octaveCentres()

	for _, class := range classes {
		t.Logf("%-12s DRR error: median %+.4f dB, largest |error| %.2g dB over %d channels", class, medianOf(drr[class]), largestAbs(drr[class]), len(drr[class]))

		// The DRR holds by construction (synth scales the tail to it, and
		// nothing lies in the direct window but the direct path): measured
		// below 1e-12 dB. The criterion is 1 dB.
		if !(largestAbs(drr[class]) < 1e-6) {
			t.Errorf("%s: largest |DRR error| %.3g dB, want below 1e-6 dB (the criterion is 1 dB)", class, largestAbs(drr[class]))
		}

		if limited[classBand{class, 0}] == nil {
			for k := range centres {
				if len(limited[classBand{class, k}]) > 0 {
					t.Errorf("%s, band %d: a T60 carries the mark of the octave filter", class, k)
				}
			}
		}

		for k, f := range centres {
			e := t60[classBand{class, k}]
			if len(e) == 0 {
				t.Errorf("%s, %.0f Hz: no channel where both sides have a T60", class, f)

				continue
			}

			if !(math.Abs(medianOf(e)) <= doneWhenMedian) {
				t.Errorf("%s, %.0f Hz: median T60 error %+.2f %%, want within %g %%", class, f, medianOf(e), doneWhenMedian)
			}

			if !(largestAbs(e) <= doneWhenLargest) {
				t.Errorf("%s, %.0f Hz: largest |T60 error| %.2f %%, want at most %g %%", class, f, largestAbs(e), doneWhenLargest)
			}
		}

		line := fmt.Sprintf("%-12s T60 error median / largest |error| %%:", class)
		for k, f := range centres {
			e := t60[classBand{class, k}]
			line += fmt.Sprintf(" | %4.0f Hz %+5.2f %6.3f (%d)", f, medianOf(e), largestAbs(e), len(e))
		}

		t.Log(line)

		for k, f := range centres {
			t.Logf("%-12s %4.0f Hz largest at %s", class, f, worstAt[classBand{class, k}])
		}

		for k, f := range centres {
			if e := limited[classBand{class, k}]; len(e) > 0 {
				t.Logf("%-12s %4.0f Hz, limited by the octave filter: median %+.1f %%, largest |error| %.1f %% (%d)", class, f, medianOf(e), largestAbs(e), len(e))
			}
		}
	}
}

// doneWhenMedian and doneWhenLargest are the criterion of docs/decisions.md item 2.4 on
// the T60 of the oracle parameters, in %, per class of Grid and octave band:
// the median of the error and the largest |error| over the channels. With
// the defaults of synth (third-octave bands, two calibration passes) the
// largest median is +3.90 % (stereo rooms, 8 kHz) and the largest |error|
// 12.52 % (tails, 63 Hz), then 11.92 % (mono rooms, 8 kHz); see the log of
// the test for every class and band. The criterion holds in every class and
// band. Before the calibration the 8 kHz band of the rooms read +15.6 %
// (mono) and +14.9 % (stereo) in the median, and the largest error was
// 23.0 % (mono rooms, 63 Hz).
const (
	doneWhenMedian  = 5.0
	doneWhenLargest = 15.0
)

// dotOf returns the inner product of a and b, of equal length.
func dotOf(a, b []float64) float64 {
	sum := 0.0
	for i := range a {
		sum += a[i] * b[i]
	}

	return sum
}

// octaveCentres returns the nominal centre frequencies of the octave bands
// of metrics at the rate of Grid.
func octaveCentres() []float64 {
	return []float64{63, 125, 250, 500, 1000, 2000, 4000, 8000}
}

// medianOf returns the median of x, NaN if x is empty.
func medianOf(x []float64) float64 {
	if len(x) == 0 {
		return math.NaN()
	}

	s := slices.Clone(x)
	sort.Float64s(s)

	return s[len(s)/2]
}

// largestAbs returns the largest magnitude in x, NaN if x is empty.
func largestAbs(x []float64) float64 {
	if len(x) == 0 {
		return math.NaN()
	}

	m := 0.0
	for _, v := range x {
		m = math.Max(m, math.Abs(v))
	}

	return m
}

// oracleScore is one score of TestOracleParamsOnGrid.
type oracleScore struct {
	name string
	// value returns the score of a channel; NaN if it has none.
	value func(cr metrics.ChannelReport) float64
	// magnitude says that the magnitude of the value is what counts, as for
	// an error with a sign; otherwise lower is better.
	magnitude bool
}

// meanAbsEDTError returns the mean magnitude of the finite EDT errors of the
// bands, in %.
func meanAbsEDTError(ch metrics.ChannelReport) float64 {
	sum, n := 0.0, 0

	for _, b := range ch.Bands {
		if isFinite(b.EDT.Error) {
			sum += math.Abs(b.EDT.Error)
			n++
		}
	}

	if n == 0 {
		return math.NaN()
	}

	return sum / float64(n)
}

var oracleScores = []oracleScore{
	{"NPM dB", func(c metrics.ChannelReport) float64 { return c.NPM }, false},
	{"NPM band dB", func(c metrics.ChannelReport) float64 { return c.NPMBand }, false},
	{"|T60 err| %", func(c metrics.ChannelReport) float64 { v, _ := meanAbsT60Error(c); return v }, false},
	{"|EDT err| %", meanAbsEDTError, false},
	{"DRR err dB", func(c metrics.ChannelReport) float64 { return c.DRR.Error }, true},
	{"DRR band err dB", func(c metrics.ChannelReport) float64 { return c.DRRBand.Error }, true},
	{"C50 err dB", func(c metrics.ChannelReport) float64 { return c.C50.Error }, true},
	{"C80 err dB", func(c metrics.ChannelReport) float64 { return c.C80.Error }, true},
	{"EDC dist dB", func(c metrics.ChannelReport) float64 { return c.EDCDistance }, false},
	{"LSD early dB", func(c metrics.ChannelReport) float64 { return c.LSDEarly }, false},
	{"LSD late dB", func(c metrics.ChannelReport) float64 { return c.LSDLate }, false},
	{"LSD early sm dB", func(c metrics.ChannelReport) float64 { return c.LSDEarlySmoothed }, false},
	{"LSD late sm dB", func(c metrics.ChannelReport) float64 { return c.LSDLateSmoothed }, false},
	{"LSD early band dB", func(c metrics.ChannelReport) float64 { return c.LSDEarlyBand }, false},
	{"LSD late band dB", func(c metrics.ChannelReport) float64 { return c.LSDLateBand }, false},
	{"LSD early sm band dB", func(c metrics.ChannelReport) float64 { return c.LSDEarlySmoothedBand }, false},
	{"LSD late sm band dB", func(c metrics.ChannelReport) float64 { return c.LSDLateSmoothedBand }, false},
}

// rank returns the value by which a score is compared: its magnitude where
// the magnitude counts, the value otherwise, and +Inf where it is NaN.
func (s oracleScore) rank(v float64) float64 {
	switch {
	case math.IsNaN(v):
		return math.Inf(1)
	case s.magnitude:
		return math.Abs(v)
	default:
		return v
	}
}

// TestOracleParamsOnGrid pins the scores of the oracle parameters by class of
// Grid and logs, next to each, the floor (TrivialSplit) and the ceiling of
// a method told the source (OracleSource) of the same class: the median of
// each, and where the oracle parameters stand. The pinned intervals are the
// measured range over the channels of the class widened by 0.5 plus a tenth
// of the range, in the unit of the score: the synthesised tail is one
// realisation per scenario, and the scores that compare waveforms or
// spectra move with it. The dry control is checked apart: there ĥ is the
// estimate of TrivialSplit.
func TestOracleParamsOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	type key struct{ estimator, class, score string }

	values := map[key][]float64{}
	classes := []string{}
	seen := map[string]bool{}

	for i := range cases {
		sc := cases[i].Scenario
		class := scenarioClass(sc)

		if sc.Tail == nil && sc.Room == nil {
			checkOracleParamsControl(t, b, sc)

			continue
		}

		if !seen[class] {
			seen[class] = true
			classes = append(classes, class)
		}

		for _, e := range baselines() {
			r := b.report(t, e.Name(), sc.Name)
			for _, cr := range r.Channels {
				for _, s := range oracleScores {
					k := key{e.Name(), class, s.name}
					values[k] = append(values[k], s.value(cr))
				}
			}
		}
	}

	params, floor, ceiling := OracleParams{}.Name(), TrivialSplit{}.Name(), OracleSource{}.Name()
	suggest := ""

	for _, class := range classes {
		for _, s := range oracleScores {
			v := values[key{params, class, s.name}]
			lo, hi := spanOf(v)

			rp := s.rank(medianOf(v))
			rf := s.rank(medianOf(finiteOf(values[key{floor, class, s.name}])))
			rc := s.rank(medianOf(finiteOf(values[key{ceiling, class, s.name}])))

			standing := "between floor and ceiling"

			switch {
			case rp < rc:
				standing = "better than the ceiling"
			case rp >= rf:
				standing = "no better than the floor"
			}

			t.Logf("%-12s %-21s params %8.2f … %8.2f (median %8.2f) | floor median %8.2f | ceiling median %8.2f | %s",
				class, s.name, lo, hi, medianOf(v), medianOf(finiteOf(values[key{floor, class, s.name}])),
				medianOf(finiteOf(values[key{ceiling, class, s.name}])), standing)

			if len(finiteOf(v)) != len(v) {
				t.Errorf("%s, %s: %d of %d values of the oracle parameters are not finite", class, s.name, len(v)-len(finiteOf(v)), len(v))
			}

			pin, ok := oracleParamsScores[class][s.name]
			if !ok {
				m := 0.5 + 0.1*(hi-lo)
				suggest += fmt.Sprintf("%q/%q: {%.2f, %.2f},\n", class, s.name, lo-m, hi+m)

				continue
			}

			if !(lo >= pin[0] && hi <= pin[1]) {
				t.Errorf("%s, %s: %.3f … %.3f, want within %g … %g", class, s.name, lo, hi, pin[0], pin[1])
			}
		}
	}

	if suggest != "" {
		t.Errorf("no pinned interval for:\n%s", suggest)
	}
}

// checkOracleParamsControl checks the dry control: h is a unit impulse, so
// no band has a T60 and the DRR is +Inf, and ĥ is the unit impulse followed
// by one second of zeros, the estimate of TrivialSplit, with ŝ = y.
func checkOracleParamsControl(t *testing.T, b *baselineGrid, sc Scenario) {
	t.Helper()

	p := b.report(t, OracleParams{}.Name(), sc.Name)
	f := b.report(t, TrivialSplit{}.Name(), sc.Name)

	a, c := p.Channels[0], f.Channels[0]
	if !sameValue(a.NPM, c.NPM) || !sameValue(a.LSDEarly, c.LSDEarly) || !sameValue(a.Resynthesis, c.Resynthesis) ||
		!sameValue(p.SISDR, f.SISDR) || !sameValue(a.DRR.Estimate, c.DRR.Estimate) || a.PreDelayError != c.PreDelayError {
		t.Errorf("%s: the oracle parameters %+v, the floor %+v; want the same scores", sc.Name, a, c)
	}
}

// spanOf returns the smallest and the largest finite value of x.
func spanOf(x []float64) (lo, hi float64) {
	f := finiteOf(x)
	if len(f) == 0 {
		return math.NaN(), math.NaN()
	}

	return slices.Min(f), slices.Max(f)
}

// finiteOf returns the finite values of x.
func finiteOf(x []float64) []float64 {
	out := make([]float64, 0, len(x))

	for _, v := range x {
		if isFinite(v) {
			out = append(out, v)
		}
	}

	return out
}

// oracleParamsScores pins the scores of the oracle parameters by class of
// Grid and score: the measured range over the channels of the class, widened
// as TestOracleParamsOnGrid says.
var oracleParamsScores = map[string]map[string][2]float64{
	"tail": {
		"NPM dB":               {-8.94, 0.99},
		"NPM band dB":          {-8.89, 1.13},
		"|T60 err| %":          {-0.63, 3.27},
		"|EDT err| %":          {-6.01, 86.88},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-0.85, 4.34},
		"C50 err dB":           {-1.25, 3.29},
		"C80 err dB":           {-1.24, 3.40},
		"EDC dist dB":          {-0.75, 4.16},
		"LSD early dB":         {1.51, 9.03},
		"LSD late dB":          {7.82, 9.71},
		"LSD early sm dB":      {-0.49, 2.55},
		"LSD late sm dB":       {2.08, 5.02},
		"LSD early band dB":    {1.40, 9.66},
		"LSD late band dB":     {7.81, 9.87},
		"LSD early sm band dB": {-0.51, 2.69},
		"LSD late sm band dB":  {2.27, 5.62},
	},
	"tail-snr10": {
		"NPM dB":               {-1.84, -0.68},
		"NPM band dB":          {-1.78, -0.11},
		"|T60 err| %":          {-0.17, 1.81},
		"|EDT err| %":          {4.66, 23.14},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-0.83, 4.18},
		"C50 err dB":           {0.08, 2.77},
		"C80 err dB":           {0.03, 2.61},
		"EDC dist dB":          {0.05, 2.40},
		"LSD early dB":         {6.11, 7.56},
		"LSD late dB":          {8.16, 10.11},
		"LSD early sm dB":      {0.26, 1.50},
		"LSD late sm dB":       {2.87, 5.32},
		"LSD early band dB":    {5.84, 7.74},
		"LSD late band dB":     {7.88, 10.13},
		"LSD early sm band dB": {0.22, 1.66},
		"LSD late sm band dB":  {3.45, 5.73},
	},
	"tail-snr20": {
		"NPM dB":               {-1.85, -0.68},
		"NPM band dB":          {-1.77, -0.15},
		"|T60 err| %":          {-0.28, 1.25},
		"|EDT err| %":          {4.48, 15.66},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-0.80, 3.83},
		"C50 err dB":           {-0.42, 1.46},
		"C80 err dB":           {-0.46, 1.48},
		"EDC dist dB":          {-0.34, 1.51},
		"LSD early dB":         {6.49, 7.92},
		"LSD late dB":          {8.09, 9.46},
		"LSD early sm dB":      {0.48, 1.61},
		"LSD late sm dB":       {2.24, 4.31},
		"LSD early band dB":    {6.49, 7.91},
		"LSD late band dB":     {7.82, 9.62},
		"LSD early sm band dB": {0.45, 1.78},
		"LSD late sm band dB":  {2.58, 4.78},
	},
	"tail-snr30": {
		"NPM dB":               {-1.75, -0.69},
		"NPM band dB":          {-1.76, -0.15},
		"|T60 err| %":          {-0.43, 1.57},
		"|EDT err| %":          {5.29, 11.89},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-0.80, 3.77},
		"C50 err dB":           {-0.32, 1.50},
		"C80 err dB":           {-0.44, 1.27},
		"EDC dist dB":          {-0.41, 1.24},
		"LSD early dB":         {6.45, 7.52},
		"LSD late dB":          {8.14, 9.39},
		"LSD early sm dB":      {0.38, 1.60},
		"LSD late sm dB":       {2.54, 4.16},
		"LSD early band dB":    {6.38, 7.61},
		"LSD late band dB":     {7.79, 9.40},
		"LSD early sm band dB": {0.42, 1.66},
		"LSD late sm band dB":  {2.77, 4.56},
	},
	"tail-snr60": {
		"NPM dB":               {-1.81, -0.61},
		"NPM band dB":          {-1.84, -0.23},
		"|T60 err| %":          {-0.20, 1.75},
		"|EDT err| %":          {3.99, 14.77},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-0.86, 4.43},
		"C50 err dB":           {-0.57, 1.82},
		"C80 err dB":           {-0.72, 1.72},
		"EDC dist dB":          {-0.53, 1.76},
		"LSD early dB":         {6.20, 7.70},
		"LSD late dB":          {8.17, 9.52},
		"LSD early sm dB":      {0.39, 1.76},
		"LSD late sm dB":       {2.52, 4.50},
		"LSD early band dB":    {5.89, 7.79},
		"LSD late band dB":     {8.15, 9.68},
		"LSD early sm band dB": {0.61, 2.02},
		"LSD late sm band dB":  {2.47, 5.07},
	},
	"room-mono": {
		"NPM dB":               {-7.21, 1.10},
		"NPM band dB":          {-7.06, 1.09},
		"|T60 err| %":          {-0.31, 3.58},
		"|EDT err| %":          {-1.06, 158.22},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-4.06, 5.08},
		"C50 err dB":           {-1.84, 4.41},
		"C80 err dB":           {-1.23, 5.70},
		"EDC dist dB":          {-0.83, 11.03},
		"LSD early dB":         {2.57, 9.27},
		"LSD late dB":          {7.38, 12.87},
		"LSD early sm dB":      {-0.39, 3.15},
		"LSD late sm dB":       {1.38, 10.18},
		"LSD early band dB":    {2.71, 9.39},
		"LSD late band dB":     {7.38, 13.72},
		"LSD early sm band dB": {-0.41, 3.74},
		"LSD late sm band dB":  {1.41, 10.61},
	},
	"room-stereo": {
		"NPM dB":               {-0.87, 0.53},
		"NPM band dB":          {-0.83, 0.53},
		"|T60 err| %":          {-0.04, 3.37},
		"|EDT err| %":          {10.45, 78.74},
		"DRR err dB":           {-0.50, 0.50},
		"DRR band err dB":      {-3.83, 3.53},
		"C50 err dB":           {-0.90, 5.12},
		"C80 err dB":           {1.03, 6.67},
		"EDC dist dB":          {1.76, 10.35},
		"LSD early dB":         {6.75, 8.93},
		"LSD late dB":          {9.19, 13.22},
		"LSD early sm dB":      {0.68, 3.13},
		"LSD late sm dB":       {5.00, 10.46},
		"LSD early band dB":    {6.88, 9.21},
		"LSD late band dB":     {8.17, 13.40},
		"LSD early sm band dB": {0.93, 3.79},
		"LSD late sm band dB":  {2.96, 10.74},
	},
}
