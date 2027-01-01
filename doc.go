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
// # With two channels
//
// Options.Subtract adds a stage before the second step: wpe.Subtract takes out of both
// channels what can be predicted of their late reverberation from the past of the two. The
// suppression then acts on what is left, with the room as it was estimated from the
// recording. The impulse response, the pre-delays and the ratio stay as they are without the
// option. It is off by default, and it does nothing for one channel, without a room estimate or
// with Options.Dry.
//
// Take it for two channels of a source with pauses between its sounds, such as percussion or
// single notes. On 95 recordings of five such sources in 14 synthetic rooms of bench, with a
// DRR of −8 to +4 dB, the SI-SDR of Direct rises by 3.2 dB in the median instead of 1.2 dB, and
// 91 are ahead of Split without the option (TestSplitSubtractCriterion). On 28 real recordings
// of music in four rooms it rises by 1.7 dB instead of 0.8 dB, and all 28 are ahead. What arrives
// later than 128 ms after the direct sound falls by 14 dB there instead of 5 dB, without the
// step that matches the level (TestSplitSubtractReal).
//
// What it costs:
//
//   - Held chords lose more of the chord. In 12 recordings of them in the same synthetic rooms
//     that have an estimate, the chord itself falls by 9.4 dB in the median instead of 4.4 dB, and
//     its late reverberation by 15.6 dB instead of 5.4 dB. That is Direct as it is returned, the
//     step that matches its level included: −1.3 dB in the median without the option and 0 dB
//     with it (TestSplitSubtractChords). The SI-SDR falls by up to 3.5 dB there, and by up to
//     13 dB on the development set. Nothing detects this. For such material leave the option
//     out, or try a frame of twice the default length,
//     wpe.SubtractOptions.FrameSeconds = 2·wpe.DefaultSubtractFrameSeconds: the chord then falls by
//     6.0 dB and its late reverberation by 9.3 dB, and the 95 recordings above gain 2.2 dB.
//   - Where the recording hardly correlates with the source, the SI-SDR can fall, as it can
//     without the option, and by more.
//   - The re-synthesis Direct * IR[0] can be quieter than the recording, because IR still holds
//     all of the reverberation that was estimated and Direct is never raised: by more than
//     1 dB in 26 of the 95 recordings and in 11 of the 12 chords, against 1 and none without the
//     option.
//   - Time: 3 minutes of two channels at 48 kHz take 30 s instead of 18 s on an Apple M5 Pro. The
//     memory is about the same, because the estimate of the room needs the most.
//
// A dry recording that reads as a room is harmed by Split, and a little more with the option:
// 2 of 56 dry recordings of bench with two channels are, and the worse one loses 22 dB
// instead of 21 dB (TestSplitSubtractDry).
//
// # Recordings without a room
//
// A source that rings on by itself, such as a string instrument, can read as a
// room (package params, "Limits"). Options.Dry is for a caller who knows that a
// recording holds no room: it comes back unchanged, with a unit impulse.
//
// Package metrics is the scorer, and the nested module bench holds the synthetic
// ground truth and the scores of Split; see docs/research.md and docs/decisions.md.
package deconvolve
