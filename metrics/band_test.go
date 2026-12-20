package metrics

import (
	"bytes"
	"math"
	"strings"
	"testing"

	algofft "github.com/cwbudde/algo-fft"
)

// bandNoise returns n samples of seeded Gaussian noise limited to the given
// ranges in Hz: the bins of its FFT of n points outside them are set to
// zero. n must be a power of two.
func bandNoise(t *testing.T, seed int64, n int, ranges ...[2]float64) []float64 {
	t.Helper()

	return limitTo(t, gaussian(seed, n), ranges...)
}

// limitTo returns x with the bins of its FFT of len(x) points outside the
// ranges in Hz set to zero. len(x) must be a power of two.
func limitTo(t *testing.T, x []float64, ranges ...[2]float64) []float64 {
	t.Helper()

	n := len(x)

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		t.Fatal(err)
	}

	bins := make([]complex128, plan.SpectrumLen())

	err = plan.Forward(bins, x)
	if err != nil {
		t.Fatal(err)
	}

	for k := range bins {
		f := float64(k) * testRate / float64(n)
		in := false

		for _, r := range ranges {
			in = in || (f >= r[0] && f <= r[1])
		}

		if !in {
			bins[k] = 0
		}
	}

	out := make([]float64, n)

	err = plan.Inverse(out, bins)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// tone returns n samples of a sine of frequency f and amplitude a.
func tone(n int, f, a float64) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = a * math.Sin(2*math.Pi*f*float64(i)/testRate)
	}

	return x
}

// faded returns x with raised-cosine fades of 0.1 s at both ends. A signal
// that starts or stops at full level has the spectrum of that step: a tone
// cut off after 0.68 s has energy within 30 dB of its line, smoothed in
// 1/3 octave, over 818 to 1190 Hz instead of 891 to 1122 Hz.
func faded(x []float64) []float64 {
	out := make([]float64, len(x))
	fade := testRate / 10

	for i, v := range x {
		g := 1.0
		if k := min(i, len(x)-1-i); k < fade {
			g = 0.5 - 0.5*math.Cos(math.Pi*float64(k)/float64(fade))
		}

		out[i] = g * v
	}

	return out
}

// bandScores returns the band-restricted scores of a channel by name.
func bandScores(ch ChannelReport) map[string]float64 {
	return map[string]float64{
		"NPM": ch.NPMBand, "DRR error": ch.DRRBand.Error,
		"early LSD": ch.LSDEarlyBand, "late LSD": ch.LSDLateBand,
		"smoothed early LSD": ch.LSDEarlySmoothedBand, "smoothed late LSD": ch.LSDLateSmoothedBand,
	}
}

// wholeScores returns the whole-band twins of bandScores.
func wholeScores(ch ChannelReport) map[string]float64 {
	return map[string]float64{
		"NPM": ch.NPM, "DRR error": ch.DRR.Error,
		"early LSD": ch.LSDEarly, "late LSD": ch.LSDLate,
		"smoothed early LSD": ch.LSDEarlySmoothed, "smoothed late LSD": ch.LSDLateSmoothed,
	}
}

// bandIR is a random impulse response of 2^15 samples by definition A, the
// length of the FFT grid of NPMBand, so that a signal limited on that grid
// stays limited there.
func bandIR(seed int64) (h []float64, pre int) {
	pre = 96
	tail := decaying(gaussian(seed, 1<<15-pre-1-testGap), 0.3)

	return buildIR(pre, tail, 0), pre
}

// TestBandTruthAgainstItself checks that the truth scored against itself
// reads a band NPM of −Inf and every other band score exactly 0, for a
// broadband and for a band-limited s.
func TestBandTruthAgainstItself(t *testing.T) {
	t.Parallel()

	h, pre := bandIR(21)

	impulse := make([]float64, testRate/2)
	impulse[100] = 1

	for name, s := range map[string][]float64{
		"unit impulse":    impulse,
		"500 Hz to 2 kHz": bandNoise(t, 22, 1<<15, [2]float64{500, 2000}),
	} {
		truth := monoTruth(t, s, h, pre)
		r := mustScore(t, truth, s, h, pre)
		ch := r.Channels[0]

		t.Logf("%s: band share %.3f in %d intervals", name, r.Band.Share, len(r.Band.Intervals))

		if !math.IsInf(ch.NPMBand, -1) {
			t.Errorf("%s: band NPM %g dB, want −Inf", name, ch.NPMBand)
		}

		for score, v := range bandScores(ch) {
			if score != "NPM" && v != 0 {
				t.Errorf("%s: band %s %g dB, want exactly 0", name, score, v)
			}
		}

		// The truth continued by zeros is the truth: the band DRR limits
		// both on one grid.
		longer := append(append([]float64(nil), h...), make([]float64, 600)...)
		ch = mustScore(t, truth, s, longer, pre).Channels[0]

		if !math.IsInf(ch.NPMBand, -1) {
			t.Errorf("%s, continued by zeros: band NPM %g dB, want −Inf", name, ch.NPMBand)
		}

		for score, v := range bandScores(ch) {
			if score != "NPM" && v != 0 {
				t.Errorf("%s, continued by zeros: band %s %g dB, want exactly 0", name, score, v)
			}
		}
	}
}

