package bench

import (
	"math"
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
		{name: "frame 11 ms", opts: wpe.Options{FrameSeconds: 2 * wpe.DefaultFrameSeconds}},
		{name: "frame 21 ms", opts: wpe.Options{FrameSeconds: 4 * wpe.DefaultFrameSeconds}},
		{name: "frame 85 ms", opts: wpe.Options{FrameSeconds: 16 * wpe.DefaultFrameSeconds}},
		{name: "delay of 2 hops, barred", opts: wpe.Options{DelaySeconds: wpe.DefaultFrameSeconds / 2}, barred: true},
		{name: "delay of 4 hops", opts: wpe.Options{DelaySeconds: wpe.DefaultFrameSeconds}},
		{name: "filter 0.1 s", opts: wpe.Options{FilterSeconds: 0.1}},
		{name: "filter 0.3 s", opts: wpe.Options{FilterSeconds: 0.3}},
		{name: "filter 0.4 s", opts: wpe.Options{FilterSeconds: 0.4}},
		{name: "loading 1e-3", opts: wpe.Options{Loading: 1e-3}},
		{name: "loading 1e-1", opts: wpe.Options{Loading: 1e-1}},
		{name: "attenuation 12 dB", opts: wpe.Options{MaxAttenuationDB: 12}},
		{name: "attenuation 15 dB", opts: wpe.Options{MaxAttenuationDB: 15}},
		{name: "attenuation 30 dB", opts: wpe.Options{MaxAttenuationDB: 30}},
		{name: "no smoothing over bins", opts: wpe.Options{NeighbourWeight: wpe.NoSmoothing}},
		{name: "bins fully smoothed", opts: wpe.Options{NeighbourWeight: 1}},
		{name: "rise of 2.2 ms", opts: wpe.Options{RiseSeconds: 0.0022}},
		{name: "rise of 4.4 ms", opts: wpe.Options{RiseSeconds: 0.0044}},
	}
}

// wpeSums are what the choice between two settings rests on, in dB.
type wpeSums struct {
	// gain is the sum of the median gains over the counted tails and the counted
	// rooms.
	gain float64
	// loss is the sum of the median gains over the recordings without a room and
	// over the sustained chords, which are negative.
	loss float64
}

// wpeWinner returns the setting that the rule at TestWPEDevelopment chooses.
func wpeWinner(sums []wpeSums, variants []wpeVariant) int {
	most, winner := math.Inf(-1), -1

	for v, s := range sums {
		if !variants[v].barred {
			most = math.Max(most, s.gain)
		}
	}

	for v, s := range sums {
		if !variants[v].barred && s.gain >= most-0.05 && (winner < 0 || s.loss > sums[winner].loss) {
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
//  2. The sum of the median gains over the counted tails and the counted rooms
//     decides.
//  3. Settings within 0.05 dB of the largest sum count as equal. Of those, the one
//     wins that lowers the recordings without a room and the sustained chords
//     least, by the sum of the two medians. Losses there are expected, so they
//     break ties and veto nothing.
//  4. All sums are means over two tempos of the source, the default one and twice
//     that.
//
// Settings were varied one after the other from the best one so far, starting
// from the gain settings of package dereverb, until the rule kept the one it had.
// No frame below 5 ms was tried, because of the cost: half the frame is twice the
// coefficients.
//
// Two parts of the rule are not as they were written down before the first
// comparison. Part 1 asked for four hops, until the share was worked out; three
// hops had been seen to score better by then. Part 4 was added when a filter of
// 0.5 s lost 0.7 dB of the sum against one of 0.4 s: a filter that reaches back to
// the event before predicts the next one from it. The sources of this set and of
// Grid play two events per second, so without part 4 the filter is fitted to the
// tempo of the bench, and scores better there (0.3 or 0.4 s).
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
			control := summariseSplit(cells[v], func(c splitCell) bool { return c.Class == "control" && c.Kind != DrySustained })

			sums[v].gain += (tails.Median + rooms.Median) / float64(len(tempos))
			sums[v].loss += (chords.Median + control.Median) / float64(len(tempos))

			t.Logf("tempo %g, %-23s tails %+.2f dB, %d of %d, least %+.2f | rooms %+.2f dB, %d of %d, least %+.2f | chords %+.2f, least %+.2f | dry %+.2f, least %+.2f",
				tempo, variant.name, tails.Median, tails.Improved, tails.N, tails.Lowest,
				rooms.Median, rooms.Improved, rooms.N, rooms.Lowest, chords.Median, chords.Lowest, control.Median, control.Lowest)
		}
	}

	for v, variant := range variants {
		t.Logf("%-23s gain %+.3f dB, loss %+.2f dB", variant.name, sums[v].gain, sums[v].loss)
	}

	if v := wpeWinner(sums, variants); v != 0 {
		t.Errorf("the rule chooses %q, not the default", variants[v].name)
	}
}
