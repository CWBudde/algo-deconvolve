package metrics

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Row is the result of one estimator on one scenario.
type Row struct {
	Estimator string `json:"estimator"`
	Scenario  string `json:"scenario"`
	// Report holds the scores. It is nil if the estimator or the scoring
	// failed.
	Report *Report `json:"report,omitempty"`
	// Err is the message of the failure, empty for a row with a report.
	Err string `json:"error,omitempty"`
}

// Table collects the reports of estimators on scenarios, one Row for each
// pair.
//
// The rows keep the order in which they were added, and WriteText and
// WriteJSON write them in that order: the output is a function of the rows
// alone, so equal tables give equal bytes.
type Table struct {
	Rows []Row `json:"rows"`
}

// Add appends the report of an estimator on a scenario.
func (t *Table) Add(estimator, scenario string, report *Report) {
	t.Rows = append(t.Rows, Row{Estimator: estimator, Scenario: scenario, Report: report})
}

// AddError appends a row for an estimator that failed on a scenario.
func (t *Table) AddError(estimator, scenario string, err error) {
	msg := "unknown error"
	if err != nil {
		msg = err.Error()
	}

	t.Rows = append(t.Rows, Row{Estimator: estimator, Scenario: scenario, Err: msg})
}

// rows returns the rows of the table, none for a nil table.
func (t *Table) rows() []Row {
	if t == nil {
		return nil
	}

	return t.Rows
}

// Equal reports whether two tables hold the same rows in the same order. All
// values that are not finite are equal to each other: NaN equals NaN, and
// also +Inf and −Inf, because a table that was written as JSON and read back
// has NaN in the place of all three. Nil tables are equal to each other
// only.
func (t *Table) Equal(other *Table) bool {
	if t == nil || other == nil {
		return t == nil && other == nil
	}

	if len(t.Rows) != len(other.Rows) {
		return false
	}

	for i, a := range t.Rows {
		b := other.Rows[i]
		if a.Estimator != b.Estimator || a.Scenario != b.Scenario || a.Err != b.Err || !equalReports(a.Report, b.Report) {
			return false
		}
	}

	return true
}

func equalReports(a, b *Report) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	if a.SampleRate != b.SampleRate || !equalValues(a.SISDR, b.SISDR) || !equalBands(a.Band, b.Band) || len(a.Channels) != len(b.Channels) {
		return false
	}

	for i := range a.Channels {
		if !equalChannels(&a.Channels[i], &b.Channels[i]) {
			return false
		}
	}

	return true
}

func equalChannels(a, b *ChannelReport) bool {
	if a.PreDelayError != b.PreDelayError || len(a.Bands) != len(b.Bands) ||
		!equalValues(a.PreDelayErrorMs, b.PreDelayErrorMs) ||
		!equalPairs(a.DRR, b.DRR) || !equalPairs(a.C50, b.C50) || !equalPairs(a.C80, b.C80) ||
		!equalValues(a.EDCDistance, b.EDCDistance) || !equalValues(a.NPM, b.NPM) ||
		!equalValues(a.LSDEarly, b.LSDEarly) || !equalValues(a.LSDLate, b.LSDLate) ||
		!equalValues(a.LSDEarlySmoothed, b.LSDEarlySmoothed) || !equalValues(a.LSDLateSmoothed, b.LSDLateSmoothed) ||
		!equalValues(a.Resynthesis, b.Resynthesis) ||
		!equalValues(a.NPMBand, b.NPMBand) || !equalPairs(a.DRRBand, b.DRRBand) ||
		!equalValues(a.LSDEarlyBand, b.LSDEarlyBand) || !equalValues(a.LSDLateBand, b.LSDLateBand) ||
		!equalValues(a.LSDEarlySmoothedBand, b.LSDEarlySmoothedBand) || !equalValues(a.LSDLateSmoothedBand, b.LSDLateSmoothedBand) {
		return false
	}

	for i, x := range a.Bands {
		y := b.Bands[i]
		if !equalValues(x.CenterFreq, y.CenterFreq) || !equalPairs(x.T60, y.T60) || !equalPairs(x.EDT, y.EDT) ||
			x.T60TrueFrom != y.T60TrueFrom || x.T60EstimateFrom != y.T60EstimateFrom ||
			!equalValues(x.FilterT60, y.FilterT60) || x.T60FilterLimited != y.T60FilterLimited ||
			x.EDTFilterLimited != y.EDTFilterLimited {
			return false
		}
	}

	return true
}

