package main

import (
	"bufio"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	zipLocalSig      = 0x04034b50
	zipDescriptorSig = 0x08074b50
	zipFlagDeferred  = 1 << 3
	zipStored        = 0
	zipDeflated      = 8
	zipLocalLen      = 26
)

var (
	errZipMethod = errors.New("unsupported zip compression method")
	errZipStored = errors.New("stored zip member without a size")
)

// walkZipStream reads a zip archive front to back from its local file
// headers, without the central directory at the end. archive/zip cannot do
// that, and one of the sources (the OpenAIR snapshot on Zenodo) is a truncated
// upload with no directory at all.
//
// visit is called for every member. It returns a writer to receive the
// content, or nil to skip the member, and done=true once nothing further is
// wanted, which ends the walk and with it the download.
func walkZipStream(src io.Reader, visit func(name string) (w io.Writer, done bool)) error {
	// flate reads byte-wise from an io.ByteReader and therefore stops exactly
	// at the end of the compressed member, which keeps the stream in sync.
	br := bufio.NewReaderSize(src, 1<<20)

	for {
		var sig uint32

		err := binary.Read(br, binary.LittleEndian, &sig)
		if errors.Is(err, io.EOF) || (err == nil && sig != zipLocalSig) {
			return nil // central directory or end of data: no more members
		}

		if err != nil {
			return fmt.Errorf("read zip signature: %w", err)
		}

		hdr := make([]byte, zipLocalLen)

		_, err = io.ReadFull(br, hdr)
		if err != nil {
			return fmt.Errorf("read zip header: %w", err)
		}

		flags := binary.LittleEndian.Uint16(hdr[2:])
		method := binary.LittleEndian.Uint16(hdr[4:])
		csize := int64(binary.LittleEndian.Uint32(hdr[14:]))
		nameLen := int(binary.LittleEndian.Uint16(hdr[22:]))
		extraLen := int(binary.LittleEndian.Uint16(hdr[24:]))

		name := make([]byte, nameLen)

		_, err = io.ReadFull(br, name)
		if err != nil {
			return fmt.Errorf("read zip member name: %w", err)
		}

		_, err = br.Discard(extraLen)
		if err != nil {
			return fmt.Errorf("skip zip extra field: %w", err)
		}

		w, done := visit(string(name))
		if done {
			return nil
		}

		if w == nil {
			w = io.Discard
		}

		deferred := flags&zipFlagDeferred != 0

		switch {
		case method == zipDeflated:
			_, err = io.Copy(w, flate.NewReader(br))
		case method == zipStored && !deferred:
			_, err = io.CopyN(w, br, csize)
		case method == zipStored:
			err = errZipStored
		default:
			err = fmt.Errorf("%w: %d", errZipMethod, method)
		}

		if err != nil {
			return fmt.Errorf("zip member %s: %w", name, err)
		}

		if deferred {
			err = skipDescriptor(br)
			if err != nil {
				return fmt.Errorf("zip member %s: %w", name, err)
			}
		}
	}
}

// skipDescriptor consumes the data descriptor that follows a member whose
// sizes were not known when its header was written: an optional signature,
// then CRC, compressed size and uncompressed size (32-bit each).
func skipDescriptor(br *bufio.Reader) error {
	const fields = 12

	head, err := br.Peek(4)
	if err != nil {
		return fmt.Errorf("read data descriptor: %w", err)
	}

	n := fields
	if binary.LittleEndian.Uint32(head) == zipDescriptorSig {
		n += 4
	}

	_, err = br.Discard(n)
	if err != nil {
		return fmt.Errorf("skip data descriptor: %w", err)
	}

	return nil
}
