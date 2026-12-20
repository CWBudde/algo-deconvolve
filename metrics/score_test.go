package metrics

import (
	"math"
	"slices"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

// near reports whether got lies within tol of want.
func near(got, want, tol float64) bool {
	return math.Abs(got-want) <= tol
}

func TestScoreT60Error(t *testing.T) {
	t.Parallel()

	// The reverberation time of the estimate is 20 % longer in every band.
	// The tails are tones, one per band and with other phases in the
	// estimate, so that each band has one decay rate and no statistics.
	const t60 = 1.0

	n := tailSamples(1.2 * t60)
	s := gaussian(1, testRate/10)
	h := buildIR(0, toneTail(2, t60, n), 0)
	est := buildIR(0, toneTail(3, 1.2*t60, n), 0)

	r := mustScore(t, monoTruth(t, s, h, 0), s, est, 0)

	bands := r.Channels[0].Bands
	if len(bands) != 8 {
		t.Fatalf("got %d bands, want the 8 octaves from 63 Hz to 8 kHz", len(bands))
	}

	for _, b := range bands {
		t.Logf("%5.0f Hz: T60 %.4f s (%s) → %.4f s (%s), %+.3f %%; EDT %.4f s → %.4f s, %+.2f %%",
			b.CenterFreq, b.T60.True, b.T60TrueFrom, b.T60.Estimate, b.T60EstimateFrom, b.T60.Error,
			b.EDT.True, b.EDT.Estimate, b.EDT.Error)

		if !near(b.T60.Error, 20, 5) {
			t.Errorf("%.0f Hz: T60 error = %+.2f %%, want +20 ± 5", b.CenterFreq, b.T60.Error)
		}

		if !near(b.T60.True, t60, 0.01*t60) {
			t.Errorf("%.0f Hz: true T60 = %.4f s, want %g s ± 1 %%", b.CenterFreq, b.T60.True, t60)
		}

		if !near(b.EDT.Error, 20, 5) {
			t.Errorf("%.0f Hz: EDT error = %+.2f %%, want +20 ± 5", b.CenterFreq, b.EDT.Error)
		}

		if b.T60TrueFrom != DecayT30 || b.T60EstimateFrom != DecayT30 {
			t.Errorf("%.0f Hz: T60 taken from %q and %q, want T30 for both", b.CenterFreq, b.T60TrueFrom, b.T60EstimateFrom)
		}

		if want := 100 * (b.T60.Estimate/b.T60.True - 1); b.T60.Error != want {
			t.Errorf("%.0f Hz: T60 error = %g, want %g from the two values", b.CenterFreq, b.T60.Error, want)
		}
	}

	if lo, hi := bands[0].CenterFreq, bands[7].CenterFreq; !near(lo, 63, 1) || !near(hi, 8000, 100) {
		t.Errorf("bands run from %.1f Hz to %.1f Hz, want 63 Hz to 8 kHz", lo, hi)
	}
}

// TestScoreT60ErrorOfNoiseTails is the same comparison on two independent
// tails of Gaussian noise (Polack's model), 1.0 s against 1.2 s.
//
// From 1 kHz up the error reads +20 % within 5 percentage points. Below, it
// does not, and the limit here is 15 points: one realisation of a noise tail
// does not have the reverberation time of its envelope. An octave band of
// bandwidth B holds about B·T60 independent values of the decay, 45 at 63 Hz,
// and the T30 measured on the truth alone is already 3 to 5 % off the 1.0 s
// it was built with. The scorer reports the ratio of the two measured values
// correctly (TestScoreT60Error, TestScoreTrueValuesMatchAnalyzer); what moves
// is the T30 of the fixtures.
func TestScoreT60ErrorOfNoiseTails(t *testing.T) {
	t.Parallel()

	const t60 = 1.0

	n := tailSamples(1.2 * t60)
	s := gaussian(1, testRate/10)
	h := buildIR(0, decaying(gaussian(2, n), t60), 0)
	est := buildIR(0, decaying(gaussian(3, n), 1.2*t60), 0)

	for _, b := range mustScore(t, monoTruth(t, s, h, 0), s, est, 0).Channels[0].Bands {
		t.Logf("%5.0f Hz: T60 %.3f s → %.3f s, %+.1f %%", b.CenterFreq, b.T60.True, b.T60.Estimate, b.T60.Error)

		tol := 5.0
		if b.CenterFreq < 900 {
			tol = 15
		}

		if !near(b.T60.Error, 20, tol) {
			t.Errorf("%.0f Hz: T60 error = %+.2f %%, want +20 ± %g", b.CenterFreq, b.T60.Error, tol)
		}
	}
}

func TestScoreDRRError(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	// The tail raised by 3 dB, the direct path unchanged.
	est := scaled(tc.h, math.Pow(10, 3.0/20))
	est[tc.pre] = 1

	ch := mustScore(t, tc.truth, tc.s, est, tc.pre).Channels[0]
	t.Logf("DRR %.4f dB → %.4f dB, error %+.4f dB; C50 error %+.4f dB, C80 error %+.4f dB",
		ch.DRR.True, ch.DRR.Estimate, ch.DRR.Error, ch.C50.Error, ch.C80.Error)

	if !near(ch.DRR.True, 3, 1e-9) {
		t.Errorf("true DRR = %g dB, want the 3 dB the test IR was built with", ch.DRR.True)
	}

	if !near(ch.DRR.Error, -3, 0.1) {
		t.Errorf("DRR error = %+.4f dB, want −3 ± 0.1", ch.DRR.Error)
	}

	if ch.DRR.Error != ch.DRR.Estimate-ch.DRR.True {
		t.Errorf("DRR error = %g, want the difference %g", ch.DRR.Error, ch.DRR.Estimate-ch.DRR.True)
	}

	// More tail lowers the clarity as well, by less than 3 dB because the
	// first 50 ms hold part of the tail.
	if !(ch.C50.Error < 0 && ch.C50.Error > -3) || !(ch.C80.Error < 0 && ch.C80.Error > -3) {
		t.Errorf("C50 error = %+.3f dB, C80 error = %+.3f dB, want both in (−3, 0)", ch.C50.Error, ch.C80.Error)
	}
}

func TestScoreNPM(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	noise := gaussian(21, len(tc.h))

	// An error orthogonal to h at −20 dB relative to ‖h‖. The estimate then
	// makes the angle θ with h, tan θ = 0.1, and the NPM is sin θ: 0.043 dB
	// below −20 dB.
	at20 := added(tc.h, orthogonalTo(noise, tc.h, -20))
	got := mustScore(t, tc.truth, tc.s, at20, tc.pre).Channels[0].NPM
	want := -20 - 10*math.Log10(1.01)
	t.Logf("orthogonal error at −20 dB: NPM %.5f dB, closed form %.5f dB", got, want)

	if !near(got, want, 0.01) {
		t.Errorf("NPM = %.5f dB, want %.5f ± 0.01", got, want)
	}

	// The orthogonal error that leaves a projection error of exactly −20 dB:
	// tan θ = tan(asin 0.1).
	level := 20 * math.Log10(math.Tan(math.Asin(0.1)))
	exact := added(tc.h, orthogonalTo(noise, tc.h, level))
	got = mustScore(t, tc.truth, tc.s, exact, tc.pre).Channels[0].NPM
	t.Logf("orthogonal error at %.5f dB: NPM %.5f dB", level, got)

	if !near(got, -20, 0.01) {
		t.Errorf("NPM = %.5f dB, want −20 ± 0.01", got)
	}

	// An estimate orthogonal to h, and one without energy, explain nothing.
	for name, est := range map[string][]float64{
		"orthogonal": orthogonalTo(noise, tc.h, 0),
		"zero":       make([]float64, len(tc.h)),
	} {
		if got := mustScore(t, tc.truth, tc.s, est, tc.pre).Channels[0].NPM; !near(got, 0, 1e-9) {
			t.Errorf("%s estimate: NPM = %g dB, want 0", name, got)
		}
	}
}

// TestScorePreEcho gives the estimate energy before its direct path. The
// NPM counts it; everything that is taken from the direct path on does not
// see it.
func TestScorePreEcho(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	// Noise in the samples before the direct path, 20 dB below ‖h‖. h is
	// zero there, so the noise is orthogonal to it.
	echo := make([]float64, len(tc.h))
	copy(echo, gaussian(25, tc.pre))
	echo = scaled(echo, math.Sqrt(sumSquares(tc.h)/sumSquares(echo))*math.Pow(10, -20.0/20))

	ch := mustScore(t, tc.truth, tc.s, added(tc.h, echo), tc.pre).Channels[0]
	want := -20 - 10*math.Log10(1.01)
	t.Logf("pre-echo at −20 dB: NPM %.5f dB, re-synthesis %.2f dB", ch.NPM, ch.Resynthesis)

	if !near(ch.NPM, want, 0.01) {
		t.Errorf("NPM = %.5f dB, want %.5f ± 0.01", ch.NPM, want)
	}

	if ch.DRR.Error != 0 || ch.C50.Error != 0 || ch.C80.Error != 0 || ch.EDCDistance != 0 || ch.LSDEarly != 0 || ch.LSDLate != 0 {
		t.Errorf("the pre-echo changes what is taken from the direct path on: %+v", ch)
	}

	for _, b := range ch.Bands {
		if b.T60.Error != 0 || b.EDT.Error != 0 {
			t.Errorf("%.0f Hz: T60 error %g %%, EDT error %g %%, want 0", b.CenterFreq, b.T60.Error, b.EDT.Error)
		}
	}

	// The re-synthesis has the echo as well.
	if !(ch.Resynthesis > -25 && ch.Resynthesis < -15) {
		t.Errorf("re-synthesis error = %.2f dB, want about −20", ch.Resynthesis)
	}
}

func TestScoreSISDR(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	// Noise 15 dB below s and orthogonal to it, so that the projection of the
	// estimate onto s is s itself.
	noise := orthogonalTo(gaussian(31, len(tc.s)), tc.s, -15)
	got := mustScore(t, tc.truth, added(tc.s, noise), tc.h, tc.pre).SISDR
	t.Logf("noise at −15 dB: SI-SDR %.5f dB", got)

	if !near(got, 15, 0.01) {
		t.Errorf("SI-SDR = %.5f dB, want 15 ± 0.01", got)
	}

	// The estimate of the trivial split holds the reverberation: what follows
	// the end of s counts as distortion.
	longer := mustScore(t, tc.truth, tc.truth.Y[0], tc.h, tc.pre).SISDR
	if !(longer < 15) || math.IsInf(longer, 0) {
		t.Errorf("SI-SDR of the observation against s = %.2f dB, want a finite value below 15 dB", longer)
	}
}

func TestScoreLogSpectralDistance(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	// 50 ms after the direct path.
	split := tc.pre + testRate/20

	est := append([]float64(nil), tc.h...)
	for i := split; i < len(est); i++ {
		est[i] *= 2
	}

	ch := mustScore(t, tc.truth, tc.s, est, tc.pre).Channels[0]
	t.Logf("late part doubled: early %.5f dB, late %.5f dB", ch.LSDEarly, ch.LSDLate)

	if ch.LSDEarly != 0 {
		t.Errorf("early distance = %g dB, want exactly 0", ch.LSDEarly)
	}

	if !near(ch.LSDLate, 20*math.Log10(2), 0.01) {
		t.Errorf("late distance = %.5f dB, want 6.02 ± 0.01", ch.LSDLate)
	}

	// The split is an option: at 20 ms the doubled part starts 30 ms into the
	// late part, and the early part is untouched as before.
	r, err := Score(tc.truth, &Estimate{S: tc.s, H: [][]float64{est}, PreDelay: []int{tc.pre}}, Options{SplitMs: 20})
	if err != nil {
		t.Fatal(err)
	}

	if ch := r.Channels[0]; ch.LSDEarly != 0 || !(ch.LSDLate > 0 && ch.LSDLate < 20*math.Log10(2)) {
		t.Errorf("split at 20 ms: early %g dB, late %g dB, want 0 and a value in (0, 6.02)", ch.LSDEarly, ch.LSDLate)
	}

	// The early part halved instead.
	est = append([]float64(nil), tc.h...)
	for i := tc.pre; i < split; i++ {
		est[i] *= 0.5
	}

	ch = mustScore(t, tc.truth, tc.s, est, tc.pre).Channels[0]
	if !near(ch.LSDEarly, 20*math.Log10(2), 0.01) || ch.LSDLate != 0 {
		t.Errorf("early part halved: early %g dB, late %g dB, want 6.02 and 0", ch.LSDEarly, ch.LSDLate)
	}
}

// TestScoreLogSpectralDistanceOfIndependentTails records what the distance
// reads for an estimate that is statistically right but not the same
// waveform: the level of each bin of a noise-like tail is that of a Rayleigh
// magnitude (standard deviation 5.57 dB), so two realisations differ by
// √2 · 5.57 = 7.88 dB.
func TestScoreLogSpectralDistanceOfIndependentTails(t *testing.T) {
	t.Parallel()

	n := tailSamples(0.4)
	s := gaussian(1, testRate/10)
	h := buildIR(0, decaying(gaussian(41, n), 0.4), 0)
	est := buildIR(0, decaying(gaussian(42, n), 0.4), 0)

	ch := mustScore(t, monoTruth(t, s, h, 0), s, est, 0).Channels[0]
	t.Logf("two realisations of one tail: early %.2f dB, late %.2f dB, EDC distance %.2f dB, NPM %.2f dB",
		ch.LSDEarly, ch.LSDLate, ch.EDCDistance, ch.NPM)

	if !near(ch.LSDLate, 7.88, 0.5) {
		t.Errorf("late distance = %.2f dB, want 7.88 ± 0.5", ch.LSDLate)
	}

	if !(ch.EDCDistance < 1) {
		t.Errorf("EDC distance = %.2f dB, want below 1 dB for equal decays", ch.EDCDistance)
	}
}

func TestScoreEDCDistance(t *testing.T) {
	t.Parallel()

	// Smooth exponential decays, long enough to pass the floor of −60 dB:
	// the decay curves are the lines −60·t/T60 dB.
	envelope := func(t60 float64) []float64 {
		ones := make([]float64, tailSamples(1.0))
		for i := range ones {
			ones[i] = 1
		}

		return decaying(ones, t60)
	}

	s := gaussian(1, testRate/10)
	h := envelope(0.5)
	truth := monoTruth(t, s, h, 0)

	if got := mustScore(t, truth, s, h, 0).Channels[0].EDCDistance; got != 0 {
		t.Errorf("distance of a curve from itself = %g dB, want exactly 0", got)
	}

	// Between T60 = 0.5 s and 0.6 s the curves differ by 20·t dB until the
	// true one reaches the floor at 0.5 s, then by 60 − 100·t dB until the
	// estimate reaches it at 0.6 s: an area of 3 dB·s over 0.6 s.
	longer := mustScore(t, truth, s, envelope(0.6), 0).Channels[0].EDCDistance
	t.Logf("T60 0.5 s against 0.6 s: EDC distance %.4f dB", longer)

	if !near(longer, 5, 0.05) {
		t.Errorf("EDC distance = %.4f dB, want 5 ± 0.05", longer)
	}

	// The distance is symmetric.
	swapped := mustScore(t, monoTruth(t, s, envelope(0.6), 0), s, h, 0).Channels[0].EDCDistance
	if !near(swapped, longer, 1e-9) {
		t.Errorf("EDC distance = %g dB one way and %g dB the other", longer, swapped)
	}

	// A unit impulse against the decay: the estimate is at the floor from the
	// second sample on, so the distance is the mean height of the true curve
	// above the floor, 30 dB.
	impulse := mustScore(t, truth, s, []float64{1}, 0).Channels[0].EDCDistance
	if !near(impulse, 30, 0.05) {
		t.Errorf("EDC distance of a unit impulse = %.4f dB, want 30 ± 0.05", impulse)
	}

	// The floor is an option: with −30 dB the same area is cut to a quarter
	// and the duration to a half.
	r, err := Score(truth, &Estimate{S: s, H: [][]float64{envelope(0.6)}, PreDelay: []int{0}}, Options{EDCFloorDB: -30})
	if err != nil {
		t.Fatal(err)
	}

	if got := r.Channels[0].EDCDistance; !near(got, 2.5, 0.05) {
		t.Errorf("EDC distance with a floor of −30 dB = %.4f dB, want 2.5 ± 0.05", got)
	}
}

func TestScoreResynthesisError(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	// Noise in the observation, 30 dB below the reverberant signal.
	clean := tc.truth.Y[0]
	noise := scaled(gaussian(51, len(clean)), 1)
	noise = scaled(noise, math.Sqrt(sumSquares(clean)/sumSquares(noise))*math.Pow(10, -30.0/20))
	truth := *tc.truth
	truth.Y = [][]float64{added(clean, noise)}

	want := 10 * math.Log10(sumSquares(noise)/sumSquares(truth.Y[0]))
	got := mustScore(t, &truth, tc.s, tc.h, tc.pre).Channels[0].Resynthesis
	t.Logf("noise at −30 dB: re-synthesis error %.4f dB, ‖v‖/‖y‖ = %.4f dB", got, want)

	if !near(got, want, 0.001) {
		t.Errorf("re-synthesis error = %.4f dB, want %.4f ± 0.001", got, want)
	}

	// An estimate that explains nothing leaves the whole observation.
	zero := mustScore(t, &truth, make([]float64, len(tc.s)), tc.h, tc.pre).Channels[0].Resynthesis
	if zero != 0 {
		t.Errorf("re-synthesis error of an all-zero ŝ = %g dB, want 0", zero)
	}

	// The trivial split ĥ = δ, ŝ = y reproduces the observation.
	trivial := mustScore(t, &truth, truth.Y[0], []float64{1}, 0).Channels[0].Resynthesis
	if !math.IsInf(trivial, -1) {
		t.Errorf("re-synthesis error of the trivial split = %g dB, want −Inf", trivial)
	}
}

func TestScoreScaleInvariance(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	sHat := added(tc.s, orthogonalTo(gaussian(61, len(tc.s)), tc.s, -12))
	hHat := added(tc.h, orthogonalTo(gaussian(62, len(tc.h)), tc.h, -17))

	base := mustScore(t, tc.truth, sHat, hHat, tc.pre)

	for _, g := range []float64{0.01, -1, 3.7, 1e6} {
		r := mustScore(t, tc.truth, scaled(sHat, g), scaled(hHat, 1/g), tc.pre)

		if !near(r.SISDR, base.SISDR, 1e-9) {
			t.Errorf("ŝ scaled by %g: SI-SDR = %.12f dB, want %.12f", g, r.SISDR, base.SISDR)
		}

		if !near(r.Channels[0].NPM, base.Channels[0].NPM, 1e-9) {
			t.Errorf("ĥ scaled by %g: NPM = %.12f dB, want %.12f", 1/g, r.Channels[0].NPM, base.Channels[0].NPM)
		}
	}

	// The scale is not lost: it shows where it matters for a convolution
	// reverb, in the level of the early part.
	louder := mustScore(t, tc.truth, sHat, scaled(tc.h, 2), tc.pre).Channels[0]
	if !near(louder.LSDEarly, 20*math.Log10(2), 0.01) || louder.NPM > -200 {
		t.Errorf("ĥ doubled: early distance %g dB, NPM %g dB, want 6.02 and below −200", louder.LSDEarly, louder.NPM)
	}
}

func TestScoreTrueValuesMatchAnalyzer(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	est := buildIR(5, decaying(gaussian(71, tailSamples(0.3)), 0.3), -2)
	ch := mustScore(t, tc.truth, tc.s, est, 5).Channels[0]

	an := mir.NewAnalyzer(testRate)

	// The analyser is called on the whole impulse response, pre-delay
	// included: it starts at the peak by itself, and the peak is the direct
	// path.
	check := func(name string, h []float64, drr, c50, c80 float64, pick func(BandReport) (t60, edt float64, from DecaySource)) {
		wantDRR, err := an.DRR(h, mir.DefaultDRRWindowMs)
		if err != nil {
			t.Fatal(err)
		}

		broadband, err := an.Analyze(h)
		if err != nil {
			t.Fatal(err)
		}

		if drr != wantDRR || c50 != broadband.C50 || c80 != broadband.C80 {
			t.Errorf("%s: DRR, C50, C80 = %g, %g, %g dB, the analyser gives %g, %g, %g",
				name, drr, c50, c80, wantDRR, broadband.C50, broadband.C80)
		}

		bands, err := an.AnalyzeBands(h, bank.Octave(1, testRate, bank.WithFrequencyRange(63, 8000)))
		if err != nil {
			t.Fatal(err)
		}

		if len(bands) != len(ch.Bands) {
			t.Fatalf("%s: got %d bands, the analyser gives %d", name, len(ch.Bands), len(bands))
		}

		for i, b := range bands {
			if b.DecayErr != nil || b.Decay.T30 <= 0 || b.Decay.EDT <= 0 {
				t.Fatalf("%s, %.0f Hz: the analyser gives no T30 or EDT (%v)", name, b.CenterFreq, b.DecayErr)
			}

			t60, edt, from := pick(ch.Bands[i])
			if ch.Bands[i].CenterFreq != b.CenterFreq || t60 != b.Decay.T30 || edt != b.Decay.EDT || from != DecayT30 {
				t.Errorf("%s, %.0f Hz: T60 = %g s from %q, EDT = %g s; the analyser gives T30 = %g s, EDT = %g s",
					name, b.CenterFreq, t60, from, edt, b.Decay.T30, b.Decay.EDT)
			}
		}
	}

	check("truth", tc.h, ch.DRR.True, ch.C50.True, ch.C80.True,
		func(b BandReport) (float64, float64, DecaySource) { return b.T60.True, b.EDT.True, b.T60TrueFrom })
	check("estimate", est, ch.DRR.Estimate, ch.C50.Estimate, ch.C80.Estimate,
		func(b BandReport) (float64, float64, DecaySource) {
			return b.T60.Estimate, b.EDT.Estimate, b.T60EstimateFrom
		})
}

// TestScoreT20Fallback uses a tail over a noise floor 40 dB below its start:
// the range of T30 ends less than 10 dB above the floor, so the analyser
// gives T20 only.
func TestScoreT20Fallback(t *testing.T) {
	t.Parallel()

	n := tailSamples(0.5)
	s := gaussian(1, testRate/10)
	tail := decaying(gaussian(81, n), 0.5)
	floor := scaled(gaussian(82, n), math.Pow(10, -40.0/20))
	h := buildIR(0, tail, -10)
	noisy := buildIR(0, added(tail, floor), -10)

	an := mir.NewAnalyzer(testRate)

	bands, err := an.AnalyzeBands(noisy, bank.Octave(1, testRate, bank.WithFrequencyRange(63, 8000)))
	if err != nil {
		t.Fatal(err)
	}

	ch := mustScore(t, monoTruth(t, s, h, 0), s, noisy, 0).Channels[0]
	fallbacks := 0

	for i, b := range ch.Bands {
		t.Logf("%5.0f Hz: T60 %.3f s (%s) → %.3f s (%s), %+.1f %%",
			b.CenterFreq, b.T60.True, b.T60TrueFrom, b.T60.Estimate, b.T60EstimateFrom, b.T60.Error)

		want := bands[i].Decay

		switch {
		case bands[i].DecayErr != nil || want.T30 <= 0 && want.T20 <= 0:
			if !math.IsNaN(b.T60.Estimate) || !math.IsNaN(b.T60.Error) || b.T60EstimateFrom != DecayNone {
				t.Errorf("%.0f Hz: T60 = %g s from %q, want NaN from nothing", b.CenterFreq, b.T60.Estimate, b.T60EstimateFrom)
			}
		case want.T30 > 0:
			if b.T60.Estimate != want.T30 || b.T60EstimateFrom != DecayT30 {
				t.Errorf("%.0f Hz: T60 = %g s from %q, want T30 = %g s", b.CenterFreq, b.T60.Estimate, b.T60EstimateFrom, want.T30)
			}
		default:
			fallbacks++

			if b.T60.Estimate != want.T20 || b.T60EstimateFrom != DecayT20 {
				t.Errorf("%.0f Hz: T60 = %g s from %q, want T20 = %g s", b.CenterFreq, b.T60.Estimate, b.T60EstimateFrom, want.T20)
			}
		}
	}

	if fallbacks == 0 {
		t.Error("no band fell back to T20: the test does not exercise the fallback")
	}
}

func TestScoreAlignment(t *testing.T) {
	t.Parallel()

	const (
		pre  = 96
		k    = 37
		lead = 64 // leading zeros of the dry signal, at least k
	)

	// A dry signal and an estimate of it that start with silence, so that
	// advancing them by k samples loses nothing.
	silent := func(x []float64) []float64 {
		for i := range lead {
			x[i] = 0
		}

		return x
	}

	s := silent(gaussian(91, testRate/10))
	h := buildIR(pre, decaying(gaussian(92, tailSamples(0.4)), 0.4), 3)
	truth := monoTruth(t, s, h, pre)

	// An imperfect estimate with the true split.
	// Its errors start with the same silence: h is zero there as well, so
	// the projection onto h does not fill it.
	sHat := added(s, orthogonalTo(silent(gaussian(93, len(s))), s, -15))
	hHat := added(h, orthogonalTo(silent(gaussian(94, len(h))), h, -20))
	base := mustScore(t, truth, sHat, hHat, pre)

	// The same estimate with k samples of delay moved from ŝ into ĥ: from
	// y = s * h, a delay of ĥ by k is undone by an advance of ŝ by k.
	sMoved := sHat[k:]
	hMoved := append(make([]float64, k), hHat...)
	moved := mustScore(t, truth, sMoved, hMoved, pre+k)

	// And with k samples moved the other way.
	sBack := append(make([]float64, k), sHat...)
	hBack := hHat[k:]
	back := mustScore(t, truth, sBack, hBack, pre-k)

	for name, c := range map[string]struct {
		r    *Report
		want int
	}{"delay moved into ĥ": {moved, k}, "delay moved into ŝ": {back, -k}} {
		ch, ref := c.r.Channels[0], base.Channels[0]
		t.Logf("%s: pre-delay error %d samples (%.4f ms); SI-SDR %.6f dB (%.6f), re-synthesis %.6f dB (%.6f), NPM %.6f dB (%.6f)",
			name, ch.PreDelayError, ch.PreDelayErrorMs, c.r.SISDR, base.SISDR, ch.Resynthesis, ref.Resynthesis, ch.NPM, ref.NPM)

		if ch.PreDelayError != c.want || !near(ch.PreDelayErrorMs, 1000*float64(c.want)/testRate, 1e-12) {
			t.Errorf("%s: pre-delay error = %d samples, %g ms, want %d samples", name, ch.PreDelayError, ch.PreDelayErrorMs, c.want)
		}

		if !near(c.r.SISDR, base.SISDR, 1e-9) {
			t.Errorf("%s: SI-SDR = %.12f dB, want %.12f", name, c.r.SISDR, base.SISDR)
		}

		if !near(ch.Resynthesis, ref.Resynthesis, 1e-6) {
			t.Errorf("%s: re-synthesis error = %.12f dB, want %.12f", name, ch.Resynthesis, ref.Resynthesis)
		}

		if !near(ch.NPM, ref.NPM, 1e-9) || ch.DRR != ref.DRR || ch.EDCDistance != ref.EDCDistance ||
			ch.LSDEarly != ref.LSDEarly || ch.LSDLate != ref.LSDLate {
			t.Errorf("%s: the comparison of the impulse responses changed: %+v, want %+v", name, ch, ref)
		}
	}

	if base.Channels[0].PreDelayError != 0 || !near(base.SISDR, 15, 0.01) || !near(base.Channels[0].Resynthesis, -14, 3) {
		t.Errorf("reference: pre-delay error %d, SI-SDR %.3f dB, re-synthesis %.3f dB; want 0, 15 and about −14",
			base.Channels[0].PreDelayError, base.SISDR, base.Channels[0].Resynthesis)
	}

	// A pre-delay declared k samples early for an ŝ that is k samples early
	// too puts ŝ 2·k samples from s. Noise has no correlation at that lag,
	// so the SI-SDR collapses; the opposite sign of the shift would do this
	// to the two cases above.
	wrong := mustScore(t, truth, sMoved, hHat, pre-k)
	if wrong.SISDR > -10 {
		t.Errorf("ŝ advanced by k with the pre-delay k too early: SI-SDR = %.2f dB, want a collapse below −10 dB", wrong.SISDR)
	}

	// There is no search for the best lag: a shift that the pre-delay does
	// not declare is an error of the waveform.
	undeclared := mustScore(t, truth, sHat, hMoved, pre)
	if ch := undeclared.Channels[0]; ch.PreDelayError != 0 || ch.NPM < -3 {
		t.Errorf("undeclared shift of ĥ: pre-delay error %d, NPM %.2f dB, want 0 and close to 0 dB", ch.PreDelayError, ch.NPM)
	}
}

func TestScoreStereo(t *testing.T) {
	t.Parallel()

	s := gaussian(1, testRate/10)
	left := buildIR(48, decaying(gaussian(101, tailSamples(0.3)), 0.3), 3)
	// The second microphone is 20 samples further away and 2 dB quieter.
	right := scaled(buildIR(68, decaying(gaussian(102, tailSamples(0.3)), 0.3), 3), math.Pow(10, -2.0/20))

	truth := &Truth{
		SampleRate: testRate,
		S:          s,
		H:          [][]float64{left, right},
		PreDelay:   []int{48, 68},
		Y:          [][]float64{convolve(t, s, left), convolve(t, s, right)},
	}

	// The estimate has the right first channel and the second one 3 samples
	// late.
	late := append(make([]float64, 3), right...)

	r, err := Score(truth, &Estimate{S: s, H: [][]float64{left, late}, PreDelay: []int{48, 71}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if len(r.Channels) != 2 {
		t.Fatalf("got %d channel reports, want 2", len(r.Channels))
	}

	// ŝ is aligned by the pre-delay of channel 0, which is right.
	if !math.IsInf(r.SISDR, 1) {
		t.Errorf("SI-SDR = %g dB, want +Inf", r.SISDR)
	}

	if a, b := r.Channels[0], r.Channels[1]; a.PreDelayError != 0 || b.PreDelayError != 3 ||
		!math.IsInf(a.NPM, -1) || !math.IsInf(b.NPM, -1) || !(a.Resynthesis < -250) || !(b.Resynthesis > -20) {
		t.Errorf("pre-delay errors %d and %d, NPM %g and %g dB, re-synthesis %g and %g dB; "+
			"want 0 and 3, −Inf twice, and only channel 0 re-synthesised",
			a.PreDelayError, b.PreDelayError, a.NPM, b.NPM, a.Resynthesis, b.Resynthesis)
	}
}

func TestScoreRejectsBadInput(t *testing.T) {
	t.Parallel()

	good := func() (*Truth, *Estimate) {
		return &Truth{
			SampleRate: testRate,
			S:          []float64{1, 0.5},
			H:          [][]float64{{0, 1, 0.5}},
			PreDelay:   []int{1},
			Y:          [][]float64{{0, 1, 1, 0.25}},
		}, &Estimate{
			S:        []float64{1, 0.5},
			H:        [][]float64{{0, 1, 0.5}},
			PreDelay: []int{1},
		}
	}

	if truth, est := good(); true {
		if _, err := Score(truth, est, Options{}); err != nil {
			t.Fatalf("the valid input is rejected: %v", err)
		}
	}

	bad := map[string]func(*Truth, *Estimate, *Options){
		"sample rate zero":            func(tr *Truth, _ *Estimate, _ *Options) { tr.SampleRate = 0 },
		"sample rate negative":        func(tr *Truth, _ *Estimate, _ *Options) { tr.SampleRate = -48000 },
		"empty s":                     func(tr *Truth, _ *Estimate, _ *Options) { tr.S = nil },
		"empty ŝ":                     func(_ *Truth, e *Estimate, _ *Options) { e.S = []float64{} },
		"no channels":                 func(tr *Truth, _ *Estimate, _ *Options) { tr.H, tr.PreDelay, tr.Y = nil, nil, nil },
		"no estimated channels":       func(_ *Truth, e *Estimate, _ *Options) { e.H, e.PreDelay = nil, nil },
		"missing pre-delay":           func(tr *Truth, _ *Estimate, _ *Options) { tr.PreDelay = nil },
		"missing estimated pre-delay": func(_ *Truth, e *Estimate, _ *Options) { e.PreDelay = []int{1, 1} },
		"missing observation":         func(tr *Truth, _ *Estimate, _ *Options) { tr.Y = nil },
		"channel count":               func(_ *Truth, e *Estimate, _ *Options) { e.H, e.PreDelay = [][]float64{{1}, {1}}, []int{0, 0} },
		"empty h":                     func(tr *Truth, _ *Estimate, _ *Options) { tr.H[0] = nil },
		"empty ĥ":                     func(_ *Truth, e *Estimate, _ *Options) { e.H[0] = nil },
		"empty y":                     func(tr *Truth, _ *Estimate, _ *Options) { tr.Y[0] = nil },
		"pre-delay negative":          func(tr *Truth, _ *Estimate, _ *Options) { tr.PreDelay[0] = -1 },
		"pre-delay past the end":      func(tr *Truth, _ *Estimate, _ *Options) { tr.PreDelay[0] = 3 },
		"estimated pre-delay past ĥ":  func(_ *Truth, e *Estimate, _ *Options) { e.PreDelay[0] = 3 },
		"estimated pre-delay below 0": func(_ *Truth, e *Estimate, _ *Options) { e.PreDelay[0] = -1 },
		"NaN in s":                    func(tr *Truth, _ *Estimate, _ *Options) { tr.S[1] = math.NaN() },
		"Inf in h":                    func(tr *Truth, _ *Estimate, _ *Options) { tr.H[0][2] = math.Inf(1) },
		"NaN in y":                    func(tr *Truth, _ *Estimate, _ *Options) { tr.Y[0][0] = math.NaN() },
		"−Inf in ŝ":                   func(_ *Truth, e *Estimate, _ *Options) { e.S[0] = math.Inf(-1) },
		"NaN in ĥ":                    func(_ *Truth, e *Estimate, _ *Options) { e.H[0][0] = math.NaN() },
		"split negative":              func(_ *Truth, _ *Estimate, o *Options) { o.SplitMs = -1 },
		"split NaN":                   func(_ *Truth, _ *Estimate, o *Options) { o.SplitMs = math.NaN() },
		"DRR window infinite":         func(_ *Truth, _ *Estimate, o *Options) { o.DRRWindowMs = math.Inf(1) },
		"EDC floor positive":          func(_ *Truth, _ *Estimate, o *Options) { o.EDCFloorDB = 10 },
		"EDC floor too low":           func(_ *Truth, _ *Estimate, o *Options) { o.EDCFloorDB = -250 },
		"LSD smoothing negative":      func(_ *Truth, _ *Estimate, o *Options) { o.LSDSmoothing = -3 },
	}

	for name, spoil := range bad {
		truth, est := good()

		var opts Options

		spoil(truth, est, &opts)

		if r, err := Score(truth, est, opts); err == nil || r != nil {
			t.Errorf("%s: got report %v and error %v, want nil and an error", name, r != nil, err)
		}
	}

	truth, est := good()

	if _, err := Score(nil, est, Options{}); err == nil {
		t.Error("nil truth: no error")
	}

	if _, err := Score(truth, nil, Options{}); err == nil {
		t.Error("nil estimate: no error")
	}
}

// TestScoreUndefinedValues scores inputs on which some quantities do not
// exist. They read NaN, never 0, and nothing panics.
func TestScoreUndefinedValues(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	s := tc.s
	impulse := []float64{1}

	t.Run("unit impulse against itself", func(t *testing.T) {
		t.Parallel()

		// y = s exactly: an FFT convolution with one tap would round.
		truth := &Truth{SampleRate: testRate, S: s, H: [][]float64{impulse}, PreDelay: []int{0}, Y: [][]float64{s}}
		r := mustScore(t, truth, s, impulse, 0)
		ch := r.Channels[0]

		for _, b := range ch.Bands {
			for name, v := range map[string]float64{
				"true T60": b.T60.True, "estimated T60": b.T60.Estimate, "T60 error": b.T60.Error,
				"true EDT": b.EDT.True, "estimated EDT": b.EDT.Estimate, "EDT error": b.EDT.Error,
			} {
				if !math.IsNaN(v) {
					t.Errorf("%.0f Hz: %s = %g, want NaN", b.CenterFreq, name, v)
				}
			}

			if b.T60TrueFrom != DecayNone || b.T60EstimateFrom != DecayNone {
				t.Errorf("%.0f Hz: T60 taken from %q and %q, want from nothing", b.CenterFreq, b.T60TrueFrom, b.T60EstimateFrom)
			}
		}

		// Without reverberant energy the ratios are +Inf on both sides, and
		// their difference does not exist.
		for name, p := range map[string]Pair{"DRR": ch.DRR, "C50": ch.C50, "C80": ch.C80} {
			if !math.IsInf(p.True, 1) || !math.IsInf(p.Estimate, 1) || !math.IsNaN(p.Error) {
				t.Errorf("%s = %+v, want +Inf, +Inf and a NaN error", name, p)
			}
		}

		if !math.IsNaN(ch.LSDLate) {
			t.Errorf("late distance = %g dB, want NaN: there is no late part", ch.LSDLate)
		}

		if ch.LSDEarly != 0 || ch.EDCDistance != 0 || !math.IsInf(ch.NPM, -1) || !math.IsInf(r.SISDR, 1) || !math.IsInf(ch.Resynthesis, -1) {
			t.Errorf("early distance %g dB, EDC distance %g dB, NPM %g dB, SI-SDR %g dB, re-synthesis %g dB; want 0, 0, −Inf, +Inf, −Inf",
				ch.LSDEarly, ch.EDCDistance, ch.NPM, r.SISDR, ch.Resynthesis)
		}
	})

	t.Run("unit impulse as the estimate", func(t *testing.T) {
		t.Parallel()

		ch := mustScore(t, tc.truth, s, impulse, 0).Channels[0]

		for _, b := range ch.Bands {
			if math.IsNaN(b.T60.True) || !math.IsNaN(b.T60.Estimate) || !math.IsNaN(b.T60.Error) {
				t.Errorf("%.0f Hz: T60 = %+v, want a true value and NaN for the estimate and the error", b.CenterFreq, b.T60)
			}
		}

		if !math.IsInf(ch.DRR.Error, 1) || !math.IsNaN(ch.LSDLate) || math.IsNaN(ch.LSDEarly) || math.IsNaN(ch.EDCDistance) || math.IsNaN(ch.NPM) {
			t.Errorf("DRR error %g dB, late distance %g dB, early distance %g dB, EDC distance %g dB, NPM %g dB; "+
				"want +Inf, NaN and three numbers", ch.DRR.Error, ch.LSDLate, ch.LSDEarly, ch.EDCDistance, ch.NPM)
		}
	})

	t.Run("very short impulse responses", func(t *testing.T) {
		t.Parallel()

		for _, h := range [][]float64{{1, 0.5}, {1, 0.5, -0.25}, {0, 0, 1}, {1, 0, 0, 0, 0, 0, 0, 0}} {
			pre := 0
			if h[0] == 0 {
				pre = 2
			}

			r := mustScore(t, monoTruth(t, s, h, pre), s, h, pre)
			if ch := r.Channels[0]; !math.IsInf(ch.NPM, -1) || ch.EDCDistance != 0 || ch.LSDEarly != 0 {
				t.Errorf("h = %v: NPM %g dB, EDC distance %g dB, early distance %g dB; want −Inf, 0, 0", h, ch.NPM, ch.EDCDistance, ch.LSDEarly)
			}
		}
	})

	t.Run("all-zero estimates", func(t *testing.T) {
		t.Parallel()

		zeroS := mustScore(t, tc.truth, make([]float64, len(s)), tc.h, tc.pre)
		if !math.IsNaN(zeroS.SISDR) || zeroS.Channels[0].Resynthesis != 0 {
			t.Errorf("all-zero ŝ: SI-SDR %g dB, re-synthesis %g dB, want NaN and 0", zeroS.SISDR, zeroS.Channels[0].Resynthesis)
		}

		ch := mustScore(t, tc.truth, s, make([]float64, len(tc.h)), tc.pre).Channels[0]

		for name, v := range map[string]float64{
			"estimated DRR": ch.DRR.Estimate, "DRR error": ch.DRR.Error,
			"estimated C50": ch.C50.Estimate, "C50 error": ch.C50.Error,
			"estimated C80": ch.C80.Estimate, "C80 error": ch.C80.Error,
			"EDC distance": ch.EDCDistance, "early distance": ch.LSDEarly, "late distance": ch.LSDLate,
			"estimated T60 at 1 kHz": ch.Bands[4].T60.Estimate, "estimated EDT at 1 kHz": ch.Bands[4].EDT.Estimate,
		} {
			if !math.IsNaN(v) {
				t.Errorf("all-zero ĥ: %s = %g, want NaN", name, v)
			}
		}

		if ch.NPM != 0 || ch.Resynthesis != 0 {
			t.Errorf("all-zero ĥ: NPM %g dB, re-synthesis %g dB, want 0 and 0", ch.NPM, ch.Resynthesis)
		}
	})

	t.Run("all-zero truth", func(t *testing.T) {
		t.Parallel()

		truth := &Truth{
			SampleRate: testRate,
			S:          make([]float64, 100),
			H:          [][]float64{make([]float64, 50)},
			PreDelay:   []int{0},
			Y:          [][]float64{make([]float64, 149)},
		}

		r := mustScore(t, truth, s, tc.h, tc.pre)
		if ch := r.Channels[0]; !math.IsNaN(r.SISDR) || !math.IsNaN(ch.NPM) || !math.IsNaN(ch.Resynthesis) || !math.IsNaN(ch.EDCDistance) {
			t.Errorf("SI-SDR %g dB, NPM %g dB, re-synthesis %g dB, EDC distance %g dB, want NaN four times",
				r.SISDR, ch.NPM, ch.Resynthesis, ch.EDCDistance)
		}
	})

	t.Run("low sample rate", func(t *testing.T) {
		t.Parallel()

		// At 8 kHz the octaves at 4 kHz and 8 kHz do not exist.
		truth := *tc.truth
		truth.SampleRate = 8000

		r, err := Score(&truth, &Estimate{S: s, H: [][]float64{tc.h}, PreDelay: []int{tc.pre}}, Options{})
		if err != nil {
			t.Fatal(err)
		}

		if n := len(r.Channels[0].Bands); n != 6 {
			t.Errorf("got %d bands at 8 kHz, want the 6 octaves from 63 Hz to 2 kHz", n)
		}

		if ch := r.Channels[0]; ch.LSDEarly != 0 || ch.LSDLate != 0 {
			t.Errorf("early distance %g dB, late distance %g dB, want 0 and 0", ch.LSDEarly, ch.LSDLate)
		}
	})
}

// TestScoreDRRAtTheDirectPath checks that the direct-sound window of the DRR
// sits at PreDelay (definition A) and not at the largest sample: a reflection
// that is louder than the direct path is reverberant energy.
func TestScoreDRRAtTheDirectPath(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	const reflection = testRate / 100 // 10 ms after the direct path

	loud := slices.Clone(tc.h)
	loud[tc.pre+reflection] = 1.2

	// The ratio by hand: the samples of the window, the direct path first,
	// over all that follow.
	ratio := func(h []float64, windowMs float64) float64 {
		w := int(math.Round(windowMs * 1e-3 * testRate))

		return 10 * math.Log10(sumSquares(h[tc.pre:tc.pre+w+1])/sumSquares(h[tc.pre+w+1:]))
	}

	for _, windowMs := range []float64{0, 1, 20} {
		used := windowMs
		if used == 0 {
			used = mir.DefaultDRRWindowMs
		}

		r, err := Score(monoTruth(t, tc.s, loud, tc.pre), &Estimate{S: tc.s, H: [][]float64{tc.h}, PreDelay: []int{tc.pre}},
			Options{DRRWindowMs: windowMs})
		if err != nil {
			t.Fatal(err)
		}

		drr := r.Channels[0].DRR
		t.Logf("window %g ms: DRR %.4f dB with the reflection, %.4f dB without, error %+.4f dB", used, drr.True, drr.Estimate, drr.Error)

		if !near(drr.True, ratio(loud, used), 1e-9) {
			t.Errorf("window %g ms: true DRR = %.6f dB, want %.6f dB around the direct path", used, drr.True, ratio(loud, used))
		}

		if !near(drr.Estimate, ratio(tc.h, used), 1e-9) {
			t.Errorf("window %g ms: estimated DRR = %.6f dB, want %.6f dB", used, drr.Estimate, ratio(tc.h, used))
		}
	}

	// With the default window the reflection is reverberant energy that the
	// estimate lacks, so the estimate reads too high.
	if e := mustScore(t, monoTruth(t, tc.s, loud, tc.pre), tc.s, tc.h, tc.pre).Channels[0].DRR.Error; !(e > 0) {
		t.Errorf("DRR error = %+.4f dB, want a positive one", e)
	}
}
