// Package joint splits a recording into its direct sound and an impulse response with a model of
// both (PLAN.md item 5.1, docs/research.md §5.4): in the power of a short-time Fourier transform the
// recording is a source of a few spectra in a room, a non-negative convolutive transfer function
// (N-CTF) whose early powers are read from the recording.
//
// Results follow definition A of docs/research.md §3: Direct is an estimate of the anechoic source, and
// IR holds the direct path, exactly 1.0 at PreDelay[0] in channel 0.
//
// # Model
//
// With the power P of channel 0 in frame l and bin k, frames of 85 ms and a hop of a quarter of that,
//
//	P(k, l) ≈ Σ_m h(k, m)·x(k, l−m),  x(k, l) ≈ Σ_r w(k, r)·a(r, l),
//
// all values not negative: x is the power of the direct sound, w holds 12 spectra and a their
// activations. This is the N-CTF model with an NMF of the source of Mohammadiha and Doclo (2016). By their
// account the N-CTF model is that of Kameoka, Nakatani and Yoshioka (2009), whose paper was not at hand.
//
// The room h is 1 in lag 0 for the direct path, and behind it a reverberation with one free value
// per third octave, its energy E over that of the direct path. How that energy is spread over the lags
// follows from the reverberation time that package params estimated, which stays as it is, as
// in package dereverb ("Late-reverberation spectrum" there). Before anything is heard, E is that of a tail that
// starts white and has the estimated ratio over all frequencies, as package synth makes it.
//
// # Scale
//
// Any factor per frequency can move from the source to the room (docs/research.md §1.2). Here the
// direct path is 1 at every frequency, so that its colour belongs to the source. What is left is E,
// and a spectrum alone does not show it. What does is time: when a source stops, the energy
// falls at once to the part that the room holds, and that part depends on E.
//
// # Energy per third octave
//
// The event model of params.EstimateRoom (internal/eventfit) fits the energy between two onsets, in one
// band, with sources that start at once, are held and stop, for every E of a grid. Here it is read
// twice: per octave, around the energy that the room estimate gives the band, with a standard
// deviation of 3 dB, and then per third octave around that with 2 dB. From 1.2 times the highest octave
// centre on, 9.6 kHz at 48 kHz, where no reverberation time is estimated and many responses end, the
// deviations are 5 and 10 dB. The result is the mean of the posterior, so a band without an event keeps
// the value that it had. A third octave beyond the filter banks, above 18 kHz, takes the evidence of the
// highest band. Inside an octave the third octaves hardly part, because the filters overlap; what the second
// reading finds is mostly where the response ends.
// The values are read before the fit of the source and do not change in it.
//
// # Fit and gain
//
// The cost is the generalised Kullback-Leibler divergence. The source starts from four updates with
// every bin free, then an NMF (algo-dsp/dsp/separate) of the result. Two forms of the paper follow: in the integrated one,
// the default, x is the model, and w and a are updated inside the convolution. In the weighted one
// (Options.Weight) x is free and its distance from the model is a part of the cost. FreeSource leaves the
// model out. A recording is fitted in blocks of about 10 s: each starts with the reverberation that
// the one before leaves, and reads 2 s ahead.
//
// Every bin is then multiplied by x over Σ h·x, the gain of the paper, with the phase of the
// recording and at most 26 dB of attenuation.
//
// # Impulse response
//
// IR is the response of deconvolve.Split, whose tail is a synthetic noise, with every third octave
// behind the direct path scaled to the energy that was found. The factor is one for all lags, so that the
// decay goes on behind the early part as it was. With a factor for the first 130 ms alone it steps there, and the
// T60 error grew by 1.4 to 1.7 points in the median on the development set of bench, where it stays with
// one factor.
//
// The response is no better than that of deconvolve.Split in its first 50 ms. On bench.Grid its early
// spectrum is nearer to the true one in 47 % of 85 recordings, its late one in the median, and the median error of
// its T60 per octave band is up to 1.4 points larger (TestJointCriterion).
//
// # Deviations from Mohammadiha and Doclo (2016)
//
//   - The paper updates h in every lag and bin. With a source that is free or has few spectra, the two can
//     explain each other. On the development set of bench the best such update that started from the
//     energies of the events gained 0.1 dB in the median, with a prior on h, and improved fewer recordings; most
//     lost (docs/research.md §5.4). So h is not updated.
//   - The power is used (p = 2), not the magnitude: energies add up over the lags, and the values of the events are energies.
//   - There is no sparsity term.
//   - Activations and spectra are updated from the same gradients, which saves a pass through the
//     room per iteration. The cost can then rise, which the paper's order excludes.
//
// # Held sounds
//
// A chord that never pauses can read as a room. Where both estimators of the T60 agree in fewer than two
// octave bands, nothing confirms the room (Result.Confirmed): the energies then stay as
// the room estimate has them, at the end of its interval that removes least, and no bin falls by more than 12 dB.
//
// # What it gains
//
// On the 85 scenarios of bench.Grid with a sparse source and a direct-to-reverberant ratio below 5 dB the
// SI-SDR of Direct rises by 2.4 dB in the median of the tails and 1.8 dB in that of the rooms, against 0.9
// and 1.1 dB of deconvolve.Split, which it beats in 87 % (TestJointCriterion). Clicks and chirps gain most, notes
// 0.6 to 0.8 dB. On the 28 of 40 real recordings of music in four rooms that have an estimate it is no
// better than Split: 0.6 against 0.8 dB, ahead in 15 (TestJointReal). In 18 of those nothing confirms the room.
//
// # Limits
//
// The early reflections themselves are not found: E is an energy, and the response has the reflections
// of a synthetic tail. Where a recording hardly correlates with its source, the gain can lower the
// SI-SDR by many dB. A dry recording that reads as a room is harmed as by deconvolve.Split, and more. Noise
// is not modelled.
//
//   - H. Kameoka, T. Nakatani and T. Yoshioka, "Robust speech dereverberation based on non-negativity and
//     sparse nature of speech spectrograms", ICASSP 2009.
//   - N. Mohammadiha and S. Doclo, "Speech dereverberation using non-negative convolutive transfer function
//     and spectro-temporal modeling", IEEE/ACM Trans. Audio Speech Lang. Process. 24(2), 2016, arXiv 1709.05557.
package joint
