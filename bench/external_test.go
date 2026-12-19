package bench

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cwbudde/wav"
	"github.com/go-audio/audio"
)

// corpusRoot is the directory that cmd/corpus fills, seen from this package.
const corpusRoot = "../testdata/external"

// writeTestWAV stores interleaved float samples as a 32-bit float WAV.
func writeTestWAV(t *testing.T, path string, rate, channels int, data []float32) {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	enc := wav.NewEncoder(f, rate, 32, channels, 3)

	err = enc.Write(&audio.Float32Buffer{
		Format:         &audio.Format{NumChannels: channels, SampleRate: rate},
		Data:           data,
		SourceBitDepth: 32,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDry(t *testing.T) {
	t.Parallel()

	// 0.2 s of silence, then 2 s of a 1 kHz tone at 96 kHz, in the first of
	// two channels; the second channel holds a constant that must be ignored.
	const rate = 96000

	data := make([]float32, 0, 2*rate*22/10)

	for i := range rate * 22 / 10 {
		v := 0.0
		if i >= rate/5 {
			v = 0.25 * math.Sin(2*math.Pi*1000*float64(i-rate/5)/rate)
		}

		data = append(data, float32(v), 0.9)
	}

	path := filepath.Join(t.TempDir(), "tone.wav")
	writeTestWAV(t, path, rate, 2, data)

	x, err := LoadDry(path, testRate, 0.5)
	if err != nil {
		t.Fatal(err)
	}

	if len(x) != testRate/2 {
		t.Fatalf("len = %d, want %d", len(x), testRate/2)
	}

	if peak := math.Abs(x[peakIndex(x, 0, len(x))]); math.Abs(peak-DryPeak) > 1e-9 {
		t.Errorf("peak = %g, want %g", peak, DryPeak)
	}

	// The leading silence is gone: the tone is there within the first
	// millisecond.
	if early := math.Abs(x[peakIndex(x, 0, testRate/1000)]); early < 0.1*DryPeak {
		t.Errorf("largest sample of the first millisecond is %g: the leading silence was kept", early)
	}

	crossings := 0

	for i := 1; i < len(x); i++ {
		if (x[i-1] < 0) != (x[i] < 0) {
			crossings++
		}
	}

	// 1 kHz for 0.5 s crosses zero 1000 times.
	if crossings < 990 || crossings > 1010 {
		t.Errorf("%d zero crossings in 0.5 s, want about 1000 for a 1 kHz tone", crossings)
	}

	// The file is cut inside the tone, so it is faded out over 5 ms: in the
	// last millisecond the fade is below 0.1.
	if late := math.Abs(x[peakIndex(x, len(x)-testRate/1000, len(x))]); late > 0.1*DryPeak {
		t.Errorf("largest sample of the last millisecond is %g: a cut file must be faded out", late)
	}
}

func TestLoadDryShortFileAndErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	short := filepath.Join(dir, "short.wav")
	silent := filepath.Join(dir, "silent.wav")

	tone := make([]float32, 4800)
	for i := range tone {
		tone[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/testRate))
	}

	writeTestWAV(t, short, testRate, 1, tone)
	writeTestWAV(t, silent, testRate, 1, make([]float32, 4800))

	// A file shorter than the request is returned whole.
	x, err := LoadDry(short, testRate, 5)
	if err != nil {
		t.Fatal(err)
	}

	if len(x) != 4799 {
		t.Errorf("len = %d, want the 4800 samples of the file less its leading zero", len(x))
	}

	for _, bad := range []struct {
		path     string
		rate     int
		duration float64
	}{
		{filepath.Join(dir, "missing.wav"), testRate, 1},
		{silent, testRate, 1},
		{short, 0, 1},
		{short, testRate, 0},
		{short, testRate, -1},
		{short, testRate, math.NaN()},
		{short, testRate, math.Inf(1)},
	} {
		if _, err := LoadDry(bad.path, bad.rate, bad.duration); err == nil {
			t.Errorf("LoadDry(%s, %d, %g): no error", filepath.Base(bad.path), bad.rate, bad.duration)
		}
	}
}

// TestLoadDryDurationBelowOneSample asks for less than one sample. That is an
// error and must not reach the code that takes the peak of what is left.
func TestLoadDryDurationBelowOneSample(t *testing.T) {
	t.Parallel()

	const rate = 96000

	tone := make([]float32, rate/10)
	for i := range tone {
		tone[i] = float32(0.5 * math.Cos(2*math.Pi*1000*float64(i)/rate))
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "tone.wav")
	slow := filepath.Join(dir, "slow.wav")

	writeTestWAV(t, path, rate, 1, tone)
	writeTestWAV(t, slow, 8000, 1, tone)

	for _, tc := range []struct {
		name     string
		path     string
		rate     int
		duration float64
	}{
		// 0.096 samples of the file: the cut would leave nothing.
		{"no resampling", path, rate, 1e-6},
		{"both rates", path, testRate, 1e-6},
		// Two samples of the file, but 0.16 samples at the requested rate.
		{"requested rate", path, 8000, 2e-5},
		// Two samples at the requested rate, but 0.16 samples of the file.
		{"file rate", slow, rate, 2e-5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			x, err := LoadDry(tc.path, tc.rate, tc.duration)
			if err == nil {
				t.Fatalf("LoadDry(%d Hz, %g s) returned %d samples and no error", tc.rate, tc.duration, len(x))
			}

			if !strings.Contains(err.Error(), "shorter than one sample") {
				t.Errorf("LoadDry(%d Hz, %g s): %v, want an error that names the duration as too short", tc.rate, tc.duration, err)
			}
		})
	}

	// Half a sample rounds up to one: the shortest duration that is accepted.
	// One sample that is cut from a longer file is faded to zero, which is
	// reported as silence.
	if _, err := LoadDry(path, rate, 0.5/rate); err == nil || !strings.Contains(err.Error(), "silent after the cut") {
		t.Errorf("LoadDry of one sample: %v, want the error of a file that is silent after the cut", err)
	}

	x, err := LoadDry(path, rate, 2.0/rate)
	if err != nil {
		t.Fatal(err)
	}

	if len(x) != 2 {
		t.Errorf("len = %d, want 2", len(x))
	}
}

