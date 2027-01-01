package wpe

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-linalg"
)

// chords returns seconds of legato chords of one second, each of three notes drawn from five
// pitches in three octaves, with a level near 0.1.
func chords(seconds float64, seed int64) []float64 {
	const length, fade = testRate, testRate * 3 / 100

	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals
	x := make([]float64, int(seconds*testRate))

	for at := 0; at < len(x); at += length {
		for range 3 {
			pitch := 110 * math.Pow(2, float64([]int{0, 2, 4, 7, 9}[rng.Intn(5)])/12+float64(rng.Intn(3)))

			for i := range min(length+fade, len(x)-at) {
				level := 0.05 * math.Min(1, math.Min(float64(i), float64(length+fade-i))/fade)

				for k := 1.0; k <= 12; k++ {
					x[at+i] += level / k * math.Sin(2*math.Pi*k*pitch*float64(i)/testRate)
				}
			}
		}
	}

	return x
}

// reverberant is a source in one synthetic room per channel, with what channel 0 is made of.
type reverberant struct {
	source []float64
	// parts holds the reverberation of channel 0 that arrives within 64 ms, 128 ms, 256 ms and
	// 512 ms of the direct sound, each less the one before, and the rest. From the third on it
	// counts as late.
	parts [][]float64
	// channels have noise 40 dB below the level of the source.
	channels [][]float64
}

// inRoom returns s in rooms with the given T60 in seconds and a DRR of 0 dB.
func inRoom(t *testing.T, s []float64, channels int, t60 float64) reverberant {
	t.Helper()

	out := reverberant{source: s}
	clean := make([][]float64, channels)

	for c := range clean {
		h := tail(t60, 0, int64(200+c))
		clean[c] = slices.Clone(s)

		for i, v := range convolve(t, s, h) {
			clean[c][i] += v
		}

		if c > 0 {
			continue
		}

		from := 0

		for _, edge := range []float64{0.064, 0.128, 0.256, 0.512, t60 + 1} {
			to, part := min(int(edge*testRate), len(h)), make([]float64, len(h))
			if from < to {
				copy(part[from:to], h[from:to])
				out.parts = append(out.parts, convolve(t, s, part))
			}

			from = to
		}
	}

	out.channels = noisy(clean, 0.01*math.Sqrt(energy(s)/float64(len(s))))

	return out
}

// measure returns what y keeps of the source and of its late reverberation in dB, by least
// squares as bench.MeasureSustain does it.
func (r reverberant) measure(t *testing.T, y []float64) (source, late float64) {
	t.Helper()

	columns := append([][]float64{r.source}, r.parts...)

	fit, err := linalg.NewLeastSquares(len(y), len(columns))
	if err != nil {
		t.Fatal(err)
	}

	matrix, gains := make([]float64, 0, len(columns)*len(y)), make([]float64, len(columns))
	for i := range y {
		for _, c := range columns {
			matrix = append(matrix, c[i])
		}
	}

	err = fit.Factor(matrix)
	if err == nil {
		err = fit.Solve(gains, y)
	}

	if err != nil {
		t.Fatal(err)
	}

	left, whole := make([]float64, len(y)), make([]float64, len(y))

	for j, part := range r.parts[2:] {
		for i, v := range part {
			left[i] += gains[j+3] * v
			whole[i] += v
		}
	}

	return 20 * math.Log10(math.Abs(gains[0])), levelDB(energy(left), energy(whole))
}

