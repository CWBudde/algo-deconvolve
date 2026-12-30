package bench

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/cwbudde/algo-acoustics/acoustics"
	"github.com/cwbudde/algo-acoustics/hybrid"
	"github.com/cwbudde/algo-acoustics/raytrace"
	"github.com/cwbudde/algo-dsp/dsp/filter/bank"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
)

const (
	// eyringTolerance is the largest relative difference between the T30
	// of a room with scattering walls and Eyring's formula with the air
	// term (docs/decisions.md item 1.5).
	eyringTolerance = 0.10
	// scatteringWalls is the smallest scattering coefficient for which the
	// late field is diffuse enough for Eyring's formula: algo-acoustics
	// validates its tracer against it at 0.3 and 1.0.
	scatteringWalls = 0.3
	// steepOrder is the order of the Butterworth band filters with which the
	// decay of a room is compared with Eyring's formula. The default order 4
	// of bank.Octave, which the metrics package uses, passes so much of the
	// slower band below that the 4 kHz band of the hall of 3 s reads 13 %
	// long, where the air makes its T60 24 % shorter than at 2 kHz;
	// with order 16 it reads 3.7 % long, and order 24 changed such a reading
	// by about a point more in the probes of this item.
	steepOrder = 16
	// checkedBands is the number of octave bands, from 63 Hz, whose T30 is
	// held to Eyring's formula: 63 Hz to 4 kHz. The 8 kHz band is logged
	// only (see TestGridRoomsDecayLikeEyring).
	checkedBands = 7
	// cutPercent is the share of its length to which
	// TestGridRoomsDecayLikeEyring cuts an IR to show that the rendered
	// length does not limit the T30.
	cutPercent = 85
)

// octaveT30 returns the T30 in seconds of each octave band of x from 63 Hz to
// 8 kHz, as measure/ir of algo-dsp reads it through bank.Octave with
// Butterworth filters of the given order; NaN in a band without a decay.
func octaveT30(t *testing.T, x []float64, fs, order int) []float64 {
	t.Helper()

	an := mir.NewAnalyzer(float64(fs))

	bands, err := an.AnalyzeBands(x, bank.Octave(1, float64(fs), bank.WithFrequencyRange(63, 8000), bank.WithOrder(order)))
	if err != nil {
		t.Fatal(err)
	}

	if len(bands) != len(acoustics.Octave8.CenterFreqs) {
		t.Fatalf("%d bands, want %d", len(bands), len(acoustics.Octave8.CenterFreqs))
	}

	t30 := make([]float64, len(bands))
	for i, b := range bands {
		t30[i] = math.NaN()
		if b.DecayErr == nil {
			t30[i] = b.Decay.T30
		}
	}

	return t30
}

// gridRooms returns one case of every room condition of Grid, in the order
// of Grid.
func gridRooms(t *testing.T) []*gridCase {
	t.Helper()

	var rooms []*gridCase

	seen := map[string]bool{}
	cases := gridCases(t)

	for i := range cases {
		g := &cases[i]
		if g.Scenario.Room == nil || seen[condition(g.Scenario)] {
			continue
		}

		seen[condition(g.Scenario)] = true
		rooms = append(rooms, g)
	}

	return rooms
}

