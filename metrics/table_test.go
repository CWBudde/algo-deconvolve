package metrics

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

// testTable returns a table with every kind of row: a full report, a report
// with undefined and infinite values, a stereo report and a failed estimator.
func testTable(t *testing.T) *Table {
	t.Helper()

	tc := newTestCase(t)
	sHat := added(tc.s, orthogonalTo(gaussian(61, len(tc.s)), tc.s, -12))
	hHat := buildIR(tc.pre+3, decaying(gaussian(62, tailSamples(0.5)), 0.5), 1)

	table := &Table{}
	table.Add("noisy", "tail", mustScore(t, tc.truth, sHat, hHat, tc.pre+3))
	// NaN (T60 of a unit impulse), +Inf (its DRR) and −Inf (the re-synthesis
	// error of y against itself).
	table.Add("trivial", "tail", mustScore(t, tc.truth, tc.truth.Y[0], []float64{1}, 0))
	table.AddError("broken", "tail", errors.New("no convergence after 100 iterations"))

	stereo := &Truth{
		SampleRate: testRate,
		S:          tc.s,
		H:          [][]float64{tc.h, scaled(tc.h, 0.8)},
		PreDelay:   []int{tc.pre, tc.pre},
		Y:          [][]float64{tc.truth.Y[0], scaled(tc.truth.Y[0], 0.8)},
	}

	r, err := Score(stereo, &Estimate{S: sHat, H: [][]float64{hHat, tc.h}, PreDelay: []int{tc.pre + 3, tc.pre}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	table.Add("noisy", "stereo", r)

	return table
}

func render(t *testing.T, table *Table) (text, js []byte) {
	t.Helper()

	var a, b bytes.Buffer

	err := table.WriteText(&a)
	if err != nil {
		t.Fatal(err)
	}

	err = table.WriteJSON(&b)
	if err != nil {
		t.Fatal(err)
	}

	return a.Bytes(), b.Bytes()
}

func TestTableOutputIsDeterministic(t *testing.T) {
	t.Parallel()

	// Two tables from two runs of the same scoring.
	text1, json1 := render(t, testTable(t))
	text2, json2 := render(t, testTable(t))

	if !bytes.Equal(text1, text2) {
		t.Errorf("the text differs between two runs:\n%s\n%s", text1, text2)
	}

	if !bytes.Equal(json1, json2) {
		t.Error("the JSON differs between two runs")
	}

	t.Logf("\n%s", text1)
}

func TestTableText(t *testing.T) {
	t.Parallel()

	table := testTable(t)
	text, _ := render(t, table)
	lines := strings.Split(strings.TrimRight(string(text), "\n"), "\n")

	// Two header lines, then one line per estimator × scenario × channel in
	// the order of the rows, and one line for the failed estimator.
	want := []string{"noisy tail 0", "trivial tail 0", "broken tail error: no convergence after 100 iterations", "noisy stereo 0", "noisy stereo 1"}
	if len(lines) != 2+len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), 2+len(want), text)
	}

	for i, w := range want {
		got := strings.Join(strings.Fields(lines[2+i]), " ")
		if !strings.HasPrefix(got, w) {
			t.Errorf("line %d starts with %q, want %q", 2+i, got, w)
		}
	}

	// Every line of numbers has one field per column, and the columns are
	// aligned: all such lines have the same width.
	columns := len(strings.Fields(lines[0]))

	for i, line := range lines {
		if strings.Contains(line, "error:") {
			continue
		}

		if i != 1 && len(strings.Fields(line)) != columns {
			t.Errorf("line %d has %d fields, the header has %d: %q", i, len(strings.Fields(line)), columns, line)
		}

		if len([]rune(line)) != len([]rune(lines[0])) {
			t.Errorf("line %d is %d characters wide, the header %d", i, len([]rune(line)), len([]rune(lines[0])))
		}
	}

	for _, s := range []string{"n/a", "+Inf", "-Inf", "pre_err", "si_sdr", "t60_flt", "edt_flt", "lsd_early_sm", "lsd_late_sm"} {
		if !strings.Contains(string(text), s) {
			t.Errorf("the text does not contain %q:\n%s", s, text)
		}
	}

	if strings.Contains(string(text), "NaN") {
		t.Errorf("the text contains NaN, want n/a:\n%s", text)
	}
}

