package bench

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
	"github.com/cwbudde/algo-deconvolve/params"
)

// This file holds what the tests of the blind DRR and gap of package params
// (docs/decisions.md item 2.3) share: the two sets of scenarios and the scoring of one
// recording. The development set served to choose the method and to calibrate
// the intervals (paramsdrrdev_test.go); the sweep measures the result
// (paramsdrr_test.go) and was run only after every parameter was fixed. The
// development set shares no seed, no T60 of a flat tail, no tilted profile, no
// room and no step of the DRR with the sweep, with Grid or with the guard set of
// item 2.1; single bands of the tilted profiles do share values. The sweep
// shares no seed, no flat T60 and no room with Grid and the guard set; its
// steps include those of Grid.

// drrCondition is one impulse response of a set.
type drrCondition struct {
	Name string
	// Class is "tails" or "rooms".
	Class string
	// Step is the whole-band DRR in dB the condition was made for: exact for
	// a tail, within 0.3 dB in channel 0 of a room.
	Step float64
	// Tails holds one tail per channel (independent noise, one DRR and T60);
	// it is nil for a room.
	Tails []TailConfig
	Room  *RoomConfig
}

// render returns the impulse response of the condition.
func (c drrCondition) render() (*IR, error) {
	if c.Room != nil {
		return RoomIR(*c.Room)
	}

	out := &IR{SampleRate: c.Tails[0].SampleRate}
	length := 0

	for _, cfg := range c.Tails {
		h, err := PolackIR(cfg)
		if err != nil {
			return nil, err
		}

		out.Channels = append(out.Channels, h.Channels[0])
		out.PreDelay = append(out.PreDelay, h.PreDelay[0])
		length = max(length, h.Len())
	}

	for i, x := range out.Channels {
		out.Channels[i] = append(x, make([]float64, length-len(x))...)
	}

	return out, out.validate()
}

// gap returns the true gap in seconds of channel 0 of the condition.
func (c drrCondition) gap(h *IR) float64 {
	if c.Room == nil {
		return c.Tails[0].Gap
	}

	return h.Echoes[0][1].Delay - h.Echoes[0][0].Delay
}

// delay returns the true delay in seconds of the direct sound of channel 1
// relative to channel 0, NaN for one channel.
func (c drrCondition) delay(h *IR) float64 {
	switch {
	case len(h.Channels) < 2:
		return math.NaN()
	case c.Room == nil:
		return float64(h.PreDelay[1]-h.PreDelay[0]) / float64(h.SampleRate)
	default:
		return h.Echoes[1][0].Delay - h.Echoes[0][0].Delay
	}
}

// drrTails returns the tails of a set, one per step and number of channels.
// lags are the delays of the second channel in samples.
func drrTails(steps []float64, t60 [2][][]float64, gaps [2][]float64, lags []int, seed int64) []drrCondition {
	const preDelay = 200

	var out []drrCondition

	for ch := range 2 {
		for i, step := range steps {
			c := drrCondition{Name: fmt.Sprintf("tail_%dch_drr%+g", ch+1, step), Class: "tails", Step: step}

			for k := range ch + 1 {
				c.Tails = append(c.Tails, TailConfig{
					SampleRate: GridSampleRate,
					T60:        t60[ch][i],
					DRR:        step,
					PreDelay:   preDelay + k*lags[i],
					Gap:        gaps[ch][i],
					Seed:       seed + int64(100*ch+10*i+k),
				})
			}

			out = append(out, c)
		}
	}

	return out
}

// drrRoom is a room with the microphones that give its steps.
type drrRoom struct {
	size       [3]float64
	absorption []float64
	scattering float64
	source     [3]float64
	places     []drrPlace
}

// drrPlace is a step of the DRR with the microphone that gives it, and the
// pair of another direction that gives it in its first channel. The distances
// were solved by rendering the room (seed 77) until the whole-band DRR was
// within 0.15 dB of the step (0.3 dB for one pair); no estimator took part.
type drrPlace struct {
	step float64
	mono [3]float64
	pair [2][3]float64
}

