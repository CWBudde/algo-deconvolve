package metrics

import (
	"math"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/spectrum"
	algofft "github.com/cwbudde/algo-fft"
)

// lsdCase is one estimate of the smoothed log-spectral distance tests.
type lsdCase struct {
	name string
	h    []float64
}

// lsdCases returns the truth of TestScoreLogSpectralDistanceOfIndependentTails
// for the given seed (a Polack tail of 0.4 s, built as in that test) and the
// estimates of the measurement: the truth itself, another realisation of the
// same tail, the same tail with a T60 20 % longer (from the same noise and
// from the other one), the late part doubled, and the other realisation with
// its late part 1 dB louder.
func lsdCases(seed, other int64) (truth []float64, cases []lsdCase) {
	const t60 = 0.4

	n := tailSamples(1.2 * t60)
	h := buildIR(0, decaying(gaussian(seed, n), t60), 0)
	otherTail := buildIR(0, decaying(gaussian(other, n), t60), 0)

	// The split of 50 ms; the direct path is sample 0.
	split := testRate / 20

	doubled := append([]float64(nil), h...)
	for i := split; i < len(doubled); i++ {
		doubled[i] *= 2
	}

	louder := append([]float64(nil), otherTail...)
	for i := split; i < len(louder); i++ {
		louder[i] *= math.Pow(10, 1.0/20)
	}

	return h, []lsdCase{
		{"itself", h},
		{"other realisation", otherTail},
		{"T60 +20 %, same noise", buildIR(0, decaying(gaussian(seed, n), 1.2*t60), 0)},
		{"T60 +20 %, other noise", buildIR(0, decaying(gaussian(other, n), 1.2*t60), 0)},
		{"late part doubled", doubled},
		{"other realisation, late +1 dB", louder},
	}
}

// TestScoreSmoothedLogSpectralDistance measures the log-spectral distance on
// raw bins and smoothed in 1/1, 1/3 and 1/6 octave on the Polack tails of
// TestScoreLogSpectralDistanceOfIndependentTails, three pairs of seeds.
//
// Measured (late part, smoothed in 1/1 | 1/3 | 1/6 octave; raw 7.7–8.3 dB):
// another realisation reads 0.54–0.84 | 1.10–1.20 | 1.45–1.58 dB, a T60 20 %
// longer from the other noise 1.18–1.55 | 1.43–1.77 | 1.72–1.99 dB. The
// early part reads 6.8 dB raw and 0.34–0.43 | 0.63–0.74 | 1.02–1.16 dB
// smoothed for another realisation; the change of T60 barely reaches the
// first 50 ms (0.16 dB from the same noise). Octave smoothing reads the
// realisation nearest to 0 and separates the longer decay from it in every
// pair, so it is the default; the finer smoothings separate less, in one
// pair by 0.23 dB (1/3) and 0.14 dB (1/6).
func TestScoreSmoothedLogSpectralDistance(t *testing.T) {
	t.Parallel()

	s := gaussian(1, testRate/10)
	doubledDB := 20 * math.Log10(2)

	for _, seeds := range [][2]int64{{41, 42}, {43, 44}, {45, 46}} {
		h, cases := lsdCases(seeds[0], seeds[1])
		truth := monoTruth(t, s, h, 0)
		late := map[string]float64{}

		for _, fraction := range []int{1, 3, 6} {
			for _, c := range cases {
				r, err := Score(truth, &Estimate{S: s, H: [][]float64{c.h}, PreDelay: []int{0}}, Options{LSDSmoothing: fraction})
				if err != nil {
					t.Fatal(err)
				}

				ch := r.Channels[0]
				t.Logf("seeds %v, 1/%d octave, %-30s raw early %.3f late %.3f dB, smoothed early %.3f late %.3f dB",
					seeds, fraction, c.name+":", ch.LSDEarly, ch.LSDLate, ch.LSDEarlySmoothed, ch.LSDLateSmoothed)

				if fraction == DefaultLSDSmoothing {
					late[c.name] = ch.LSDLateSmoothed
				}

				switch c.name {
				case "itself":
					if ch.LSDEarly != 0 || ch.LSDLate != 0 || ch.LSDEarlySmoothed != 0 || ch.LSDLateSmoothed != 0 {
						t.Errorf("seeds %v, 1/%d octave: the truth against itself reads %g, %g, %g, %g dB, want exactly 0",
							seeds, fraction, ch.LSDEarly, ch.LSDLate, ch.LSDEarlySmoothed, ch.LSDLateSmoothed)
					}
				case "late part doubled":
					// A gain of 2 multiplies every smoothed power by 4.
					if ch.LSDEarlySmoothed != 0 || !near(ch.LSDLateSmoothed, doubledDB, 1e-9) {
						t.Errorf("seeds %v, 1/%d octave: late part doubled reads early %g, late %.10f dB smoothed, want 0 and %.10f",
							seeds, fraction, ch.LSDEarlySmoothed, ch.LSDLateSmoothed, doubledDB)
					}
				case "other realisation":
					if !(ch.LSDLate > 7) || !(ch.LSDEarly > 6) {
						t.Errorf("seeds %v: another realisation reads %.2f and %.2f dB raw, want above 6 and 7", seeds, ch.LSDEarly, ch.LSDLate)
					}
				}
			}
		}

		// At the default: the realisation reads near 0, below the longer
		// decay of the same noise statistics, and a level error of 1 dB
		// stands out of it.
		realisation := late["other realisation"]
		if !(realisation < 1) {
			t.Errorf("seeds %v: another realisation reads %.3f dB smoothed, want below 1 dB (raw: 7.7–8.3 dB)", seeds, realisation)
		}

		if longer := late["T60 +20 %, other noise"]; !(longer > realisation+0.3) {
			t.Errorf("seeds %v: a T60 20 %% longer reads %.3f dB, another realisation %.3f dB; want the first above the second by 0.3 dB",
				seeds, longer, realisation)
		}

		if louder := late["other realisation, late +1 dB"]; !(louder > 1) {
			t.Errorf("seeds %v: another realisation 1 dB louder reads %.3f dB, want above 1 dB", seeds, louder)
		}
	}
}

