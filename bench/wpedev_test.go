package bench

import (
	"os"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// wpeVariant is a setting of package wpe.
type wpeVariant struct {
	name string
	opts wpe.Options
	// barred is set for a setting that is shown and cannot win.
	barred bool
}

// wpeVariants returns the default and settings that differ from it in one point.
func wpeVariants() []wpeVariant {
	return []wpeVariant{
		{name: "default"},
		{name: "frame 43 ms", opts: wpe.Options{FrameSeconds: wpe.DefaultFrameSeconds / 4}},
		{name: "frame 85 ms", opts: wpe.Options{FrameSeconds: wpe.DefaultFrameSeconds / 2}},
		{name: "frame 341 ms", opts: wpe.Options{FrameSeconds: 2 * wpe.DefaultFrameSeconds}},
		{name: "delay of 2 hops, barred", opts: wpe.Options{DelaySeconds: wpe.DefaultFrameSeconds / 2}, barred: true},
		{name: "delay of 4 hops", opts: wpe.Options{DelaySeconds: wpe.DefaultFrameSeconds}},
		{name: "filter 0.2 s", opts: wpe.Options{FilterSeconds: 0.2}},
		{name: "filter 0.4 s", opts: wpe.Options{FilterSeconds: 0.4}},
		{name: "filter 0.8 s", opts: wpe.Options{FilterSeconds: 0.8}},
		{name: "loading 1e-3", opts: wpe.Options{Loading: 1e-3}},
		{name: "loading 1e-1", opts: wpe.Options{Loading: 1e-1}},
		{name: "attenuation 8 dB", opts: wpe.Options{MaxAttenuationDB: 8}},
		{name: "attenuation 12 dB", opts: wpe.Options{MaxAttenuationDB: 12}},
		{name: "attenuation 20 dB", opts: wpe.Options{MaxAttenuationDB: 20}},
		{name: "no smoothing over bins", opts: wpe.Options{NeighbourWeight: wpe.NoSmoothing}},
		{name: "bins smoothed by 0.3", opts: wpe.Options{NeighbourWeight: 0.3}},
		{name: "rise of 18 ms", opts: wpe.Options{RiseSeconds: 0.01772}},
	}
}

// wpeSums are what the choice between two settings rests on.
type wpeSums struct {
	// improved is the number of counted recordings that improve, over both tempos.
	improved int
	// gain is the sum of the median gains over the counted tails and the counted
	// rooms in dB, as the mean over the tempos.
	gain float64
	// loss is the sum of the median gains over the recordings without a room and
	// over the sustained chords in dB, which are negative. It is shown and decides
	// nothing.
	loss float64
}

// wpeWinner returns the setting that the rule at TestWPEDevelopment chooses: the
// largest gain among those that are not barred and improve at most slack recordings
// fewer than the most.
func wpeWinner(sums []wpeSums, barred func(v int) bool, slack int) int {
	most, winner := 0, -1

	for v, s := range sums {
		if !barred(v) {
			most = max(most, s.improved)
		}
	}

	for v, s := range sums {
		if !barred(v) && s.improved >= most-slack && (winner < 0 || s.gain > sums[winner].gain) {
			winner = v
		}
	}

	return winner
}

// TestWPEDevelopment compares the settings of package wpe on the recordings that
// TestSplitDevelopment uses, which share no seed, no flat T60, no geometry and no
// DRR with Grid. It takes minutes, so it runs only with
// ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 30m -run TestWPEDevelopment -v .
//
// The rule of the choice:
//
//  1. A delay at which white noise is predicted from the samples that two frames
//     share cannot win: fewer than three hops (package comment of wpe).
//  2. The number of counted recordings that improve, over both tempos, is within two
//     of the most, which is one per tempo as in TestSplitDevelopment.
//  3. Among those the sum of the median gains over the counted tails and the counted
//     rooms is the largest.
//  4. Everything is measured at two tempos of the source, the default one and twice
//     that, because a filter that reaches back to the event before predicts the next
//     one from it, and the sources of this set and of Grid play two events per second.
//
// The losses on the recordings without a room and on the sustained chords are
// expected. They are shown and decide nothing.
//
// Frames of 21 to 171 ms were compared together with filters of 0.1 to 0.6 s and
// attenuations of 12 and 20 dB, then the frame of 341 ms and every other setting one
// by one, then attenuation, smoothing and loading together. The rule was written down
// before that. An earlier choice went by the medians alone: it took a frame of 5.3 ms,
// which serves the impulses, the chirps and the gated noise, and improved far
// fewer recordings.
func TestWPEDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to compare the settings of package wpe")
	}

	set, variants := splitDevelopmentSet(t), wpeVariants()
	sums := make([]wpeSums, len(variants))
	tempos := []float64{1, 2}

	for _, tempo := range tempos {
		cells := make([][]splitCell, len(variants))
		for v := range cells {
			cells[v] = make([]splitCell, len(set.sources))
		}

		err := drrParallel(len(set.sources), func(i int) error {
			c, cell, err := set.recording(i, tempo)
			if err != nil {
				return err
			}

			for v, variant := range variants {
				s, err := wpe.Suppress(c.Y[0], c.SampleRate, variant.opts)
				if err != nil {
					return err
				}

				after, err := siSDROf(c, s)
				if err != nil {
					return err
				}

				cells[v][i] = cell
				cells[v][i].Gain = after - cell.Trivial
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		for v, variant := range variants {
			tails := summariseSplit(cells[v], func(c splitCell) bool { return c.counts() && !c.room() })
			rooms := summariseSplit(cells[v], func(c splitCell) bool { return c.counts() && c.room() })
			chords := summariseSplit(cells[v], func(c splitCell) bool { return c.Kind == DrySustained })
			control := summariseSplit(cells[v], func(c splitCell) bool { return c.Class == "control" })

			sums[v].improved += tails.Improved + rooms.Improved
			sums[v].gain += (tails.Median + rooms.Median) / float64(len(tempos))
			sums[v].loss += (chords.Median + control.Median) / float64(len(tempos))

			t.Logf("tempo %g, %-23s tails %+.2f dB, %d of %d, least %+.2f | rooms %+.2f dB, %d of %d, least %+.2f | chords %+.2f, least %+.2f | dry %+.2f, least %+.2f",
				tempo, variant.name, tails.Median, tails.Improved, tails.N, tails.Lowest,
				rooms.Median, rooms.Improved, rooms.N, rooms.Lowest, chords.Median, chords.Lowest, control.Median, control.Lowest)
		}
	}

	for v, variant := range variants {
		t.Logf("%-28s improves %d, gain %+.3f dB, loss %+.2f dB", variant.name, sums[v].improved, sums[v].gain, sums[v].loss)
	}

	if v := wpeWinner(sums, func(v int) bool { return variants[v].barred }, 2); v != 0 {
		t.Errorf("the rule chooses %q, not the default", variants[v].name)
	}
}
