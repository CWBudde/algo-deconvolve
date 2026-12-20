// Package synth synthesises a room impulse response from a few parameters:
// a reverberation time per octave band, a direct-to-reverberant ratio and a
// pre-delay (PLAN item 2.4, docs/research.md §5.1). It is the synthesis half
// of the parametric layer: the parameters come from an estimator, the
// response goes to a convolution reverb or to the scorer.
//
// # Normalisation
//
// Every response follows definition A of docs/research.md §3, "direct sound"
// as the anechoic source: in every channel the direct path is exactly 1.0 at
// sample Params.PreDelay, every sample before it is exactly 0, and no later
// sample reaches 1 in magnitude. Where the parameters would make a later
// sample reach 1, Synthesize returns an error (ErrPeak) and leaves the
// direct path alone. The DRR is the energy of the direct path over the
// energy of everything after it. Nothing lies between the direct path and
// Options.Gap, which is beyond the 2.5 ms direct-sound window of
// algo-dsp/measure/ir, so ir.Analyzer.DRR with its default window reads the
// DRR of Params up to rounding.
//
// # Method
//
// Per band, a carrier goes through a band filter and is multiplied by the
// energy envelope exp(−6·ln10·t/T60) of that band, with t = 0 at the direct
// path; the bands are summed, scaled to the DRR and put after the direct
// path. This is Polack's statistical model of the late reverberation
// (J.-D. Polack, 1988) built as Moorer suggested, from exponentially decaying
// filtered noise (J. A. Moorer, 1979).
//
// The bands are the octave bands of Bands (63 Hz to 8 kHz, those below half
// the sample rate), with the Butterworth filters of order 4 of
// algo-dsp/dsp/filter/bank, plus a lowpass of the same order at the lower
// edge of the 63 Hz band and a highpass at the upper edge of the highest
// band. So the response covers 0 Hz to half the sample rate, and the two
// outer bands decay with the T60 of their neighbour. A response for a
// convolution reverb should not stop at 11.2 kHz; at 48 kHz the highpass band
// holds more than half the energy at the start of a white tail.
//
// Each band has a carrier of its own, independent of the other bands. The
// band filters meet at their −3 dB points, where they are complementary in
// power only for independent signals: the same carrier in two bands would
// add in amplitude there, 3 dB too loud for filters of order 4. The
// carriers have unit mean power and the band filter passes its share of it,
// so at its start the tail is white: the band energies are proportional to
// the bandwidths and only the decay differs between bands (the colouration
// convention of docs/research.md §1.2).
//
// The envelope is applied after the band filter, so the band signal decays
// at exactly its rate and the filter adds no ringing of its own. Applying it
// before the filter was measured as well and gave no smaller error of the
// T60. Between filter and envelope, the band signal is equalised by default
// (CarrierEqualised): divided by its RMS over a sliding window of four
// periods of the band, so that the energy of a band follows the exponential
// more closely than that of a stationary noise does. A decaying noise is one
// realisation of a random process, and in a narrow band of a short decay it
// has few independent values: the 63 Hz octave of a decay of 0.3 s reads a
// T60 in measure/ir up to 46 % off with the plain carrier (CarrierPlain)
// and up to 30 % with the equalised one (noise tail, 40 seeds). From 4 kHz
// on every combination of tail and carrier stays within 5 %, the equalised
// noise tail from 2 kHz on. A carrier of constant envelope, such as a sinusoid per
// band, reads within 1 %, but it is tonal; a band signal whose envelope is
// flattened by iteration reads no better than the equaliser once the
// analysis filters it again.
//
// # Tails
//
// TailNoise, the default, is white noise on every sample: uniform, from
// dsp/signal.Generator.WhiteNoise, not the Gaussian noise of Polack's model.
// After the band filter the band signal is close to Gaussian; the tests log
// the excess kurtosis per band. TailVelvet is velvet noise (V. Välimäki,
// B. Holm-Rasmussen, B. Alary, H.-M. Lehtonen, 2017, eqs. 1–3, from
// dsp/signal.Generator.VelvetNoisePulses): one pulse in each grid period of
// fs/VelvetDensity samples. It deviates from that paper in three ways. The
// paper copies a measured response, with a coloration filter and a gain per
// time segment fitted to it, and a cascade of allpass filters after the
// velvet noise; here the decay comes from T60 per octave band, as for the
// noise tail. The pulses share their positions across the bands of a
// channel, and each band draws its own signs, so that the bands stay
// independent. And the density is 5000 pulses per second, not the 2000 that
// Välimäki and Prawda (2021) found to sound smooth, because after the band
// split 2000 pulses per second are not dense in the sense of the normalised
// echo density of J. S. Abel and P. Huang (2006): see VelvetDensity. The
// echo density was measured in a probe outside this repository; this
// package does not compute it.
//
// # Early part
//
// Between the direct path and the mixing time (Options.MixingTime) the
// response is sparse. The carrier is the grid of the tail (every sample for
// the noise tail, the velvet pulses for the velvet tail), thinned at random:
// a point at t from the direct path is kept with the probability
// (t/t_mix)², so that the density of pulses grows as t², as the density of
// reflections in a room does (H. Kuttruff, Room Acoustics), until it is the
// full grid at the mixing time. A kept pulse is raised by 1/√p, so the mean
// power of the carrier, and with it the energy envelope of every band, is
// continuous across the mixing time: the rising density is the crossfade
// from the early to the late part. The grid starts at Options.Gap, and the
// first reflection is the first point kept: with the defaults a median of
// 1.2 ms after the gap for the noise tail and 6.9 ms for the sparser
// velvet grid (20 seeds). The bands share the pulse positions, so a reflection arrives in every
// band at once, with a sign of its own per band, and goes through the same
// band filter and envelope as the tail. The equaliser starts at the mixing
// time.
//
// The early part is generic. It carries no geometry: no image sources, no
// directions, no pattern of delays or levels from a room, and nothing that
// differs from the tail except the density of its pulses. It is the early
// part of no particular room.
//
// # Channels
//
// A stereo response (Options.Channels = 2) has the same parameters and the
// direct path 1.0 at the same sample in both channels, and early parts and
// tails that are independent between the channels: a decorrelated pair, not
// the response of two microphones in one room.
//
// # Out of scope
//
// One T60 per band and an exponential decay: dark velvet noise and the
// non-exponential decays it models (J. Fagerström, S. J. Schlecht,
// V. Välimäki, 2024) are not implemented, nor are a double slope, a decay
// that changes its spectrum other than per band, or modulation.
//
// # Randomness
//
// All randomness comes from dsp/signal generators whose seeds are derived
// from Options.Seed, the channel and the band; there is no global random
// source. Equal parameters, options and seeds give equal samples on one
// platform.
package synth
