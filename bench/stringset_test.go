package bench

import (
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"testing"
)

// This file holds the recordings of docs/decisions.md item 2.8: string and wind instruments
// recorded without a room, dry and in the responses of drrDevelopment and
// drrSweep. They come from the external corpus, so every test that uses them
// skips without it.
//
// The development set has the bass viol, the first 65 s of the consort part
// and the guitar strings 1, 3 and 5; the test set has the tenor viol, the rest of
// the consort part and the strings 2, 4 and 6. The winds are in both, as a
// control. The noise seeds of the development set lie in 2000000 to 2099999, those of
// the test set in 2100000 to 2199999, and the seeds of the guitar phrases in
// the same ranges.

const (
	// consortSplit is where the consort part is divided, in seconds.
	consortSplit = 65
	// guitarFade is the time in seconds in which a string is damped.
	guitarFade = 0.02
)

// guitarFrets are the frets of EGFxSet in the corpus.
var guitarFrets = []int{0, 3, 7, 12, 19}

// winds are the wind instruments of OpenAIR in the corpus.
var winds = []string{"bassoon-piece", "bassoon-scale", "cornet-piece", "cornet-scale", "trumpet-fanfare", "trumpet-piece"}

// instrumentFiles returns recordings of OpenAIR, whole and scaled to DryPeak. It
// skips the test if they are absent.
func instrumentFiles(t *testing.T, names ...string) []segment {
	t.Helper()

	return corpusFiles(t, externalDrySet, names...)
}

// corpusFiles returns WAV files of one directory of the corpus.
func corpusFiles(t *testing.T, dir string, names ...string) []segment {
	t.Helper()

	var out []segment

	for _, name := range names {
		found, err := filepath.Glob(filepath.Join(corpusRoot, dir, name+".wav"))
		if err != nil {
			t.Fatal(err)
		}

		if len(found) == 0 {
			t.Skip(ErrNoCorpus)
		}

		x, err := LoadDry(found[0], GridSampleRate, 200)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, segment{name, x})
	}

	return out
}

// guitarNotes returns the notes of the given strings, one slice per string.
func guitarNotes(t *testing.T, strings ...int) [][]segment {
	t.Helper()

	var out [][]segment

	for _, s := range strings {
		var names []string
		for _, fret := range guitarFrets {
			names = append(names, fmt.Sprintf("%d-%d", s, fret))
		}

		out = append(out, corpusFiles(t, filepath.Join("egfxset", "clean"), names...))
	}

	return out
}

// guitarPhrase returns 10 s of guitar made of single notes: one every 0.15 to
// 1.2 s, on a random string and fret, at a random level over 10 dB. A note ends
// when its string is played again, or, with stopped, after 40 to 95 % of the
// time to the next note, in both cases with a fade of 20 ms. Without stopped
// every note rings on over the ones after it.
func guitarPhrase(notes [][]segment, stopped bool, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(gridDuration*GridSampleRate))
	fade := int(guitarFade * GridSampleRate)

	type stroke struct {
		at, end, choir int
		note           []float64
		gain           float64
	}

	var strokes []stroke

	for at := int(0.3 * rng.Float64() * GridSampleRate); at < len(x); {
		gap := int((0.15 + 1.05*rng.Float64()) * GridSampleRate)
		choir := rng.Intn(len(notes))
		s := stroke{at, len(x), choir, notes[choir][rng.Intn(len(notes[choir]))].X, math.Pow(10, -rng.Float64()/2)}

		if held := 0.4 + 0.55*rng.Float64(); stopped {
			s.end = at + int(held*float64(gap))
		}

		strokes = append(strokes, s)
		at += gap
	}

	for i, s := range strokes {
		for _, next := range strokes[i+1:] {
			if next.choir == s.choir {
				s.end = min(s.end, next.at)

				break
			}
		}

		for k, v := range s.note[:min(len(s.note), len(x)-s.at, s.end-s.at+fade)] {
			x[s.at+k] += s.gain * v * edge(s.end-s.at+fade-1-k, fade)
		}
	}

	peak := math.Abs(x[peakIndex(x, 0, len(x))])
	for i := range x {
		x[i] *= DryPeak / peak
	}

	return x
}

// guitarPhrases returns n phrases, every other one with stopped notes.
func guitarPhrases(notes [][]segment, n int, seed int64) []segment {
	out := make([]segment, n)
	for i := range out {
		stopped := i%2 == 1
		out[i] = segment{fmt.Sprintf("guitar%d_%s", i, map[bool]string{false: "ringing", true: "stopped"}[stopped]), guitarPhrase(notes, stopped, seed+int64(i))}
	}

	return out
}

// dryStrings returns every segment without a room as in the item: at 40 and
// 60 dB SNR with one channel and at 30 dB with two.
func dryStrings(set string, segments []segment, seed int64) []voiceSource {
	var out []voiceSource

	for i, s := range segments {
		for k, snr := range []float64{40, 30, 60} {
			ch := 1 + k%2
			out = append(out, voiceSource{
				Set: set, Name: fmt.Sprintf("%s_%dch_snr%g", s.Name, ch, snr),
				Dry: given(s.X), Channels: ch, SNR: snr, Seed: seed + int64(3*i+k),
			})
		}
	}

	return out
}

// playedStrings returns n recordings per condition of the segments in turn, at 40, 30 and
// 60 dB SNR.
func playedStrings(set string, segments []segment, conditions []drrCondition, responses []*IR, n int, seed int64) []voiceSource {
	var out []voiceSource

	for i, c := range conditions {
		for k := range n {
			s, snr := segments[(n*i+k)%len(segments)], []float64{40, 30, 60}[(i+k)%3]
			out = append(out, voiceSource{
				Set: set, Name: fmt.Sprintf("%s_%s_snr%g", c.Name, s.Name, snr),
				Dry: given(s.X), H: responses[i], SNR: snr, Seed: seed + int64(n*i+k),
			})
		}
	}

	return out
}

// before returns the part of x up to at seconds, and after the rest.
func before(s segment, at float64) segment {
	return segment{s.Name, s.X[:int(at*GridSampleRate)]}
}

func after(s segment, at float64) segment {
	return segment{fmt.Sprintf("%s-from%gs", s.Name, at), s.X[int(at*GridSampleRate):]}
}

// stringDevelopmentSegments returns the segments of the development set: viols cut into
// 10 s every step seconds, 40 guitar phrases, and winds.
func stringDevelopmentSegments(t *testing.T, step float64) (viols, guitars, wind []segment) {
	t.Helper()

	files := instrumentFiles(t, "bass-viol-piece", "bass-viol-pizzicato", "viol-consort-treble")
	files[2] = before(files[2], consortSplit)

	return cut(files, step, gridDuration), guitarPhrases(guitarNotes(t, 1, 3, 5), 40, 2090000),
		cut(instrumentFiles(t, winds...), gridDuration, gridDuration)
}

// stringTestSegments returns the segments of the test set: viols cut into 10 s
// every 5 s, 20 guitar phrases, and winds.
func stringTestSegments(t *testing.T) (viols, guitars, wind []segment) {
	t.Helper()

	files := instrumentFiles(t, "tenor-viol-pizzicato", "viol-consort-treble")
	files[1] = after(files[1], consortSplit)

	return cut(files, gridDuration/2, gridDuration), guitarPhrases(guitarNotes(t, 2, 4, 6), 20, 2190000),
		cut(instrumentFiles(t, winds...), gridDuration, gridDuration)
}