func TestTableJSONRoundTrip(t *testing.T) {
	t.Parallel()

	table := testTable(t)
	_, js := render(t, table)

	if !json.Valid(js) {
		t.Fatalf("WriteJSON wrote invalid JSON:\n%.2000s", js)
	}

	for _, s := range []string{"NaN", "Inf"} {
		if bytes.Contains(js, []byte(s)) {
			t.Errorf("the JSON contains %q, want null", s)
		}
	}

	for _, key := range []string{`"lsd_early_smoothed_db"`, `"lsd_late_smoothed_db"`, `"filter_t60_s"`, `"t60_filter_limited"`, `"edt_filter_limited"`} {
		if !bytes.Contains(js, []byte(key)) {
			t.Errorf("the JSON has no key %s", key)
		}
	}

	if !bytes.Contains(js, []byte("null")) {
		t.Error("the JSON contains no null, but the table has undefined values")
	}

	back, err := ReadJSON(bytes.NewReader(js))
	if err != nil {
		t.Fatal(err)
	}

	if !table.Equal(back) || !back.Equal(table) {
		t.Error("the table read back from JSON differs from the one written")
	}

	// What was ±Inf is NaN after the trip, and finite values are exact.
	before, after := table.Rows[1].Report.Channels[0], back.Rows[1].Report.Channels[0]
	if !math.IsInf(before.Resynthesis, -1) || !math.IsNaN(after.Resynthesis) || !math.IsInf(before.DRR.Estimate, 1) || !math.IsNaN(after.DRR.Estimate) {
		t.Errorf("re-synthesis %g → %g dB, estimated DRR %g → %g dB; want −Inf → NaN and +Inf → NaN",
			before.Resynthesis, after.Resynthesis, before.DRR.Estimate, after.DRR.Estimate)
	}

	if a, b := table.Rows[0].Report, back.Rows[0].Report; a.SISDR != b.SISDR || a.Channels[0].NPM != b.Channels[0].NPM ||
		a.Channels[0].Bands[3].T60 != b.Channels[0].Bands[3].T60 || a.Channels[0].PreDelayError != 3 || b.Channels[0].PreDelayError != 3 ||
		a.Channels[0].LSDLateSmoothed != b.Channels[0].LSDLateSmoothed || a.Channels[0].Bands[3].FilterT60 != b.Channels[0].Bands[3].FilterT60 {
		t.Error("finite values changed on the way through JSON")
	}

	if back.Rows[2].Report != nil || back.Rows[2].Err != "no convergence after 100 iterations" {
		t.Errorf("the failed row reads back as %+v", back.Rows[2])
	}

	// A second trip writes the same bytes.
	_, again := render(t, back)
	if !bytes.Equal(js, again) {
		t.Error("the JSON of the table read back differs from the JSON it was read from")
	}

	// The standard encoder works on a table as well.
	plain, err := json.Marshal(table)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	var decoded Table

	err = json.Unmarshal(plain, &decoded)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	if !table.Equal(&decoded) {
		t.Error("the table differs after json.Marshal and json.Unmarshal")
	}

	if _, err := ReadJSON(strings.NewReader(`{"rows": [{"estimator": 3}]}`)); err == nil {
		t.Error("ReadJSON accepts a number as the name of an estimator")
	}
}

