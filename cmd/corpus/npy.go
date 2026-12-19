package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	errNotNPY         = errors.New("not an NPY file")
	errNPYUnsupported = errors.New("unsupported NPY layout, need little-endian float64 in C order")
	errAxes           = errors.New("axes must be one of rl, rsl, rcl, rscl and match the array rank")

	npyShapeRe = regexp.MustCompile(`'shape':\s*\(([^)]*)\)`)
)

const (
	npyMagic      = "\x93NUMPY"
	npyFloat64    = "'descr': '<f8'"
	npyCOrder     = "'fortran_order': False"
	bytesPerFloat = 8
)

// readNPYHeader consumes the header of a NumPy .npy stream and returns the
// array shape. Only the layout that occurs in the datasets is accepted.
func readNPYHeader(r io.Reader) ([]int, error) {
	pre := make([]byte, len(npyMagic)+2)

	_, err := io.ReadFull(r, pre)
	if err != nil {
		return nil, fmt.Errorf("read magic: %w", err)
	}

	if string(pre[:len(npyMagic)]) != npyMagic {
		return nil, errNotNPY
	}

	var hlen int

	// Format 1.0 stores the header length in two bytes, later formats in four.
	if pre[len(npyMagic)] == 1 {
		var n uint16

		err = binary.Read(r, binary.LittleEndian, &n)
		hlen = int(n)
	} else {
		var n uint32

		err = binary.Read(r, binary.LittleEndian, &n)
		hlen = int(n)
	}

	if err != nil {
		return nil, fmt.Errorf("read header length: %w", err)
	}

	raw := make([]byte, hlen)

	_, err = io.ReadFull(r, raw)
	if err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}

	hdr := string(raw)
	if !strings.Contains(hdr, npyFloat64) || !strings.Contains(hdr, npyCOrder) {
		return nil, fmt.Errorf("%w: %s", errNPYUnsupported, strings.TrimSpace(hdr))
	}

	m := npyShapeRe.FindStringSubmatch(hdr)
	if m == nil {
		return nil, fmt.Errorf("%w: no shape in %s", errNotNPY, strings.TrimSpace(hdr))
	}

	var shape []int

	for f := range strings.SplitSeq(m[1], ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}

		d, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("bad shape %q: %w", m[1], err)
		}

		shape = append(shape, d)
	}

	return shape, nil
}

// arrayLayout resolves the axes string against the shape. The first axis is
// always the measurement position (row) and the last one time; in between an
// array can have a song axis (s) and a channel axis (c).
func arrayLayout(axes string, shape []int) (songs, chans, length int, err error) {
	if len(axes) != len(shape) || !slices.Contains([]string{"rl", "rsl", "rcl", "rscl"}, axes) {
		return 0, 0, 0, fmt.Errorf("%w: axes %q, shape %v", errAxes, axes, shape)
	}

	songs, chans = 1, 1

	for i, a := range axes {
		switch a {
		case 's':
			songs = shape[i]
		case 'c':
			chans = shape[i]
		}
	}

	return songs, chans, shape[len(shape)-1], nil
}

// arrayOut expands the output template of an array item.
func arrayOut(tmpl string, row, song int) string {
	return strings.NewReplacer("{row}", strconv.Itoa(row), "{song}", strconv.Itoa(song)).Replace(tmpl)
}

// extractArray reads the selected rows of a float64 array and writes each
// (row, song) slice as one WAV file. The stream is compressed, so rows before
// the last selected one are read and dropped; rows after it are never fetched.
func extractArray(src io.Reader, it arrayItem, dir string) error {
	br := bufio.NewReaderSize(src, 1<<20)

	shape, err := readNPYHeader(br)
	if err != nil {
		return err
	}

	songs, chans, length, err := arrayLayout(it.Axes, shape)
	if err != nil {
		return err
	}

	last := slices.Max(it.Rows)
	if last >= shape[0] {
		return fmt.Errorf("row %d out of range, array has %d rows", last, shape[0])
	}

	rowBytes := int64(songs) * int64(chans) * int64(length) * bytesPerFloat
	buf := make([]byte, rowBytes)

	for row := 0; row <= last; row++ {
		if !slices.Contains(it.Rows, row) {
			_, err = io.CopyN(io.Discard, br, rowBytes)
			if err != nil {
				return fmt.Errorf("skip row %d: %w", row, err)
			}

			continue
		}

		_, err = io.ReadFull(br, buf)
		if err != nil {
			return fmt.Errorf("read row %d: %w", row, err)
		}

		for song := range songs {
			c := clip{Rate: it.SampleRate, Data: make([][]float64, chans)}

			for ch := range chans {
				off := (song*chans + ch) * length * bytesPerFloat
				c.Data[ch] = make([]float64, length)

				for i := range length {
					bits := binary.LittleEndian.Uint64(buf[off+i*bytesPerFloat:])
					c.Data[ch][i] = math.Float64frombits(bits)
				}
			}

			out := arrayOut(it.Out, row, song)

			err = writeWAV(filepath.Join(dir, out), c)
			if err != nil {
				return err
			}

			fmt.Printf("  %-52s peak %.4f\n", out, c.peak())
		}
	}

	return nil
}
