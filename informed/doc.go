// Package informed estimates the impulse response of a room from a recording and the dry signal
// that was played in it (docs/decisions.md item 4.5, docs/research.md §5.2 and §9). It is not
// blind: where deconvolve.Split has to guess the source, here it is known, and what is left is a
// measurement with music or speech in place of a sweep.
//
// # Normalisation
//
// The response follows definition A of docs/research.md §3, "direct sound" as the anechoic source:
// it includes the direct path, exactly 1.0 in channel 0 at PreDelay[0], and channel 1 keeps its
// level and its delay relative to channel 0. Result.Level and Result.Offset say where the dry signal
// is in the recording, so that the dry signal, times Level, through IR and Offset samples later is
// the recording.
//
// Where the dry signal excites some frequencies only, the direct path is a wide and low pulse there.
// Its level is then not read from its largest sample, which would make the whole response too loud
// by the share of the frequencies that are missing (12 dB for a quarter of them), but from the
// spectrum that an impulse at that place has in the excited band.
//
// # Method
//
// SolverRobust, the default, is after K. Y. Lee, N. Meyer-Kahlen, K. Prawda, V. Välimäki,
// S. J. Schlecht, "AnyRIR: Robust non-intrusive room impulse response estimation in the wild"
// (2025): the response is the one whose residual y − s * h has the least robust loss in the
// time-frequency domain, in which a stationary noise counts squared and what stands out of it, a
// door or a voice, in proportion to its magnitude (P. J. Huber, 1964). In steps:
//
//  1. Place. A Wiener deconvolution of the recording, whose loud frames are turned down, over all
//     delays up to Options.MaxOffsetSeconds shows about where the direct path is. The response that
//     is fitted starts 5 ms before.
//  2. Start. Of seven Wiener deconvolutions with constants from 1 to 1e-6 each frequency takes the
//     one that leaves the lowest median residual in the frames in which the dry signal is loud.
//  3. Fit. Five times, the expected level of the residual is read per frequency, what exceeds
//     Options.Limit times that level is cut off in every bin of every frame, and the response
//     moves towards the least squares of what is left.
//  4. Finish. The direct path is the first peak of the response, in the excited band, that reaches
//     half of its largest sample. In every octave band the decay time is measured, and the response
//     continued by a synthetic decay (package synth) from 5 dB above the point on at which it meets
//     the noise (Lundeby et al. 1995), at the level that it has in the 15 dB before. What the
//     dry signal does not excite is filled by the flat spectrum of the direct path and the same
//     decay, with the decay time and the level of the nearest bands.
//
// The package deviates from Lee et al. in these points:
//
//   - They solve a weighted least-squares problem over the whole recording by LSMR for each set of
//     weights. Here the residual is modified instead of weighted (Huber 1981), so that the matrix
//     of the least squares is that of the autocorrelation of the dry signal. A step of its search
//     then costs six transforms of twice the length of the response, however long the
//     recording is, and the recording itself is gone through 5 times instead of some hundred
//     times.
//   - The search is L-BFGS (algo-linalg) with the optimal circulant preconditioner of T. Chan
//     (1988) in place of their equalisation by linear prediction, at the sample rate of the
//     recording and not at 32 kHz.
//   - Their threshold is the standard deviation of the background noise. Here it has a second part
//     that grows with the level that the dry signal is predicted to have at a time and frequency,
//     since the error of the response is heard there. That part, as a power, falls at least 33-fold
//     from pass to pass. Without it the error of the start is taken for other sounds, and the
//     search stalls.
//   - A frequency counts by the variance that what is left of its residual has as a noise, and the
//     search ends after 60 steps in each pass, which is what keeps the noise out of the response
//     where the dry signal is weak. They weight by the residual alone and go on until the search
//     has converged.
//   - The frames are 43 ms long with a sine window and half a frame of overlap, not 256 samples
//     without a window, and they start from the Wiener filters above and not from zero.
//   - Alignment, normalisation, tail and the excited band are not in the paper.
//
// SolverWiener is plain Wiener deconvolution Y·S*/(|S|² + λ), with the same place and finish. It is
// a baseline, and a quick look.
//
// # Results
//
// The numbers are medians over the 100 recordings of bench.Grid of a sparse source (clicks, chirps,
// notes) in a synthetic tail or room at an SNR of 30 dB or more, 10 to 14 s each, in the band that
// the source excites. NPM is the misalignment of the waveform, and "early" the spectral distance of the
// first 50 ms in octaves (TestInformedGrid, TestInformedBursts):
//
//	                                          NPM         early     T60 error
//	SolverRobust                              −28.6 dB    0.02 dB   0.8 %
//	SolverWiener                              −23.9 dB    0.03 dB   1.3 %
//	deconvolve.Split, which is blind          −0.4 dB     1.5 dB    9 %
//	with other sounds 10 dB below, robust     −10.8 dB    0.07 dB
//	the same, best Wiener filter (0.1)        −5.2 dB     1.5 dB
//	with other sounds as loud, robust         −5.5 dB     0.13 dB
//	the same, best Wiener filter (1)          −3.0 dB     2.9 dB
//
// The other sounds are bursts of noise, or a voice in a room of its own, in about a sixth of the
// time. With them most decay times cannot be measured, and the noise stays in the response. In the
// ten recordings with two channels the delay between them is right to the sample. Sustained chords
// excite little between their partials: NPM −5.5 dB, early 0.7 dB on 14 recordings of the
// development set.
//
// On 40 real recordings of music, binaural, from a loudspeaker in four rooms (DIFFRIR), the dry
// signal through the response explains 98.9 % of the recording, and through the response measured
// with a sweep 97.8 %. The early spectrum is within 0.6 dB of the measured one in its shape, and
// 4.4 dB below it in its level: see the third point under "Limits" (TestInformedReal).
//
// # Is it the right dry signal?
//
// Result.Explained is the share of the recording that the dry signal explains. On 15 recordings of
// the development set of bench it reads 0.999 and more, and with the dry signal of another
// recording 0.03 to 0.24, because 2.5 s of response fit a part of anything. The shorter the
// recording against Options.LengthSeconds, the less this says: a dry signal that does not belong to
// it reads 0.3 with 5 s, and about 0.6 with 1 to 3 s. Other sounds lower it by their share of the
// energy: to 0.91 if they are 10 dB below the recording and to about 0.53 if they are as loud. So
// does a dry file that starts late or ends early: 0.69 to 0.81 with a fifth to two fifths of it
// missing.
//
// # Limits
//
//   - The clocks of the two files have to agree. A drift is not corrected, and it is the whole
//     recording that counts: in a probe at 16 kHz half a sample from start to end cost most of the
//     accuracy at the top (an NPM of −11 instead of −59 dB), and one and a half all of it. Two
//     devices with clocks of their own are 10 to 50 ppm apart, which is half a sample at 48 kHz
//     after one second or less. Explained falls with it.
//   - The room has to stay as it is, and so do the source and the microphone.
//   - Outside of Result.Band the response is not known. The direct path is assumed to be flat there,
//     as the colouration convention of docs/research.md §1.2 has it. With a loudspeaker and a
//     microphone between the dry signal and the recording it is not flat, and the response then has
//     another level against its direct path than one that was measured at all frequencies: on
//     DIFFRIR 4.4 dB. Dry signal, Level and response still give the recording. Inside of the band
//     the response holds the colour of that chain.
//   - The direct path of a loudspeaker has several peaks, and PreDelay names the first that reaches
//     half of the largest. On DIFFRIR that is mostly 6 samples before the largest.
//   - Where the dry signal ends abruptly inside of the hearing range, as behind the lowpass of a codec,
//     the level of the direct path reads up to 1 dB low, and so the response as much too loud.
//   - A reflection that is stronger than twice the direct path is taken for it.
//   - A dry signal that repeats itself within the length of the response, such as a regular click,
//     leaves open which part of the response belongs to which repetition.
//   - Below the splice the waveform is not the true one. DecayNotMeasured marks the bands in which
//     the noise stays in the response: a shorter Options.LengthSeconds then leaves less of it.
//   - A constant offset in the recording counts as another sound. Take it out before if it is not
//     small against the signal.
//
// # Cost
//
// On one core of an Apple M5 Pro, at 48 kHz with the default options:
//
//	                       robust   Wiener   memory of the process
//	13 s, one channel      7.4 s    0.7 s
//	13 s, two channels     14 s     1.2 s    0.4 GB
//	3 min, one channel     28 s     3.3 s    2.5 GB
//	3 min, two channels    48 s     5.5 s    2.7 GB
//
// The time of the search for the response depends on Options.LengthSeconds and not on the
// recording, which is why a short recording takes so long. Time and memory grow in proportion to
// both.
package informed
