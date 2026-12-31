package bench

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// voiceDevelopment returns the development set of docs/decisions.md item 2.6 that has no room
// in it: voices of Voice at 25 to 60 dB SNR with one and two channels, and
// the speakers p001 and p003 of EARS, cut every 2.5 s, with several noises.
func voiceDevelopment(speech []segment) []voiceSource {
	var out []voiceSource

	add := func(set, name string, dry func() ([]float64, error), channels int, snr float64, seed int64) {
		out = append(out, voiceSource{
			Set: set, Name: fmt.Sprintf("%s_%dch_snr%g", name, channels, snr), Dry: dry, Channels: channels, SNR: snr, Seed: seed,
		})
	}

	for i := range 150 {
		for ch := 1; ch <= 2; ch++ {
			add("dry voice", fmt.Sprintf("voice%d", i), synthetic(int64(900000+i)), ch, []float64{40, 30, 60}[i%3], int64(910000+2*i+ch))
		}
	}

	for i := range 240 {
		add("dry voice", fmt.Sprintf("voice%d", 1000+i), synthetic(int64(960000+i)), 1+i%2, []float64{30, 40, 30, 60, 35, 25}[i/2%6], int64(970000+2*i))
	}

	for i, s := range speech {
		for k, snr := range []float64{40, 30, 60} {
			add("dry speech", s.Name, given(s.X), 1, snr, int64(920000+3*i+k))
		}

		for k, snr := range []float64{40, 30, 50, 25, 40, 30} {
			add("dry speech", fmt.Sprintf("%s_noise%d", s.Name, k), given(s.X), 1+k/4, snr, int64(980000+10*i+k))
		}
	}

	return out
}

// voiceDevelopmentReverberant returns the reverberant part: in every response of
// drrDevelopment six voices, three stretches of speech, each dry kind and gated
// noise; where the DRR is above 3 dB eight more voices and each sparse kind and
// gated noise again; and one sparse kind each at 10 and at 20 dB SNR.
func voiceDevelopmentReverberant(speech []segment, responses []*IR) []voiceSource {
	var out []voiceSource

	snrs := []float64{40, 30, 60}
	add := func(set, name string, dry func() ([]float64, error), h *IR, snr float64, seed int64) {
		out = append(out, voiceSource{Set: set, Name: fmt.Sprintf("%s_snr%g", name, snr), Dry: dry, H: h, SNR: snr, Seed: seed})
	}
	kindOf := func(kind DryKind, seed int64) func() ([]float64, error) {
		if kind == drrGated {
			return func() ([]float64, error) { return gatedNoise(gridDuration, GridSampleRate, seed, 1), nil }
		}

		return func() ([]float64, error) {
			return Dry(DryConfig{Kind: kind, SampleRate: GridSampleRate, Duration: gridDuration, Seed: seed})
		}
	}

	for i, c := range drrDevelopment() {
		n, h := int64(i), responses[i]

		for k := range 6 {
			add("voice", c.Name, synthetic(930000+10*n+int64(k)), h, snrs[(i+k)%3], 940000+10*n+int64(k))
		}

		for k := range 3 {
			s := speech[(5*i+7*k)%len(speech)]
			add("speech", c.Name+"_"+s.Name, given(s.X), h, snrs[(i+k)%3], 950000+10*n+int64(k))
		}

		for k, kind := range append(DryKinds(), drrGated) {
			seed := 700000 + 7*n + int64(k)
			add(drrKindName(kind), c.Name, kindOf(kind, seed), h, []float64{40, 30, 60, 35}[(i+k)%4], seed+500000)
		}

		for k, snr := range []float64{10, 20} {
			kind, seed := sparseKinds()[(i+k)%5], 730000+10*n+int64(k)
			add(drrKindName(kind)+" in noise", c.Name, kindOf(kind, seed), h, snr, seed+500000)
		}

		if c.Step < 3 {
			continue
		}

		for k := range 8 {
			add("voice", c.Name, synthetic(990000+10*n+int64(k)), h, snrs[k%3], 995000+10*n+int64(k))
		}

		for k, kind := range append(sparseKinds(), drrGated) {
			seed := 720000 + 10*n + int64(k)
			add(drrKindName(kind), c.Name, kindOf(kind, seed), h, snrs[k%3], seed+500000)
		}
	}

	return out
}

// voiceEvidence is roomEvidence of the estimate of a recording.
func voiceEvidence(c voiceCell) float64 { return roomEvidence(c.Estimate) }

// roomEvidence is the reading that decides in the check of docs/decisions.md item 2.6: Rest,
// weighted by Agreement below 0.4 as in package params, −1 where Agreement is
// below its own limit, NaN without a ratio.
func roomEvidence(e *params.RoomEstimate) float64 {
	switch a := e.Agreement; {
	case math.IsNaN(a):
		return e.Rest
	case a < 0.22:
		return -1
	default:
		return e.Rest * math.Min(1, a/0.4)
	}
}