// TestModelKeepsChords pins chords in a room of 1.2 s with one channel. Without a model shape
// 0.5 reduces the late reverberation by 4.5 dB less than 60 components do and still takes
// 1.0 dB more of the chords. The frame of 341 ms does nearly all of that: with shape 1 and no
// model it loses 7.7 dB at a reduction of 18.5 dB, the model 7.9 dB at 19.8 dB. Three spectra
// do not describe ten chords, and take 5.6 dB more of them than 60 do.
func TestModelKeepsChords(t *testing.T) {
	t.Parallel()

	r := inRoom(t, chords(10, 3), 1, 1.2)
	long := SubtractOptions{FrameSeconds: DefaultModelFrameSeconds}
	got := map[string][2]float64{}

	for _, tc := range []struct {
		name         string
		opts         SubtractOptions
		source, late float64
	}{
		{"default", SubtractOptions{}, -6.12, -9.62},
		{"shape 0.5", SubtractOptions{}.shaped(0.5), -8.86, -15.36},
		{"long frame, shape 0.5", long.shaped(0.5), -4.25, -8.44},
		{"long frame, shape 1", long.shaped(1), -7.74, -18.51},
		{"60 components", SubtractOptions{Components: 60}, -7.87, -19.83},
		{"3 components", SubtractOptions{Components: 3}, -13.44, -24.13},
	} {
		source, late := r.measure(t, subtract(t, r.channels, tc.opts)[0])
		got[tc.name] = [2]float64{source, late}
		t.Logf("%-22s source %+.2f dB, late reverberation %+.2f dB", tc.name, source, late)

		if math.Abs(source-tc.source) > 0.3 || math.Abs(late-tc.late) > 1 {
			t.Errorf("%s: measured %+.2f and %+.2f dB", tc.name, tc.source, tc.late)
		}
	}

	if model, plain := got["60 components"], got["shape 0.5"]; !(model[0] > plain[0]+0.5 && model[1] < plain[1]-3) {
		t.Errorf("the model keeps %+.2f dB at %+.2f dB, shape 0.5 without it %+.2f dB at %+.2f dB", model[0], model[1], plain[0], plain[1])
	}
}

// TestModelLongRecording pins that the number of components has to grow with the recording: 60
// were chosen on 12 s. One per second, here 40 in 40 s of chords that change every second, start
// from one frame per chord, and take 4.3 dB more of the chords than four per second while they
// reduce the late reverberation by 11 dB less. Without a model shape 0.6 does better on both
// counts.
func TestModelLongRecording(t *testing.T) {
	t.Parallel()

	type result struct{ source, late float64 }

	r := inRoom(t, chords(40, 2), 1, 1)
	run := func(o SubtractOptions, want result) result {
		source, late := r.measure(t, subtract(t, r.channels, o)[0])
		t.Logf("%d components: source %+.2f dB, late reverberation %+.2f dB", o.Components, source, late)

		if math.Abs(source-want.source) > 0.3 || math.Abs(late-want.late) > 1 {
			t.Errorf("%d components: measured %+.2f and %+.2f dB", o.Components, want.source, want.late)
		}

		return result{source, late}
	}

	plain := run(SubtractOptions{}.shaped(0.6), result{-9.65, -21.21})
	few := run(SubtractOptions{Components: 40}, result{-13.82, -18.14})
	many := run(SubtractOptions{Components: 160}, result{-9.54, -29.35})

	for name, other := range map[string]result{"160 components": many, "no model": plain} {
		if !(other.source > few.source+3 && other.late < few.late-2) {
			t.Errorf("40 components are not worse than %s", name)
		}
	}
}

// TestModelHeldTone: a tone that lasts until the recording ends is removed down to the noise
// with the model as without it, and one that is followed by a pause is kept by both.
func TestModelHeldTone(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ pause, frame, model float64 }{{0, -39.5, -37.4}, {1, 0, 0}} {
		x := make([]float64, 10*testRate)
		for i := testRate; i < len(x)-int(tc.pause*testRate); i++ {
			x[i] = 0.3 * math.Sin(2*math.Pi*1000*float64(i)/testRate)
		}

		y := noisy([][]float64{x}, 2e-3)
		held := func(o SubtractOptions) float64 {
			out := subtract(t, y, o)[0]

			return levelDB(energy(out[2*testRate:8*testRate]), energy(y[0][2*testRate:8*testRate]))
		}

		frame, model := held(SubtractOptions{FrameSeconds: DefaultModelFrameSeconds}), held(SubtractOptions{Components: 60})
		t.Logf("pause of %g s: %+.2f dB of the tone are left without a model, %+.2f dB with it", tc.pause, frame, model)

		if math.Abs(frame-tc.frame) > max(0.1, -0.1*tc.frame) || math.Abs(model-tc.model) > max(0.1, -0.1*tc.model) {
			t.Errorf("pause of %g s: measured %+.2f and %+.2f dB", tc.pause, tc.frame, tc.model)
		}
	}
}