// TestScoreSmoothedLogSpectralDistanceEdges checks the smoothed distance
// where the raw one is undefined or 0, and that it follows the option.
func TestScoreSmoothedLogSpectralDistanceEdges(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	// Without a late part, both late distances are NaN; the unit impulse
	// against itself reads 0 early.
	impulse := []float64{1}
	truth := &Truth{SampleRate: testRate, S: tc.s, H: [][]float64{impulse}, PreDelay: []int{0}, Y: [][]float64{tc.s}}

	ch := mustScore(t, truth, tc.s, impulse, 0).Channels[0]
	if ch.LSDEarlySmoothed != 0 || !math.IsNaN(ch.LSDLateSmoothed) {
		t.Errorf("unit impulse: smoothed early %g dB, late %g dB, want 0 and NaN", ch.LSDEarlySmoothed, ch.LSDLateSmoothed)
	}

	// An all-zero estimate has no spectrum.
	ch = mustScore(t, tc.truth, tc.s, make([]float64, len(tc.h)), tc.pre).Channels[0]
	if !math.IsNaN(ch.LSDEarlySmoothed) || !math.IsNaN(ch.LSDLateSmoothed) {
		t.Errorf("all-zero ĥ: smoothed early %g dB, late %g dB, want NaN", ch.LSDEarlySmoothed, ch.LSDLateSmoothed)
	}

	// At 8 kHz the bands of the upper edge reach half the sample rate; the
	// truth against itself still reads 0.
	low := *tc.truth
	low.SampleRate = 8000

	r, err := Score(&low, &Estimate{S: tc.s, H: [][]float64{tc.h}, PreDelay: []int{tc.pre}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if ch := r.Channels[0]; ch.LSDEarlySmoothed != 0 || ch.LSDLateSmoothed != 0 {
		t.Errorf("8 kHz: smoothed early %g dB, late %g dB, want 0 and 0", ch.LSDEarlySmoothed, ch.LSDLateSmoothed)
	}

	// The raw distances do not depend on the smoothing; the smoothed ones
	// do, and the zero value is the default.
	est := buildIR(tc.pre, decaying(gaussian(81, tailSamples(0.4)), 0.4), 3)
	score := func(fraction int) ChannelReport {
		r, err := Score(tc.truth, &Estimate{S: tc.s, H: [][]float64{est}, PreDelay: []int{tc.pre}}, Options{LSDSmoothing: fraction})
		if err != nil {
			t.Fatal(err)
		}

		return r.Channels[0]
	}

	def, octave, third := score(0), score(DefaultLSDSmoothing), score(3)
	if def.LSDLateSmoothed != octave.LSDLateSmoothed || def.LSDEarlySmoothed != octave.LSDEarlySmoothed {
		t.Errorf("zero option: %g, %g dB; default %g, %g dB", def.LSDEarlySmoothed, def.LSDLateSmoothed, octave.LSDEarlySmoothed, octave.LSDLateSmoothed)
	}

	if third.LSDLate != octave.LSDLate || third.LSDEarly != octave.LSDEarly || third.LSDLateSmoothed == octave.LSDLateSmoothed {
		t.Errorf("1/3 against 1/1 octave: raw %g, %g against %g, %g dB; smoothed late %g against %g dB",
			third.LSDEarly, third.LSDLate, octave.LSDEarly, octave.LSDLate, third.LSDLateSmoothed, octave.LSDLateSmoothed)
	}
}

// TestScoreSmoothedLogSpectralDistanceByHand computes the smoothed late
// distance of one estimate from the definition: the power of every bin from
// 1 to half the FFT length smoothed by spectrum.SmoothFractionalOctave, the
// bins of 44.7 Hz to 11.2 kHz taken from that, each limited to 120 dB under
// its largest, and the RMS of the level difference. Smoothing only the bins
// of the range would give the bins near its edges half a band, and another
// value.
func TestScoreSmoothedLogSpectralDistanceByHand(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	est := buildIR(tc.pre, decaying(gaussian(83, tailSamples(0.4)), 0.4), 3)

	for _, fraction := range []int{1, 3} {
		r, err := Score(tc.truth, &Estimate{S: tc.s, H: [][]float64{est}, PreDelay: []int{tc.pre}}, Options{LSDSmoothing: fraction})
		if err != nil {
			t.Fatal(err)
		}

		split := testRate / 20
		a, b := tc.h[tc.pre+split:], est[tc.pre+split:]

		n := 2
		for n < max(len(a), len(b)) || float64(n) < 4*testRate/lsdLowHz {
			n *= 2
		}

		lo := int(math.Ceil(lsdLowHz * float64(n) / testRate))
		hi := int(math.Floor(lsdHighHz * float64(n) / testRate))

		plan, err := algofft.NewPlanReal64(n)
		if err != nil {
			t.Fatal(err)
		}

		smoothed := func(x []float64) []float64 {
			padded := make([]float64, n)
			copy(padded, x)

			bins := make([]complex128, plan.SpectrumLen())
			if err := plan.Forward(bins, padded); err != nil {
				t.Fatal(err)
			}

			freqs := make([]float64, n/2)
			for k := range freqs {
				freqs[k] = float64(k+1) * testRate / float64(n)
			}

			out, err := spectrum.SmoothFractionalOctave(freqs, spectrum.Power(bins[1:n/2+1]), fraction)
			if err != nil {
				t.Fatal(err)
			}

			return out[lo-1 : hi]
		}

		la, okA := levels(smoothed(a))
		lb, okB := levels(smoothed(b))

		if !okA || !okB {
			t.Fatal("no spectrum")
		}

		sum := 0.0
		for k := range la {
			sum += (la[k] - lb[k]) * (la[k] - lb[k])
		}

		want := math.Sqrt(sum / float64(len(la)))
		got := r.Channels[0].LSDLateSmoothed
		t.Logf("1/%d octave: smoothed late distance %.12f dB, by hand %.12f dB", fraction, got, want)

		if !near(got, want, 1e-9) {
			t.Errorf("1/%d octave: smoothed late distance %.12f dB, by hand %.12f dB", fraction, got, want)
		}
	}
}
