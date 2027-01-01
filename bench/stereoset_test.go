package bench

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

// This file holds a set of stereo rooms that scores methods for two channels (docs/decisions.md
// item 4.3, PLAN.md item 4.6), because Grid has only two such rooms. The list was fixed on
// 2027-01-01, before any method ran on it, by the properties of the rooms alone. It must
// not change, and no setting is chosen on it.
//
// It shares no size, no position, no absorption profile and no seed with Grid, with
// drrDevelopment or with drrSweep (TestStereoRooms); single bands of the tilted profiles do
// share values.

// stereoRooms returns 14 shoebox rooms and halls of 20 to 3800 m³ with two microphones each,
// 0.17 to 1 m apart. By Eyring's formula the T60 at 500 Hz to 1 kHz is 0.3 to 2 s. Step is the
// whole-band DRR of channel 0 rounded to 0.1 dB, from −8.1 to +4.1 dB. The distances were
// solved by rendering the rooms; no estimator took part.
func stereoRooms() []drrCondition {
	rooms := []struct {
		drr        float64
		size       [3]float64
		absorption []float64
		scattering float64
		source     [3]float64
		pair       [2][3]float64
		mixing     float64
	}{
		{
			-2.1,
			[3]float64{3.2, 2.7, 2.3},
			[]float64{0.124, 0.145, 0.176, 0.207, 0.218, 0.238, 0.259, 0.28},
			0.35,
			[3]float64{0.95, 0.85, 1.25},
			[2][3]float64{{1.5, 1.29, 1.305}, {1.5, 1.46, 1.305}},
			0,
		},
		{
			3.1,
			[3]float64{3.7, 2.9, 2.5},
			[]float64{0.269, 0.248, 0.228, 0.207, 0.196, 0.186, 0.196, 0.207},
			0.25,
			[3]float64{1.25, 1.05, 1.15},
			[2][3]float64{{1.715, 1.189, 1.173}, {1.715, 1.689, 1.173}},
			0,
		},
		{
			-6.9,
			[3]float64{4.6, 3.8, 2.7},
			[]float64{0.135, 0.144, 0.162, 0.179, 0.197, 0.215, 0.215, 0.233},
			0.15,
			[3]float64{1.35, 1.15, 1.4},
			[2][3]float64{{2.634, 2.306, 1.528}, {2.784, 2.506, 1.528}},
			0,
		},
		{
			0.7,
			[3]float64{5.1, 3.6, 2.55},
			[]float64{0.099, 0.115, 0.14, 0.164, 0.172, 0.189, 0.205, 0.222},
			0.4,
			[3]float64{1.6, 1.3, 1.1},
			[2][3]float64{{2.143, 1.49, 1.209}, {2.143, 2.29, 1.209}},
			0,
		},
		{
			-4.5,
			[3]float64{5.8, 4.7, 2.95},
			[]float64{0.168},
			0.3,
			[3]float64{1.45, 3.15, 1.55},
			[2][3]float64{{2.704, 2.398, 1.613}, {2.884, 2.398, 1.613}},
			0,
		},
		{
			4.1,
			[3]float64{6.3, 5.4, 3.2},
			[]float64{0.114, 0.121, 0.136, 0.151, 0.166, 0.182, 0.182, 0.197},
			0.2,
			[3]float64{2.35, 2.05, 1.25},
			[2][3]float64{{2.678, 2.519, 1.297}, {3.028, 2.519, 1.297}},
			0,
		},
		{
			-8.1,
			[3]float64{7.9, 6.1, 3.4},
			[]float64{0.091, 0.106, 0.129, 0.152, 0.16, 0.175, 0.19, 0.205},
			0.45,
			[3]float64{1.9, 1.75, 1.65},
			[2][3]float64{{4.275, 3.056, 1.531}, {4.275, 4.056, 1.531}},
			0,
		},
		{
			-1,
			[3]float64{8.7, 5.9, 3.6},
			[]float64{0.183, 0.169, 0.155, 0.141, 0.133, 0.126, 0.133, 0.141},
			0.3,
			[3]float64{2.75, 2.4, 1.4},
			[2][3]float64{{3.858, 2.677, 1.511}, {4.338, 3.037, 1.511}},
			0,
		},
		{
			1.9,
			[3]float64{10.8, 7.6, 4.2},
			[]float64{0.144},
			0.5,
			[3]float64{3.3, 4.3, 1.7},
			[2][3]float64{{4.034, 3.97, 1.7}, {4.034, 4.18, 1.7}},
			0,
		},
		{
			-5.5,
			[3]float64{13.1, 9.2, 5.1},
			[]float64{0.105, 0.112, 0.126, 0.14, 0.154, 0.167, 0.167, 0.181},
			0.35,
			[3]float64{3.85, 3.1, 1.5},
			[2][3]float64{{6.346, 4.722, 1.625}, {6.346, 5.422, 1.625}},
			0,
		},
		{
			-3.1,
			[3]float64{14.2, 10.4, 6.3},
			[]float64{0.087, 0.101, 0.123, 0.144, 0.152, 0.166, 0.18, 0.195},
			0.4,
			[3]float64{4.15, 6.2, 1.55},
			[2][3]float64{{6.399, 5.3, 1.662}, {6.579, 5.54, 1.662}},
			0,
		},
		{
			0.6,
			[3]float64{17.3, 12.1, 7.4},
			[]float64{0.151},
			0.55,
			[3]float64{5.3, 4.9, 1.75},
			[2][3]float64{{6.765, 5.999, 1.787}, {7.665, 5.999, 1.787}},
			0.1,
		},
		{
			-6.2,
			[3]float64{21.5, 13.6, 8.2},
			[]float64{0.206, 0.19, 0.174, 0.159, 0.151, 0.143, 0.151, 0.159},
			0.5,
			[3]float64{5.7, 5.2, 1.6},
			[2][3]float64{{12.599, 7.615, 1.738}, {12.599, 8.065, 1.738}},
			0.1,
		},
		{
			-0.2,
			[3]float64{24, 15.5, 10.3},
			[]float64{0.124, 0.132, 0.148, 0.165, 0.181, 0.198, 0.198, 0.214},
			0.45,
			[3]float64{7.1, 8.4, 1.8},
			[2][3]float64{{9.849, 7.575, 1.827}, {9.849, 7.775, 1.827}},
			0.1,
		},
	}

	out := make([]drrCondition, len(rooms))
	for i, r := range rooms {
		out[i] = drrCondition{
			Name: fmt.Sprintf("stereo_%gm_drr%+g", r.size[0], r.drr), Class: "rooms", Step: r.drr,
			Room: &RoomConfig{
				SampleRate: GridSampleRate, Size: r.size, Absorption: r.absorption, Scattering: r.scattering,
				Source: r.source, Receivers: r.pair[:], MixingTime: r.mixing, Seed: int64(430000 + i),
			},
		}
	}

	return out
}