// TestBandSmoothingOverExcitedBins checks that the smoothed band distances
// average over the excited bins only. The estimate is h limited to the band:
// right wherever s has energy and zero elsewhere. A smoothing window of an
// excited bin near the edge of the band reaches half an octave beyond it
// (1/1 octave by default), where the estimate has no power; a mean over all
// bins of the window would read it low there.
func TestBandSmoothingOverExcitedBins(t *testing.T) {
	t.Parallel()

	h, pre := bandIR(71)
	s := bandNoise(t, 72, len(h), [2]float64{500, 2000})
	truth := monoTruth(t, s, h, pre)

	band, err := ExcitedBand(s, testRate, Options{})
	if err != nil {
		t.Fatal(err)
	}

	ranges := make([][2]float64, len(band.Intervals))
	for i, iv := range band.Intervals {
		ranges[i] = [2]float64{iv.LowHz, iv.HighHz}
	}

	ch := mustScore(t, truth, s, limitTo(t, h, ranges...), pre).Channels[0]

	t.Logf("h limited to the band: band %v", bandScores(ch))
	t.Logf("h limited to the band: whole %v", wholeScores(ch))

	// Measured 1.81 dB early and 0.30 dB late; the cut of the parts in time
	// leaks some of h across the edges of the band. A mean over all bins of
	// each window reads 2.51 and 1.00 dB.
	if !(ch.LSDEarlySmoothedBand < 2.1) || !(ch.LSDLateSmoothedBand < 0.6) {
		t.Errorf("smoothed band LSD %g dB early and %g dB late, want below 2.1 and 0.6 dB", ch.LSDEarlySmoothedBand, ch.LSDLateSmoothedBand)
	}
}