func TestEyringT60(t *testing.T) {
	t.Parallel()

	// The formula of Kuttruff, Room Acoustics, chapter 5, written out,
	// against the hall of 3 s of Grid.
	size := [3]float64{32, 20, 14}
	volume := size[0] * size[1] * size[2]
	surface := 2 * (size[0]*size[1] + size[0]*size[2] + size[1]*size[2])
	cfg := RoomConfig{
		SampleRate: GridSampleRate, Size: size, Absorption: []float64{0.152}, Scattering: 0.5,
		Source: [3]float64{6, 8.5, 1.5}, Receivers: [][3]float64{{15.2, 12.1, 1.6}},
	}

	got, err := cfg.EyringT60()
	if err != nil {
		t.Fatal(err)
	}

	for b, f := range acoustics.Octave8.CenterFreqs {
		m := raytrace.AlphaAirISO9613_1(f, 20, 0.5) / (10 * math.Log10(math.E))
		want := 24 * math.Ln10 / acoustics.SpeedOfSound * volume / (-surface*math.Log(1-0.152) + 4*m*volume)
		noAir := 24 * math.Ln10 / acoustics.SpeedOfSound * volume / (-surface * math.Log(1-0.152))

		t.Logf("%5.0f Hz: %.3f s (formula %.3f s, without air %.3f s)", f, got[b], want, noAir)

		// metrics.EyringRT60 uses 0.161 s/m for 24·ln(10)/c, which is
		// 0.16110 s/m at 343 m/s: 0.06 % apart.
		if math.Abs(got[b]/want-1) > 1e-3 {
			t.Errorf("%.0f Hz: %.4f s, want %.4f s", f, got[b], want)
		}
	}

	// At 63 Hz the air takes 0.12 dB/km and changes nothing; at 8 kHz it
	// takes 105 dB/km and decides the decay.
	if got[0] < 3.15 || got[7] > 1.2 {
		t.Errorf("T60 %.2f s at 63 Hz and %.2f s at 8 kHz, want above 3.15 s and below 1.2 s", got[0], got[7])
	}

	// A room too live to render still has its T60; RoomIR rejects it.
	cfg.Absorption = []float64{0.01}

	live, err := cfg.EyringT60()
	if err != nil || !(live[0] > 8/durationT60s) {
		t.Errorf("absorption 0.01 in 8960 m³: T60 %v and error %v, want more than %.2f s at 63 Hz", live, err, 8/durationT60s)
	}

	if _, err := RoomIR(cfg); err == nil || !strings.Contains(err.Error(), "to render, more than") {
		t.Errorf("absorption 0.01 in 8960 m³: RoomIR error %v, want one about the rendered length", err)
	}

	cfg.Absorption = []float64{1.5}
	if _, err := cfg.EyringT60(); err == nil {
		t.Error("absorption 1.5: no error")
	}
}

// TestGridHallsAreNamedByTheirT60 checks that each hall of Grid has the T60
// of its name by Eyring's formula with the air term, as the mean of the
// 500 Hz and the 1 kHz band.
func TestGridHallsAreNamedByTheirT60(t *testing.T) {
	t.Parallel()

	halls := 0

	for _, sc := range Grid() {
		if sc.Room == nil || sc.Dry.Kind != DryImpulses || !strings.HasPrefix(sc.Name, "room-t60-") {
			continue
		}

		halls++

		var named float64
		if _, err := fmt.Sscanf(strings.TrimPrefix(sc.Name, "room-t60-"), "%gs", &named); err != nil {
			t.Fatalf("%s: %v", sc.Name, err)
		}

		t60, err := sc.Room.EyringT60()
		if err != nil {
			t.Fatal(err)
		}

		mid := (t60[3] + t60[4]) / 2
		t.Logf("%s: %.3f s at 500 Hz and 1 kHz; Eyring with air per band %.2f s", sc.Name, mid, t60)

		if math.Abs(mid/named-1) > 0.02 || sc.Room.Scattering < scatteringWalls {
			t.Errorf("%s: %.3f s with scattering %g, want %g s within 2 %% and scattering walls", sc.Name, mid, sc.Room.Scattering, named)
		}
	}

	if halls != 3 {
		t.Errorf("%d halls, want 3", halls)
	}
}

