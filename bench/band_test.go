package bench

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

// bandScoresOf returns the band-restricted scores of a channel and their
// whole-band twins, by name.
func bandScoresOf(ch metrics.ChannelReport) (band, whole map[string]float64) {
	band = map[string]float64{
		"NPM": ch.NPMBand, "DRR error": ch.DRRBand.Error,
		"early LSD": ch.LSDEarlyBand, "late LSD": ch.LSDLateBand,
		"smoothed early LSD": ch.LSDEarlySmoothedBand, "smoothed late LSD": ch.LSDLateSmoothedBand,
	}
	whole = map[string]float64{
		"NPM": ch.NPM, "DRR error": ch.DRR.Error,
		"early LSD": ch.LSDEarly, "late LSD": ch.LSDLate,
		"smoothed early LSD": ch.LSDEarlySmoothed, "smoothed late LSD": ch.LSDLateSmoothed,
	}

	return band, whole
}

// bandClass groups the scenarios of Grid with a response for the band
// scores: the tails by their DRR, the rooms of 1.1 and the halls of 1.5.
func bandClass(sc Scenario) string {
	switch {
	case sc.Room != nil && sc.Room.Scattering >= 0.5:
		return "hall"
	case sc.Room != nil:
		return "room"
	case sc.Tail != nil:
		return fmt.Sprintf("tail-drr%+g", sc.Tail.DRR)
	default:
		return "control"
	}
}

// TestBandOnGrid logs the band that each dry kind of Grid excites and checks
// that it is the same in every report of that kind, for both baselines and
// every channel: the band comes from s alone.
func TestBandOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)
	bands := map[DryKind]metrics.Band{}

	for i := range cases {
		sc := cases[i].Scenario

		want, err := metrics.ExcitedBand(cases[i].Case.S, GridSampleRate, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		bands[sc.Dry.Kind] = want

		for _, e := range baselines() {
			got := b.report(t, e.Name(), sc.Name).Band
			if got.Share != want.Share || !slices.Equal(got.Intervals, want.Intervals) {
				t.Errorf("%s on %s: band %+v, want that of s %+v", e.Name(), sc.Name, got, want)
			}
		}
	}

	for _, kind := range DryKinds() {
		t.Logf("%-10s share %.3f of 44.7 Hz – 11.2 kHz in %d intervals: %+v", kind, bands[kind].Share, len(bands[kind].Intervals), bands[kind].Intervals)
	}
}

// bandTolerance is the largest difference in dB between a band score and
// its whole-band twin where every frequency is excited: the NPM is summed
// over the bins of an FFT, which rounds (measured up to 1e-13 dB in
// metrics); the other scores are then the same numbers.
const bandTolerance = 1e-11

// TestBandOnImpulseTrain checks that the impulse train excites every
// frequency, and that every band score of both baselines then equals its
// whole-band twin.
func TestBandOnImpulseTrain(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)
	worst := 0.0

	for i := range cases {
		sc := cases[i].Scenario
		if sc.Dry.Kind != DryImpulses {
			continue
		}

		for _, e := range baselines() {
			r := b.report(t, e.Name(), sc.Name)

			if r.Band.Share != 1 || len(r.Band.Intervals) != 1 || r.Band.Intervals[0] != (metrics.Interval{LowHz: 0, HighHz: GridSampleRate / 2}) {
				t.Fatalf("%s: band %+v, want 0 Hz to half the sample rate", sc.Name, r.Band)
			}

			for ch, cr := range r.Channels {
				band, whole := bandScoresOf(cr)

				for name, v := range band {
					d := math.Abs(v - whole[name])
					if v == whole[name] || math.IsNaN(v) && math.IsNaN(whole[name]) {
						d = 0
					}

					worst = math.Max(worst, d)

					tol := 0.0
					if name == "NPM" {
						tol = bandTolerance
					}

					if !(d <= tol) {
						t.Errorf("%s on %s, channel %d: band %s %.15g dB, whole-band %.15g dB; want within %g dB",
							e.Name(), sc.Name, ch, name, v, whole[name], tol)
					}
				}
			}
		}
	}

	t.Logf("impulse train: band scores within %.2g dB of their whole-band twins", worst)
}