// drrRooms returns the rooms of a set.
func drrRooms(rooms []drrRoom, seed int64) []drrCondition {
	var out []drrCondition

	for _, r := range rooms {
		for _, p := range r.places {
			for ch, receivers := range [][][3]float64{{p.mono}, p.pair[:]} {
				out = append(out, drrCondition{
					Name:  fmt.Sprintf("room_%gm_%dch_drr%+g", r.size[0], ch+1, p.step),
					Class: "rooms",
					Step:  p.step,
					Room: &RoomConfig{
						SampleRate: GridSampleRate,
						Size:       r.size,
						Absorption: r.absorption,
						Scattering: r.scattering,
						Source:     r.source,
						Receivers:  receivers,
						Seed:       seed + int64(len(out)),
					},
				})
			}
		}
	}

	return out
}

// drrDevelopment returns the conditions of the development set.
func drrDevelopment() []drrCondition {
	short, middle, long := []float64{0.35}, []float64{0.8}, []float64{1.4}
	tilted := []float64{0.9, 0.85, 0.8, 0.75, 0.7, 0.6, 0.5, 0.4}

	out := drrTails(
		[]float64{-11, -8.4, -6.2, -3.6, -1.2, 1.4, 3.8, 6.3, 8.6, 11.4},
		[2][][]float64{
			{long, middle, tilted, short, {1.7}, {0.55}, {2.4}, {1}, {0.65}, {0.5}},
			{{1}, {0.65}, short, {2.4}, {0.5}, middle, {1.7}, tilted, {0.55}, long},
		},
		[2][]float64{
			{0.0095, 0.015, 0.0125, 0.008, 0.011, 0.0045, 0.007, 0.0035, 0.006, 0.0035},
			{0.0125, 0.015, 0.0035, 0.011, 0.008, 0.007, 0.0045, 0.006, 0.0095, 0.0035},
		},
		[]int{0, -23, 0, -9, 0, 5, 0, 19, 0, 33}, 20000)

	return append(out, drrRooms([]drrRoom{
		{
			[3]float64{7.3, 5.2, 3.1},
			[]float64{0.078, 0.091, 0.104, 0.13, 0.143, 0.156, 0.169, 0.182},
			0.3,
			[3]float64{2.1, 1.7, 1.45},
			[]drrPlace{
				{-11, [3]float64{4.628, 3.17, 1.744}, [2][3]float64{{4.04, 4.016, 1.754}, {4.04, 4.236, 1.754}}},
				{3.8, [3]float64{2.552, 1.963, 1.503}, [2][3]float64{{2.436, 2.101, 1.503}, {2.436, 2.321, 1.503}}},
			},
		},
		{
			[3]float64{4.1, 3.3, 2.6},
			[]float64{0.132, 0.154, 0.176, 0.22, 0.242, 0.264, 0.286, 0.308},
			0.2,
			[3]float64{1.1, 0.9, 1.2},
			[]drrPlace{
				{-3.6, [3]float64{2.013, 1.573, 1.314}, [2][3]float64{{1.725, 1.837, 1.313}, {1.625, 1.957, 1.313}}},
				{8.6, [3]float64{1.314, 1.058, 1.227}, [2][3]float64{{1.249, 1.123, 1.227}, {1.149, 1.243, 1.227}}},
			},
		},
		{
			[3]float64{12.5, 8.4, 4.6},
			[]float64{0.16},
			0.5,
			[3]float64{3.2, 3.5, 1.6},
			[]drrPlace{
				{-8.4, [3]float64{7.054, 5.092, 1.684}, [2][3]float64{{6.23, 6.26, 1.682}, {6.23, 6.71, 1.682}}},
				{1.4, [3]float64{4.301, 3.955, 1.624}, [2][3]float64{{4.072, 4.294, 1.624}, {4.072, 4.744, 1.624}}},
			},
		},
		{
			[3]float64{5.4, 4.9, 2.4},
			[]float64{0.192, 0.224, 0.256, 0.32, 0.352, 0.384, 0.416, 0.448},
			0.1,
			[3]float64{1.4, 3.6, 1.1},
			[]drrPlace{
				{-6.2, [3]float64{4.673, 0.764, 1.536}, [2][3]float64{{4.673, 0.764, 1.536}, {4.843, 0.764, 1.536}}},
				{11.4, [3]float64{1.649, 3.384, 1.133}, [2][3]float64{{1.708, 3.482, 1.133}, {1.878, 3.482, 1.133}}},
			},
		},
		{
			[3]float64{18, 11, 7},
			[]float64{0.14},
			0.4,
			[3]float64{5, 4, 1.7},
			[]drrPlace{
				{-1.2, [3]float64{6.829, 4.874, 1.7}, [2][3]float64{{6.406, 5.427, 1.7}, {6.506, 5.097, 1.7}}},
				{6.3, [3]float64{5.771, 4.369, 1.7}, [2][3]float64{{5.608, 4.617, 1.7}, {5.708, 4.287, 1.7}}},
			},
		},
	}, 21000)...)
}

