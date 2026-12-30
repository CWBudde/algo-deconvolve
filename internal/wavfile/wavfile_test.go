package wavfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/cwbudde/wav"
)

// read returns the header fields and the samples per channel of a WAV file of
// 32-bit float samples, from the bytes and without the package that wrote it.
func read(t *testing.T, b []byte) (rate int, channels [][]float32) {
	t.Helper()

	le := binary.LittleEndian
	if len(b) < headerSize {
		t.Fatalf("%d bytes", len(b))
	}

	for at, want := range map[int]string{0: "RIFF", 8: "WAVE", 12: "fmt ", 36: "data"} {
		if got := string(b[at : at+4]); got != want {
			t.Fatalf("%q at byte %d, want %q", got, at, want)
		}
	}

	rate = int(le.Uint32(b[24:]))
	n := int(le.Uint16(b[22:]))

	for name, v := range map[string][2]int{
		"size of the file":    {int(le.Uint32(b[4:])), len(b) - 8},
		"size of the format":  {int(le.Uint32(b[16:])), 16},
		"format":              {int(le.Uint16(b[20:])), 3},
		"bytes per second":    {int(le.Uint32(b[28:])), rate * n * 4},
		"bytes per frame":     {int(le.Uint16(b[32:])), n * 4},
		"bits per sample":     {int(le.Uint16(b[34:])), 32},
		"size of the samples": {int(le.Uint32(b[40:])), len(b) - headerSize},
	} {
		if v[0] != v[1] {
			t.Errorf("%s: %d, want %d", name, v[0], v[1])
		}
	}

	channels = make([][]float32, n)

	for i := 0; headerSize+4*i < len(b); i++ {
		channels[i%n] = append(channels[i%n], math.Float32frombits(le.Uint32(b[headerSize+4*i:])))
	}

	return rate, channels
}

// signal returns n samples that are no float32 values, most of them above 1.
func signal(n int, phase float64) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = 7.3 * math.Sin(phase+float64(i)*float64(i))
	}

	return x
}

// special holds values that clipping, scaling or a way through integers would
// change.
func special() []float64 {
	return []float64{
		0, math.Copysign(0, -1), 1, -1, 1.5, -7.25, 0.1, 1e-9, -1e30,
		math.MaxFloat32, -math.MaxFloat32, math.SmallestNonzeroFloat32,
	}
}

func same(got []float32, want []float64) bool {
	return slices.EqualFunc(got, want, func(a float32, b float64) bool {
		return math.Float32bits(a) == math.Float32bits(float32(b))
	})
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()

	backwards := special()
	slices.Reverse(backwards)

	for name, tc := range map[string]struct {
		rate     int
		channels [][]float64
	}{
		"no sample":        {48000, [][]float64{{}}},
		"one sample":       {48000, [][]float64{{1}}},
		"special, mono":    {44100, [][]float64{special()}},
		"special, stereo":  {24000, [][]float64{special(), backwards}},
		"one block":        {3000, [][]float64{signal(blockFrames, 0)}},
		"more than blocks": {768000, [][]float64{signal(2*blockFrames+1, 0), signal(2*blockFrames+1, 1)}},
	} {
		b, err := Encode(tc.rate, tc.channels)
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		rate, channels := read(t, b)
		if rate != tc.rate || len(channels) != len(tc.channels) {
			t.Fatalf("%s: %d channels at %d Hz", name, len(channels), rate)
		}

		for c, x := range channels {
			if !same(x, tc.channels[c]) {
				t.Errorf("%s: channel %d comes back changed", name, c)
			}
		}

		if cap(b) != len(b) {
			t.Errorf("%s: %d bytes in a buffer for %d", name, len(b), cap(b))
		}
	}
}

// TestReadByTheLibrary reads the file with the decoder that the repository uses.
func TestReadByTheLibrary(t *testing.T) {
	t.Parallel()

	x := [][]float64{signal(5000, 0), signal(5000, 1)}

	b, err := Encode(44100, x)
	if err != nil {
		t.Fatal(err)
	}

	buf, err := wav.NewDecoder(bytes.NewReader(b)).FullPCMBuffer()
	if err != nil {
		t.Fatal(err)
	}

	if buf.Format.SampleRate != 44100 || buf.Format.NumChannels != 2 || len(buf.Data) != 10000 {
		t.Fatalf("%+v, %d samples", buf.Format, len(buf.Data))
	}

	for i, v := range buf.Data {
		if v != float32(x[i%2][i/2]) {
			t.Fatalf("sample %d is %g, want %g", i, v, x[i%2][i/2])
		}
	}
}

// TestWriteToFile shows that a file on disk, which the command line tool will
// write, holds the same as one in memory.
func TestWriteToFile(t *testing.T) {
	t.Parallel()

	x := [][]float64{signal(5000, 0)}
	path := filepath.Join(t.TempDir(), "x.wav")

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	err = errors.Join(Write(f, 48000, x), f.Close())
	if err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	want, err := Encode(48000, x)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the file differs from the one in memory (%v)", err)
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()

	x := []float64{0, 0}

	for name, tc := range map[string]struct {
		rate     int
		channels [][]float64
		want     error
	}{
		"no channel":       {48000, nil, ErrChannels},
		"three channels":   {48000, [][]float64{x, x, x}, ErrChannels},
		"unequal lengths":  {48000, [][]float64{x, x[1:]}, ErrChannels},
		"no rate":          {0, [][]float64{x}, ErrSampleRate},
		"rate too high":    {math.MaxUint32/8 + 1, [][]float64{x, x}, ErrSampleRate},
		"NaN":              {48000, [][]float64{{0, math.NaN()}}, ErrSample},
		"infinite":         {48000, [][]float64{x, {0, math.Inf(-1)}}, ErrSample},
		"above a float32":  {48000, [][]float64{{1e39}}, ErrSample},
		"highest rate, ok": {math.MaxUint32 / 8, [][]float64{x, x}, nil},
	} {
		b, err := Encode(tc.rate, tc.channels)
		if !errors.Is(err, tc.want) || (err == nil) != (b != nil) {
			t.Errorf("%s: %d bytes, %v", name, len(b), err)
		}
	}
}

// full fails after n bytes.
type full struct {
	memory

	n int
}

var errFull = errors.New("no space left")

func (f *full) Write(p []byte) (int, error) {
	if f.at+len(p) > f.n {
		return 0, errFull
	}

	return f.memory.Write(p)
}

func TestErrorsOfTheWriter(t *testing.T) {
	t.Parallel()

	x := [][]float64{signal(3*blockFrames, 0)}

	for _, n := range []int{0, 40, headerSize, headerSize + 4*blockFrames} {
		err := Write(&full{n: n}, 48000, x)
		if !errors.Is(err, errFull) {
			t.Errorf("room for %d bytes: %v", n, err)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	x := [][]float64{signal(480000, 0)}
	b.SetBytes(4 * 480000)

	for b.Loop() {
		_, err := Encode(48000, x)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// Input that does not make a file must not cost the memory of one.
func TestEncodeChecksBeforeItAllocates(t *testing.T) {
	x := make([]float64, 1<<22)

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)

	_, err := Encode(48000, [][]float64{x, x, x})

	runtime.ReadMemStats(&after)

	if !errors.Is(err, ErrChannels) {
		t.Errorf("got %v, want ErrChannels", err)
	}

	if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
		t.Errorf("%d bytes allocated for a file that is not written", got)
	}
}
