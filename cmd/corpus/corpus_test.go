package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func randomBytes(n int, seed uint64) []byte {
	rng := rand.New(rand.NewPCG(seed, seed))
	b := make([]byte, n)

	for i := range b {
		b[i] = byte(rng.Uint32())
	}

	return b
}

// buildZip writes the members in order. archive/zip streams them, so every
// member carries a data descriptor, as in the archive the stream reader is for.
func buildZip(t *testing.T, method uint16, names []string, contents [][]byte) []byte {
	t.Helper()

	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	for i, name := range names {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}

		_, err = w.Write(contents[i])
		if err != nil {
			t.Fatal(err)
		}
	}

	err := zw.Close()
	if err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func TestWalkZipStream(t *testing.T) {
	names := []string{"a.txt", "dir/b.bin", "c.txt"}
	contents := [][]byte{[]byte("first member"), randomBytes(200_000, 1), bytes.Repeat([]byte("xyz"), 5000)}
	archive := buildZip(t, zip.Deflate, names, contents)

	t.Run("complete", func(t *testing.T) {
		got := map[string]*bytes.Buffer{}

		err := walkZipStream(bytes.NewReader(archive), func(name string) (io.Writer, bool) {
			got[name] = &bytes.Buffer{}
			return got[name], false
		})
		if err != nil {
			t.Fatal(err)
		}

		for i, name := range names {
			if got[name] == nil || !bytes.Equal(got[name].Bytes(), contents[i]) {
				t.Errorf("member %s differs", name)
			}
		}
	})

	t.Run("skipped members keep the stream in sync", func(t *testing.T) {
		var last bytes.Buffer

		err := walkZipStream(bytes.NewReader(archive), func(name string) (io.Writer, bool) {
			if name == "c.txt" {
				return &last, false
			}

			return nil, false
		})
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(last.Bytes(), contents[2]) {
			t.Error("last member differs after skipping the others")
		}
	})

	t.Run("truncated", func(t *testing.T) {
		cut := archive[:len(archive)/2] // ends inside the second member

		var first bytes.Buffer

		err := walkZipStream(bytes.NewReader(cut), func(name string) (io.Writer, bool) {
			if name == "a.txt" {
				return &first, false
			}

			return nil, true // stop before the damaged member is read
		})
		if err != nil {
			t.Fatalf("stopping early must not report the damaged tail: %v", err)
		}

		if !bytes.Equal(first.Bytes(), contents[0]) {
			t.Error("first member differs")
		}

		err = walkZipStream(bytes.NewReader(cut), func(string) (io.Writer, bool) { return nil, false })
		if err == nil {
			t.Error("reading into the damaged member must fail")
		}
	})
}

// npyBytes encodes a float64 array in NPY format 1.0.
func npyBytes(shape string, values []float64) []byte {
	hdr := fmt.Sprintf("{'descr': '<f8', 'fortran_order': False, 'shape': (%s), }", shape)
	for (len(npyMagic)+4+len(hdr)+1)%64 != 0 {
		hdr += " "
	}

	hdr += "\n"

	var buf bytes.Buffer

	buf.WriteString(npyMagic)
	buf.Write([]byte{1, 0})
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(hdr)))
	buf.WriteString(hdr)
	_ = binary.Write(&buf, binary.LittleEndian, values)

	return buf.Bytes()
}

func TestExtractArray(t *testing.T) {
	// Shape (rows, songs, channels, length) = (3, 2, 2, 4); the value encodes
	// its own index so that a wrong offset shows up.
	const rows, songs, chans, length = 3, 2, 2, 4

	values := make([]float64, rows*songs*chans*length)
	for i := range values {
		values[i] = float64(i) / 100
	}

	dir := t.TempDir()
	item := arrayItem{Axes: "rscl", Rows: []int{0, 2}, SampleRate: 48000, Out: "r{row}_s{song}.wav"}

	err := extractArray(bytes.NewReader(npyBytes("3, 2, 2, 4", values)), item, dir)
	if err != nil {
		t.Fatal(err)
	}

	if exists(filepath.Join(dir, "r1_s0.wav")) {
		t.Error("row 1 was not selected but was written")
	}

	for _, row := range item.Rows {
		for song := range songs {
			c, err := readWAV(filepath.Join(dir, arrayOut(item.Out, row, song)))
			if err != nil {
				t.Fatal(err)
			}

			if c.Rate != 48000 || len(c.Data) != chans || c.frames() != length {
				t.Fatalf("row %d song %d: got %d Hz, %d ch, %d frames", row, song, c.Rate, len(c.Data), c.frames())
			}

			for ch := range chans {
				for i := range length {
					want := values[((row*songs+song)*chans+ch)*length+i]
					if math.Abs(c.Data[ch][i]-want) > 1e-6 {
						t.Errorf("row %d song %d ch %d frame %d: got %g, want %g", row, song, ch, i, c.Data[ch][i], want)
					}
				}
			}
		}
	}
}