// TestLoadDryShortestFilesAndLongestDuration covers the ends of the input: a
// file without samples, a file of one sample, and a duration beyond what an
// int can count in samples.
func TestLoadDryShortestFilesAndLongestDuration(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.wav")
	single := filepath.Join(dir, "single.wav")
	short := filepath.Join(dir, "short.wav")

	tone := make([]float32, 4800)
	for i := range tone {
		tone[i] = float32(0.5 * math.Cos(2*math.Pi*440*float64(i)/testRate))
	}

	writeTestWAV(t, empty, testRate, 1, nil)
	writeTestWAV(t, single, 96000, 1, []float32{0.5})
	writeTestWAV(t, short, testRate, 1, tone)

	if x, err := LoadDry(empty, testRate, 1); err == nil {
		t.Errorf("LoadDry of a file without samples returned %d samples and no error", len(x))
	}

	// One sample at 96 kHz is a file like any other.
	x, err := LoadDry(single, 96000, 1)
	if err != nil {
		t.Fatal(err)
	}

	if len(x) != 1 || math.Abs(x[0]) != DryPeak {
		t.Errorf("LoadDry of one sample: %v, want one sample of %g", x, DryPeak)
	}

	// At 8 kHz it is a twelfth of a sample: the resampler returns nothing.
	if x, err := LoadDry(single, 8000, 1); err == nil || !strings.Contains(err.Error(), "nothing is left") {
		t.Errorf("LoadDry of a twelfth of a sample: %d samples and %v, want the error that nothing is left", len(x), err)
	}

	// 1e300 s is finite, but its length in samples is not an int.
	x, err = LoadDry(short, testRate, 1e300)
	if err != nil {
		t.Fatal(err)
	}

	if len(x) != len(tone) {
		t.Errorf("len = %d, want the %d samples of the file", len(x), len(tone))
	}
}

func TestExternalWithoutCorpus(t *testing.T) {
	t.Parallel()

	if _, err := ExternalDry(t.TempDir()); !errors.Is(err, ErrNoCorpus) {
		t.Errorf("ExternalDry on an empty directory: %v, want ErrNoCorpus", err)
	}

	if _, err := ExternalGrid(t.TempDir()); !errors.Is(err, ErrNoCorpus) {
		t.Errorf("ExternalGrid on an empty directory: %v, want ErrNoCorpus", err)
	}
}

// TestExternalGrid uses the downloaded corpus and is skipped without it
// (AGENTS.md rule 4).
func TestExternalGrid(t *testing.T) {
	t.Parallel()

	grid, err := ExternalGrid(corpusRoot)
	if errors.Is(err, ErrNoCorpus) {
		t.Skip("no external corpus; run `just corpus-fetch`")
	}

	if err != nil {
		t.Fatal(err)
	}

	files, err := ExternalDry(corpusRoot)
	if err != nil {
		t.Fatal(err)
	}

	if len(files) == 0 || len(grid) != 2*len(files) {
		t.Fatalf("%d dry files and %d scenarios, want two scenarios per file", len(files), len(grid))
	}

	names := map[string]bool{}

	for _, sc := range grid {
		if names[sc.Name] || sc.DryFile == "" || sc.Tail == nil {
			t.Errorf("scenario %q: duplicate name, no dry file or no tail", sc.Name)
		}

		names[sc.Name] = true
	}

	// One real signal through the whole chain.
	sc := grid[0]
	sc.Dry.Duration = 2

	c, err := sc.Generate()
	if err != nil {
		t.Fatal(err)
	}

	if len(c.S) != 2*GridSampleRate {
		t.Errorf("len(S) = %d, want %d", len(c.S), 2*GridSampleRate)
	}

	reverberant := 0.0
	for i := range c.Y[0] {
		d := c.Y[0][i] - c.Noise[0][i]
		reverberant += d * d
	}

	if snr := 10 * math.Log10(reverberant/energy(c.Noise[0])); math.Abs(snr-sc.SNR) > 0.1 {
		t.Errorf("%s: SNR = %.3f dB, want %g ± 0.1", sc.Name, snr, sc.SNR)
	}
}