// TestGridRoomsDecayLikeEyring holds the per-band T30 of every room of Grid
// with scattering walls to Eyring's formula with the air term, within 10 %
// from 63 Hz to 4 kHz (docs/decisions.md item 1.5), and logs the table of all bands and
// rooms.
//
// The 8 kHz band is logged and not held. The air makes it decay about twice
// as fast as the 4 kHz band, and energy of the slower band below reaches it:
// through the skirt of the band filter of the analysis, and through the
// noise of hybrid.HistogramToPoissonBuffer, whose band noise changes its
// level in steps of 10 ms. It reads 2.5 %, 11.4 % and 10.1 % long in the
// halls of 1.2 s, 2 s and 3 s with filters of order 16, and 18 % to 50 %
// long with order 4, while the energy histogram of the ray tracer meets
// Eyring's formula within 2 % there (TestRoomRayTracerCarriesLongDecays).
// The 63 Hz band is held: it reads within 2.4 %.
//
// The rooms of 1.1 have walls that scatter little (0.1) and are logged
// without a criterion: like a specular shoebox their late field is not
// diffuse, and they read 4 % to 46 % above Eyring's formula from 125 Hz to
// 2 kHz, and −21 % to +39 % at 4 and 8 kHz.
//
// The test also cuts each IR to 85 % of its length and measures again: every
// T30 changes by at most 2 %, so the rendered length does not limit it. The
// lowest band needs that length: the analysis of measure/ir reads no T30 at
// 63 Hz when the 3 s hall is cut to 70 % or a room of 1.1 to 70 % to 85 %,
// and none in the damped room near the source when the IR was cut at 80 dB
// below its total energy instead of 100 dB.
func TestGridRoomsDecayLikeEyring(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders the whole grid")
	}

	var table strings.Builder

	fmt.Fprintf(&table, "T30 of the truth against Eyring with air, order %d (order 4 in brackets):\n%-38s %2s", steepOrder, "room", "ch")

	for _, f := range acoustics.Octave8.CenterFreqs {
		fmt.Fprintf(&table, " %21.0f Hz", f)
	}

	worstCut, checked := 0.0, 0

	for _, g := range gridRooms(t) {
		cfg := g.Scenario.Room
		h := g.Case.H

		eyring, err := cfg.EyringT60()
		if err != nil {
			t.Fatal(err)
		}

		if cfg.Scattering >= scatteringWalls {
			checked++
		}

		for ch, x := range h.Channels {
			steep := octaveT30(t, x, h.SampleRate, steepOrder)
			plain := octaveT30(t, x, h.SampleRate, 4)
			cut := octaveT30(t, x[:len(x)*cutPercent/100], h.SampleRate, steepOrder)

			fmt.Fprintf(&table, "\n%-38s %2d", condition(g.Scenario), ch)

			for b := range steep {
				dev := steep[b]/eyring[b] - 1
				fmt.Fprintf(&table, " %.2f/%.2f s %+5.1f (%+5.1f)", steep[b], eyring[b], 100*dev, 100*(plain[b]/eyring[b]-1))

				// The rendered length: every T30 survives the cut, and
				// hardly changes.
				change := math.Abs(cut[b]/steep[b] - 1)
				if !(change <= 0.02) {
					t.Errorf("%s, channel %d, %.0f Hz: T30 %.3f s, cut to %d %% of the length %.3f s; the rendered length limits it",
						g.Scenario.Name, ch, acoustics.Octave8.CenterFreqs[b], steep[b], cutPercent, cut[b])
				}

				worstCut = math.Max(worstCut, change)

				if b >= checkedBands {
					continue
				}

				if cfg.Scattering >= scatteringWalls {
					if !(math.Abs(dev) < eyringTolerance) {
						t.Errorf("%s, channel %d, %.0f Hz: T30 %.3f s, want Eyring's %.3f s within %g %%",
							g.Scenario.Name, ch, acoustics.Octave8.CenterFreqs[b], steep[b], eyring[b], 100*eyringTolerance)
					}
				}
			}

			drr, err := mir.NewAnalyzer(float64(h.SampleRate)).DRR(x, mir.DefaultDRRWindowMs)
			if err != nil {
				t.Fatal(err)
			}

			// The T30 at 1 kHz with the default filters, and the DRR of
			// measure/ir, are the numbers that docs/decisions.md item 1.1 quotes.
			fmt.Fprintf(&table, " | %.2f s long, T30 at 1 kHz (order 4) %.2f s, DRR %+.1f dB", float64(len(x))/float64(h.SampleRate), plain[4], drr)
		}
	}

	t.Log(table.String())
	t.Logf("cut to %d %% of its length, the T30 of every band and room changes by at most %.2f %%", cutPercent, 100*worstCut)

	if checked != 3 {
		t.Errorf("%d rooms with scattering walls held to Eyring's formula, want the 3 halls", checked)
	}
}

