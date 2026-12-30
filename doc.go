// Package deconvolve splits a reverberant recording into its direct sound and a
// convolution-ready impulse response by blind deconvolution.
//
// Split is the end-to-end call of the parametric layer (docs/research.md §5.1,
// docs/decisions.md item 2.5). From one or two channels of one source in one room it
//
//  1. estimates the reverberation time per octave band, the
//     direct-to-reverberant ratio (DRR), the gap before the first reflection and
//     the delay between the channels (package params),
//  2. attenuates the late reverberation in channel 0, which gives the direct
//     sound ŝ (package dereverb), and
//  3. synthesises an impulse response ĥ per channel from the same parameters
//     (package synth).
//
// The pair follows definition A of docs/research.md §3: ŝ is the source without
// the room as far as the method removes it, and ĥ holds the direct path, exactly
// 1.0 at Result.PreDelay[0] in channel 0. A blind split is the most plausible
// one under a model, not the true one (§1.2): ĥ has the decay and the ratio of
// the room, but none of its reflections, and ŝ keeps what a gain per
// frequency and frame cannot take out.
//
// A source that rings on by itself, such as a string instrument, can read as a
// room (package params, "Limits"). Options.Dry is for a caller who knows that a
// recording holds no room: it comes back unchanged, with a unit impulse.
//
// Package metrics is the scorer, and the nested module bench holds the synthetic
// ground truth and the scores of Split; see docs/research.md and docs/decisions.md.
package deconvolve