func equalBands(a, b Band) bool {
	if len(a.Intervals) != len(b.Intervals) || !equalValues(a.Share, b.Share) || !equalValues(a.ResolutionHz, b.ResolutionHz) {
		return false
	}

	for i, x := range a.Intervals {
		if !equalValues(x.LowHz, b.Intervals[i].LowHz) || !equalValues(x.HighHz, b.Intervals[i].HighHz) {
			return false
		}
	}

	return true
}

func equalPairs(a, b Pair) bool {
	return equalValues(a.True, b.True) && equalValues(a.Estimate, b.Estimate) && equalValues(a.Error, b.Error)
}

// equalValues reports whether a and b are the same number or both not
// finite.
func equalValues(a, b float64) bool {
	return a == b || !finite(a) && !finite(b)
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// textColumns are the columns of WriteText. The first two are aligned to the
// left, the others to the right.
var textColumns = []struct{ name, unit string }{
	{"estimator", ""},
	{"scenario", ""},
	{"ch", ""},
	{"pre_err", "smp"},
	{"t60_mean", "%"},
	{"t60_max", "%"},
	{"t60_n", ""},
	{"t60_flt", "t/e"},
	{"edt_mean", "%"},
	{"edt_flt", "t/e"},
	{"drr_err", "dB"},
	{"c50_err", "dB"},
	{"c80_err", "dB"},
	{"edc", "dB"},
	{"npm", "dB"},
	{"lsd_early", "dB"},
	{"lsd_late", "dB"},
	{"lsd_early_sm", "dB"},
	{"lsd_late_sm", "dB"},
	{"si_sdr", "dB"},
	{"resyn", "dB"},
	{"band_share", "%"},
	{"npm_band", "dB"},
	{"drr_band_err", "dB"},
	{"lsd_early_band", "dB"},
	{"lsd_late_band", "dB"},
	{"lsd_early_sm_band", "dB"},
	{"lsd_late_sm_band", "dB"},
}

// textLeftColumns is the number of columns aligned to the left.
const textLeftColumns = 2

// WriteText writes the table as aligned text: a line of column names, a line
// of units, and then, in the order of the rows, one line per estimator,
// scenario and channel. A row without a report gives one line with its
// error. The columns are:
//
//   - estimator, scenario, ch: the row and the channel, counted from 0;
//   - pre_err: the pre-delay error in samples;
//   - t60_mean, t60_max: the mean and the largest magnitude of the T60 error
//     in % over the octave bands in which the error exists, and t60_n: the
//     number of those bands of the number of bands;
//   - t60_flt: of the bands that enter t60_mean, the number in which the
//     true T60 is marked as limited by the octave filter and the number in
//     which the estimated one is (BandReport.T60FilterLimited), as
//     "true/estimate";
//   - edt_mean: the mean magnitude of the EDT error in %, likewise, and
//     edt_flt: the marks of the bands that enter it;
//   - drr_err, c50_err, c80_err: the errors in dB, estimate minus truth;
//   - edc: the EDC distance, npm: the NPM, lsd_early and lsd_late: the
//     log-spectral distances on raw bins, lsd_early_sm and lsd_late_sm: the
//     same after fractional-octave smoothing, si_sdr: the SI-SDR of ŝ (the same on every
//     channel of a row), resyn: the re-synthesis error; all in dB;
//   - band_share: the share in % of the range of the log-spectral distances
//     that the band excited by s covers (Band.Share, the same on every
//     channel of a row);
//   - npm_band, drr_band_err, lsd_early_band, lsd_late_band,
//     lsd_early_sm_band, lsd_late_sm_band: the scores restricted to that
//     band (ChannelReport.NPMBand and the others), in dB.
//
// A value that does not exist reads n/a, an infinite one +Inf or -Inf.
// Everything else the reports hold is in the JSON only.
func (t *Table) WriteText(w io.Writer) error {
	names := make([]string, len(textColumns))
	units := make([]string, len(textColumns))

	for i, c := range textColumns {
		names[i], units[i] = c.name, c.unit
	}

	type line struct {
		cells []string
		// tail replaces the cells after the first two.
		tail string
	}

	lines := []line{{cells: names}, {cells: units}}

	for _, row := range t.rows() {
		if row.Report == nil {
			msg := strings.Join(strings.Fields(row.Err), " ")
			if msg == "" {
				msg = "no report"
			}

			lines = append(lines, line{cells: []string{row.Estimator, row.Scenario}, tail: "error: " + msg})

			continue
		}

		for c := range row.Report.Channels {
			lines = append(lines, line{cells: textCells(row, c)})
		}
	}

	widths := make([]int, len(textColumns))

	for _, l := range lines {
		for i, cell := range l.cells {
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}

	var b strings.Builder

	for _, l := range lines {
		for i, cell := range l.cells {
			if i > 0 {
				b.WriteString("  ")
			}

			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell))
			if i < textLeftColumns {
				b.WriteString(cell + pad)
			} else {
				b.WriteString(pad + cell)
			}
		}

		if l.tail != "" {
			b.WriteString("  " + l.tail)
		}

		b.WriteByte('\n')
	}

	_, err := io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("metrics: write table: %w", err)
	}

	return nil
}

