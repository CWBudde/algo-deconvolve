// Package metrics scores an estimate (ŝ, ĥ) of a blind deconvolution against
// the ground truth (s, h) and the observation y (docs/research.md §7, PLAN
// item 1.2).
//
// Score compares one estimate with one truth and returns a Report: per
// channel the error of the room-acoustic quantities of ĥ, the distance of ĥ
// from h as a decay curve, as a waveform and as a spectrum, and the error of
// the re-synthesis ŝ * ĥ against y; once per estimate, the SI-SDR of ŝ. A
// Table collects the reports of several estimators on several scenarios and
// writes them as text and as JSON.
//
// The package belongs to the library module, so it knows nothing of the
// scenarios of bench/: it takes plain slices. bench.Run fills a Table from a
// set of scenarios.
//
// # Convention
//
// Truth and estimate follow definition A of docs/research.md §3. S is the
// anechoic source. An impulse response contains the direct path, and
// PreDelay names its sample index per channel; by the normalisation of §3
// the direct path of channel 0 is 1.0 there. Score does not check that
// value: an estimate with a direct path of another level is scored as it is,
// and the level shows in the spectral distance of the early part.
//
// The two impulse responses are compared from their direct paths: sample
// PreDelay of the one corresponds to sample PreDelay of the other, and what
// precedes it enters the NPM only. The difference of the two pre-delays is a
// number of its own
// (ChannelReport.PreDelayError) and enters no other value. Because
// y = s * h, an estimate whose ĥ is late by k samples is right if its ŝ is
// early by k samples; ŝ is therefore delayed by the pre-delay error of
// channel 0 before it is compared with s, and an estimate that only moves
// delay between ŝ and ĥ is charged once, in the pre-delay error. No lag is
// searched: a shift that the pre-delays do not declare is an error of the
// waveform.
//
// # Methods
//
// Reverberation time, early decay time and clarity are the quantities of
// ISO 3382-1:2009 (Acoustics — Measurement of room acoustic parameters —
// Part 1: Performance spaces), computed by algo-dsp/measure/ir: the energy
// decay curve by backward integration after M. R. Schroeder, "New method of
// measuring reverberation time," JASA 37, 1965, and the decay times from that
// curve truncated at the noise floor after A. Lundeby et al., "Uncertainties
// of measurements in room acoustics," Acustica 81, 1995, in the octave bands
// of IEC 61260 from 63 Hz to 8 kHz (algo-dsp/dsp/filter/bank). The
// direct-to-reverberant ratio is that of the same package.
//
// The scoring of T60 and DRR follows the protocol of the ACE challenge
// (J. Eaton, N. D. Gaubitch, A. H. Moore, P. A. Naylor, "Estimation of room
// acoustic parameters: The ACE Challenge," IEEE/ACM TASLP 24(10), 2016): the
// estimate is compared with the value measured on the true impulse response,
// per frequency band for T60, and in dB for DRR.
//
// The normalised projection misalignment is that of D. R. Morgan, J. Benesty,
// M. M. Sondhi, "On the evaluation of estimated impulse responses," IEEE
// Signal Processing Letters 5(7), 1998. The scale-invariant
// signal-to-distortion ratio is that of J. Le Roux, S. Wisdom, H. Erdogan,
// J. R. Hershey, "SDR – half-baked or well done?," ICASSP 2019.
//
// # Scores restricted to the band that s excites
//
// No method recovers h where s has no energy (docs/research.md §1.2): there
// y holds nothing of h. Over the whole band, an estimate that is right where
// s excites h and wrong elsewhere reads as poor, and on a band-limited
// source even the deconvolution of y by the true s can read a worse NPM
// than ĥ = δ. Report.Band is therefore the set of frequencies that s
// excites, and NPMBand, DRRBand and the four band log-spectral distances of
// ChannelReport score h and ĥ after both are limited to it in the same way.
// The whole-band scores keep their meaning, and where s excites every
// frequency the two agree (see ChannelReport.NPMBand).
//
// The band is the set of frequencies at which the power spectrum of s,
// smoothed in 1/N octave, is within R dB of its largest value; N = 3 and
// R = 30 dB by default (Options.BandSmoothing, BandRangeDB). It comes from
// the true s alone, not from y, h or the estimate, and it is the same for
// every channel and every estimator of a case. The spectrum is an averaged
// periodogram after P. D. Welch, "The use of fast Fourier transform for the
// estimation of power spectra: A method based on time averaging over short,
// modified periodograms," IEEE Trans. Audio Electroacoustics 15(2), 1967:
// Hann segments of 2^k samples with a bin spacing of at most 2 Hz and half
// a segment of overlap, by stft.Transform.Welch of algo-dsp. Welch takes
// the segments that lie in the signal; here s is continued by zeros at both
// ends and the segments are centred on every half segment, so that the
// windows over every sample add up to 1. Only ratios of the averaged power
// are used. A segment of 1.46 Hz at 48 kHz resolves the narrowest smoothing
// band of the range, 1/3 octave at 44.7 Hz, which is 10.3 Hz wide, with 7
// bins, and a 10 s signal gives 30 segments to average. A signal that
// starts or stops at full level has the spectrum of that step, which the
// periodogram of the first and the last segment shows.
//
// # Deviations
//
//   - ACE reports bias, mean squared error and correlation over a corpus, and
//     takes its ground truth from the tools of that corpus. This package
//     reports the error of one case, with the ground truth measured by
//     algo-dsp/measure/ir on the known impulse response (direct-sound window
//     of 2.5 ms from the direct path on for DRR); statistics over the rows of
//     a Table are left to the caller.
//
//   - T60 is T30, the slope between −5 dB and −35 dB of the decay curve. Where
//     measure/ir gives no T30, because the decay does not stay 10 dB above the
//     noise floor down to −35 dB, it is T20 (−5 dB to −25 dB), and each value
//     says which one it is. Truth and estimate fall back independently, so a
//     T30 can be compared with a T20.
//
//   - An estimate that is not an impulse response by definition A is not
//     rejected. Clarity, the decay curve and the spectra start at sample
//     PreDelay whatever is there, and so does the direct-sound window of the
//     DRR: measure/ir.Analyzer.DRR centres it on the absolute peak, which
//     need not be the direct path, so the ratio is taken with
//     measure/ir.Analyzer.Clarity from PreDelay on. measure/ir starts the
//     decay times of a band at the peak of the band signal.
//
//   - The decay times of a band cannot be shorter than those of its octave
//     filter. An impulse response that is a unit impulse followed by zeros
//     reads about 0.066 s at 63 Hz and 0.0006 s at 8 kHz, not "no value".
//     Score measures this limit at the sample rate of the case, from a unit
//     impulse followed by 1 s of zeros (BandReport.FilterT60), and marks the
//     decay times shorter than FilterLimitFactor = 3 times it, on either
//     side, without changing any value (BandReport.T60FilterLimited,
//     EDTFilterLimited). The factor is measured; see FilterLimitFactor.
//
//   - NPM and SI-SDR are computed without a search for the best lag, in the
//     alignment given above. Le Roux et al. define the SI-SDR for signals of
//     one length; here the shorter one counts as continued by zeros.
//
//   - The log-spectral distance is taken on two parts of the impulse
//     response, split 50 ms after the direct path (Options.SplitMs), twice:
//     on raw bins (LSDEarly, LSDLate), where two realisations of one
//     noise-like tail are 7.7 dB (late) and 6.8 dB (early) apart because
//     the measure asks for the waveform's spectrum, and with both power
//     spectra smoothed in fractional octaves before the logarithm
//     (LSDEarlySmoothed, LSDLateSmoothed; 1/1 octave by default,
//     Options.LSDSmoothing), where the same pair reads 0.7 dB and 0.3 dB.
//     The smoothing is algo-dsp/dsp/spectrum.SmoothFractionalOctave, a
//     rectangular mean of the power over ±1/(2N) octave around each bin;
//     its cost grows with the square of the FFT length, about 2 s for one
//     spectrum of 2^18 bins at 1/1 octave.
//
//   - The band DRR (ChannelReport.DRRBand) limits each whole response to the
//     band with a zero-phase brick wall before it measures the DRR, so the
//     true side is the DRR of the band-limited h. Two other definitions were
//     measured on the bench and not chosen: counting only the energy in
//     the excited bins of the two windowed parts, and the mean of the DRR
//     per octave over the octaves the band covers. Both read the oracle of
//     the bench 3.2 to 5.1 dB low on band-limited sources, where this one
//     reads it within 1.9 dB.
//
// The energy-decay-curve distance and the re-synthesis error have no single
// source; ChannelReport defines them.
package metrics
