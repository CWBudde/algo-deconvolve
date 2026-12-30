// Package dereverb suppresses the late reverberation of a recording from two
// room parameters, the reverberation time (T60) per octave band and the
// direct-to-reverberant ratio (DRR), by a gain per bin and frame of a
// short-time Fourier transform (docs/decisions.md item 2.5, docs/research.md §5.1). It gives
// the ŝ of the parametric layer; package params estimates the parameters and
// package synth makes the matching impulse response.
//
// No function of this package returns an impulse response. In the terms of
// docs/research.md §3 the output is an estimate of the source without the room
// (definition A), as far as a gain can remove the room: the gain takes energy
// out of a bin and does not restore its phase, and early reflections that fall
// into the frame of the direct sound stay.
//
// # Late-reverberation spectrum
//
// The model is that of Habets, Gannot and Cohen (2009; Habets 2010), a source
// whose reverberation is diffuse and decays exponentially from the direct path
// on (Polack 1988). With the energy density s(t) of the direct sound in a bin,
// D the energy of the direct path over that of the reverberation, and
// β = ln(10⁶)/T60, the energy density of the reverberation is on average
//
//	r(t) = (s * ρ)(t)/D,  ρ(t) = β·exp(−β·t) for t > 0.
//
// A frame reads a density through the squared window. That is a convolution,
// and it commutes with the one above: if S(t) is the power of the direct sound
// that a frame at the time t reads, the reverberation in it has the power
// Λ(t) = (S * ρ)(t)/D, for any window and any overlap. The frames sample S at
// the hop T. With S linear between two frames, a = exp(−βT) and
//
//	c₁ = (1 − a·(1 + βT))/(βT),  c₀ = 1 − a − c₁,
//
// the integral over the last hop gives
//
//	Λ(ℓ) = a·Λ(ℓ−1) + c₁·S(ℓ−1)/D + c₀·S(ℓ)/D.
//
// The first two terms are the late reverberation λ(ℓ): what the sound of
// earlier frames leaves in this one. The third is the reverberation of the
// sound in the frame itself. The power of the recording is P = S + Λ, so
// S(ℓ) = (P(ℓ) − λ(ℓ))/(1 + c₀/D), which closes the recursion. The gain removes λ
// alone. The third term follows the direct sound at once; removing it would
// lower every onset by the same factor and take contrast away.
//
// The relation holds for the mean. The power of a single bin scatters around it,
// so S(ℓ) comes out negative in some frames, and it is left so: the recursion
// is then linear in P and λ has no bias. With S clamped at 0 the scatter only
// ever adds sound, and λ read 1 to 4 dB high in a decay (TestLatePSDFollowsTruth
// has the setting). Only the λ that is handed out is clamped.
//
// The paper writes the relation as a recursion over the power of the reverberant
// signal. The constants c₀ and c₁, which account for the overlap of the frames,
// and the ratio per bin below are of this package.
//
// D differs between the bins. A room, and package synth, starts its
// reverberation white (the colouration convention of docs/research.md §1.2), so
// the energy of the tail in a bin is proportional to its T60:
// D(f) = D·⟨T60⟩/T60(f), where ⟨T60⟩ is the mean over the frequencies that D
// was measured on (Room.Band). The T60 is interpolated linearly in log T60 over
// log f between the centres of the octave bands and held outside them.
//
// The D of this model is a plain ratio of energies, with no window around the
// direct path: params.RoomEstimate.EnergyRatio, not its DRR, whose window
// counts the ringing of a band-limited direct path as reverberation.
//
// ModelLebart is the estimate of Lebart, Boucher and Denbigh (2001), from the
// T60 alone: λ(ℓ) = exp(−β·T_d)·P(ℓ − d), with the time T_d of d frames, about
// 50 ms, after which all energy counts as reverberation. It takes D to be so
// small that the direct sound does not matter, so it removes too much of a
// held sound close to the source. It is here for comparison.
//
// # Gain
//
// The gain is power subtraction, √(1 − λ/P), by
// algo-dsp/dsp/effects/restoration.SpectralGain, never below the largest
// attenuation. Two smoothings are on:
//
//   - Over bins, 0.3 of the gain is the mean of the five bins around it. It
//     takes out gains that open in single bins (musical noise) and also
//     widens an onset in a bin by its neighbours.
//   - Over time, a rising gain closes 70 % of its distance per frame at 48 kHz
//     (a time constant of 18 ms). An onset that follows a pause at the
//     attenuation of 12 dB starts at a gain of about −2 dB and is within
//     0.6 dB of the open gain in the next frame. A falling gain is not
//     smoothed.
//
// The decision-directed estimate of Ephraim and Malah (1984), which only the
// Wiener rule uses, is off: it raised the median improvement but made more
// recordings worse. The frame of 85 ms, the rule, the attenuation and the
// smoothings were chosen on the development set of bench
// (TestSplitDevelopment), none on the scenarios that score the package.
//
// # Limits
//
// Stationary noise is not reverberation, but the model does not know it: it
// takes noise for a source in the room. For a steady power the gain settles at
// √(1 − (1 − c₀)/(1 + D)) with D the ratio of the bin (−2.5 dB for a T60 of
// 0.8 s and a DRR of 0 dB); noise, whose power scatters, reads up to 1 dB away
// from that (−3.4 dB there, TestSteadyNoise). The gain falls to
// the largest attenuation after a loud sound, so the noise in the pauses is
// lower than the noise under the sound. No gain is above 1: noise is never
// amplified. Subtracting a noise floor (restoration.MinimumStatistics) from P
// before the recursion was measured and is not done: it changed the sparse
// sources by less than 0.05 dB in the median and made held chords worse,
// because the floor follows them.
//
// Tsilfidis and Mourjopoulos (2011) act only where the reverberation is
// audible, by a masking model. Nothing of that is implemented; what guards
// against over-processing here is the largest attenuation of 12 dB and
// Options.Amount.
//
// Where the reverberation is much stronger than the direct sound and the
// source is tonal, reverberant partials interfere with the direct ones, and
// attenuating the late part can lower the correlation with the source instead
// of raising it.
package dereverb
