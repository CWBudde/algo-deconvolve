// Package wavfile writes the results of a split as WAV files of 32-bit float
// samples, for the browser demo in web/ and for the command line tool (PLAN 8.1).
//
// Float, because neither a direct sound nor an impulse response is bound to stay
// within ±1, and because the level between them is part of the result
// (deconvolve.Result): nothing is clipped, scaled or dithered. A sample changes
// only by rounding to the nearest float32.
//
// The encoder is that of github.com/cwbudde/wav.
package wavfile

import (
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/cwbudde/wav"
	"github.com/go-audio/audio"
)

// Errors returned for input that does not make a WAV file.
var (
	// ErrChannels is returned for channels that are not one or two of equal
	// length.
	ErrChannels = errors.New("wavfile: want one or two channels of equal length")
	// ErrSampleRate is returned for a sample rate that is not positive or that
	// the header cannot hold.
	ErrSampleRate = errors.New("wavfile: sample rate out of range")
	// ErrSample is returned for a sample that is NaN, or that is infinite as a
	// float32.
	ErrSample = errors.New("wavfile: a sample is no finite float32")
	// ErrTooLong is returned for more samples than a WAV file can hold, whose
	// sizes are 32-bit numbers.
	ErrTooLong = errors.New("wavfile: too long for a WAV file")
)

const (
	// formatFloat is WAVE_FORMAT_IEEE_FLOAT.
	formatFloat    = 3
	bytesPerSample = 4
	// headerSize is the size in bytes of what the encoder writes before the
	// samples.
	headerSize = 44
	// blockFrames is the number of frames that are handed to the encoder at a
	// time, which holds each block in memory once more.
	blockFrames = 4096
)

// Write writes one or two channels of equal length, which may be 0, to w as a
// WAV file of 32-bit float samples. It returns ErrChannels, ErrSampleRate,
// ErrTooLong or ErrSample for input that does not fit, the last of them after a
// part of the file is written, and the errors of w. It does not close w.
func Write(w io.WriteSeeker, sampleRate int, channels [][]float64) error {
	err := check(sampleRate, channels)
	if err != nil {
		return err
	}

	enc := wav.NewEncoder(w, sampleRate, 8*bytesPerSample, len(channels), formatFloat)
	format := &audio.Format{NumChannels: len(channels), SampleRate: sampleRate}
	block := make([]float32, 0, blockFrames*len(channels))

	// At least one block, so that a file without samples has its data chunk too.
	for from := 0; from == 0 || from < len(channels[0]); from += blockFrames {
		block = block[:0]

		for i := from; i < min(from+blockFrames, len(channels[0])); i++ {
			for c, x := range channels {
				v := float32(x[i])
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					return fmt.Errorf("%w: %g, sample %d of channel %d", ErrSample, x[i], i, c)
				}

				block = append(block, v)
			}
		}

		err = enc.Write(&audio.Float32Buffer{Format: format, Data: block, SourceBitDepth: 8 * bytesPerSample})
		if err != nil {
			return fmt.Errorf("wavfile: %w", err)
		}
	}

	err = enc.Close()
	if err != nil {
		return fmt.Errorf("wavfile: %w", err)
	}

	return nil
}

// Encode returns the file that Write writes.
func Encode(sampleRate int, channels [][]float64) ([]byte, error) {
	// Before the memory is allocated, whose size check bounds.
	err := check(sampleRate, channels)
	if err != nil {
		return nil, err
	}

	size := headerSize
	for _, x := range channels {
		size += bytesPerSample * len(x)
	}

	m := &memory{data: make([]byte, 0, size)}

	err = Write(m, sampleRate, channels)
	if err != nil {
		return nil, err
	}

	return m.data, nil
}

func check(sampleRate int, channels [][]float64) error {
	if len(channels) != 1 && len(channels) != 2 {
		return fmt.Errorf("%w: %d channels", ErrChannels, len(channels))
	}

	if a, b := len(channels[0]), len(channels[len(channels)-1]); a != b {
		return fmt.Errorf("%w: %d and %d samples", ErrChannels, a, b)
	}

	frame := int64(bytesPerSample * len(channels))

	// The header holds the bytes per second as well.
	if sampleRate <= 0 || int64(sampleRate) > math.MaxUint32/frame {
		return fmt.Errorf("%w: %d Hz", ErrSampleRate, sampleRate)
	}

	// The size of the file is written without its first 8 bytes.
	if n := int64(len(channels[0])); n > (math.MaxUint32-headerSize)/frame {
		return fmt.Errorf("%w: %d samples in %d channels", ErrTooLong, n, len(channels))
	}

	return nil
}

// memory is a file in memory, as the encoder needs one: it goes back to the
// header when it knows the sizes.
type memory struct {
	data []byte
	at   int
}

func (m *memory) Write(p []byte) (int, error) {
	n := copy(m.data[m.at:], p)
	m.data = append(m.data, p[n:]...)
	m.at += len(p)

	return len(p), nil
}

// Seek goes to a place within the data.
func (m *memory) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += int64(m.at)
	case io.SeekEnd:
		offset += int64(len(m.data))
	}

	if offset < 0 || offset > int64(len(m.data)) {
		return 0, fmt.Errorf("wavfile: seek to %d of %d bytes", offset, len(m.data))
	}

	m.at = int(offset)

	return offset, nil
}
