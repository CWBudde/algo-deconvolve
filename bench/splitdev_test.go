package bench

import (
	"math"
	"os"
	"testing"

	"github.com/cwbudde/algo-deconvolve/dereverb"
	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
	"github.com/cwbudde/algo-dsp/dsp/effects/restoration"
)

// splitVariant is a setting of the suppression.
type splitVariant struct {
	name string
	opts dereverb.Options
	// room changes the parameters of an estimate, nil for none.
	room func(dereverb.Room, *params.RoomEstimate) dereverb.Room
}

// splitVariants returns the default and settings that differ from it in one
// point.
func splitVariants() []splitVariant {
	ratio := func(shift float64) func(dereverb.Room, *params.RoomEstimate) dereverb.Room {
		return func(r dereverb.Room, est *params.RoomEstimate) dereverb.Room {
			r.DRR = est.EnergyRatio.Value + shift*est.EnergyRatio.Width()/2

			return r
		}
	}

	return []splitVariant{
		{name: "default"},
		{name: "attenuation 6 dB", opts: dereverb.Options{MaxAttenuationDB: 6}},
		{name: "attenuation 8 dB", opts: dereverb.Options{MaxAttenuationDB: 8}},
		{name: "attenuation 15 dB", opts: dereverb.Options{MaxAttenuationDB: 15}},
		{name: "attenuation 20 dB", opts: dereverb.Options{MaxAttenuationDB: 20}},
		{name: "Wiener rule", opts: dereverb.Options{Rule: restoration.GainWiener}},
		{name: "Lebart, T60 alone", opts: dereverb.Options{Model: dereverb.ModelLebart}},
		{name: "frame 43 ms", opts: dereverb.Options{FrameSeconds: dereverb.DefaultFrameSeconds / 2}},
		{name: "frame 171 ms", opts: dereverb.Options{FrameSeconds: dereverb.DefaultFrameSeconds * 2}},
		{name: "no smoothing over bins", opts: dereverb.Options{NeighbourWeight: dereverb.NoSmoothing}},
		{name: "bins fully smoothed", opts: dereverb.Options{NeighbourWeight: 1}},
		{name: "no smoothing of the rise", opts: dereverb.Options{RiseSeconds: dereverb.NoSmoothing}},
		{name: "rise of 42 ms", opts: dereverb.Options{RiseSeconds: 0.0418}},
		{name: "ratio as estimated, always", room: ratio(0)},
		{name: "ratio halfway to its upper end", room: ratio(0.5)},
		{name: "ratio at its upper end", room: ratio(1)},
	}
}

// developmentSet is a set of recordings: responses, and the sources that are played in
// them. splitDevelopmentSet returns the one that the settings of a suppression are chosen
// on, and stereoRoomSet one that scores methods for two channels.
type developmentSet struct {
	conditions []drrCondition
	responses  []*IR
	// ratios holds the whole-band DRR in dB of channel 0 of every response.
	ratios  []float64
	sources []drrSource
}

// splitDevelopmentSet returns the set of recordings that the settings of a suppression are
// chosen on: the 40 responses of drrDevelopment with the five sparse dry kinds,
// gated noise and sustained chords at 30, 35, 40 and 60 dB SNR, and 28 recordings
// without a room.
func splitDevelopmentSet(t *testing.T) developmentSet {
	t.Helper()

	return splitDevelopmentSources().render(t)
}

// splitDevelopmentSources returns splitDevelopmentSet without its responses, which takes no
// time. The recordings without a room need no more.
func splitDevelopmentSources() developmentSet {
	set := developmentSet{conditions: drrDevelopment()}
	kinds := append(sparseKinds(), drrGated, DrySustained)
	snrs := []float64{40, 30, 60, 35}

	for i := range set.conditions {
		for k, kind := range kinds {
			set.sources = append(set.sources, drrSource{i, kind, snrs[(i+k)%len(snrs)], int64(700000 + len(set.sources))})
		}
	}

	for r := range 4 {
		for k, kind := range kinds {
			set.sources = append(set.sources, drrSource{-1, kind, snrs[(r+k)%len(snrs)], int64(800000 + len(set.sources))})
		}
	}

	return set
}

