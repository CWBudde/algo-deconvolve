// Package params estimates room parameters blindly, from a reverberant
// recording alone, for the parametric layer of docs/research.md §5.1. It
// holds the reverberation time per octave band (PLAN item 2.1); the second
// T60 estimator, the DRR and the pre-delay follow (items 2.2 and 2.3).
//
// No function of this package returns an impulse response, so the
// normalisation of docs/research.md §3 does not arise here. The T60 it
// reports is that of the late reverberation, the part of the response after
// the mixing time, in the octave bands of metrics.Measure and synth.Bands:
// T60Estimate.T60s fills synth.Params.T60 as it is.
//
// # Method
//
// EstimateT60 reads one channel. Per octave band (the Butterworth filters of
// order 4 of algo-dsp/dsp/filter/bank, 63 Hz to 8 kHz, as metrics and synth
// use them):
//
//  1. Sub-frame energy. The band signal is cut into sub-frames of 10 ms
//     (SubframeSeconds), short enough to resolve a decay of 0.3 s in steps
//     of 2 dB. Their energy is averaged over a centred window of about 4/B
//     seconds for a bandwidth of B Hz: a band-limited noise has about B·T
//     independent values in a span T, so its energy over 4/B fluctuates by
//     about ±50 %, and a box average leaves the slope of an exponential
//     decay as it is.
//  2. Noise floor. The minimum-statistics tracker of Martin (2001), by
//     algo-dsp/dsp/effects/restoration.MinimumStatistics, follows the
//     sub-frame energies of all bands; the floor of a band is the lowest
//     value its estimate takes after the first search window of 1.536 s.
//     The noise is taken as stationary over the recording, and the lowest
//     estimate is the one whose window held a pause. A band whose smoothed
//     energy never rises MinDropDB above its floor has no estimate
//     (StatusNoEnergy).
//  3. Onsets. features.Extract and onset.Detect of algo-dsp/measure/music
//     find the onsets of the signal and of its percussive part
//     (dsp/separate.HPSS); a candidate ends 5 ms before the next of them,
//     since a new excitation, quieter than the decay it falls into, does not
//     make the band energy rise but prolongs the decay. The start of a
//     stretch of digital silence (features.Silence, exact zeros for at
//     least a sub-frame) ends a candidate in the same way.
//  4. Candidate free decays (after Löllmann et al. 2010). A run starts at a
//     local maximum of the smoothed energy and lasts while the energy stays
//     at or below that maximum, up to the next onset or until it comes
//     within 3 dB of the floor, and it ends at its lowest point. The fitted
//     stretch starts 50 ms after the maximum, at the mixing time (20 to
//     80 ms, docs/research.md §1.1): before it the direct sound of a source
//     that stops and the early reflections make the decay faster. A stretch
//     is a candidate if it lasts MinDecaySeconds (50 ms) and its smoothed
//     energy falls by MinDropDB (10 dB, the range of the early decay time
//     of ISO 3382-1, the smallest of the standard decay ranges; with 15 dB
//     the impulse train of the bench, two clicks per second, leaves no
//     candidate in a tail of 2 s), and if its decay curve is not concave
//     (see below).
//  5. Fit (after Ratnam et al. 2003). Each candidate is fitted by maximum
//     likelihood with the model of a damped Gaussian noise in a stationary
//     Gaussian noise, x(t) ~ N(0, A·e^(−β·t) + N), N the floor of the band,
//     A and β free; T60 = ln(10⁶)/β. The likelihood reads every
//     ⌊fs/(8·f_high)⌋-th sample of the band signal (f_high its upper edge)
//     and is maximised over (ln A, ln β) by Fisher scoring with step
//     halving, from a straight line through the logarithm of the sub-frame
//     energies above the floor.
//  6. Aggregation (after Kendrick et al. 2008). The band estimate is the
//     first mode, from short to long, of a kernel density of the
//     logarithms of the candidate decay times that has at least MinDecays
//     (3) of them within one bandwidth: the median of those. The bandwidth
//     follows Silverman's rule of thumb (Silverman 1986) from the scatter of
//     the logarithms, at least ln 1.05. A decay that the source prolongs
//     reads long, never short, so a separate group of long decays does not
//     move the estimate, while decay times that agree within their scatter
//     form one mode. Fewer than MinDecays candidates, or no such mode, give
//     StatusFitFailed.
//
// The decay curve of a candidate is concave in dB when a parabola fitted to
// the logarithm of its sub-frame energies, over the part 10 dB or more above
// the floor, lies more than 3 dB above its chord at the middle. A free decay
// after the source stops is straight in dB, or convex when it has two slopes
// or reaches the noise: the logarithm of a sum of decaying exponentials is
// convex. A concave decay falls faster as it goes on, which is what a source
// still fading does to the decay of the room. Such runs are rejected and
// counted (BandT60.Rejected).
//
// With TwoSlope, each candidate is also fitted with two exponential terms and
// a noise term by algo-dsp/measure/ir.FitDecayFunction (the model of Xiang &
// Goggans 2001, 2003, fitted to the backward integral of the squared band
// signal), and the fast and the slow decay times of the candidates in which
// both terms are resolved are aggregated as above (EarlyT60, LateT60).
//
// # Deviations from the papers
//
// Ratnam, Jones, Wheeler, O'Brien, Lansing and Feng (2003) model the decay
// as an exponentially damped Gaussian noise, estimate its decay rate by
// maximum likelihood in windows that slide over the whole signal, and take
// an order statistic of the estimates. Here the model has a stationary noise
// term of known power (the floor of the band), it is fitted only to the
// candidates of the pre-selection, each over its own length, per octave band
// on the band signal read at a stride, and the maximum is found by Fisher
// scoring. Without the noise term the estimates read long wherever a decay
// reaches the floor (+4 % to +27 % per band in the tests).
//
// Löllmann, Yilmaz, Jeub and Vary (2010) pre-select frames in which the
// energy of successive sub-frames falls before the maximum-likelihood fit,
// and follow the estimates in a histogram. Here the whole recording is
// searched at once, per octave band. A run does not stop at the first
// sub-frame whose energy rises: it goes on as long as the energy stays below
// its starting maximum, and ends at its lowest point. In a narrow band of a
// tonal source the decay fluctuates deeply, and runs that stop at the first
// rise go from a peak to a dip, steeper than the decay; on the bench of
// this repository they read the T60 short in every band, by a median of
// 5 % to 30 % per band. The onsets of the
// signal and of its percussive part end the runs as well.
//
// Kendrick, Cox, Li, Zhang and Chambers (2008) estimate the T60 and the EDT
// from the decays at the ends of notes and words, and take the shortest
// decays as those with the most abrupt stop and the least contamination;
// Kendrick, Li, Cox, Zhang and Chambers (2007) fit a model of several decays
// by maximum likelihood. Here the shortest consistent decays are the first
// mode of a kernel density, the rejection of concave decays is this
// package's own, and the two-slope option fits the backward integral by
// least squares (measure/ir.FitDecayFunction) instead of the likelihood of
// a multi-decay model.
//
// # Limits
//
// A blind estimate reads the decay of what it hears. Where the source fades
// more slowly than the room, as plucked strings or notes with a long release
// do, the estimate is the decay of the source and an upper bound of that of
// the room; on the dry control without a room it reads the decay of the
// source (0.41 s for the notes of the bench with a release of 60 dB in
// 0.4 s). Where the source does not excite a band, or never stops for long
// enough, the band has no estimate. The floor of minimum statistics reads
// the noise of the 63 Hz and 125 Hz bands low (0.71 and 0.78 of the true
// power in the tests), and it takes a stationary signal without pauses for
// noise, so a steady tone or legato playing gives StatusNoEnergy in the
// bands it fills.
package params
