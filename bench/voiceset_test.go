package bench

import (
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/params"
)

// This file holds what the tests of docs/decisions.md item 2.6 share: recordings of a voice,
// synthetic (Voice) or read by a person (EARS), dry and in the responses of
// drrDevelopment and drrSweep. The voices of the development set have the seeds 900000
// to 999999, those of the test set 1100000 to 1129999, and no noise seed is
// shared. The dry kinds of the development set take seeds from 700000 on, as in
// TestSplitDevelopment.

// voiceSource is one recording to be made.
type voiceSource struct {
	// Set names the group of the recording, Name the recording.
	Set, Name string
	// Dry returns the dry signal.
	Dry func() ([]float64, error)
	// H is the response, nil for a dry recording with the given Channels.
	H        *IR
	Channels int
	SNR      float64
	// Seed selects the noise, and level and delay of the second channel of a dry
	// recording.
	Seed int64
}

// voiceCell is one recording with its estimate.
type voiceCell struct {
	voiceSource

	Estimate *params.RoomEstimate
	// Gain is what Split changes the SI-SDR of the recording by, in dB; NaN if it
	// was not measured.
	Gain float64
}

// fitted reports whether a ratio was fitted, whatever became of it: those are
// the recordings that had an estimate before the check of docs/decisions.md item 2.6.
func (c voiceCell) fitted() bool { return !math.IsNaN(c.Estimate.Rest) }

// borneOut reports whether the check of docs/decisions.md item 2.6 lets the ratio stand: those
// are the recordings that had an estimate before the check of item 2.8.
func (c voiceCell) borneOut() bool { return borneOut(c.Estimate) }

// borneOut is voiceCell.borneOut for an estimate.
func borneOut(e *params.RoomEstimate) bool { return roomEvidence(e) >= 0.06 }

// kept reports whether the recording has an estimate.
func (c voiceCell) kept() bool { return c.Estimate.Status == params.StatusOK }

// synthetic returns the dry signal of Voice with the seed.
func synthetic(seed int64) func() ([]float64, error) {
	return func() ([]float64, error) {
		return Voice(VoiceConfig{SampleRate: GridSampleRate, Duration: gridDuration, Seed: seed})
	}
}

// given returns x as the dry signal.
func given(x []float64) func() ([]float64, error) {
	return func() ([]float64, error) { return x, nil }
}

// dryIR is the response of a dry recording: 1 in channel 0 and, for two
// channels, a level of 0.5 to 1.5 and a delay below 0.9 ms in channel 1.
func dryIR(channels int, seed int64) *IR {
	h := &IR{SampleRate: GridSampleRate, Channels: [][]float64{{1}}, PreDelay: []int{0}}
	if channels == 1 {
		return h
	}

	rng := rand.New(rand.NewSource(seed + 99)) //nolint:gosec // reproducible test signals
	lag := rng.Intn(40)
	second := make([]float64, lag+1)
	second[lag] = 0.5 + rng.Float64()

	h.Channels = [][]float64{append([]float64{1}, make([]float64, lag)...), second}
	h.PreDelay = []int{0, lag}

	return h
}

// mix renders the recording.
func (src voiceSource) mix() (*Case, error) {
	s, err := src.Dry()
	if err != nil {
		return nil, err
	}

	h := src.H
	if h == nil {
		h = dryIR(src.Channels, src.Seed)
	}

	return Mix(s, h, src.SNR, src.Seed)
}