func TestTableEqual(t *testing.T) {
	t.Parallel()

	a, b := testTable(t), testTable(t)
	if !a.Equal(b) {
		t.Fatal("two tables from the same scoring differ")
	}

	// Non-finite values are equal to each other, as after a trip through
	// JSON; a non-finite and a finite value are not.
	b.Rows[1].Report.Channels[0].Resynthesis = math.NaN()
	if !a.Equal(b) {
		t.Error("−Inf and NaN compare as different")
	}

	changes := map[string]func(*Table){
		"a value":             func(x *Table) { x.Rows[0].Report.Channels[0].NPM += 1e-9 },
		"a value to NaN":      func(x *Table) { x.Rows[0].Report.SISDR = math.NaN() },
		"NaN to a value":      func(x *Table) { x.Rows[1].Report.Channels[0].Bands[0].T60.Estimate = 0.5 },
		"a band value":        func(x *Table) { x.Rows[0].Report.Channels[0].Bands[7].EDT.Error = 1 },
		"the decay source":    func(x *Table) { x.Rows[0].Report.Channels[0].Bands[7].T60TrueFrom = DecayT20 },
		"the pre-delay":       func(x *Table) { x.Rows[0].Report.Channels[0].PreDelayError = 4 },
		"an estimator":        func(x *Table) { x.Rows[0].Estimator = "other" },
		"a scenario":          func(x *Table) { x.Rows[3].Scenario = "other" },
		"an error":            func(x *Table) { x.Rows[2].Err = "other" },
		"a missing report":    func(x *Table) { x.Rows[0].Report = nil },
		"a missing row":       func(x *Table) { x.Rows = x.Rows[:3] },
		"a missing channel":   func(x *Table) { x.Rows[3].Report.Channels = x.Rows[3].Report.Channels[:1] },
		"a missing band":      func(x *Table) { x.Rows[0].Report.Channels[0].Bands = x.Rows[0].Report.Channels[0].Bands[:7] },
		"the order of rows":   func(x *Table) { x.Rows[0], x.Rows[1] = x.Rows[1], x.Rows[0] },
		"the sample rate":     func(x *Table) { x.Rows[0].Report.SampleRate = 44100 },
		"a broadband value":   func(x *Table) { x.Rows[0].Report.Channels[0].C80.True = 0 },
		"a spectral distance": func(x *Table) { x.Rows[0].Report.Channels[0].LSDLate = 0 },
		"a smoothed distance": func(x *Table) { x.Rows[0].Report.Channels[0].LSDEarlySmoothed += 1e-9 },
		"the late smoothing":  func(x *Table) { x.Rows[3].Report.Channels[1].LSDLateSmoothed = math.NaN() },
		"the filter T60":      func(x *Table) { x.Rows[0].Report.Channels[0].Bands[2].FilterT60 = 1 },
		"a T60 filter mark":   func(x *Table) { x.Rows[0].Report.Channels[0].Bands[0].T60FilterLimited.Estimate = true },
		"an EDT filter mark":  func(x *Table) { x.Rows[0].Report.Channels[0].Bands[1].EDTFilterLimited.True = true },
	}

	for name, change := range changes {
		c := copyTable(a)
		change(c)

		if a.Equal(c) || c.Equal(a) {
			t.Errorf("a change of %s goes unnoticed", name)
		}
	}

	var none *Table

	if a.Equal(nil) || none.Equal(a) || !none.Equal(nil) {
		t.Error("nil tables: want equal to each other only")
	}
}

// copyTable returns a copy of the table that shares no memory with it.
func copyTable(t *Table) *Table {
	c := &Table{Rows: append([]Row(nil), t.Rows...)}

	for i, row := range c.Rows {
		if row.Report == nil {
			continue
		}

		report := *row.Report
		report.Channels = append([]ChannelReport(nil), report.Channels...)
		report.Band.Intervals = append([]Interval(nil), report.Band.Intervals...)

		for j := range report.Channels {
			report.Channels[j].Bands = append([]BandReport(nil), report.Channels[j].Bands...)
		}

		c.Rows[i].Report = &report
	}

	return c
}