// TestBandDiscriminates checks that the band-restricted scores look at the
// band alone: with s limited to 500 Hz – 2 kHz, an estimate that is h in the
// band and wrong outside it reads band scores of a near-perfect estimate and
// whole-band scores of a poor one; an estimate that is wrong in the band
// and h outside it reads the opposite. Both fail if the restriction is
// removed, because the two sets of scores would then be the same.
func TestBandDiscriminates(t *testing.T) {
	t.Parallel()

	h, pre := bandIR(31)
	n := len(h)
	s := bandNoise(t, 32, n, [2]float64{500, 2000})
	truth := monoTruth(t, s, h, pre)

	// The band reaches from 445 Hz to 2245 Hz (1/6 octave beyond the edges
	// of s); the errors keep clear of it or inside it.
	outside := bandNoise(t, 33, n, [2]float64{0, 300}, [2]float64{3500, testRate / 2})
	inside := bandNoise(t, 34, n, [2]float64{600, 1800})
	inBand := limitTo(t, h, [2]float64{445, 2245})

	// Outside: as much energy as h. Inside: as much as h has in the band.
	wrongOutside := added(h, scaled(outside, math.Sqrt(sumSquares(h)/sumSquares(outside))))
	wrongInside := added(h, scaled(inside, math.Sqrt(sumSquares(inBand)/sumSquares(inside))))

	out := mustScore(t, truth, s, wrongOutside, pre).Channels[0]
	in := mustScore(t, truth, s, wrongInside, pre).Channels[0]

	t.Logf("wrong outside: band %v", bandScores(out))
	t.Logf("wrong outside: whole %v", wholeScores(out))
	t.Logf("wrong inside:  band %v", bandScores(in))
	t.Logf("wrong inside:  whole %v", wholeScores(in))

	// Wrong outside the band.
	if !(out.NPMBand < -100) || !(out.NPM > -4) {
		t.Errorf("wrong outside: NPM %g dB in the band and %g dB in all; want below −100 and above −4", out.NPMBand, out.NPM)
	}

	if !(math.Abs(out.DRRBand.Error) < 0.01) || !(math.Abs(out.DRR.Error) > 3) {
		t.Errorf("wrong outside: DRR error %g dB in the band and %g dB in all; want within ±0.01 and beyond ±3", out.DRRBand.Error, out.DRR.Error)
	}

	// The parts of the log-spectral distances are cut in time, which leaks
	// some of the error outside the band into it.
	whole := wholeScores(out)

	for score, v := range bandScores(out) {
		if score == "NPM" || score == "DRR error" {
			continue
		}

		if !(v < 0.5) || !(5*v < whole[score]) {
			t.Errorf("wrong outside: %s %g dB in the band and %g dB in all; want below 0.5 dB and a fifth of the whole-band value", score, v, whole[score])
		}
	}

	// Wrong in the band.
	whole = wholeScores(in)

	if !(in.NPMBand > -4) || !(in.NPM < -10) {
		t.Errorf("wrong inside: NPM %g dB in the band and %g dB in all; want above −4 and below −10", in.NPMBand, in.NPM)
	}

	if !(math.Abs(in.DRRBand.Error) > 3) || !(math.Abs(in.DRRBand.Error) > 3*math.Abs(in.DRR.Error)) {
		t.Errorf("wrong inside: DRR error %g dB in the band and %g dB in all; want beyond ±3 dB and 3 times the whole-band value", in.DRRBand.Error, in.DRR.Error)
	}

	// The whole-band distances average the error of the band over the
	// whole range, about the square root of the share of 0.16 of it.
	for score, v := range bandScores(in) {
		if score == "NPM" || score == "DRR error" {
			continue
		}

		if !(v > 2*whole[score]) {
			t.Errorf("wrong inside: %s %g dB in the band and %g dB in all; want twice the whole-band value", score, v, whole[score])
		}
	}
}

// TestBandOfAnImpulse checks an s that excites every frequency: the band
// covers the whole range, and every band score equals its whole-band twin.
// The log-spectral distances and the DRR are the same numbers; the NPM
// differs by the rounding of the FFT.
func TestBandOfAnImpulse(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)
	s := make([]float64, testRate/2)
	s[0] = 1
	truth := monoTruth(t, s, tc.h, tc.pre)

	hHat := buildIR(tc.pre+3, decaying(gaussian(41, tailSamples(0.5)), 0.5), 1)
	r := mustScore(t, truth, s, hHat, tc.pre+3)
	ch := r.Channels[0]

	if r.Band.Share != 1 || len(r.Band.Intervals) != 1 || r.Band.Intervals[0] != (Interval{0, testRate / 2}) {
		t.Fatalf("band %+v, want one interval from 0 Hz to half the sample rate and the share 1", r.Band)
	}

	whole := wholeScores(ch)

	for score, v := range bandScores(ch) {
		tol := 0.0
		if score == "NPM" {
			tol = 1e-11
		}

		t.Logf("%-18s %.15g dB in the band, %.15g dB in all, difference %.2g dB", score, v, whole[score], v-whole[score])

		if !(math.Abs(v-whole[score]) <= tol) {
			t.Errorf("%s %.15g dB in the band and %.15g dB in all, want within %g dB", score, v, whole[score], tol)
		}
	}
}