// drrSweep returns the conditions of the sweep: the whole-band DRR in steps of
// 2.5 dB from −10 to +10 dB, as tails (T60 of 0.4 to 1.8 s and a tilted one,
// gaps of 2.6 to 14 ms) and in three rooms, each with one microphone and
// with two channels.
func drrSweep() []drrCondition {
	tilted := []float64{1.3, 1.25, 1.15, 1, 0.85, 0.7, 0.6, 0.45}

	out := drrTails(
		[]float64{-10, -7.5, -5, -2.5, 0, 2.5, 5, 7.5, 10},
		[2][][]float64{
			{{1.1}, {0.4}, {1.8}, {0.7}, tilted, {0.4}, {1.1}, {0.7}, {1.8}},
			{{0.7}, {1.8}, tilted, {1.1}, {0.4}, {1.8}, {0.7}, tilted, {0.4}},
		},
		[2][]float64{
			{0.005, 0.01, 0.0026, 0.014, 0.005, 0.0075, 0.0026, 0.01, 0.005},
			{0.0075, 0.005, 0.01, 0.0026, 0.005, 0.014, 0.005, 0.0026, 0.0075},
		},
		[]int{0, 11, 0, -17, 0, 26, 0, -6, 0}, 30000)

	return append(out, drrRooms([]drrRoom{
		{
			[3]float64{6.6, 5.7, 2.9},
			[]float64{0.09, 0.105, 0.12, 0.15, 0.165, 0.18, 0.195, 0.21},
			0.25,
			[3]float64{1.7, 2.2, 1.35},
			[]drrPlace{
				{-10, [3]float64{4.473, 3.494, 1.658}, [2][3]float64{{3.876, 4.369, 1.659}, {3.876, 4.669, 1.659}}},
				{-2.5, [3]float64{2.816, 2.721, 1.474}, [2][3]float64{{2.554, 3.051, 1.471}, {2.554, 3.351, 1.471}}},
				{5, [3]float64{2.159, 2.414, 1.401}, [2][3]float64{{2.06, 2.559, 1.401}, {2.06, 2.859, 1.401}}},
			},
		},
		{
			[3]float64{9.2, 6.3, 3.7},
			[]float64{0.13},
			0.35,
			[3]float64{2.6, 2.1, 1.5},
			[]drrPlace{
				{-7.5, [3]float64{4.498, 3.524, 1.619}, [2][3]float64{{3.811, 3.948, 1.611}, {4.011, 3.948, 1.611}}},
				{0, [3]float64{3.358, 2.669, 1.547}, [2][3]float64{{3.111, 2.879, 1.547}, {3.311, 2.879, 1.547}}},
				{7.5, [3]float64{2.922, 2.341, 1.52}, [2][3]float64{{2.824, 2.441, 1.52}, {3.024, 2.441, 1.52}}},
			},
		},
		{
			[3]float64{15, 9.5, 5.5},
			[]float64{0.19},
			0.45,
			[3]float64{4.4, 5.8, 1.6},
			[]drrPlace{
				{-5, [3]float64{7.374, 4.212, 1.668}, [2][3]float64{{8.009, 5.279, 1.673}, {8.009, 5.779, 1.673}}},
				{2.5, [3]float64{5.654, 5.13, 1.628}, [2][3]float64{{5.762, 5.603, 1.628}, {5.762, 6.103, 1.628}}},
				{10, [3]float64{4.929, 5.518, 1.612}, [2][3]float64{{4.974, 5.717, 1.612}, {4.974, 6.217, 1.612}}},
			},
		},
	}, 31000)...)
}