// bandLimitedNPMMargin is the smallest margin in dB by which the oracle's
// band NPM lies below that of the floor, per band-limited dry kind, over
// every channel of every scenario with a tail or a room at an SNR of 20 dB
// or more, as measured. Every smallest margin is at 20 dB SNR. The values
// are those of a seeded grid; the tolerance of TestOracleBandNPMBelowFloor
// covers rounding only.
var bandLimitedNPMMargin = map[DryKind]float64{
	DryChirps:    16.71,
	DryNotesHard: 4.57,
	DryNotesSoft: 3.51,
	DryPlucked:   8.21,
	DrySustained: 1.11,
}

// TestOracleBandNPMBelowFloor checks the claim of docs/decisions.md item 1.6: restricted
// to the band that s excites, the oracle source is a ceiling of the NPM for
// every band-limited dry kind, where over the whole band it is not
// (TestBaselineMargins). At 10 dB SNR the margins are logged without a
// criterion.
func TestOracleBandNPMBelowFloor(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	type key struct {
		kind DryKind
		snr  float64
	}

	margins := map[key]*span{}
	smallest := map[DryKind]float64{}

	for i := range cases {
		sc := cases[i].Scenario
		if sc.Dry.Kind == DryImpulses || (sc.Tail == nil && sc.Room == nil) {
			continue
		}

		floor := b.report(t, TrivialSplit{}.Name(), sc.Name)
		ceiling := b.report(t, OracleSource{}.Name(), sc.Name)

		for ch := range floor.Channels {
			m := floor.Channels[ch].NPMBand - ceiling.Channels[ch].NPMBand
			k := key{sc.Dry.Kind, sc.SNR}

			if margins[k] == nil {
				margins[k] = &span{}
			}

			margins[k].add(m)

			if sc.SNR < 20 {
				continue
			}

			if v, ok := smallest[sc.Dry.Kind]; !ok || m < v {
				smallest[sc.Dry.Kind] = m
			}

			if !(m > 0) {
				t.Errorf("%s, channel %d: band NPM %.2f dB, the floor's %.2f dB; want the oracle lower",
					sc.Name, ch, ceiling.Channels[ch].NPMBand, floor.Channels[ch].NPMBand)
			}
		}
	}

	keys := make([]key, 0, len(margins))
	for k := range margins {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}

		return keys[i].snr < keys[j].snr
	})

	for _, k := range keys {
		t.Logf("%-10s SNR %2g dB: band NPM of the floor minus the oracle's %s dB", k.kind, k.snr, margins[k])
	}

	for kind, want := range bandLimitedNPMMargin {
		got := smallest[kind]
		t.Logf("%-10s smallest margin from 20 dB SNR on: %.2f dB", kind, got)

		if !(math.Abs(got-want) < 0.1) {
			t.Errorf("%s: smallest margin %.2f dB, want %.2f dB ± 0.1", kind, got, want)
		}
	}
}

