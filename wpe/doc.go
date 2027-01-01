// Package wpe removes the late reverberation of a recording that delayed linear
// prediction finds in it: what can be predicted of a frame of a short-time Fourier
// transform from frames some time before it is taken for reverberation
// (docs/research.md §5.2). It needs no estimate of the room. Two functions do it:
//
//   - Subtract subtracts the prediction, for one channel or several, by the weighted
//     prediction error method that gives the package its name (Nakatani et al. 2010,
//     Yoshioka & Nakatani 2012, Jukić et al. 2015; docs/decisions.md item 4.2).
//   - Suppress attenuates by a gain per bin and frame what the prediction finds, for one
//     channel (Kinoshita et al. 2009; docs/decisions.md item 4.1).
//
// # Which one to take
//
// Take Subtract if the recording has two or more channels of one source in one room: the
// second channel is what makes the method work. On the 10 synthetic recordings of bench that
// have one (two rooms, five sources) it gains 0.55 dB of SI-SDR in the median, against
// 0.16 dB from one of the two channels and 0.48 dB of Suppress
// (TestWPESubtractCriterion). It is linear, so it has no musical noise, and it returns every
// channel. With one channel
// Suppress does more in a room: +0.6 dB in synthetic tails and +0.8 dB in rooms, where Subtract
// gains 0.4 and 0.25 dB, and 81 of 85 recordings improve instead of 70. Subtract in
// turn does less harm where there is no room.
//
// Neither finds out whether there is a room. If its parameters can be
// estimated, package dereverb leaves dry recordings alone and does more for impulses and
// chirps.
//
// deconvolve.Split runs Subtract before dereverb if Options.Subtract asks for it, for two
// channels with a room estimate. On sparse sources in 14 synthetic rooms the two together
// gain 3.2 dB in the median, where Subtract alone gains 1.9 dB and dereverb alone 1.2 dB
// (TestSplitSubtractCriterion). The package comment of deconvolve says what that costs.
// Split does not use Suppress.
//
// # Subtract: the weighted prediction error method
//
// With X_c(ℓ) a bin of frame ℓ in channel c, the prediction of every channel is made from
// K frames of all C channels that lie D frames and more before it,
//
//	R_c(ℓ) = Σ_d Σ_k g_cdk*·X_d(ℓ − D − k),  k = 0 … K−1,
//
// and the output is X_c − R_c, transformed back. The filters minimise the energy of the
// output over the recording, each frame with a weight w(ℓ) that all channels share. That
// is the solution of one system of equations per bin, of the order C·K, with a
// right-hand side per channel.
//
// The weights come from the source model. A source that is Gaussian with a variance of
// its own in every frame gives w = 1/variance, and the variance is taken from the output
// itself: the filters are fitted, the weights worked out from the new output, and the
// filters fitted again (Nakatani et al. 2010; Yoshioka & Nakatani 2012 for several outputs). Jukić et al.
// (2015) show that this is iteratively reweighted least squares for a sparse output, and
// give the family
//
//	w(ℓ) = max(P(ℓ), ε)^(p/2 − 1),
//
// with P the power of the output, here the mean over the channels. SubtractOptions.Shape is
// p: 0 is the method of 2010, 1 the Laplacian model, and at 2 every frame counts alike, which
// is the prediction of Suppress. The floor ε is 1e-10 of the largest P of the bin, as in
// NARA-WPE (Drude et al. 2018). The two papers of Nakatani and Yoshioka were not at hand;
// the equations are those of Jukić et al. and of NARA-WPE, and TestParity compares the
// result with NARA-WPE: the largest difference is 1.1e-14 of the input.
//
// It deviates from them in four points: the diagonal of the equations is loaded
// (SubtractOptions.Loading), the filter is shortened in a short recording, the
// number of iterations is fixed instead of a limit on the change, and the floor is one of
// the power for every p, where Jukić et al. put theirs on the power to 1 − p/2.
//
// The default fits the filters once, with the weights of the recording as it is. On the development
// set of bench a second and a third iteration lower the number of recordings that improve,
// where Jukić et al. iterate until the output settles, on speech with two microphones.
//
// # Subtract: which recordings it changes, and how
//
// The output aims at the direct sound with the early reflections, definition B of
// docs/research.md §3, in every channel. The prediction starts 128 ms before the frame, so what
// arrives in the first tenth of a second mostly stays.
//
// Recordings without a room are changed as well. Of those of bench at 40 dB SNR, impulses,
// chirps and hard notes stay at 40 dB, plucked tones come out at 34 dB, soft notes
// at 30 dB and sustained chords at 20 dB. Leave a recording alone if you know that it is dry.
//
// Sustained chords in a room lose part of the chord with the room (TestWPESustain): with one
// channel the chord falls by 3.0 dB and the reverberation that arrives after 128 ms by
// 3.4 dB, in the median. With two channels it is 3.6 and 12.7 dB. A smaller Shape
// takes less of both, a larger one more of both.
//
// A frame of small power has the largest weight, so the pauses of a recording decide
// what the filter may do:
//
//   - A held tone that is followed by a pause is kept, because a filter that
//     predicts the tone would write an echo of it into the pause.
//   - A tone that is held until the recording ends is removed almost whole after its
//     first tenth of a second, by 29 dB in TestSubtractHeldTone. Nothing in the recording says
//     that it is not the room. Leave drones and held pads alone, or set
//     SubtractOptions.Amount: at 0.5 a tone falls by 6 dB at most.
//   - If the pauses are digital silence, as in a file that was gated or rendered,
//     they outweigh everything else, and with a Shape of 0.5 and less the filter does next
//     to nothing (TestInvertibleRoom for shape 0). A recording with a noise floor is free of that.
//
// # Subtract: several channels
//
// One channel has no exact inverse of a room, two or more have one of finite length
// unless their responses share a zero (Miyoshi & Kaneda 1988). In TestInvertibleRoom, with
// three iterations and shape 1, two channels leave 14 dB less of an echo and one channel
// 1 dB less, with the same filter. So give Subtract every
// channel that there is, also when only one of them is wanted. The channels must hold
// the same source. A silent channel or a copy of another one adds nothing.
//
// # Subtract: delay and filter
//
// The section on the delay below holds for Subtract too. Weights lower what is predicted
// from shared samples of one channel, but not always of two: at two hops up to 8.5 % of white
// noise would be taken for reverberation with shape 0 (TestWeightedWhiteNoise). At three hops it
// is chance alone.
//
// The filters read what lies 0.13 to 1.1 s back. For C channels a recording gets one
// coefficient per 8·C frames, so that the filter of 1 s is reached with one channel from 8 s
// on and with two from 16 s on. Below LowHz the filter can have a length of its own. Shorter ones
// there did not help on the development set, so the default is one length for all.
//
// A longer frame keeps more of held chords. At twice the default, 341 ms, and with the delay
// of 256 ms that comes with it, chords in 14 stereo rooms lose 2.4 dB with both channels instead
// of 5.7 dB, and the reverberation that arrives after 128 ms falls by 5.5 dB instead of 10.7 dB.
// At an equal reduction, which the default frame reaches with a smaller Shape or Amount, the longer
// one is 0.5 dB ahead there and 0.1 to 0.4 dB with one channel (TestWPELongFrame). Notes with pauses,
// impulses and chirps gain about half as much with it.
//
// Weights from a model of the source instead of the power of each frame, as in Jukić,
// Mohammadiha et al. (ICASSP 2015), were tried and are not part of the package
// (docs/decisions.md item 4.3).
//
// The loading is a share of the weighted diagonal, to which the quiet frames contribute
// most. The same number is therefore a heavier load than in Suppress, and the default is
// 1e-5.
//
// # Suppress: what it returns, and what it does to a recording without a room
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
// # Suppress: prediction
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
// # Suppress: length of the filter and of the recording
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
// # Suppress: pre-whitening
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
// # Suppress: gain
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
// Suppress transforms the recording twice, once for the equations and once for the gain.
// No spectrogram is held: next to two copies of the signal the memory is that of
// the equations, K² values per bin: with the defaults 13 MB at 48 kHz, for any
// length from 5 s on.
//
// Subtract holds none either. The floor of the weights depends on the largest power of a
// bin over the whole recording, so each iteration reads the recording once for that power and once
// for the equations, and a last time filters it. Its equations have
// (C·K)² values per bin: with the defaults and long recordings 35 MB for one channel and 139 MB for
// two at 48 kHz, next to two copies of the signal. Three minutes at 48 kHz take 3.6 s of
// processor time for one channel and 11 s for two on an Apple M5 Pro, and 1 s with Suppress.
package wpe