// TestGridRoomsLevelAtTheMixingTime checks the level match of the late field
// in the halls of Grid: across the mixing time the level falls by the decay
// of the room, within 3 dB, as TestRoomIRHasNoStepAtTheMixingTime does in a
// small room. The rooms of 1.1 are logged only: their walls scatter little
// and absorb differently per band, so their decay has no single slope, and
// the broadband T30 is not the slope at the mixing time.
func TestGridRoomsLevelAtTheMixingTime(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders the whole grid")
	}

	for _, g := range gridRooms(t) {
		cfg := g.Scenario.Room
		fs := g.Case.SampleRate

		mixing := cfg.MixingTime
		if mixing == 0 {
			mixing = defaultMixingTime
		}

		m, err := mir.NewAnalyzer(float64(fs)).Analyze(g.Case.H.Channels[0])
		if err != nil {
			t.Fatal(err)
		}

		mix, gap, span := int(mixing*float64(fs)), fs/100, fs/50
		x := g.Case.H.Channels[0]
		step := 10*math.Log10(energy(x[mix+gap:mix+gap+span])) - 10*math.Log10(energy(x[mix-gap-span:mix-gap]))
		decay := -60 * 0.04 / m.T30

		t.Logf("%-38s mixing time %.2f s: level changes by %+.1f dB, the decay of T30 %.2f s by %+.1f dB", condition(g.Scenario), mixing, step, m.T30, decay)

		if cfg.Scattering >= scatteringWalls && !(math.Abs(step-decay) <= 3) {
			t.Errorf("%s: level changes by %+.1f dB across the mixing time, want the decay of %+.1f dB ± 3 dB", g.Scenario.Name, step, decay)
		}
	}
}

// TestRoomRayTracerCarriesLongDecays checks the settings with which RoomIR
// drives raytrace.RayTracer in the hall of 3 s: no limit on the bounces, a
// histogram of 1.5 times the longest T60 after the mixing time, and a
// receiver that grows with the room. The energy histogram meets Eyring's
// formula with the air term in every band and falls far below the level that
// a T30 needs before it ends.
func TestRoomRayTracerCarriesLongDecays(t *testing.T) {
	t.Parallel()

	var cfg *RoomConfig

	for _, sc := range Grid() {
		if strings.HasPrefix(sc.Name, "room-t60-3s_") {
			cfg = sc.Room

			break
		}
	}

	if cfg == nil {
		t.Fatal("Grid has no hall of 3 s")
	}

	r, err := cfg.resolve()
	if err != nil {
		t.Fatal(err)
	}

	p, err := r.parts(cfg.Receivers[0], 2*cfg.Seed)
	if err != nil {
		t.Fatal(err)
	}

	hist := p.histogram
	first := int(math.Ceil(r.mixing / hist.BinDuration))
	tenth := int(math.Round(0.1 / hist.BinDuration))

	t.Logf("%d rays, receiver radius %.2f m, %d bins of %g s, %.2f s in all", r.rays, r.radius, len(hist.Bins), hist.BinDuration, hist.Duration)

	for b, f := range acoustics.Octave8.CenterFreqs {
		remaining := make([]float64, len(hist.Bins)+1)
		for i := len(hist.Bins) - 1; i >= first; i-- {
			remaining[i] = remaining[i+1] + hist.Bins[i].BandEnergy[b]
		}

		// The decay of the histogram after the mixing time, and the
		// highest level of the Schroeder curve at which a bin is empty.
		var head, tail float64

		empty, emptyAt := 0, math.Inf(-1)

		for i := first; i < len(hist.Bins); i++ {
			e := hist.Bins[i].BandEnergy[b]
			if e <= 0 {
				empty++
				emptyAt = math.Max(emptyAt, 10*math.Log10(remaining[i]/remaining[first]))
			}

			if i < first+tenth {
				head += e
			}

			if i >= len(hist.Bins)-tenth {
				tail += e
			}
		}

		got := histogramT30(hist, b)
		span := 10 * math.Log10(tail/head)

		t.Logf("%5.0f Hz: T30 of the histogram %.3f s, Eyring with air %.3f s (%+.1f %%); the last 0.1 s is %.1f dB below the first after the mixing time; %d empty bins, the earliest at %.1f dB",
			f, got, r.eyring[b], 100*(got/r.eyring[b]-1), span, empty, emptyAt)

		if !(math.Abs(got/r.eyring[b]-1) < eyringTolerance) {
			t.Errorf("%.0f Hz: T30 of the histogram %.3f s, want Eyring's %.3f s within %g %%", f, got, r.eyring[b], 100*eyringTolerance)
		}

		// A T30 needs 35 dB of decay and some room below it. The receiver
		// collects about 7 rays per bin in this hall, so a late bin can
		// stay empty; none may above −60 dB.
		if !(span < -60) || emptyAt > -60 {
			t.Errorf("%.0f Hz: the histogram falls by %.1f dB and has an empty bin at %.1f dB, want more than 60 dB and none above −60 dB", f, -span, emptyAt)
		}
	}
}