// drrGated is the kind of the gated noise bursts, which only the development
// set uses: a source unlike the dry kinds of the bench.
const drrGated = DryKind(-1)

// drrKindName names a kind, drrGated included.
func drrKindName(k DryKind) string {
	if k == drrGated {
		return "gated-noise"
	}

	return k.String()
}

// gatedNoise returns bursts of white Gaussian noise of 30 to 430 ms and of
// random level, with pauses of 150 to 650 ms, all of them divided by tempo.
func gatedNoise(seconds float64, fs int, seed int64, tempo float64) []float64 {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*float64(fs)))

	for at := fs / 10; at < len(x); {
		length := int((0.03 + 0.4*rng.Float64()) * float64(fs) / tempo)
		level := 0.1 + 0.4*rng.Float64()

		for i := at; i < min(len(x), at+length); i++ {
			x[i] = level * rng.NormFloat64()
		}

		at += length + int((0.15+0.5*rng.Float64())*float64(fs)/tempo)
	}

	return x
}

// drrCell is one recording, mono or a stereo pair, with its truth and the
// estimate of params.EstimateRoom.
type drrCell struct {
	Name     string
	Class    string
	Kind     DryKind
	SNR      float64
	Step     float64
	Channels int
	// Truth is ChannelReport.DRRBand.True, for a pair the mean in dB of its
	// two channels. NaN for the dry control.
	Truth float64
	// Gap is the true gap of channel 0 and Delay the true delay of channel
	// 1, in seconds.
	Gap, Delay float64
	Estimate   *params.RoomEstimate
}

// err returns |estimate − truth| in dB, +Inf without an estimate.
func (c drrCell) err() float64 {
	if e := math.Abs(c.Estimate.DRR.Value - c.Truth); !math.IsNaN(e) {
		return e
	}

	return math.Inf(1)
}

// drrSource names one recording to be made of a condition.
type drrSource struct {
	condition int
	kind      DryKind
	snr       float64
	// seed is that of the dry signal; the noise takes seed + 500000.
	seed int64
}

// mix returns the recording of the source in the response h.
func (src drrSource) mix(h *IR) (*Case, error) { return src.mixAt(h, 1) }

// mixAt is mix with tempo times as many events per second.
func (src drrSource) mixAt(h *IR, tempo float64) (*Case, error) {
	var (
		s   []float64
		err error
	)

	if src.kind == drrGated {
		s = gatedNoise(gridDuration, GridSampleRate, src.seed, tempo)
	} else {
		s, err = Dry(DryConfig{Kind: src.kind, SampleRate: GridSampleRate, Duration: gridDuration, Rate: tempo * src.kind.defaultRate(), Seed: src.seed})
	}

	if err != nil {
		return nil, err
	}

	return Mix(s, h, src.snr, src.seed+500000)
}

