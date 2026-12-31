package bench

import (
	"os"
	"testing"

	"github.com/cwbudde/algo-deconvolve/wpe"
)

// subtractVariant is a setting of wpe.Subtract.
type subtractVariant struct {
	name string
	opts wpe.SubtractOptions
	// barred is set for a setting that is shown and cannot win.
	barred bool
}

// subtractVariants returns the default, settings that differ from it in one point, and the
// ones that came closest to it.
func subtractVariants() []subtractVariant {
	const frame = wpe.DefaultSubtractFrameSeconds

	shape := func(p float64) *float64 { return &p }

	return []subtractVariant{
		{name: "default"},
		{name: "frame 85 ms", opts: wpe.SubtractOptions{FrameSeconds: frame / 2}},
		{name: "frame 341 ms", opts: wpe.SubtractOptions{FrameSeconds: 2 * frame}},
		{name: "delay of 2 hops, barred", opts: wpe.SubtractOptions{DelaySeconds: frame / 2}, barred: true},
		{name: "delay of 4 hops", opts: wpe.SubtractOptions{DelaySeconds: frame}},
		{name: "filter 0.6 s", opts: wpe.SubtractOptions{FilterSeconds: 0.6}},
		{name: "filter 1.5 s", opts: wpe.SubtractOptions{FilterSeconds: 1.5}},
		{name: "filter 0.6 s below 500 Hz", opts: wpe.SubtractOptions{LowFilterSeconds: 0.6}},
		{name: "shape 0", opts: wpe.SubtractOptions{Shape: shape(0)}},
		{name: "shape 0.5", opts: wpe.SubtractOptions{Shape: shape(0.5)}},
		{name: "2 iterations", opts: wpe.SubtractOptions{Iterations: 2}},
		{name: "3 iterations", opts: wpe.SubtractOptions{Iterations: 3}},
		{name: "loading 1e-4", opts: wpe.SubtractOptions{Loading: 1e-4}},
		{name: "loading 1e-6", opts: wpe.SubtractOptions{Loading: 1e-6}},
		{name: "shape 0.35, loading 1e-4", opts: wpe.SubtractOptions{Shape: shape(0.35), Loading: 1e-4}},
		{name: "shape 0.5, loading 1e-4, filter 1.5 s", opts: wpe.SubtractOptions{Shape: shape(0.5), Loading: 1e-4, FilterSeconds: 1.5}},
		{name: "4 hops, loading 1e-4, filter 1.5 s", opts: wpe.SubtractOptions{DelaySeconds: frame, Loading: 1e-4, FilterSeconds: 1.5}},
	}
}