// TestExcitedBand checks the band of signals whose band is known. A 1/N-octave
// smoothing spreads a line or an edge by 1/(2N) octave, so a tone at f
// gives f·2^(∓1/(2N)) and noise limited to lo … hi gives lo·2^(−1/(2N)) to
// hi·2^(1/(2N)). The edges are held to two bins of the periodogram plus 1 %
// of their frequency: the main lobe and the first side lobes of the Hann
// window widen a line by a few bins, and the edges read up to 7.7 Hz (0.7 %)
// outside the ideal ones, at the upper edge of a tone of 1 kHz.
func TestExcitedBand(t *testing.T) {
	t.Parallel()

	third := math.Pow(2, 1.0/6)
	octave := math.Sqrt2

	for _, tc := range []struct {
		name string
		s    []float64
		opts Options
		want []Interval
	}{
		{"tone of 1 kHz", faded(tone(1<<16, 1000, 1)), Options{}, []Interval{{1000 / third, 1000 * third}}},
		{"noise 500 Hz to 2 kHz", faded(bandNoise(t, 51, 1<<16, [2]float64{500, 2000})), Options{}, []Interval{{500 / third, 2000 * third}}},
		{
			"two bands", faded(bandNoise(t, 52, 1<<16, [2]float64{300, 600}, [2]float64{3000, 6000})),
			Options{},
			[]Interval{{300 / third, 600 * third}, {3000 / third, 6000 * third}},
		},
		{"octave smoothing", faded(bandNoise(t, 51, 1<<16, [2]float64{500, 2000})), Options{BandSmoothing: 1}, []Interval{{500 / octave, 2000 * octave}}},
		// The tone of 4 kHz is 20 dB below the other one, and its smoothed
		// power another 6 dB lower: its band holds four times the bins.
		{
			"two tones in 30 dB", faded(added(tone(1<<16, 1000, 1), tone(1<<16, 4000, 0.1))),
			Options{},
			[]Interval{{1000 / third, 1000 * third}, {4000 / third, 4000 * third}},
		},
		{"two tones in 20 dB", faded(added(tone(1<<16, 1000, 1), tone(1<<16, 4000, 0.1))), Options{BandRangeDB: 20}, []Interval{{1000 / third, 1000 * third}}},
	} {
		band, err := ExcitedBand(tc.s, testRate, tc.opts)
		if err != nil {
			t.Fatal(err)
		}

		t.Logf("%-22s %+v, share %.4f", tc.name, band.Intervals, band.Share)

		if band.ResolutionHz != testRate/32768.0 {
			t.Errorf("%s: resolution %g Hz, want %g Hz", tc.name, band.ResolutionHz, testRate/32768.0)
		}

		if len(band.Intervals) != len(tc.want) {
			t.Errorf("%s: %d intervals %+v, want %+v", tc.name, len(band.Intervals), band.Intervals, tc.want)

			continue
		}

		for i, w := range tc.want {
			got := band.Intervals[i]
			lo, hi := 2*band.ResolutionHz+0.01*w.LowHz, 2*band.ResolutionHz+0.01*w.HighHz
			if !(math.Abs(got.LowHz-w.LowHz) <= lo) || !(math.Abs(got.HighHz-w.HighHz) <= hi) {
				t.Errorf("%s: interval %d is %.2f … %.2f Hz, want %.2f … %.2f Hz within %.2f and %.2f Hz", tc.name, i, got.LowHz, got.HighHz, w.LowHz, w.HighHz, lo, hi)
			}
		}

		// The share is that of the range of the log-spectral distances.
		want := 0.0
		for _, iv := range band.Intervals {
			want += math.Min(iv.HighHz, lsdHighHz) - math.Max(iv.LowHz, lsdLowHz)
		}

		want /= lsdHighHz - lsdLowHz

		if !(math.Abs(band.Share-want) < 1e-12) {
			t.Errorf("%s: share %g, want %g", tc.name, band.Share, want)
		}
	}
}

