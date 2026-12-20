package metrics

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

// unitImpulse returns 1.0 followed by seconds of zeros at the sample rate fs.
func unitImpulse(fs int, seconds float64) []float64 {
	h := make([]float64, 1+int(seconds*float64(fs)))
	h[0] = 1

	return h
}

// TestScoreFilterLimitedUnitImpulse scores a unit impulse followed by zeros,
// as truth and as estimate. Its decay times are those of the octave filter,
// and every band is marked on both sides. The values stay what they are.
func TestScoreFilterLimitedUnitImpulse(t *testing.T) {
	t.Parallel()

	for _, fs := range []int{testRate, 44100, 16000} {
		s := gaussian(1, fs/10)
		h := unitImpulse(fs, 0.5)
		truth := &Truth{SampleRate: fs, S: s, H: [][]float64{h}, PreDelay: []int{0}, Y: [][]float64{convolve(t, s, h)}}

		r, err := Score(truth, &Estimate{S: s, H: [][]float64{h}, PreDelay: []int{0}}, Options{})
		if err != nil {
			t.Fatal(err)
		}

		// The values of the analyser, unmarked and unchanged.
		bands, err := mir.NewAnalyzer(float64(fs)).AnalyzeBands(h, bank.Octave(1, float64(fs), bank.WithFrequencyRange(63, 8000)))
		if err != nil {
			t.Fatal(err)
		}

		for i, b := range r.Channels[0].Bands {
			t.Logf("%d Hz, %5.0f Hz: T60 %.4f s, EDT %.4f s, filter T60 %.4f s", fs, b.CenterFreq, b.T60.True, b.EDT.True, b.FilterT60)

			if b.T60.True != bands[i].Decay.T30 || b.EDT.True != bands[i].Decay.EDT || b.T60.Error != 0 {
				t.Errorf("%d Hz, %.0f Hz: T60 %g s, EDT %g s, error %g; the analyser gives %g s and %g s",
					fs, b.CenterFreq, b.T60.True, b.EDT.True, b.T60.Error, bands[i].Decay.T30, bands[i].Decay.EDT)
			}

			// From 0.1 s of zeros on the decay of a unit impulse does not
			// depend on their number: 0.5 s here, 1 s for the limit.
			if !near(b.FilterT60, b.T60.True, 1e-4) {
				t.Errorf("%d Hz, %.0f Hz: filter T60 %g s, the unit impulse reads %g s", fs, b.CenterFreq, b.FilterT60, b.T60.True)
			}

			all := Marks{True: true, Estimate: true}
			if b.T60FilterLimited != all || b.EDTFilterLimited != all {
				t.Errorf("%d Hz, %.0f Hz: marks T60 %+v, EDT %+v, want all set", fs, b.CenterFreq, b.T60FilterLimited, b.EDTFilterLimited)
			}
		}

		// The limit falls with the centre frequency, from 0.066 s at 63 Hz:
		// it is derived at each sample rate, and near half the sample rate
		// the filters differ (0.0011 s at 4 kHz at 48 kHz, 0.0013 s at
		// 16 kHz).
		bs := r.Channels[0].Bands
		if !near(bs[0].FilterT60, 0.066, 0.002) {
			t.Errorf("%d Hz: filter T60 %g s at %.0f Hz, want 0.066 s", fs, bs[0].FilterT60, bs[0].CenterFreq)
		}

		for i := 1; i < len(bs); i++ {
			if !(bs[i].FilterT60 < bs[i-1].FilterT60) {
				t.Errorf("%d Hz: filter T60 %g s at %.0f Hz after %g s at %.0f Hz, want it to fall",
					fs, bs[i].FilterT60, bs[i].CenterFreq, bs[i-1].FilterT60, bs[i-1].CenterFreq)
			}
		}
	}
}