// renderConditions returns the response of every condition, rendered as many at
// a time as there are processors.
func renderConditions(t *testing.T, conditions []drrCondition) []*IR {
	t.Helper()

	responses := make([]*IR, len(conditions))

	err := drrParallel(len(conditions), func(i int) error {
		h, err := conditions[i].render()
		responses[i] = h

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return responses
}

var (
	sweepOnce      sync.Once
	sweepResponses []*IR
)

// sweepIRs returns the responses of drrSweep, rendered once per test binary. A
// test must only read them.
func sweepIRs(t *testing.T) []*IR {
	t.Helper()

	sweepOnce.Do(func() { sweepResponses = renderConditions(t, drrSweep()) })

	if sweepResponses == nil {
		t.Fatal("the sweep could not be rendered")
	}

	return sweepResponses
}

// drrCells mixes every source into the response of its condition and estimates,
// as many at a time as there are processors. No recording is kept.
func drrCells(t *testing.T, conditions []drrCondition, responses []*IR, sources []drrSource) []drrCell {
	t.Helper()

	cells := make([]drrCell, len(sources))

	err := drrParallel(len(sources), func(i int) error {
		src := sources[i]
		cond, h := conditions[src.condition], responses[src.condition]

		c, err := src.mix(h)
		if err != nil {
			return err
		}

		cells[i], err = drrCellOf(c)
		cells[i].Name = fmt.Sprintf("%s_snr%g_%s", cond.Name, src.snr, drrKindName(src.kind))
		cells[i].Class, cells[i].Kind, cells[i].SNR = cond.Class, src.kind, src.snr
		cells[i].Step, cells[i].Gap, cells[i].Delay = cond.Step, cond.gap(h), cond.delay(h)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return cells
}

// drrCellOf estimates one case and reads its truth.
func drrCellOf(c *Case) (drrCell, error) {
	est, err := params.EstimateRoom(c.Y, c.SampleRate, params.T60Options{})
	if err != nil {
		return drrCell{}, err
	}

	return drrCellWith(c, est)
}

// drrCellWith reads the truth of one case next to an estimate of it.
func drrCellWith(c *Case, est *params.RoomEstimate) (drrCell, error) {
	cell := drrCell{Channels: len(c.Y), Estimate: est}

	// DRRBand.True depends on S, H and PreDelay alone, so the scorer gets an
	// estimate and an observation of one sample: the scores of ŝ and of the
	// re-synthesis, which are not read, then cost nothing.
	truth := c.Truth()
	truth.Y = make([][]float64, len(c.Y))
	unit := &metrics.Estimate{S: []float64{1}, PreDelay: make([]int, len(c.Y))}

	for ch := range truth.Y {
		truth.Y[ch] = []float64{1}
		unit.H = append(unit.H, []float64{1})
	}

	report, err := metrics.Score(truth, unit, metrics.Options{})
	if err != nil {
		return cell, err
	}

	for _, ch := range report.Channels {
		cell.Truth += ch.DRRBand.True / float64(len(report.Channels))
	}

	return cell, nil
}

// drrParallel calls f(0) to f(n−1), as many at a time as there are
// processors, and joins their errors.
func drrParallel(n int, f func(i int) error) error {
	var wg sync.WaitGroup

	errs := make([]error, n)
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))

	for i := range n {
		slots <- struct{}{}

		wg.Go(func() {
			defer func() { <-slots }()

			errs[i] = f(i)
		})
	}

	wg.Wait()

	return errors.Join(errs...)
}

// drrStats summarises a group of cells.
type drrStats struct {
	N, Missing int
	// Median is the median error in dB with +Inf for a missing estimate,
	// Signed the median signed error of the estimates there are, and
	// Constant the least median error of any constant guess over the group.
	Median, Signed, Constant float64
	// Covered and GapCovered are the shares of all cells whose interval
	// holds the truth, a missing one counted as outside. Width is the median
	// width of the intervals there are, in dB.
	Covered, Width, GapCovered float64
	// GapError and GapWidth are medians in ms over the estimates there are,
	// and GapHeard the number that the recording narrows.
	GapError, GapWidth float64
	GapHeard           int
	// DelayCovered counts the pairs whose interval holds the delay, of
	// Delays with an estimate.
	DelayCovered, Delays int
}

func summariseDRR(cells []drrCell) drrStats {
	s := drrStats{N: len(cells)}

	var errs, signed, widths, truths, gapErrs, gapWidths []float64

	for _, c := range cells {
		e := c.Estimate
		errs = append(errs, c.err())
		truths = append(truths, c.Truth)

		if math.IsNaN(e.DRR.Value) {
			s.Missing++

			continue
		}

		signed = append(signed, e.DRR.Value-c.Truth)
		widths = append(widths, e.DRR.Width())
		gapErrs = append(gapErrs, 1000*math.Abs(e.Gap.Value-c.Gap))
		gapWidths = append(gapWidths, 1000*e.Gap.Width())

		if e.DRR.Contains(c.Truth) {
			s.Covered++
		}

		if e.Gap.Contains(c.Gap) {
			s.GapCovered++
		}

		if e.GapHeard {
			s.GapHeard++
		}

		if c.Channels == 2 {
			s.Delays++

			if e.ChannelDelay.Contains(c.Delay) {
				s.DelayCovered++
			}
		}
	}

	s.Covered /= float64(s.N)
	s.GapCovered /= float64(s.N)
	s.Median, s.Signed, s.Width = t60MedianOf(errs), t60MedianOf(signed), t60MedianOf(widths)
	s.GapError, s.GapWidth = t60MedianOf(gapErrs), t60MedianOf(gapWidths)
	s.Constant = bestConstant(truths)

	return s
}

// bestConstant returns the least median of |truth − g| over all constants g.
// The median error of a guess is least at the middle of the shortest
// interval that holds half of the values, so it is half the length of that
// interval. With an even number the median is the mean of the two middle
// errors; the search over the middles of all pairs of values covers both.
func bestConstant(truths []float64) float64 {
	best := math.Inf(1)
	errs := make([]float64, len(truths))

	for i, a := range truths {
		for _, b := range truths[i:] {
			for k, v := range truths {
				errs[k] = math.Abs(v - (a+b)/2)
			}

			best = math.Min(best, t60MedianOf(errs))
		}
	}

	return best
}

// drrGroup is a named selection of cells.
type drrGroup struct {
	name string
	sel  func(drrCell) bool
}

// logDRR logs one row per group and returns the statistics by row.
func logDRR(t *testing.T, title string, cells []drrCell, groups []drrGroup) []drrStats {
	t.Helper()

	out := make([]drrStats, len(groups))
	text := fmt.Sprintf("%s\n  %-22s %4s %4s %7s %7s %7s %7s %6s | %6s %6s %6s %5s | %s\n", title,
		"", "n", "miss", "median", "signed", "const", "covered", "width", "gapcov", "gaperr", "gapwid", "heard", "delay")

	for g, group := range groups {
		var in []drrCell

		for _, c := range cells {
			if group.sel(c) {
				in = append(in, c)
			}
		}

		s := summariseDRR(in)
		out[g] = s
		text += fmt.Sprintf("  %-22s %4d %4d %7.2f %+7.2f %7.2f %6.1f%% %6.2f | %5.1f%% %6.2f %6.2f %5d | %d/%d\n",
			group.name, s.N, s.Missing, s.Median, s.Signed, s.Constant, 100*s.Covered, s.Width,
			100*s.GapCovered, s.GapError, s.GapWidth, s.GapHeard, s.DelayCovered, s.Delays)
	}

	t.Log(text)

	return out
}

// sparseKinds are the dry kinds of the criterion.
func sparseKinds() []DryKind {
	return slices.DeleteFunc(DryKinds(), func(k DryKind) bool { return k == DrySustained })
}