// histogramT30 returns the T30 in seconds of one band of an energy
// histogram: the slope of its Schroeder curve from −5 dB to −35 dB, fitted by
// least squares over the bins.
func histogramT30(hist *raytrace.EnergyHistogram, band int) float64 {
	remaining := make([]float64, len(hist.Bins)+1)
	for i := len(hist.Bins) - 1; i >= 0; i-- {
		remaining[i] = remaining[i+1] + hist.Bins[i].BandEnergy[band]
	}

	if !(remaining[0] > 0) {
		return math.NaN()
	}

	var n, st, sl, stt, stl float64

	for i := range hist.Bins {
		if remaining[i] <= 0 {
			break
		}

		level := 10 * math.Log10(remaining[i]/remaining[0])
		if level > -5 || level < -35 {
			continue
		}

		at := float64(i) * hist.BinDuration
		n++
		st += at
		sl += level
		stt += at * at
		stl += at * level
	}

	return -60 / ((n*stl - st*sl) / (n*stt - st*st))
}

// TestLateFieldFindingsOfAlgoAcoustics pins the two findings of PLAN
// item 0.11 on algo-acoustics v0.3.0, which RoomIR works around, in the halls of
// Grid and in its live room with the far microphone. If this test fails, algo-acoustics has changed, and the workaround
// may no longer be needed.
//
//   - EnergyHistogram.ToLateMono, which RaytraceEngine.RenderMono uses, fills
//     every bin of 10 ms with white noise from t = 0, so part of the late
//     field lies ahead of the direct sound. RoomIR renders the histogram by
//     hybrid.HistogramToPoissonBuffer instead.
//   - hybrid.AlignLateTail, which Renderer uses, compares an energy per
//     image source with an energy per sample, so it sets the late field too
//     loud by about 10·lg(480/N) for N image sources in the 10 ms before the
//     mixing time. RoomIR matches the energy of the image sources in the
//     30 ms before the mixing time instead.
func TestLateFieldFindingsOfAlgoAcoustics(t *testing.T) {
	t.Parallel()

	for _, sc := range Grid() {
		// The halls, and one room of 1.1 for comparison.
		if sc.Room == nil || sc.Dry.Kind != DryImpulses ||
			!strings.HasPrefix(sc.Name, "room-t60-") && !strings.HasPrefix(sc.Name, "room-live_far-mono_") {
			continue
		}

		cfg := sc.Room

		r, err := cfg.resolve()
		if err != nil {
			t.Fatal(err)
		}

		p, err := r.parts(cfg.Receivers[0], 2*cfg.Seed)
		if err != nil {
			t.Fatal(err)
		}

		direct, err := directSample(p.events, cfg.SampleRate)
		if err != nil {
			t.Fatal(err)
		}

		white := p.histogram.ToLateMono(cfg.SampleRate).Samples
		ahead := energy(white[:direct]) / energy(white)

		aligned := hybrid.AlignLateTail(p.late, p.events, hybrid.HybridConfig{CrossoverMode: hybrid.TimeBased, CrossoverTimeSeconds: r.mixing})
		step := 10*math.Log10(energy(aligned.Samples)/energy(p.late.Samples)) - 20*math.Log10(p.gain)

		events := 0

		for _, e := range p.events {
			if e.TimeSeconds >= r.mixing-0.01 && e.TimeSeconds <= r.mixing {
				events++
			}
		}

		name := condition(sc)
		t.Logf("%-38s ToLateMono: %5.2f %% of the energy ahead of the direct sound; AlignLateTail: %+5.1f dB against RoomIR, %d image sources in the 10 ms before the mixing time (10·lg(480/N) = %+.1f dB)",
			name, 100*ahead, step, events, 10*math.Log10(480/float64(events)))

		if !(ahead > 0.01) {
			t.Errorf("%s: ToLateMono puts %.2f %% of the energy ahead of the direct sound, want more than 1 %%; has algo-acoustics fixed it?", name, 100*ahead)
		}

		// In the halls the image sources before the mixing time are few.
		if strings.HasPrefix(name, "room-t60-") && !(step > 3) {
			t.Errorf("%s: AlignLateTail sets the late field %+.1f dB against RoomIR, want more than +3 dB; has algo-acoustics fixed it?", name, step)
		}
	}
}
