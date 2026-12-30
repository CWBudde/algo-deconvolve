package webdemo

import (
	"encoding/binary"
	"math"
)

// bytesPerSample is the size of an element of a Float32Array.
const bytesPerSample = 4

// DecodeSamples returns the samples in the bytes of a Float32Array. Typed arrays
// have the byte order of the machine, which is little-endian wherever a browser
// runs WebAssembly today. Bytes after the last whole sample are ignored.
func DecodeSamples(b []byte) []float64 {
	x := make([]float64, len(b)/bytesPerSample)
	for i := range x {
		x[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[bytesPerSample*i:])))
	}

	return x
}

// EncodeSamples returns x as the bytes of a Float32Array, each sample rounded to
// the nearest float32.
func EncodeSamples(x []float64) []byte {
	b := make([]byte, bytesPerSample*len(x))
	for i, v := range x {
		binary.LittleEndian.PutUint32(b[bytesPerSample*i:], math.Float32bits(float32(v)))
	}

	return b
}
