package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/cwbudde/wav"
	"github.com/go-audio/audio"
)

const (
	wavFormatFloat = 3
	wavFloatBits   = 32
)

// clip is one audio file in memory: Data[channel][frame].
type clip struct {
	Rate int
	Data [][]float64
}

func (c clip) frames() int {
	if len(c.Data) == 0 {
		return 0
	}

	return len(c.Data[0])
}

func (c clip) peak() float64 {
	p := 0.0

	for _, ch := range c.Data {
		for _, v := range ch {
			p = math.Max(p, math.Abs(v))
		}
	}

	return p
}

func readWAV(path string) (clip, error) {
	f, err := os.Open(path)
	if err != nil {
		return clip{}, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()

	buf, err := wav.NewDecoder(f).FullPCMBuffer()
	if err != nil {
		return clip{}, fmt.Errorf("decode %s: %w", path, err)
	}

	nch := buf.Format.NumChannels
	if nch < 1 {
		return clip{}, fmt.Errorf("%s: no channels", path)
	}

	n := len(buf.Data) / nch
	c := clip{Rate: buf.Format.SampleRate, Data: make([][]float64, nch)}

	for ch := range nch {
		c.Data[ch] = make([]float64, n)
		for i := range n {
			c.Data[ch][i] = float64(buf.Data[i*nch+ch])
		}
	}

	return c, nil
}

// writeWAV stores the clip as 32-bit float WAV. Float keeps the relative
// level of a dry/IR/wet triplet, which integer PCM with per-file
// normalisation would destroy. The encoder clamps to [-1, 1], so a clip that
// exceeds full scale is rejected instead of silently clipped.
func writeWAV(path string, c clip) error {
	if p := c.peak(); p > 1 {
		return fmt.Errorf("%s: peak %.3f exceeds full scale", path, p)
	}

	nch, n := len(c.Data), c.frames()
	data := make([]float32, nch*n)

	for ch := range nch {
		for i, v := range c.Data[ch] {
			data[i*nch+ch] = float32(v)
		}
	}

	return writeAtomic(path, func(f *os.File) error {
		enc := wav.NewEncoder(f, c.Rate, wavFloatBits, nch, wavFormatFloat)

		err := enc.Write(&audio.Float32Buffer{
			Format:         &audio.Format{NumChannels: nch, SampleRate: c.Rate},
			Data:           data,
			SourceBitDepth: wavFloatBits,
		})
		if err != nil {
			return fmt.Errorf("encode: %w", err)
		}

		return enc.Close()
	})
}

// writeAtomic writes through a temporary file so that an interrupted download
// never leaves a truncated file that a later run would take for complete.
func writeAtomic(path string, write func(*os.File) error) error {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	tmp := path + ".part"

	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("create: %w", err)
	}

	err = write(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}

	err = os.Rename(tmp, path)
	if err != nil {
		return fmt.Errorf("rename: %w", err)
	}

	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