// stereoRoomSources returns the recordings of a kind of source in stereoRooms: one per room
// at 40 dB SNR, and with a source of its own one at 30 dB in every third room, 19 in all.
func stereoRoomSources(kind DryKind) []drrSource {
	var out []drrSource

	rooms := len(stereoRooms())
	seed := int64(3100000 + 100*int(kind))

	for i := range rooms {
		out = append(out, drrSource{i, kind, 40, seed + int64(i)})
	}

	for i := 0; i < rooms; i += 3 {
		out = append(out, drrSource{i, kind, 30, seed + int64(rooms+i)})
	}

	return out
}

// stereoRoomSet renders stereoRooms and returns the recordings of the given kinds of source
// in them, kind by kind.
func stereoRoomSet(t *testing.T, kinds ...DryKind) developmentSet {
	t.Helper()

	set := developmentSet{conditions: stereoRooms()}
	for _, kind := range kinds {
		set.sources = append(set.sources, stereoRoomSources(kind)...)
	}

	return set.render(t)
}

var (
	stereoOnce sync.Once
	stereoSet  developmentSet
)

// stereoChords returns the set of the sustained chords, rendered once per test binary. A
// test must only read it.
func stereoChords(t *testing.T) developmentSet {
	t.Helper()

	stereoOnce.Do(func() { stereoSet = stereoRoomSet(t, DrySustained) })

	if stereoSet.responses == nil {
		t.Fatal("the stereo rooms could not be rendered")
	}

	return stereoSet
}

// TestStereoRooms checks that the rooms share nothing with the other sets, and that they
// have the T60 and the DRR that stereoRooms states.
func TestStereoRooms(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders 14 rooms")
	}

	var others []*RoomConfig

	for _, sc := range Grid() {
		if sc.Room != nil {
			others = append(others, sc.Room)
		}
	}

	for _, c := range slices.Concat(drrDevelopment(), drrSweep()) {
		if c.Room != nil {
			others = append(others, c.Room)
		}
	}

	set := stereoChords(t)

	for i, c := range set.conditions {
		for _, o := range others {
			places := append([][3]float64{o.Source}, o.Receivers...)
			if o.Size == c.Room.Size || o.Seed == c.Room.Seed || slices.Equal(o.Absorption, c.Room.Absorption) ||
				slices.ContainsFunc(append([][3]float64{c.Room.Source}, c.Room.Receivers...), func(p [3]float64) bool { return slices.Contains(places, p) }) {
				t.Errorf("%s shares something with a room of %v", c.Name, o.Size)
			}
		}

		eyring, err := c.Room.EyringT60()
		if err != nil {
			t.Fatal(err)
		}

		h := set.responses[i]

		m, err := metrics.Measure(h.Channels[0], h.PreDelay[0], h.SampleRate, metrics.Options{})
		if err != nil {
			t.Fatal(err)
		}

		// TailBands has 500 Hz and 1 kHz at 3 and 4.
		decay, a, b := (eyring[3]+eyring[4])/2, c.Room.Receivers[0], c.Room.Receivers[1]
		spacing := math.Hypot(math.Hypot(a[0]-b[0], a[1]-b[1]), a[2]-b[2])
		t.Logf("%-22s T60 %.2f s, DRR %+.2f dB, microphones %.2f m apart", c.Name, decay, m.DRR, spacing)

		if math.Abs(m.DRR-c.Step) > 0.1 || decay < 0.29 || decay > 2.05 || spacing < 0.16 || spacing > 1.01 {
			t.Errorf("%s: T60 %.2f s, DRR %+.2f dB, microphones %.2f m apart", c.Name, decay, m.DRR, spacing)
		}
	}

	if n := len(set.sources); n != 19 {
		t.Errorf("%d recordings, want 19", n)
	}
}