// TestScoreFilterLimitedFactor holds the mark to FilterLimitFactor on tails
// without statistics: one tone at the centre of a band under the envelope
// of k times the limit of that band. At k = 2 the T60 and the EDT are
// marked, at k = 4 neither is, in every band.
func TestScoreFilterLimitedFactor(t *testing.T) {
	t.Parallel()

	limits := mustScore(t, newTestCase(t).truth, gaussian(1, 10), unitImpulse(testRate, 1), 0).Channels[0].Bands

	for i, band := range limits {
		for _, k := range []float64{2, 4} {
			t60 := k * band.FilterT60
			h := make([]float64, max(int(1.5*t60*testRate), testRate/5))

			for j := range h {
				h[j] = math.Sin(2*math.Pi*band.CenterFreq*float64(j)/testRate+0.3) * math.Pow(10, -3*float64(j)/(t60*testRate))
			}

			b := mustScore(t, monoTruth(t, gaussian(1, 10), h, 0), gaussian(1, 10), h, 0).Channels[0].Bands[i]
			t.Logf("%5.0f Hz, k = %g: T60 %.4f s (%.2f limits, %+.1f %%), EDT %.4f s (%.2f limits, %+.1f %%), marked %v, %v",
				b.CenterFreq, k, b.T60.True, b.T60.True/b.FilterT60, 100*(b.T60.True/t60-1),
				b.EDT.True, b.EDT.True/b.FilterT60, 100*(b.EDT.True/t60-1), b.T60FilterLimited.True, b.EDTFilterLimited.True)

			want := k < FilterLimitFactor
			if b.T60FilterLimited.True != want || b.EDTFilterLimited.True != want {
				t.Errorf("%.0f Hz, k = %g: T60 marked %v, EDT marked %v, want %v", b.CenterFreq, k, b.T60FilterLimited.True, b.EDTFilterLimited.True, want)
			}
		}
	}
}

// TestScoreFilterLimitedTails checks that real decays are not marked: the
// tails of the other tests, from 0.3 s, in no band; the unit impulse as the
// estimate of such a tail on the estimate's side only; and a band without
// a value carries no mark.
func TestScoreFilterLimitedTails(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	short := buildIR(0, decaying(gaussian(91, tailSamples(0.3)), 0.3), 0)

	for name, h := range map[string][]float64{"tail of 0.4 s": tc.h, "tail of 0.3 s": short} {
		for _, b := range mustScore(t, tc.truth, tc.s, h, 0).Channels[0].Bands {
			if b.T60FilterLimited != (Marks{}) || b.EDTFilterLimited != (Marks{}) {
				t.Errorf("%s, %.0f Hz: T60 %.3f s and %.3f s, EDT %.3f s and %.3f s marked %+v and %+v, want no mark",
					name, b.CenterFreq, b.T60.True, b.T60.Estimate, b.EDT.True, b.EDT.Estimate, b.T60FilterLimited, b.EDTFilterLimited)
			}
		}
	}

	r := mustScore(t, tc.truth, tc.s, unitImpulse(testRate, 1), 0)
	for _, b := range r.Channels[0].Bands {
		want := Marks{Estimate: true}
		if b.T60FilterLimited != want || b.EDTFilterLimited != want {
			t.Errorf("unit impulse as the estimate, %.0f Hz: marks %+v and %+v, want the estimate only", b.CenterFreq, b.T60FilterLimited, b.EDTFilterLimited)
		}
	}

	// A unit impulse of one sample has no decay time and no mark.
	for _, b := range mustScore(t, tc.truth, tc.s, []float64{1}, 0).Channels[0].Bands {
		if b.T60FilterLimited.Estimate || b.EDTFilterLimited.Estimate {
			t.Errorf("one sample, %.0f Hz: marks %+v and %+v on a NaN", b.CenterFreq, b.T60FilterLimited, b.EDTFilterLimited)
		}
	}

	// The text counts the marks of the bands that enter the mean, true and
	// estimated side.
	table := &Table{}
	table.Add("impulse", "tail", r)

	var text bytes.Buffer

	err := table.WriteText(&text)
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimSpace(text.String()), "\n")
	header, row := strings.Fields(lines[0]), strings.Fields(lines[2])

	for _, column := range []string{"t60_flt", "edt_flt"} {
		i := indexOf(header, column)
		if i < 0 || row[i] != "0/8" {
			t.Errorf("column %s: %q in\n%s, want 0/8", column, row[max(i, 0)], text.String())
		}
	}
}

func indexOf(x []string, s string) int {
	for i, v := range x {
		if v == s {
			return i
		}
	}

	return -1
}