// voiceCells renders and estimates the sources, and with split also measures
// the gain of Split with default options. No recording is kept.
func voiceCells(t *testing.T, sources []voiceSource, split bool) []voiceCell {
	t.Helper()

	cells := make([]voiceCell, len(sources))

	err := drrParallel(len(sources), func(i int) error {
		c, err := sources[i].mix()
		if err != nil {
			return fmt.Errorf("%s: %w", sources[i].Name, err)
		}

		est, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
		if err != nil {
			return fmt.Errorf("%s: %w", sources[i].Name, err)
		}

		cells[i] = voiceCell{sources[i], est, math.NaN()}
		if !split {
			return nil
		}

		cells[i].Gain, err = splitGain(c, est)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return cells
}

// splitGain returns what Split with the estimate changes the SI-SDR by, in dB.
func splitGain(c *Case, est *params.RoomEstimate) (float64, error) {
	res, err := deconvolve.SplitRoom(c.Y, c.SampleRate, est, deconvolve.Options{})
	if err != nil {
		return 0, err
	}

	before, err := siSDROf(c, c.Y[0])
	if err != nil {
		return 0, err
	}

	after, err := siSDROf(c, res.Direct)

	return after - before, err
}

// segment is a stretch of a dry recording.
type segment struct {
	Name string
	X    []float64
}

// speechFiles returns the recordings of the speakers of EARS in the external
// corpus, whole and scaled to DryPeak. It skips the test if they are absent.
func speechFiles(t *testing.T, speakers ...string) []segment {
	t.Helper()

	var out []segment

	for _, speaker := range speakers {
		files, err := filepath.Glob(filepath.Join(corpusRoot, "ears", speaker+"_*.wav"))
		if err != nil {
			t.Fatal(err)
		}

		if len(files) == 0 {
			t.Skip(ErrNoCorpus)
		}

		sort.Strings(files)

		for _, file := range files {
			x, err := LoadDry(file, GridSampleRate, 60)
			if err != nil {
				t.Fatal(err)
			}

			out = append(out, segment{strings.TrimSuffix(filepath.Base(file), "_regular.wav"), x})
		}
	}

	return out
}

// cut cuts the files into segments of 10 s that start every step seconds. The
// last one of a file may be shorter, down to least seconds.
func cut(files []segment, step, least float64) []segment {
	var out []segment

	length := int(gridDuration * GridSampleRate)

	for _, f := range files {
		for k := 0; ; k++ {
			from := int(float64(k) * step * GridSampleRate)
			if len(f.X)-from < int(least*GridSampleRate) {
				break
			}

			out = append(out, segment{
				fmt.Sprintf("%s_%gs", f.Name, float64(k)*step),
				f.X[from:min(len(f.X), from+length)],
			})
		}
	}

	return out
}

// voiceTally counts the recordings of a group: all, those with a ratio fitted
// (the ones with an estimate before the check), and those of them refused.
type voiceTally struct{ all, fitted, refused int }

func tally(cells []voiceCell, sel func(voiceCell) bool) voiceTally {
	return tallyOf(cells, sel, voiceCell.fitted)
}

// tallyOf is tally with another rule for the recordings that had an estimate.
func tallyOf(cells []voiceCell, sel, had func(voiceCell) bool) voiceTally {
	var n voiceTally

	for _, c := range cells {
		if !sel(c) {
			continue
		}

		n.all++

		if had(c) {
			n.fitted++

			if !c.kept() {
				n.refused++
			}
		}
	}

	return n
}

// plus returns the counts of two groups together.
func (n voiceTally) plus(m voiceTally) voiceTally {
	return voiceTally{n.all + m.all, n.fitted + m.fitted, n.refused + m.refused}
}

func (n voiceTally) String() string {
	return fmt.Sprintf("%d recordings, %d with a ratio, %d of them refused", n.all, n.fitted, n.refused)
}

// refusedNames returns the names of the recordings whose estimate is taken back.
func refusedNames(cells []voiceCell) string {
	var names []string

	for _, c := range cells {
		if c.fitted() && !c.kept() {
			names = append(names, c.Set+" "+c.Name)
		}
	}

	return strings.Join(names, ", ")
}

// logVoice logs a recording with what the check read of it.
func logVoice(t *testing.T, note string, c voiceCell) {
	t.Helper()
	t.Logf("%s: %s %s, %v, agreement %.3f, rest %.3f, residual %.1f dB, undershoot %.3f, energy ratio %.1f dB, gain %+.2f dB",
		note, c.Set, c.Name, c.Estimate.Status, c.Estimate.Agreement, c.Estimate.Rest,
		c.Estimate.ModeResidual, c.Estimate.Undershoot, c.Estimate.EnergyRatio.Value, c.Gain)
}

// TestVoiceSetsShareNoSeed checks that every recording of the test set has a
// noise of its own, which no recording of the development set has.
func TestVoiceSetsShareNoSeed(t *testing.T) {
	t.Parallel()

	seen := map[int64]string{}
	speech := []segment{{Name: "speech"}, {Name: "more speech"}}

	for _, src := range append(voiceDevelopment(speech), voiceDevelopmentReverberant(speech, make([]*IR, len(drrDevelopment())))...) {
		seen[src.Seed] = "development set: " + src.Name
	}

	for _, src := range append(voiceTestDry(), voiceTestReverberant(make([]*IR, len(drrSweep())))...) {
		if other, ok := seen[src.Seed]; ok {
			t.Errorf("%s and %s share the seed %d", src.Name, other, src.Seed)
		}

		seen[src.Seed] = src.Name
	}
}
