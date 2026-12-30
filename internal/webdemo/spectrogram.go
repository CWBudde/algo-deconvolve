package webdemo

import (
	"fmt"
	"math"

	"github.com/cwbudde/algo-dsp/dsp/stft"
)

const (
	// spectrogramColumns is the largest number of columns of a spectrogram.
	spectrogramColumns = 600
	// spectrogramRows is its number of rows, some 18 per octave at 48 kHz.
	spectrogramRows = 160
	// spectrogramRangeDB is the range of its levels.
	spectrogramRangeDB = 80.0
	// spectrogramLowHz is its lowest frequency: the lower edge of the octave band
	// of 63 Hz.
	spectrogramLowHz = 44.668359215096316
	// maxBinHz is the largest distance of the bins of the FFT behind it. A frame
	// is then 83 to 167 ms long.
	maxBinHz = 12.0
)

// Grid is the grid of a spectrogram.
type Grid struct {
	// Columns and Rows are its numbers of cells.
	Columns, Rows int
	// Step is the width of a column in seconds; column 0 starts at time 0. The
	// last column can end after the signal, or up to a quarter of a frame before it.
	Step float64
	// LowHz and HighHz are the lower edge of row 0 and the upper edge of the last
	// row, which is half the sample rate. The rows between them have equal widths
	// on a logarithmic axis.
	LowHz, HighHz float64
	// RangeDB is the range of the levels, from −RangeDB to 0.
	RangeDB float64
}

// spectrogram computes the cells of a Grid from the frames of an STFT, one frame at a
// time.
type spectrogram struct {
	grid Grid
	// t has half of the distance of the frames as its hop: frame i is its frame
	// 2i+1, so that the frames are centred between the edges of the columns.
	t *stft.STFT
	// frames is the number of frames and perColumn that of a column.
	frames, perColumn int
	// edges holds the edges of the rows in bins.
	edges []float64
}

// newSpectrogram returns the spectrogram for signals of n samples.
func newSpectrogram(n, sampleRate int) (*spectrogram, error) {
	fs := float64(sampleRate)

	nfft := 4
	for fs/float64(nfft) > maxBinHz {
		nfft *= 2
	}

	// Frames a quarter of their length apart at most. Every sample, the last one too,
	// is then at most that far from the centre of a frame, where its window is 0.5.
	column := max(1, ceilDiv(n, spectrogramColumns))
	perColumn := ceilDiv(column, nfft/4)
	half := ceilDiv(column, 2*perColumn)

	t, err := stft.New(nfft, half)
	if err != nil {
		return nil, fmt.Errorf("webdemo: spectrogram: %w", err)
	}

	// Those whose centre is a sample of the signal.
	frames := t.FrameCount(n) / 2
	low := min(spectrogramLowHz, fs/4)

	s := &spectrogram{
		grid: Grid{
			Columns: ceilDiv(frames, perColumn), Rows: spectrogramRows,
			Step:  float64(2*half*perColumn) / fs,
			LowHz: low, HighHz: fs / 2, RangeDB: spectrogramRangeDB,
		},
		t: t, frames: frames, perColumn: perColumn,
		edges: make([]float64, spectrogramRows+1),
	}

	for r := range s.edges {
		f := low * math.Pow(fs/2/low, float64(r)/spectrogramRows)
		s.edges[r] = min(f/fs*float64(nfft), float64(nfft/2))
	}

	return s, nil
}

// power returns the power of x per cell. In time it is the mean over the frames of
// the column. In frequency it is the largest value within the row of the spectrum,
// with straight lines between its bins: low rows are narrower than a bin, and high
// ones hold many, of which the sum would raise a noise above a tone.
func (s *spectrogram) power(x []float64) ([]float64, error) {
	out := make([]float64, s.grid.Columns*s.grid.Rows)
	bins := make([]complex128, s.t.Bins())
	p := make([]float64, len(bins))

	at := func(e float64) float64 {
		k := min(int(e), len(p)-2)
		w := e - float64(k)

		return (1-w)*p[k] + w*p[k+1]
	}

	for i := range s.frames {
		err := s.t.FrameInto(bins, x, 2*i+1)
		if err != nil {
			return nil, fmt.Errorf("webdemo: spectrogram: %w", err)
		}

		for k, v := range bins {
			p[k] = real(v)*real(v) + imag(v)*imag(v)
		}

		column := i / s.perColumn
		cells := out[column*s.grid.Rows:][:s.grid.Rows]
		// The last column can have fewer.
		share := 1 / float64(min(s.perColumn, s.frames-column*s.perColumn))

		for r := range cells {
			lo, hi := s.edges[r], s.edges[r+1]
			largest := max(at(lo), at(hi))

			for k := int(math.Ceil(lo)); float64(k) <= hi; k++ {
				largest = max(largest, p[k])
			}

			cells[r] += share * largest
		}
	}

	return out, nil
}

// spectrograms sets Grid and the Levels of the signals, which p.Recording holds in the
// same order.
func (p *Plots) spectrograms(signals [][]float64, sampleRate int) error {
	s, err := newSpectrogram(len(signals[0]), sampleRate)
	if err != nil {
		return err
	}

	p.Grid = s.grid
	loudest := 0.0

	for i, x := range signals {
		cells, err := s.power(x)
		if err != nil {
			return err
		}

		p.Recording[i].Levels = cells

		for _, v := range cells {
			loudest = max(loudest, v)
		}
	}

	for _, signal := range p.Recording {
		for k, v := range signal.Levels {
			// Silence has no level, also where it is the loudest.
			signal.Levels[k] = -spectrogramRangeDB
			if v > 0 {
				signal.Levels[k] = max(-spectrogramRangeDB, 10*math.Log10(v/loudest))
			}
		}
	}

	return nil
}
