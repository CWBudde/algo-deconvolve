module github.com/cwbudde/algo-deconvolve/bench

go 1.25.0

require (
	github.com/cwbudde/algo-acoustics v0.3.0
	github.com/cwbudde/algo-deconvolve v0.0.0
	github.com/cwbudde/algo-dsp v0.19.0
	github.com/cwbudde/algo-fft v0.8.0
	github.com/cwbudde/wav v0.1.4
	github.com/go-audio/audio v1.0.0
)

require (
	github.com/cwbudde/algo-linalg v0.1.0 // indirect
	github.com/cwbudde/algo-vecmath v0.1.3 // indirect
	github.com/cwbudde/gll-tools v0.1.1 // indirect
	github.com/go-audio/riff v1.0.0 // indirect
	golang.org/x/sys v0.40.0 // indirect
)

replace github.com/cwbudde/algo-deconvolve => ../
