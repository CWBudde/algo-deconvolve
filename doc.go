// Package deconvolve splits a reverberant recording into its direct sound and a
// convolution-ready impulse response by blind deconvolution.
//
// The split itself is not implemented yet. What exists is the scorer
// (package metrics), the blind estimates of the reverberation time per octave
// band, the direct-to-reverberant ratio and the gap before the first
// reflection (package params), the impulse response synthesis of the parametric
// layer (package synth) and, in the nested module bench, the synthetic
// ground truth; see docs/research.md and PLAN.md.
package deconvolve