// textCells returns the cells of the line of one channel of a row.
func textCells(row Row, c int) []string {
	ch := row.Report.Channels[c]

	t60 := make([]float64, len(ch.Bands))
	edt := make([]float64, len(ch.Bands))

	var t60Marks, edtMarks [2]int

	for i, b := range ch.Bands {
		t60[i], edt[i] = b.T60.Error, b.EDT.Error

		if finite(b.T60.Error) {
			countMarks(&t60Marks, b.T60FilterLimited)
		}

		if finite(b.EDT.Error) {
			countMarks(&edtMarks, b.EDTFilterLimited)
		}
	}

	t60Mean, t60Max, t60N := magnitudes(t60)
	edtMean, _, _ := magnitudes(edt)

	return []string{
		row.Estimator,
		row.Scenario,
		strconv.Itoa(c),
		strconv.Itoa(ch.PreDelayError),
		formatValue(t60Mean, 1),
		formatValue(t60Max, 1),
		fmt.Sprintf("%d/%d", t60N, len(ch.Bands)),
		fmt.Sprintf("%d/%d", t60Marks[0], t60Marks[1]),
		formatValue(edtMean, 1),
		fmt.Sprintf("%d/%d", edtMarks[0], edtMarks[1]),
		formatValue(ch.DRR.Error, 2),
		formatValue(ch.C50.Error, 2),
		formatValue(ch.C80.Error, 2),
		formatValue(ch.EDCDistance, 2),
		formatValue(ch.NPM, 2),
		formatValue(ch.LSDEarly, 2),
		formatValue(ch.LSDLate, 2),
		formatValue(ch.LSDEarlySmoothed, 2),
		formatValue(ch.LSDLateSmoothed, 2),
		formatValue(row.Report.SISDR, 2),
		formatValue(ch.Resynthesis, 2),
		formatValue(100*row.Report.Band.Share, 1),
		formatValue(ch.NPMBand, 2),
		formatValue(ch.DRRBand.Error, 2),
		formatValue(ch.LSDEarlyBand, 2),
		formatValue(ch.LSDLateBand, 2),
		formatValue(ch.LSDEarlySmoothedBand, 2),
		formatValue(ch.LSDLateSmoothedBand, 2),
	}
}

// countMarks adds the marks of one band to the counts of the true and the
// estimated side.
func countMarks(counts *[2]int, m Marks) {
	if m.True {
		counts[0]++
	}

	if m.Estimate {
		counts[1]++
	}
}

// magnitudes returns the mean and the largest magnitude of the finite values
// of x and their number. Without a finite value the first two are NaN.
func magnitudes(x []float64) (mean, largest float64, n int) {
	sum := 0.0

	for _, v := range x {
		if !finite(v) {
			continue
		}

		sum += math.Abs(v)
		largest = math.Max(largest, math.Abs(v))
		n++
	}

	if n == 0 {
		return math.NaN(), math.NaN(), 0
	}

	return sum / float64(n), largest, n
}

// formatValue writes v with the given number of decimals; n/a for NaN.
func formatValue(v float64, decimals int) string {
	switch {
	case math.IsNaN(v):
		return "n/a"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	}

	s := strconv.FormatFloat(v, 'f', decimals, 64)
	// A small negative value rounds to "-0.00".
	if strings.Trim(s, "-0.") == "" {
		s = strings.TrimPrefix(s, "-")
	}

	return s
}