// TestOracleBandScoresOnGrid pins the band DRR error and the band
// log-spectral distances of the oracle source at 40 dB SNR, per class of
// scenario and dry kind, and logs the whole-band value each replaces. It
// also logs the errors of C50 and C80, which have no band-restricted twin.
func TestOracleBandScoresOnGrid(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)
	cases := gridCases(t)

	type key struct {
		class string
		kind  DryKind
	}

	names := []string{"DRR error", "early LSD", "late LSD", "smoothed early LSD", "smoothed late LSD"}
	bandSpans := map[key]map[string]*span{}
	wholeSpans := map[key]map[string]*span{}
	clarity := map[key]*[2]span{}
	worst := map[DryKind]map[string]float64{}

	for i := range cases {
		sc := cases[i].Scenario
		if sc.SNR != gridSNR || (sc.Tail == nil && sc.Room == nil) {
			continue
		}

		r := b.report(t, OracleSource{}.Name(), sc.Name)
		k := key{bandClass(sc), sc.Dry.Kind}

		if bandSpans[k] == nil {
			bandSpans[k], wholeSpans[k], clarity[k] = map[string]*span{}, map[string]*span{}, &[2]span{}

			for _, n := range names {
				bandSpans[k][n], wholeSpans[k][n] = &span{}, &span{}
			}
		}

		if worst[sc.Dry.Kind] == nil {
			worst[sc.Dry.Kind] = map[string]float64{}
		}

		for ch, cr := range r.Channels {
			band, whole := bandScoresOf(cr)

			for _, n := range names {
				bandSpans[k][n].add(band[n])
				wholeSpans[k][n].add(whole[n])

				v := math.Abs(band[n])
				worst[sc.Dry.Kind][n] = math.Max(worst[sc.Dry.Kind][n], v)

				bound := oracleBandBounds[sc.Dry.Kind][n]
				if !(v < bound) {
					t.Errorf("%s, channel %d: band %s %.2f dB, want within %g dB", sc.Name, ch, n, band[n], bound)
				}
			}

			clarity[k][0].add(cr.C50.Error)
			clarity[k][1].add(cr.C80.Error)
		}
	}

	keys := make([]key, 0, len(bandSpans))
	for k := range bandSpans {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}

		return keys[i].class < keys[j].class
	})

	for _, k := range keys {
		line := fmt.Sprintf("%-10s %-11s", k.kind, k.class)
		for _, n := range names {
			line += fmt.Sprintf(" | %s %s (whole %s)", n, bandSpans[k][n], wholeSpans[k][n])
		}

		t.Logf("%s | C50 error %s, C80 error %s", line, clarity[k][0], clarity[k][1])
	}

	for _, kind := range DryKinds() {
		t.Logf("%-10s largest magnitude: %v", kind, worst[kind])
	}
}

// oracleBandBounds holds, per dry kind, the bounds in dB of the magnitude of
// the oracle's band DRR error and of its band log-spectral distances at
// 40 dB SNR, over every class (tails by DRR, rooms, halls). The measured
// largest values are in the comments, about 10 % below the bounds; the
// whole-band values they replace are logged next to them.
//
// The band distances of the oracle are not near 0 for the band-limited
// kinds: the band reaches 1/6 octave beyond where s has energy, down to
// 30 dB below its largest smoothed power, and there the Wiener filter of
// the oracle attenuates ĥ. The early part also cuts the ringing of the
// band-limited direct path at the split.
var oracleBandBounds = map[DryKind]map[string]float64{
	// 0.003, 0.05, 2.23 (the live room), 0.008, 0.17: the whole-band values.
	DryImpulses: {"DRR error": 0.05, "early LSD": 0.1, "late LSD": 2.5, "smoothed early LSD": 0.05, "smoothed late LSD": 0.2},
	// 0.01, 3.90, 2.38, 2.80, 0.30.
	DryChirps: {"DRR error": 0.05, "early LSD": 4.4, "late LSD": 2.7, "smoothed early LSD": 3.1, "smoothed late LSD": 0.35},
	// 0.37, 4.20, 6.54, 3.31, 3.33.
	DryNotesHard: {"DRR error": 0.45, "early LSD": 4.7, "late LSD": 7.2, "smoothed early LSD": 3.7, "smoothed late LSD": 3.7},
	// 0.79, 4.97, 6.87, 3.72, 3.55.
	DryNotesSoft: {"DRR error": 0.9, "early LSD": 5.5, "late LSD": 7.6, "smoothed early LSD": 4.1, "smoothed late LSD": 3.9},
	// 0.16, 3.92, 4.06, 3.19, 1.29.
	DryPlucked: {"DRR error": 0.2, "early LSD": 4.4, "late LSD": 4.5, "smoothed early LSD": 3.5, "smoothed late LSD": 1.45},
	// 1.89, 6.52, 8.87, 4.73, 5.86.
	DrySustained: {"DRR error": 2.1, "early LSD": 7.2, "late LSD": 9.8, "smoothed early LSD": 5.2, "smoothed late LSD": 6.5},
}