// TestVoiceDevelopment shows the choice of the limits minAgreement, minRest and
// fullAgreement of package params on the development set. It estimates 1300
// recordings and needs the corpus, so it runs only with
// ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 60m -run TestVoiceDevelopment -v .
//
// Of the 66 dry recordings that had an estimate 64 lose it; the two left have an
// SNR of 25 dB, below the 30 dB of the criterion. Of the reverberant ones 2 of 353
// voices, 4 of 109 stretches of speech, 3 of 26 sustained chords and none of the
// 403 of a sparse kind or of gated noise lose theirs. The limits stand between
// the nearest recordings of the two sides: of the 0.06 asked, the dry recording
// nearest to passing at 30 dB SNR and more reads 0.046, and the nearest
// reverberant one that passes, chords aside, 0.064. The limits were chosen with
// the first form of the prediction (see TestRestStable of params), under which
// these figures were 3 of 109, 0.054 and 0.063.
//
// The check of docs/decisions.md item 2.8 runs after this one and is logged on its own. It takes 5
// more of the chords, 1 of the 403 (a plucked one) and no voice.
func TestVoiceDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to show the choice of the limits against dry voices")
	}

	speech := cut(speechFiles(t, "p001", "p003"), 2.5, gridDuration)
	dry := voiceCells(t, voiceDevelopment(speech), false)
	wet := voiceCells(t, voiceDevelopmentReverberant(speech, renderConditions(t, drrDevelopment())), false)

	for _, cells := range [][]voiceCell{dry, wet} {
		var sets []string

		for _, c := range cells {
			if !slices.Contains(sets, c.Set) {
				sets = append(sets, c.Set)
				t.Logf("%-22s %v", c.Set, tally(cells, func(d voiceCell) bool { return d.Set == c.Set }))
			}
		}
	}

	// The check of docs/decisions.md item 2.8 comes after the one studied here.
	for _, set := range []string{"voice", "speech", "sustained", "impulses", "chirps", "notes-hard", "notes-soft", "plucked", "gated-noise"} {
		n := tallyOf(wet, func(c voiceCell) bool { return c.Set == set }, voiceCell.borneOut)
		t.Logf("%-22s %d of %d lose their estimate to the check of item 2.8", set, n.refused, n.fitted)
	}

	t.Logf("refused, dry: %s", refusedNames(dry))
	t.Logf("refused, reverberant: %s", refusedNames(wet))

	nearest := func(cells []voiceCell, n int, above bool) {
		in := slices.DeleteFunc(slices.Clone(cells), func(c voiceCell) bool { return !c.fitted() })
		slices.SortStableFunc(in, func(a, b voiceCell) int {
			if above {
				a, b = b, a
			}

			return cmp.Compare(voiceEvidence(a), voiceEvidence(b))
		})

		for _, c := range in[:n] {
			logVoice(t, fmt.Sprintf("evidence %.3f of 0.06", voiceEvidence(c)), c)
		}
	}

	nearest(dry, 8, true)
	nearest(wet, 16, false)

	for _, c := range dry {
		if c.kept() && c.SNR >= 30 {
			t.Errorf("dry %s has an estimate", c.Name)
		}
	}

	voices := tally(wet, func(c voiceCell) bool { return c.Set == "voice" })
	if !(float64(voices.refused) <= 0.05*float64(voices.fitted)) {
		t.Errorf("reverberant voices: %v", voices)
	}
}

// TestVoiceStability reports how often the decision on a recording of the
// development set changes with its level and its length, with the check and
// without it. It asserts nothing and runs only with ALGO_DECONVOLVE_CALIBRATE=1.
func TestVoiceStability(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to measure the stability of the decision")
	}

	speech := cut(speechFiles(t, "p001", "p003"), 2.5, gridDuration)
	responses := renderConditions(t, drrDevelopment())
	groups := map[string][]voiceSource{}

	for i, src := range voiceDevelopment(speech) {
		if (src.Set == "dry voice" && i < 120) || (src.Set == "dry speech" && i%3 == 0) {
			groups[src.Set] = append(groups[src.Set], src)
		}
	}

	for i, src := range voiceDevelopmentReverberant(speech, responses) {
		if (src.Set == "voice" || src.Set == "speech") && i%3 == 0 {
			groups["reverberant "+src.Set] = append(groups["reverberant "+src.Set], src)
		}
	}

	logStability(t, []string{"dry voice", "dry speech", "reverberant voice", "reverberant speech"}, groups, voiceCell.fitted)
}

// logStability logs for the groups named in sets how often the decision on a
// recording changes with its level and with half a second cut off, with the check
// that is studied and without it: had tells whether a recording had an estimate then.
func logStability(t *testing.T, sets []string, groups map[string][]voiceSource, had func(voiceCell) bool) {
	t.Helper()

	const half = GridSampleRate / 2

	variants := []struct {
		name string
		f    func(x []float64) []float64
	}{
		{"as it is", func(x []float64) []float64 { return x }},
		{"level −20 dB", func(x []float64) []float64 { return scaled(x, 0.1) }},
		{"level +5 dB", func(x []float64) []float64 { return scaled(x, 1.778) }},
		{"first 0.5 s cut", func(x []float64) []float64 { return x[half:] }},
		{"last 0.5 s cut", func(x []float64) []float64 { return x[:len(x)-half] }},
	}

	for _, set := range sets {
		sources := groups[set]
		cells := make([][]voiceCell, len(sources))

		err := drrParallel(len(sources), func(i int) error {
			c, err := sources[i].mix()
			if err != nil {
				return err
			}

			for _, v := range variants {
				cell := voiceCell{voiceSource: sources[i]}

				var y [][]float64
				for _, x := range c.Y {
					y = append(y, v.f(x))
				}

				cell.Estimate, err = params.EstimateRoom(y, GridSampleRate, params.T60Options{})
				if err != nil {
					return err
				}

				cells[i] = append(cells[i], cell)
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		for k, v := range variants {
			before, after, estimates := 0, 0, 0

			for _, c := range cells {
				if had(c[k]) != had(c[0]) {
					before++
				}

				if c[k].kept() != c[0].kept() {
					after++
				}

				if c[k].kept() {
					estimates++
				}
			}

			t.Logf("%-19s %-16s %3d recordings, %3d with an estimate; the decision changes in %d without the check and in %d with it",
				set, v.name, len(cells), estimates, before, after)
		}
	}
}

// scaled returns x times gain.
func scaled(x []float64, gain float64) []float64 {
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = gain * v
	}

	return out
}