func TestExtractArrayRejects(t *testing.T) {
	values := make([]float64, 8)

	tests := map[string]struct {
		data []byte
		item arrayItem
	}{
		"axes rank":      {npyBytes("2, 4", values), arrayItem{Axes: "rsl", Rows: []int{0}}},
		"row range":      {npyBytes("2, 4", values), arrayItem{Axes: "rl", Rows: []int{2}}},
		"not npy":        {[]byte("RIFF....WAVEfmt "), arrayItem{Axes: "rl", Rows: []int{0}}},
		"over fullscale": {npyBytes("1, 2", []float64{0.5, 1.5}), arrayItem{Axes: "rl", Rows: []int{0}, Out: "x.wav"}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.item.SampleRate = 48000

			err := extractArray(bytes.NewReader(tc.data), tc.item, t.TempDir())
			if err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestFileItemTarget(t *testing.T) {
	exact := fileItem{Member: "a/b.wav", Out: "set/b.wav"}

	if out, ok := exact.target("a/b.wav"); !ok || out != "set/b.wav" {
		t.Errorf("exact: got %q, %v", out, ok)
	}

	if _, ok := exact.target("a/b.wav.bak"); ok {
		t.Error("exact: matched a different name")
	}

	pattern := fileItem{Out: "set/${1}.wav", re: regexp.MustCompile(`^Clean/Middle/([1-6]-(?:0|12))\.wav$`)}

	if out, ok := pattern.target("Clean/Middle/3-12.wav"); !ok || out != "set/3-12.wav" {
		t.Errorf("pattern: got %q, %v", out, ok)
	}

	if _, ok := pattern.target("Clean/Bridge-Middle/3-12.wav"); ok {
		t.Error("pattern: matched another folder")
	}
}

func TestRangeReaderReadsOneMemberOfALargeArchive(t *testing.T) {
	// Three stored members of 9 MiB: larger than a block each, so reading the
	// middle one must leave most of the archive untouched.
	const size = 9 << 20

	names := []string{"one.bin", "two.bin", "three.bin"}
	contents := [][]byte{randomBytes(size, 1), randomBytes(size, 2), randomBytes(size, 3)}
	archive := buildZip(t, zip.Store, names, contents)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "archive.zip", time.Time{}, bytes.NewReader(archive))
	}))
	defer srv.Close()

	rr, err := newRangeReader(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	if rr.size != int64(len(archive)) {
		t.Fatalf("size: got %d, want %d", rr.size, len(archive))
	}

	zr, err := zip.NewReader(rr, rr.size)
	if err != nil {
		t.Fatal(err)
	}

	var got bytes.Buffer

	err = withMember(zr.File[1], func(r io.Reader) error {
		_, err := io.Copy(&got, r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got.Bytes(), contents[1]) {
		t.Error("member content differs")
	}

	if rr.downloaded() >= rr.size {
		t.Errorf("downloaded %d bytes of %d: the whole archive was fetched", rr.downloaded(), rr.size)
	}
}

func TestRangeReaderNeedsRangeSupport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("the server sends everything, whatever was asked"))
	}))
	defer srv.Close()

	_, err := newRangeReader(srv.URL)
	if err == nil {
		t.Error("a server without range support must be rejected")
	}
}

func TestFitAndBestLag(t *testing.T) {
	const (
		n     = 4000
		shift = 37
		scale = 0.8
	)

	rng := rand.New(rand.NewPCG(7, 7))
	est := make([]float64, n)

	for i := range est {
		est[i] = rng.NormFloat64()
	}

	// measured[m] = scale * est[m - shift] + a little noise
	measured := make([]float64, n+shift)
	for i, v := range est {
		measured[i+shift] = scale*v + 0.01*rng.NormFloat64()
	}

	lag, err := bestLag(measured, est)
	if err != nil {
		t.Fatal(err)
	}

	if lag != shift {
		t.Fatalf("lag: got %d, want %d", lag, shift)
	}

	gain, ser := fit(measured, est, lag)
	if math.Abs(gain-scale) > 0.01 {
		t.Errorf("gain: got %.4f, want %.2f", gain, scale)
	}

	// Noise 0.01 against a signal of 0.8: 38 dB.
	if ser < 35 || ser > 41 {
		t.Errorf("signal-to-error ratio: got %.1f dB, want about 38 dB", ser)
	}

	if _, wrong := fit(measured, est, 0); wrong > 3 {
		t.Errorf("at the wrong lag the ratio must collapse, got %.1f dB", wrong)
	}
}