// TestExcitedBandEdges checks the cases at the edges: a silent s, options
// out of range, and a sample rate whose half is below the range of the
// log-spectral distances.
func TestExcitedBandEdges(t *testing.T) {
	t.Parallel()

	tc := newTestCase(t)

	t.Run("silent s", func(t *testing.T) {
		t.Parallel()

		silent := make([]float64, len(tc.s))

		band, err := ExcitedBand(silent, testRate, Options{})
		if err != nil || len(band.Intervals) != 0 || band.Intervals == nil || band.Share != 0 {
			t.Fatalf("band %+v and error %v, want an empty band without an error", band, err)
		}

		truth := &Truth{SampleRate: testRate, S: silent, H: [][]float64{tc.h}, PreDelay: []int{tc.pre}, Y: tc.truth.Y}

		r, err := Score(truth, &Estimate{S: tc.s, H: [][]float64{tc.h}, PreDelay: []int{tc.pre}}, Options{})
		if err != nil {
			t.Fatal(err)
		}

		ch := r.Channels[0]
		for score, v := range bandScores(ch) {
			if !math.IsNaN(v) {
				t.Errorf("band %s %g dB, want NaN", score, v)
			}
		}

		if !math.IsNaN(ch.DRRBand.True) || !math.IsNaN(ch.DRRBand.Estimate) {
			t.Errorf("band DRR %+v, want NaN on both sides", ch.DRRBand)
		}

		// The whole-band scores do not need s.
		if !math.IsInf(ch.NPM, -1) || ch.LSDEarly != 0 {
			t.Errorf("NPM %g dB and early LSD %g dB, want −Inf and 0", ch.NPM, ch.LSDEarly)
		}
	})

	t.Run("options", func(t *testing.T) {
		t.Parallel()

		for name, opts := range map[string]Options{
			"negative smoothing": {BandSmoothing: -1},
			"negative range":     {BandRangeDB: -30},
			"range NaN":          {BandRangeDB: math.NaN()},
			"infinite range":     {BandRangeDB: math.Inf(1)},
		} {
			if _, err := ExcitedBand(tc.s, testRate, opts); err == nil || !strings.Contains(err.Error(), "band") {
				t.Errorf("%s: ExcitedBand gives the error %v, want one about the band", name, err)
			}

			r, err := Score(tc.truth, &Estimate{S: tc.s, H: [][]float64{tc.h}, PreDelay: []int{tc.pre}}, opts)
			if err == nil || r != nil || !strings.Contains(err.Error(), "band") {
				t.Errorf("%s: Score gives the error %v, want one about the band", name, err)
			}
		}

		for name, s := range map[string][]float64{"empty s": nil, "s not finite": {1, math.NaN()}} {
			if _, err := ExcitedBand(s, testRate, Options{}); err == nil {
				t.Errorf("%s: no error", name)
			}
		}

		if _, err := ExcitedBand(tc.s, 0, Options{}); err == nil {
			t.Error("sample rate 0: no error")
		}
	})

	t.Run("low sample rate", func(t *testing.T) {
		t.Parallel()

		// At 16 kHz the range ends at 8 kHz, and the segment is 8192
		// samples long (1.95 Hz).
		s := make([]float64, 16000)
		s[0] = 1

		band, err := ExcitedBand(s, 16000, Options{})
		if err != nil {
			t.Fatal(err)
		}

		if band.ResolutionHz != 16000/8192.0 || band.Share != 1 || len(band.Intervals) != 1 || band.Intervals[0] != (Interval{0, 8000}) {
			t.Errorf("band %+v, want 0 to 8000 Hz at 1.95 Hz and the share 1", band)
		}
	})
}

