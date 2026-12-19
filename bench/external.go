package bench

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cwbudde/algo-dsp/dsp/resample"
	"github.com/cwbudde/wav"
)

// ErrNoCorpus reports that the external test audio is not on disk. It is not
// committed (AGENTS.md rule 4); `just corpus-fetch` downloads it into
// testdata/external. A test that needs it skips on this error.
var ErrNoCorpus = errors.New("bench: external test audio is not present")

const (
	// externalDrySet is the directory of the dry recordings inside the
	// corpus: the anechoic recordings of OpenAIR (testdata/README.md).
	externalDrySet = "openair"
	// silenceThreshold is the level, relative to the peak, below which the
	// start of a file counts as silence (−60 dB).
	silenceThreshold = 1e-3
	// cutFade is the fade-out in seconds of a file that is cut short.
	cutFade = 0.005
)

// ExternalDry returns the dry recordings of the external corpus, sorted by
// name. root is the directory testdata/external of the repository. It returns
// ErrNoCorpus when the recordings are not there.
func ExternalDry(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, externalDrySet))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoCorpus
	}

	if err != nil {
		return nil, fmt.Errorf("bench: list the external corpus: %w", err)
	}

	var files []string

	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".wav") {
			files = append(files, filepath.Join(root, externalDrySet, e.Name()))
		}
	}

	if len(files) == 0 {
		return nil, ErrNoCorpus
	}

	sort.Strings(files)

	return files, nil
}

// ExternalGrid returns scenarios on real dry recordings: every file of
// ExternalDry with a Polack tail of 0.3 s and of 1.2 s, at the centre of Grid
// (DRR 0 dB, SNR 40 dB, the first 10 s of each file or all of a shorter
// one). It returns ErrNoCorpus when the
// recordings are not there, so the committed bench never depends on them.
func ExternalGrid(root string) ([]Scenario, error) {
	files, err := ExternalDry(root)
	if err != nil {
		return nil, err
	}

	var grid []Scenario

	for _, file := range files {
		// The whole file name: two files that differ only in their extension
		// keep different scenario names.
		base := filepath.Base(file)

		for _, t60 := range []float64{0.3, 1.2} {
			grid = append(grid, Scenario{
				Name:    fmt.Sprintf("external_t60-%gs_drr%+gdB_snr%gdB_%s", t60, gridDRR, gridSNR, base),
				Dry:     DryConfig{SampleRate: GridSampleRate, Duration: gridDuration},
				DryFile: file,
				Tail: &TailConfig{
					SampleRate: GridSampleRate,
					T60:        []float64{t60},
					DRR:        gridDRR,
					PreDelay:   gridPreDelay,
					Seed:       int64(len(grid)) + 1,
				},
				SNR:  gridSNR,
				Seed: int64(len(grid)) + 1,
			})
		}
	}

	return grid, nil
}

// LoadDry reads the first channel of a WAV file as a dry signal: the silence
// at its start is dropped (everything before the first sample within 60 dB of
// the peak), at most duration seconds are kept, the result is resampled to
// sampleRate and scaled to the peak DryPeak. A file that is cut short is
// faded out over 5 ms; a file shorter than duration is returned whole.
//
// duration must round to at least one sample, both at the rate of the file
// and at sampleRate. Less than that is an error, as is a file of which
// nothing is left at sampleRate.
func LoadDry(path string, sampleRate int, duration float64) ([]float64, error) {
	switch {
	case sampleRate <= 0:
		return nil, errors.New("bench: sample rate must be positive")
	case !(duration > 0) || math.IsInf(duration, 0):
		return nil, errors.New("bench: duration must be positive and finite")
	case math.Round(duration*float64(sampleRate)) < 1:
		return nil, fmt.Errorf("bench: a duration of %g s is shorter than one sample at %d Hz", duration, sampleRate)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("bench: open dry file: %w", err)
	}
	defer func() { _ = f.Close() }()

	buf, err := wav.NewDecoder(f).FullPCMBuffer()
	if err != nil {
		return nil, fmt.Errorf("bench: decode %s: %w", path, err)
	}

	channels, rate := buf.Format.NumChannels, buf.Format.SampleRate
	if channels < 1 || rate <= 0 {
		return nil, fmt.Errorf("bench: %s has %d channels at %d Hz", path, channels, rate)
	}

	// The lengths to keep stay floats: a long duration in samples need not
	// fit an int.
	want := math.Round(duration * float64(rate))
	if want < 1 {
		return nil, fmt.Errorf("bench: a duration of %g s is shorter than one sample of %s at %d Hz", duration, path, rate)
	}

	x := make([]float64, len(buf.Data)/channels)
	peak := 0.0

	for i := range x {
		x[i] = float64(buf.Data[i*channels])
		peak = math.Max(peak, math.Abs(x[i]))
	}

	if peak == 0 {
		return nil, fmt.Errorf("bench: %s is silent", path)
	}

	start := 0
	for math.Abs(x[start]) < silenceThreshold*peak {
		start++
	}

	x = x[start:]

	cut := false
	if float64(len(x)) > want {
		x, cut = x[:int(want)], true
	}

	if rate != sampleRate {
		x, err = resample.ResampleAligned(x, float64(rate), float64(sampleRate))
		if err != nil {
			return nil, fmt.Errorf("bench: resample %s from %d to %d Hz: %w", path, rate, sampleRate, err)
		}

		// A few samples at a high rate are less than one at a low rate.
		if len(x) == 0 {
			return nil, fmt.Errorf("bench: nothing is left of %s after resampling from %d to %d Hz", path, rate, sampleRate)
		}
	}

	// At least one sample: the duration was checked against sampleRate above.
	if want = math.Round(duration * float64(sampleRate)); float64(len(x)) > want {
		x = x[:int(want)]
	}

	if cut {
		fade := min(int(cutFade*float64(sampleRate)), len(x))
		for i := range fade {
			x[len(x)-1-i] *= edge(i, fade)
		}
	}

	peak = math.Abs(x[peakIndex(x, 0, len(x))])
	if peak == 0 {
		return nil, fmt.Errorf("bench: %s is silent after the cut", path)
	}

	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = v * DryPeak / peak
	}

	return out, nil
}