// quickModel has frames of 32 ms, few coefficients and a small model.
var quickModel = SubtractOptions{FrameSeconds: 0.032, FilterSeconds: 0.08, Components: 4}

// TestModelWeights: the weights are those of weigh for the product W·H of the recording, whose
// floor follows the largest value of the model and not of the power.
func TestModelWeights(t *testing.T) {
	t.Parallel()

	x := testRecording(t, 2)

	for _, shape := range []float64{0, DefaultModelShape, 1} {
		s, err := quickModel.shaped(shape).resolve(testRate, 2)
		if err != nil {
			t.Fatal(err)
		}

		transform, err := stft.New(s.nfft, s.hop)
		if err != nil {
			t.Fatal(err)
		}

		read := s.frames(x, transform)

		weights, err := s.weights(read, nil)
		if err != nil {
			t.Fatal(err)
		}

		var power [][]float64

		err = read(func(frame []complex128) error {
			row := make([]float64, s.bins)
			for c := range 2 {
				for k := range row {
					v := frame[c*s.bins+k]
					row[k] += (real(v)*real(v) + imag(v)*imag(v)) / 2
				}
			}

			power = append(power, row)

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		first := slices.Clone(power[40])

		err = lowRank{quickModel.Components}.fit(power)
		if err != nil {
			t.Fatal(err)
		}

		if slices.Equal(first, power[40]) {
			t.Error("the model is the power")
		}

		for i, v := range power {
			got := make([]float64, s.bins)
			weights(got)

			for k := range got {
				peak := 0.0
				for _, row := range power {
					peak = max(peak, row[k])
				}

				want := math.Pow(max(v[k]/peak, weightFloor), shape/2-1)
				if math.Abs(got[k]-want) > 1e-9*want {
					t.Fatalf("shape %g, frame %d, bin %d: weight %g, want %g", shape, i, k, got[k], want)
				}
			}
		}
	}
}

// TestLowRank checks the model on a spectrogram that is a product of two spectra and their
// activations, on fewer frames than components and on silence.
func TestLowRank(t *testing.T) {
	t.Parallel()

	product := func(frames, bins int) [][]float64 {
		out := make([][]float64, frames)
		for i := range out {
			out[i] = make([]float64, bins)
			a, b := 1+math.Sin(float64(i)/5), 1+math.Cos(float64(i)/9)

			for k := range out[i] {
				out[i][k] = a*math.Exp(-float64(k)/7) + 10*b*math.Exp(-float64(bins-k)/3) + 1e-4
			}
		}

		return out
	}

	worst := func(components int) float64 {
		got, want := product(80, 33), product(80, 33)

		err := lowRank{components}.fit(got)
		if err != nil {
			t.Fatal(err)
		}

		largest := 0.0
		for i := range got {
			for k := range got[i] {
				largest = max(largest, math.Abs(10*math.Log10(got[i][k]/want[i][k])))
			}
		}

		return largest
	}

	one, four := worst(1), worst(4)
	t.Logf("the model is off by up to %.2f dB with one component, by %.2f dB with four", one, four)

	if four > 0.6*one {
		t.Errorf("four components are off by %.2f dB, one by %.2f", four, one)
	}

	for _, frames := range []int{1, 2, 5} {
		got := product(frames, 9)

		err := lowRank{7}.fit(got)
		if err != nil {
			t.Fatal(err)
		}

		for _, row := range append(got, product(1, 9)...) {
			for _, v := range row {
				if !(v > 0) || math.IsInf(v, 0) {
					t.Errorf("%d frames: a variance of %g", frames, v)
				}
			}
		}
	}

	// A bin that is silent in the frame that the dictionary starts from is modelled as well.
	late := [][]float64{{1, 2}, {1, 0}, {1, 2}}

	err := lowRank{1}.fit(late)
	if err != nil {
		t.Fatal(err)
	}

	if late[0][1] < 1e-3 {
		t.Errorf("a bin that is silent in the first frame has a variance of %g", late[0][1])
	}

	silence := [][]float64{make([]float64, 5), make([]float64, 5), make([]float64, 5)}

	err = lowRank{2}.fit(silence)
	if err != nil {
		t.Fatal(err)
	}

	for _, row := range silence {
		for _, v := range row {
			if !(v >= 0 && v < 1e-12) {
				t.Errorf("silence has a variance of %g", v)
			}
		}
	}
}

// TestModelEdgeCases covers silence, a silent channel and a copy, short recordings, the
// level, and equal output for equal input on any number of processors.
func TestModelEdgeCases(t *testing.T) {
	// It changes GOMAXPROCS, so it does not run next to others.
	for _, y := range subtract(t, [][]float64{make([]float64, 9000), make([]float64, 9000)}, quickModel) {
		if energy(y) != 0 {
			t.Error("silence does not stay silence")
		}
	}

	x := testRecording(t, 2)
	before := [][]float64{slices.Clone(x[0]), slices.Clone(x[1])}
	want := subtract(t, x, quickModel)

	if !slices.Equal(x[0], before[0]) || !slices.Equal(x[1], before[1]) {
		t.Error("the input was changed")
	}

	// The model is used, also by a second fit of the filters.
	plain, twice := quickModel, quickModel
	plain.Components, twice.Iterations = 0, 2

	if slices.Equal(subtract(t, x, plain.shaped(DefaultModelShape))[0], want[0]) || slices.Equal(subtract(t, x, twice)[0], want[0]) {
		t.Error("the model or the second fit changes nothing")
	}

	// A silent channel and a copy, next to the loading, which they halve. The noise is there
	// because the floor of the model is no share of the power.
	o, one := quickModel, noisy(x[:1], 1e-4)
	o.Loading = 0.01
	alone := subtract(t, one, o)
	o.Loading = 0.02

	for name, other := range map[string][]float64{"silent channel": make([]float64, len(x[0])), "copy": one[0]} {
		if d := distance(subtract(t, [][]float64{one[0], other}, o)[0], alone[0]); d > 1e-9 {
			t.Errorf("a %s changes the other one by %g", name, d)
		}
	}

	for _, processors := range []int{1, 3} {
		last := runtime.GOMAXPROCS(processors)

		var wg sync.WaitGroup

		for range 4 {
			wg.Go(func() {
				got, err := Subtract(x, testRate, quickModel)
				if err != nil || !slices.Equal(got[0], want[0]) || !slices.Equal(got[1], want[1]) {
					t.Errorf("%d processors: equal input gives another output (%v)", processors, err)
				}
			})
		}

		wg.Wait()
		runtime.GOMAXPROCS(last)
	}

	for _, exponent := range []int{-900, -20, 20, 900} {
		scaled := [][]float64{slices.Clone(x[0]), slices.Clone(x[1])}
		for _, y := range scaled {
			for i := range y {
				y[i] = math.Ldexp(y[i], exponent)
			}
		}

		for c, y := range subtract(t, scaled, quickModel) {
			for i, v := range y {
				if math.Ldexp(v, -exponent) != want[c][i] {
					t.Fatalf("scaled by 2^%d: sample %d of channel %d differs", exponent, i, c)
				}
			}
		}
	}
}

// TestModelShortRecordings: a recording too short for one coefficient comes back as it is, and
// one with fewer frames than components gets a smaller model.
func TestModelShortRecordings(t *testing.T) {
	t.Parallel()

	const hop = 128

	x := [][]float64{bursts(1, 8, [2]float64{0, 0.02}, [2]float64{0.05, 0.07}, [2]float64{0.12, 1})}
	o := quickModel
	o.Components = 200

	for _, n := range []int{1, 2, 100, 8*hop + 1, 9 * hop} {
		if y := subtract(t, [][]float64{x[0][:n]}, o)[0]; !slices.Equal(y, x[0][:n]) {
			t.Errorf("%d samples are changed", n)
		}
	}

	for _, n := range []int{12 * hop, 30 * hop, len(x[0])} {
		y := subtract(t, [][]float64{x[0][:n]}, o)[0]
		level := levelDB(energy(y), energy(x[0][:n]))

		frames := 0

		s, err := o.resolve(testRate, 1)
		if err != nil {
			t.Fatal(err)
		}

		transform, err := stft.New(s.nfft, s.hop)
		if err != nil {
			t.Fatal(err)
		}

		if frames = transform.FrameCount(n); frames >= o.Components {
			t.Fatalf("%d frames, want fewer than components", frames)
		}

		same := o
		same.Components = frames

		if slices.Equal(y, x[0][:n]) || math.Abs(level) > 4 || !slices.Equal(y, subtract(t, [][]float64{x[0][:n]}, same)[0]) {
			t.Errorf("%d samples, %d frames: a level of %+.2f dB, or not the model of %d components", n, frames, level, frames)
		}
	}
}

// TestModelDigitalSilence: pauses of digital silence give finite output.
func TestModelDigitalSilence(t *testing.T) {
	t.Parallel()

	x := bursts(3, 5, [2]float64{0.2, 0.5}, [2]float64{1, 1.3}, [2]float64{2, 2.1})
	for _, o := range []SubtractOptions{quickModel, quickModel.shaped(0), quickModel.shaped(1)} {
		for _, v := range subtract(t, [][]float64{x, make([]float64, len(x))}, o)[0] {
			if math.IsNaN(v) || math.Abs(v) > 1 {
				t.Fatalf("a sample of %g", v)
			}
		}
	}
}

// TestModelBounds: the memory of the model grows with the recording and is bounded, before
// anything of its size is allocated.
func TestModelBounds(t *testing.T) {
	t.Parallel()

	// At 48 kHz the frames have 8193 bins and start every 85 ms.
	values := func(seconds float64, components int) float64 {
		return modelValues(components, int(seconds*48000/4096)+4, 8193) / (1 << 27)
	}

	t.Logf("60 components need %.2f GiB for 3 minutes, %.2f GiB for 11", values(180, 60), values(660, 60))

	if short, long := values(660, 60), values(720, 60); short > 2 || long < 2 {
		t.Errorf("%.2f GiB for 11 minutes, %.2f GiB for 12, want the bound of 2 between them", short, long)
	}

	long := [][]float64{make([]float64, 13*60*48000)}

	_, err := Subtract(long, 48000, SubtractOptions{Components: 60})
	if !errors.Is(err, ErrOption) {
		t.Errorf("13 minutes with a model: %v", err)
	}

	// Without the model there is no bound on the length.
	_, err = Subtract(long, 48000, SubtractOptions{})
	if err != nil {
		t.Errorf("13 minutes without a model: %v", err)
	}
}

// TestModelOptions: the defaults with the model are those that are documented, an option
// that is set goes before them, and values out of range are errors.
func TestModelOptions(t *testing.T) {
	t.Parallel()

	x := testRecording(t, 1)
	o := SubtractOptions{Components: 5}
	want := subtract(t, x, o)[0]
	o.FrameSeconds, o.Iterations, o.FilterSeconds, o.Loading = DefaultModelFrameSeconds, 1, DefaultSubtractFilterSeconds, DefaultSubtractLoading

	if !slices.Equal(subtract(t, x, o.shaped(DefaultModelShape))[0], want) {
		t.Error("the defaults written out give another output")
	}

	for name, other := range map[string]SubtractOptions{
		"frame": {Components: 5, FrameSeconds: DefaultSubtractFrameSeconds}, "shape": SubtractOptions{Components: 5}.shaped(0.9), "components": {Components: 6},
	} {
		if slices.Equal(subtract(t, x, other)[0], want) {
			t.Errorf("%s has no effect", name)
		}
	}

	for _, n := range []int{-1, maxComponents + 1, math.MaxInt} {
		_, err := Subtract(x, testRate, SubtractOptions{Components: n})
		if !errors.Is(err, ErrOption) {
			t.Errorf("%d components: %v", n, err)
		}
	}

	_, err := Subtract([][]float64{{1, math.NaN()}}, testRate, o)
	if !errors.Is(err, ErrNonFinite) {
		t.Errorf("NaN: %v", err)
	}
}

// BenchmarkSubtractModel measures one and two channels of noise at 48 kHz with the model.
func BenchmarkSubtractModel(b *testing.B) {
	for name, seconds := range map[string]float64{"10s": 10, "3min": 180} {
		x := [][]float64{bursts(seconds*3, 1, [2]float64{0, seconds * 3}), bursts(seconds*3, 2, [2]float64{0, seconds * 3})}

		for channels := 1; channels <= 2; channels++ {
			b.Run(fmt.Sprintf("%s/%dch", name, channels), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					_, err := Subtract(x[:channels], 3*testRate, SubtractOptions{Components: 60})
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