// TestBandStereo checks that the band is that of s, the same for both
// channels, and that the band scores are those of each channel alone.
func TestBandStereo(t *testing.T) {
	t.Parallel()

	h0, pre := bandIR(61)
	h1, _ := bandIR(62)
	s := bandNoise(t, 63, 1<<15, [2]float64{500, 2000})
	e0 := added(h0, scaled(gaussian(64, len(h0)), 0.01))
	e1 := added(h1, scaled(bandNoise(t, 65, len(h1), [2]float64{800, 1200}), 0.05))

	stereo := &Truth{
		SampleRate: testRate,
		S:          s,
		H:          [][]float64{h0, h1},
		PreDelay:   []int{pre, pre},
		Y:          [][]float64{convolve(t, s, h0), convolve(t, s, h1)},
	}

	r, err := Score(stereo, &Estimate{S: s, H: [][]float64{e0, e1}, PreDelay: []int{pre, pre}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	band, err := ExcitedBand(s, testRate, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if !equalBands(r.Band, band) {
		t.Errorf("band of the report %+v, want that of s %+v", r.Band, band)
	}

	for c, est := range [][]float64{e0, e1} {
		mono := mustScore(t, monoTruth(t, s, stereo.H[c], pre), s, est, pre).Channels[0]
		got := bandScores(r.Channels[c])

		for score, v := range bandScores(mono) {
			if got[score] != v {
				t.Errorf("channel %d: band %s %g dB, alone %g dB", c, score, got[score], v)
			}
		}
	}

	if r.Channels[0].NPMBand == r.Channels[1].NPMBand {
		t.Errorf("both channels read the band NPM %g dB", r.Channels[0].NPMBand)
	}

	t.Logf("band NPM %.2f and %.2f dB", r.Channels[0].NPMBand, r.Channels[1].NPMBand)
}

// TestTableBandValues checks that the text and the JSON carry the band and
// the band scores, that ±Inf and NaN survive JSON as null, and that Equal
// sees a change of each.
func TestTableBandValues(t *testing.T) {
	t.Parallel()

	table := testTable(t)
	text, js := render(t, table)

	for _, s := range []string{"band_share", "npm_band", "drr_band_err", "lsd_early_band", "lsd_late_band", "lsd_early_sm_band", "lsd_late_sm_band"} {
		if !strings.Contains(string(text), s) {
			t.Errorf("the text has no column %s", s)
		}
	}

	// The trivial row: ĥ = δ of one sample reads a band DRR of +Inf, so
	// the error is +Inf, and it has no late part.
	trivial := table.Rows[1].Report.Channels[0]
	if !math.IsInf(trivial.DRRBand.Estimate, 1) || !math.IsInf(trivial.DRRBand.Error, 1) || !math.IsNaN(trivial.LSDLateBand) {
		t.Fatalf("trivial row: band DRR %+v and late band LSD %g; want +Inf and NaN", trivial.DRRBand, trivial.LSDLateBand)
	}

	// The line of the trivial row ends with the band columns.
	fields := strings.Fields(strings.Split(string(text), "\n")[3])
	want := strings.Join([]string{
		formatValue(100*table.Rows[1].Report.Band.Share, 1), formatValue(trivial.NPMBand, 2), "+Inf",
		formatValue(trivial.LSDEarlyBand, 2), "n/a", formatValue(trivial.LSDEarlySmoothedBand, 2), "n/a",
	}, " ")

	if got := strings.Join(fields[len(fields)-7:], " "); got != want {
		t.Errorf("the trivial line ends with %q, want %q", got, want)
	}

	for _, key := range []string{
		`"band"`, `"intervals"`, `"low_hz"`, `"high_hz"`, `"share"`, `"resolution_hz"`, `"npm_band_db"`, `"drr_band_db"`,
		`"lsd_early_band_db"`, `"lsd_late_band_db"`, `"lsd_early_smoothed_band_db"`, `"lsd_late_smoothed_band_db"`,
	} {
		if !bytes.Contains(js, []byte(key)) {
			t.Errorf("the JSON has no key %s", key)
		}
	}

	back, err := ReadJSON(bytes.NewReader(js))
	if err != nil {
		t.Fatal(err)
	}

	if !table.Equal(back) {
		t.Error("the table read back differs")
	}

	after := back.Rows[1].Report.Channels[0]
	if !math.IsNaN(after.DRRBand.Estimate) || !math.IsNaN(after.DRRBand.Error) || !math.IsNaN(after.LSDLateBand) {
		t.Errorf("after JSON: band DRR %+v and late band LSD %g; want NaN for +Inf and NaN", after.DRRBand, after.LSDLateBand)
	}

	first, firstBack := table.Rows[0].Report, back.Rows[0].Report
	if first.Channels[0].NPMBand != firstBack.Channels[0].NPMBand || first.Band.Share != firstBack.Band.Share ||
		first.Band.Intervals[0] != firstBack.Band.Intervals[0] || first.Channels[0].DRRBand != firstBack.Channels[0].DRRBand ||
		first.Channels[0].LSDLateSmoothedBand != firstBack.Channels[0].LSDLateSmoothedBand {
		t.Error("finite band values changed on the way through JSON")
	}

	changes := map[string]func(*Table){
		"the band NPM":            func(x *Table) { x.Rows[0].Report.Channels[0].NPMBand += 1e-9 },
		"the band DRR":            func(x *Table) { x.Rows[0].Report.Channels[0].DRRBand.True += 1e-9 },
		"the early band LSD":      func(x *Table) { x.Rows[0].Report.Channels[0].LSDEarlyBand = math.NaN() },
		"the late band LSD":       func(x *Table) { x.Rows[0].Report.Channels[0].LSDLateBand++ },
		"the smoothed early band": func(x *Table) { x.Rows[3].Report.Channels[1].LSDEarlySmoothedBand++ },
		"the smoothed late band":  func(x *Table) { x.Rows[0].Report.Channels[0].LSDLateSmoothedBand++ },
		"the share":               func(x *Table) { x.Rows[0].Report.Band.Share = 0.5 },
		"the resolution":          func(x *Table) { x.Rows[0].Report.Band.ResolutionHz = 1 },
		"an interval":             func(x *Table) { x.Rows[0].Report.Band.Intervals[0].HighHz = 100 },
		"a missing interval":      func(x *Table) { x.Rows[0].Report.Band.Intervals = nil },
	}

	for name, change := range changes {
		c := copyTable(table)
		change(c)

		if table.Equal(c) || c.Equal(table) {
			t.Errorf("a change of %s goes unnoticed", name)
		}
	}
}