// render returns the set with its responses. The recordings are made one by one, by
// recording.
func (set developmentSet) render(t *testing.T) developmentSet {
	t.Helper()

	set.responses = make([]*IR, len(set.conditions))
	set.ratios = make([]float64, len(set.conditions))

	err := drrParallel(len(set.conditions), func(i int) error {
		h, err := set.conditions[i].render()
		if err != nil {
			return err
		}

		m, err := metrics.Measure(h.Channels[0], h.PreDelay[0], h.SampleRate, metrics.Options{})
		if err != nil {
			return err
		}

		set.responses[i], set.ratios[i] = h, m.DRR

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return set
}

// recording renders recording i and returns it with a cell that holds what does
// not depend on a method: its class, its kind, its SNR and DRR, and the SI-SDR
// of the recording as it is. The source plays tempo times as many events per
// second as its kind does by default.
func (d developmentSet) recording(i int, tempo float64) (*Case, splitCell, error) {
	src := d.sources[i]
	h := &IR{SampleRate: GridSampleRate, Channels: [][]float64{{1}}, PreDelay: []int{0}}
	cell := splitCell{Name: "control", Class: "control", Kind: src.kind, SNR: src.snr, DRR: math.Inf(1)}

	if src.condition >= 0 {
		h = d.responses[src.condition]
		cell.Name, cell.Class, cell.DRR = d.conditions[src.condition].Name, d.conditions[src.condition].Class, d.ratios[src.condition]
	}

	c, err := src.mixAt(h, tempo)
	if err != nil {
		return nil, cell, err
	}

	cell.Trivial, err = siSDROf(c, c.Y[0])

	return c, cell, err
}

// TestSplitDevelopment compares the settings of package dereverb on the
// development set of docs/decisions.md item 2.3 (drrDevelopment), which shares no seed, no
// flat T60, no geometry and no DRR with Grid. It asserts only that the default
// still satisfies the rule below, and takes minutes, so it runs only with
// ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -run TestSplitDevelopment -v .
//
// The recordings: the 40 responses with the five sparse dry kinds, gated noise
// and sustained chords at 30, 35, 40 and 60 dB SNR, and 28 recordings without a
// room. A sparse kind or gated noise in a response with a whole-band DRR below
// 5 dB counts, as in TestSplitCriterion.
//
// The rule of the choice: no recording without a room falls; no sustained chord
// falls by more than 0.4 dB (the criterion allows 0.5 dB on other recordings);
// the number of counted recordings that improve is within one of the most;
// and among those the sum of the two median gains is the largest. Settings were
// varied one after the other, not in all combinations.
func TestSplitDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to compare the settings of package dereverb")
	}

	set := splitDevelopmentSet(t)
	variants := splitVariants()
	cells := make([][]splitCell, len(variants))

	for v := range cells {
		cells[v] = make([]splitCell, len(set.sources))
	}

	err := drrParallel(len(set.sources), func(i int) error {
		c, cell, err := set.recording(i, 1)
		if err != nil {
			return err
		}

		est, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil {
			return err
		}

		cell.Status = est.Status
		room, ok := dereverb.FromEstimate(est)

		for v, variant := range variants {
			cells[v][i] = cell

			if !ok {
				continue
			}

			r := room
			if variant.room != nil {
				r = variant.room(r, est)
			}

			s, err := dereverb.Suppress(c.Y[0], r, variant.opts)
			if err != nil {
				return err
			}

			after, err := siSDROf(c, s)
			if err != nil {
				return err
			}

			cells[v][i].Gain = after - cell.Trivial
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	most, improved := 0, make([]int, len(variants))

	for v, variant := range variants {
		tails := summariseSplit(cells[v], func(c splitCell) bool { return c.counts() && !c.room() })
		rooms := summariseSplit(cells[v], func(c splitCell) bool { return c.counts() && c.room() })
		chords := summariseSplit(cells[v], func(c splitCell) bool { return c.Kind == DrySustained })
		control := summariseSplit(cells[v], func(c splitCell) bool { return c.Class == "control" })

		improved[v] = tails.Improved + rooms.Improved
		most = max(most, improved[v])

		t.Logf("%-31s tails %+.2f dB, %d of %d, least %+.2f | rooms %+.2f dB, %d of %d, least %+.2f | chords least %+.2f | dry least %+.2f",
			variant.name, tails.Median, tails.Improved, tails.N, tails.Lowest,
			rooms.Median, rooms.Improved, rooms.N, rooms.Lowest, chords.Lowest, control.Lowest)

		if v == 0 && (chords.Lowest < -0.4 || control.Lowest < 0) {
			t.Errorf("the default lowers a chord by %.2f dB and a dry recording by %.2f dB", -chords.Lowest, -control.Lowest)
		}
	}

	if improved[0] < most-1 {
		t.Errorf("the default improves %d recordings, another setting %d", improved[0], most)
	}
}
