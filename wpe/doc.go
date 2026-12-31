// Package wpe suppresses the late reverberation of a recording that delayed
// linear prediction finds in it: what can be predicted of a frame from frames some
// time before it is taken for reverberation, and a gain per bin and frame of a
// short-time Fourier transform attenuates it (docs/decisions.md item 4.1, docs/research.md
// §5.2). It works from one channel alone and needs no estimate of the room. It is
// the link between package dereverb, whose gain stage it shares, and the weighted
// prediction error method that gives the package its name (PLAN.md item 4.2).
//
// # What it returns, and what it does to a recording without a room
//
// Suppress returns a signal, not an impulse response. In the terms of
// docs/research.md §3 it aims at the direct sound with the early reflections, so it is
// closer to definition B than to A. With the default options the frame that a
// prediction starts from lies 128 ms before the one it predicts, so what arrives
// within the first tenth of a second mostly stays. A score against the dry
// source, such as the SI-SDR of package metrics, counts that part as an error.
//
// The method does not find out whether there is a room. Whatever repeats itself
// or rings on is predictable from its own past, whether a room or the source makes
// it so:
//
//   - A dry recording is changed as well. Leave it alone if you know that it is
//     dry; Options.Amount is the only guard.
//   - A held tone falls by 6 to 9 dB with the default options, but not in its first
//     tenth of a second (TestHeldTone): by nearly the largest attenuation where it
//     fills several bins, by less where it lies in the middle of one, because the
//     gain is smoothed over its empty neighbours. The onsets of a held chord stay
//     and its sustain is lowered.
//   - A decay of the instrument itself is attenuated as that of a room is.
//   - Events in a steady rhythm predict each other where the filter reaches from
//     one to the next. The default one reads what lies 0.13 to 0.7 s back, which
//     holds the beat of most music. Mahkonen et al. (2013) name the regular beat as a
//     reason to leave out frames of the filter; that is not done here.
//
// Measured on the synthetic scenarios of bench (TestWPECriterion): in rooms and
// tails with a direct-to-reverberant ratio below 5 dB the SI-SDR rises in 81 of 85
// recordings, by 0.6 to 1.0 dB in the median of each kind of source. Sustained
// chords in a room fall by 0.4 dB in the median and 1.6 dB at most. Recordings without
// a room at 40 dB SNR come out at 41 dB (chirps), 34 dB (impulses) and 10 to 15 dB
// (all tonal kinds). If the parameters of the room can be estimated, package
// dereverb leaves dry recordings alone and does more for impulses and chirps.
//
// # Prediction
//
// The method is the long-term multi-step linear prediction with spectral
// subtraction of Kinoshita, Delcroix, Nakatani and Miyoshi (2009), for one channel.
// With X(ℓ) a bin of frame ℓ, K coefficients g_k and a delay of D frames, the
// estimate of the late reverberation is
//
//	R(ℓ) = Σ_k g_k*·X(ℓ − D − k),  k = 0 … K−1,
//
// with the g that minimises the energy of X − R over the whole recording. Every bin
// has a predictor of its own, from the normal equations of the least squares. The
// power |R|² goes to the gain.
//
// The paper predicts the waveform instead, with 3000 coefficients after a delay of
// 30 ms at 12 kHz, and transforms the result. Prediction per bin drops what one bin
// leaks into its neighbours. In exchange the systems are small, 14 coefficients at
// 48 kHz, and the equations are those that the weighted method iterates on.
//
// One channel gives no exact inverse of a room. The paper shows that the predicted
// energy does not exceed that of the late reverberation (its inequality 12, for a
// white source), and it falls short of it the more, the stronger the reverberation
// is: with frames of 5 ms by 0 to 3 dB for ratios of the direct to the reverberant
// sound of +6 to −6 dB (TestPredictionFollowsTruth). A long frame also holds
// reverberation that is younger than the delay, and the prediction contains part of
// that: with the default it is 1 to 10 dB above the reverberation that arrives after
// the delay, most where the room decays fast and little of it is left by then. The
// subtraction of powers does not need the phase of R, which is what makes such an
// estimate usable.
//
// Mahkonen et al. (2013) predict the magnitudes instead of the complex values,
// with three coefficients or fewer except for frames of about 20 ms, and evaluate
// that on music. That model is related work and not implemented.
//
// # Delay
//
// Frames that overlap hold the same samples, and a predictor finds them: with the
// Hann window and a hop of a quarter of a frame, white noise has a correlation of
// 0.66, 0.17, 0.0075 and 0 between frames that are 1, 2, 3 and 4 hops apart. An
// ideal predictor would then take 73 %, 9 %, 0.02 % and nothing of white noise for
// reverberation (TestDelay). The default delay is therefore three hops, the
// shortest one that leaves the direct sound alone. It ends before the frame does:
// it is 128 ms for a frame of 171 ms.
//
// # Length of the filter and of the recording
//
// The coefficients are fitted to the recording that they are applied to, so they
// also predict what is chance. Of white noise, K coefficients predict a share of at
// most (K+2)/N in N frames at this overlap (noiseShares in the tests works it out).
// With the defaults that lowers 30 s of white noise by 0.24 dB and changes it by an
// error 28 dB below it (TestWhiteNoise). A source with pauses has fewer frames that
// count, and its share is larger. A recording gets at most one coefficient per 8
// frames, so a filter of 0.6 s is cut in recordings below about 5 s, and the share
// stays at an eighth. Without that limit every frame of a recording shorter than the
// filter could be predicted.
//
// # Loading
//
// The diagonal of the equations of a bin is loaded with 1 % of the power of that bin
// (Options.Loading), because linalg.CholeskyComplex does not detect every singular
// matrix. The share is relative, so the level of a bin does not matter:
//
//   - A bin without power has no equations; nothing is predicted there and its
//     gain is 1. A bin that holds only rounding noise is a bin of noise.
//   - A pure tone gives a matrix of rank 1. With the loading δ its amplitude is
//     predicted to K/(K+δ), so the loading keeps the system solvable and does not
//     protect the tone (TestLoading).
//   - The matrix of a recording shorter than the filter would be singular; the limit
//     on K above keeps that from happening.
//
// # Pre-whitening
//
// The paper flattens the spectrum of the source by a linear prediction of order 20
// before the prediction coefficients are estimated, since a predictor of the
// waveform takes the correlation of neighbouring samples for reverberation. Here
// nothing is whitened. A filter that is short against the frame multiplies a bin by
// a constant, which drops out of the equations of that bin. What is left is the
// correlation over the frames of one bin, from tones, and there the source cannot be
// told from a room. Measured on the development set of bench with frames of 5 ms and a
// probe that is not part of the repository, whitening made it worse: the sum of the
// median gains over tails and rooms falls from 2.59 dB to 2.50 dB with a prediction of
// the waveform of order 20 and to 2.13 dB with order 80, and to 2.02, 1.80 and 1.89 dB
// with one over 1, 3 and 8 frames of a bin. It was not measured again for the
// default frame, against which such a filter is shorter still.
//
// # Gain
//
// The gain is power subtraction, √(1 − |R|²/|X|²), never below the largest
// attenuation of 10 dB, and the mean over the five bins around it. It opens at
// once: a frame of this length leaves nothing to smooth over time. The gain stage is
// that of package dereverb, whose package comment describes the smoothings.
//
// The settings were chosen on the development set of bench (TestWPEDevelopment, which
// states the rule), none on the scenarios that score the package (TestWPECriterion).
// The rule asks first how many recordings improve and then by how much. A frame of
// 43 ms has almost twice the median gain there and improves fewer recordings, and one of
// 5 ms serves impulses and noise at the cost of everything tonal. Whoever knows that the
// source is percussive can set Options.FrameSeconds accordingly.
//
// # Cost
//
// The recording is transformed twice, once for the equations and once for the gain.
// No spectrogram is held: next to two copies of the signal the memory is that of
// the equations, K² values per bin: with the defaults 13 MB at 48 kHz, for any
// length from 5 s on.
package wpe