// TestWPESubtractDevelopment compares the settings of wpe.Subtract on the recordings that
// TestWPEDevelopment uses, at both tempos. Every recording is scored with channel 0 alone,
// and those with two channels, half of them, also with both; one set of defaults
// serves both. It takes some 20 minutes, so it runs only with
// ALGO_DECONVOLVE_CALIBRATE=1:
//
//	cd bench && ALGO_DECONVOLVE_CALIBRATE=1 go test -count=1 -timeout 90m -run TestWPESubtractDevelopment -v .
//
// The rule of the choice was fixed before the first comparison:
//
//  1. A delay at which white noise is predicted from the samples that two frames
//     share cannot win. That is still fewer than three hops: TestWeightedWhiteNoise in
//     wpe shows that weights lower that share for one channel and not for two.
//  2. The number of counted recordings that improve, over both tempos and over the
//     runs with one channel and with two, is within four of the most.
//  3. Among those the sum of three medians is the largest: the gains over the counted
//     tails and the counted rooms with one channel and over the counted rooms with two.
//
// The losses on the recordings without a room and on the sustained chords are shown and
// decide nothing.
//
// Compared together were 179 settings on this set: frames of 85, 171 and 341 ms, delays of
// three and four hops, filters of 0.3 to 1.5 s, filters of another length below 250, 500
// and 1000 Hz, shapes 0 to 1, loadings of 1e-6 to 1e-2 and one to four iterations. Before
// that a fifth of the recordings ruled out frames of 43 ms, shapes above 1 and loadings
// above 1e-2. The variants above are the winner and its neighbours.
//
// What came out: at most 474 of the 504 runs improve, with a delay of four hops and small
// gains. The default improves 470 and has the largest gain of all that improve 470
// and more. The rule stands on an edge there: shape 0.5 with a loading of 1e-5 has a third more gain and
// improves 464, and without the settings of four hops shape 0.5 with a filter of 1.5 s
// and a loading of 1e-4 would have won, with 469 and 2.8 dB instead of 2.5. A second
// iteration lowers the number of recordings that improve in every
// comparison but one. A shorter filter at low frequencies never raises that number and
// lowers it by up to 13, so the default has one length for all bins.
func TestWPESubtractDevelopment(t *testing.T) {
	if os.Getenv("ALGO_DECONVOLVE_CALIBRATE") == "" {
		t.Skip("set ALGO_DECONVOLVE_CALIBRATE=1 to compare the settings of wpe.Subtract")
	}

	set, variants := splitDevelopmentSet(t), subtractVariants()
	sums := make([]wpeSums, len(variants))
	tempos := []float64{1, 2}

	for _, tempo := range tempos {
		// One cell per setting, number of channels and recording. The second channel
		// is missing in half of the recordings.
		cells := make([][2][]splitCell, len(variants))
		for v := range cells {
			cells[v] = [2][]splitCell{make([]splitCell, len(set.sources)), make([]splitCell, len(set.sources))}
		}

		err := drrParallel(len(set.sources), func(i int) error {
			c, cell, err := set.recording(i, tempo)
			if err != nil {
				return err
			}

			for v, variant := range variants {
				for more := range c.Y {
					out, err := wpe.Subtract(c.Y[:more+1], c.SampleRate, variant.opts)
					if err != nil {
						return err
					}

					after, err := siSDROf(c, out[0])
					if err != nil {
						return err
					}

					cells[v][more][i] = cell
					cells[v][more][i].Gain = after - cell.Trivial
				}
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		for v, variant := range variants {
			// A missing second channel leaves a cell without a class.
			mono, both := cells[v][0], cells[v][1]
			tails := summariseSplit(mono, func(c splitCell) bool { return c.counts() && !c.room() })
			rooms := summariseSplit(mono, func(c splitCell) bool { return c.counts() && c.room() })
			tails2 := summariseSplit(both, func(c splitCell) bool { return c.Class == "tails" && c.counts() })
			rooms2 := summariseSplit(both, func(c splitCell) bool { return c.counts() && c.room() })
			chords := summariseSplit(mono, func(c splitCell) bool { return c.Kind == DrySustained })
			control := summariseSplit(mono, func(c splitCell) bool { return c.Class == "control" })

			sums[v].improved += tails.Improved + rooms.Improved + tails2.Improved + rooms2.Improved
			sums[v].gain += (tails.Median + rooms.Median + rooms2.Median) / float64(len(tempos))
			sums[v].loss += (chords.Median + control.Median) / float64(len(tempos))

			t.Logf("tempo %g, %-38s one channel: tails %+.2f dB, %d of %d, rooms %+.2f dB, %d of %d | two: tails %+.2f dB, %d of %d, rooms %+.2f dB, %d of %d | chords %+.2f, least %+.2f | dry %+.2f, least %+.2f",
				tempo, variant.name, tails.Median, tails.Improved, tails.N, rooms.Median, rooms.Improved, rooms.N,
				tails2.Median, tails2.Improved, tails2.N, rooms2.Median, rooms2.Improved, rooms2.N,
				chords.Median, chords.Lowest, control.Median, control.Lowest)
		}
	}

	for v, variant := range variants {
		t.Logf("%-38s improves %d, gain %+.3f dB, loss %+.2f dB", variant.name, sums[v].improved, sums[v].gain, sums[v].loss)
	}

	if v := wpeWinner(sums, func(v int) bool { return variants[v].barred }, 4); v != 0 {
		t.Errorf("the rule chooses %q, not the default", variants[v].name)
	}
}
