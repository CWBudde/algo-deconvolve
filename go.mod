module github.com/cwbudde/algo-deconvolve

go 1.25.0

// The npm tools of the web demo; one of them ships Go files.
ignore ./node_modules

require (
	github.com/cwbudde/algo-dsp v0.20.0
	github.com/cwbudde/algo-fft v0.8.1
	github.com/cwbudde/algo-linalg v0.1.0
	github.com/cwbudde/algo-vecmath v0.1.3
	github.com/cwbudde/wav v0.1.4
	github.com/go-audio/audio v1.0.0
)

require (
	github.com/go-audio/riff v1.0.0 // indirect
	golang.org/x/sys v0.40.0 // indirect
)
