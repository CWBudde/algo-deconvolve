// Package params estimates room parameters blindly, from a reverberant
// recording alone, for the parametric layer of docs/research.md §5.1. It
// holds two independent estimators of the reverberation time per octave band,
// EstimateT60 from the free decays (docs/decisions.md item 2.1) and EstimateT60Distribution
// from the slopes of the energy (item 2.2), and their fusion with a
// confidence value, EstimateT60Fused, which is the one to call for a T60.
// EstimateRoom adds the direct-to-reverberant ratio (DRR), the gap before the
// first reflection and, for two channels, the delay between them, each with an
// interval (item 2.3); it is the one call for all of them.
//
// No function of this package returns an impulse response, so the
// normalisation of docs/research.md §3 does not arise here. The T60 it
// reports is that of the late reverberation, the part of the response after
// the mixing time, in the octave bands of metrics.Measure and synth.Bands:
// T60Estimate.T60s, DistributionEstimate.T60s and FusedT60.T60s fill
// synth.Params.T60 as they are.
//
// # Method of EstimateT60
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
// # Method of EstimateT60Distribution
//
// The energy E(t) of a band in a room that decays at the rate β = ln(10⁶)/T60
// obeys dE/dt = −β·E + excitation, and the excitation is never negative. So
// the logarithm of the energy falls at the rate β whenever the source is
// silent, at any level, and more slowly or not at all while it plays. Over a
// whole recording the slopes of ln E therefore pile up at −β, a decay time
// that can be read without finding the decays first:
//
//  1. Energy. The power of an STFT (Hann, frames of the power of two from
//     80 ms on, a hop of a quarter frame) is summed per octave band with the
//     squared magnitude of the octave filters of EstimateT60 as weights. The
//     frame gives the 63 Hz band, 44 Hz wide, a resolution of its own. An
//     exponential decay keeps its slope under any window.
//  2. Noise floor. The minimum statistics of Martin (2001) per STFT bin,
//     summed over the band, at the lowest value they take over time. The
//     tracker is the one EstimateT60 uses, on other input; no value is
//     shared. The floor is subtracted, and frames less than 4 floors above it
//     are left out.
//  3. Slopes. The least-squares slope of ln E over every span of consecutive
//     frames of one length, wherever it starts.
//  4. Mode. The density of the slopes over ln T60 (a Gaussian kernel of
//     0.12), falling slopes counted positive and rising ones negative: an
//     energy that only fluctuates falls as often as it rises and cancels. The
//     largest value is the mode; the estimate is the median of the decay
//     times within 18 % of its rate. The mode needs three times as many
//     falling as rising slopes, three spans without a common frame, and
//     twice as many spans in all, because in a decay the spans that overlap
//     agree.
//  5. Span. A slope scatters as the power −3/2 of the length of the span,
//     and a long span fits between two events of the source less often. The
//     span should hold a fall of 15 dB, so it depends on the T60: lengths
//     from 0.5 s down to 0.1 s are tried, and the first is taken whose mode
//     needs one at least as long. A mode that falls by less than 6 dB over
//     its span is no decay. With the longest span this bounds the T60 that
//     can be read at 5 s.
//
// The relation of the mode to the T60 follows from the model, so no
// mapping is trained. The numbers above are choices with the reasons given
// there and at the constants, checked on signals that the bench does not
// hold; none is fitted to a decay time.
//
// # Fusion
//
// FuseT60 takes the geometric mean where the two estimates agree within a
// factor of 1.25, since scatter falls on both sides, and the shorter one
// where they do not, since a source that fades prolongs a decay and never
// shortens it. FusedBand.Confidence is the shorter over the longer decay
// time, in [0, 1], and 0 where one or both are missing.
//
// # Method of EstimateRoom
//
// The energy of the reverberation follows from the energy of the source, the
// T60 and the DRR (Habets, Gannot and Cohen 2009). With the energy s(t) of
// the direct sound in a band and the decay rate β = ln(10⁶)/T60, the
// recording holds
//
//	P(t) = s(t) + (s * ρ)(t)/D + N,  ρ(t) = β·exp(−β·(t − gap)) for t > gap
//
// where D is the ratio of the energies of the direct sound and the
// reverberation, since ρ has the energy 1. The paper uses the relation to
// predict the late energy from a known DRR; here it is solved for D. With an
// unknown s it does not determine D: a source that fades like a room explains
// any recording without one. What decides is that a source starts and stops
// faster than a room: after an onset the energy of a held sound builds up by
// the factor 1 + 1/D, and when the source stops it drops to the part 1/(1 + D)
// and decays from there.
//
//  1. Events. In frames of 10 ms, per octave band and above the highest one,
//     the energy between two onsets (onset.Detect) is fitted with the model
//     for a source that starts at once, is held for a time, may fall while it
//     is held, and stops at once or with a release. For every D on a grid
//     from −20 to 24 dB the cost is the least over the shapes. A frame counts
//     by its energy: in the logarithm alone, the end of a decay, where rooms
//     leave the exponential, outweighs the direct sound.
//  2. Pooling. The costs of the events are bounded, added and scaled by 0.3,
//     since the events of one response are not independent. The ratio of a
//     band is a level common to all bands, plus what its T60 adds (a tail
//     that starts white holds energy in proportion to its T60, the
//     colouration convention of docs/research.md §1.2), plus a deviation of
//     2 dB (10 dB above the octave bands, where a response often ends). The
//     common level has a prior of 0 ± 8 dB.
//  3. Coherence. Two channels hold the same direct sound, but for a delay and a
//     level, and reverberation that differs. The coherence of the two, summed
//     over time and over the bins of a band at the delay that makes it
//     largest, is then Γ = 1/√((1 + 1/D₀)(1 + 1/D₁)), so 1/D = 1/Γ − 1 for a
//     pair of equal ratios (Jeub et al. 2011; Schwarz and Kellermann 2015). It
//     enters step 2 as one more cost, with a standard deviation of 1 dB from
//     700 Hz on and 4 dB below. It needs no onset, no decay and no T60.
//  4. Band. Over a whole recording the reverberation only multiplies the
//     spectrum of the source by 1 + 1/D per band. Divided by that, the
//     spectrum of the recording gives the band that the source excites, by
//     metrics.ExcitedBand.
//  5. Reading. The ratios of the bands are averaged as energies, by the
//     excited width in Hz. That is EnergyRatio. The score DRRBand reads the
//     same response lower, because a direct path limited to a band rings and
//     its window opens at the centre of the pulse; that loss follows from the
//     band alone and is applied to give DRR.
//
// What the coherence assumes about the microphones, whose spacing is not
// known: that the reverberation is incoherent from 700 Hz on, which holds
// for a diffuse field from a spacing of about 0.25 m on, and for two tails of
// an artificial reverberation at any frequency. Closer microphones read a
// DRR that is too high. A pair and a stereo tail are not told apart. Two
// channels with a coherence above 0.99 count as copies of one and are read as
// one channel, unless they are two microphones (see "Strings"). The coherence loses its hold at a high DRR (Braun et al. 2018):
// near 1 the ratio follows from a small difference, so with the cap at 20 dB.
//
// A recording has no DRR (NaN with a Status) if there is no onset; if no band
// that it excites over a third of its width has a T60 that both estimators
// find, and not more than half of the bands have one from either (steady
// sounds, dry clicks and stopped notes); if the levels at single frequencies fall along
// straight lines, which partials of an instrument do and a room does not
// (sourceDecays; dry plucked tones and faded notes, whose T60 both estimators
// read with high confidence); if the ratio comes out above 20 dB; or if the
// rest of the recording does not bear the estimate out (next two paragraphs).
//
// Dry sources. A dry voice has dozens of ends of syllables, and among them the
// estimators of the T60 now and then find a few that agree by chance. The
// event model then finds a ratio to go with them, mostly above 10 dB. Two
// readings tell such an estimate from that of a room:
//
//   - RoomEstimate.Agreement, the geometric mean over the bands of the
//     confidence of the T60. In a room the two estimators read one decay in two
//     ways; in a dry voice they find different chance modes.
//   - RoomEstimate.Rest. The T60 and the ratio predict the reverberation at
//     every moment from the energy before it (the model above, run forward per octave
//     band in frames of 10 ms). In a room the energy, averaged over 50 ms, comes down
//     to it whenever the source pauses, and can never lie below it. The end of a
//     dry syllable passes through that level at any speed and falls on
//     into the noise. Rest is the share of the time within 6 dB of the
//     prediction less the share below that, over the time in which the
//     prediction lies 10 dB above the noise floor and less than 80 dB below the
//     loudest moment of the band.
//
// The estimate stands if Agreement is at least 0.22 and Rest, times
// Agreement/0.4 where that is below 1, at least 0.06; otherwise it is taken back
// with StatusSourceDecay. The limits come from a development set of synthetic
// voices, two speakers and the dry kinds of bench (TestVoiceDevelopment). At
// an SNR of 30 dB and more the dry recording nearest to passing reads 0.046 of
// the 0.06, and the nearest room or tail that passes, sustained chords aside,
// 0.064, so the margin is narrow. Those near the limit that pass have a fitted
// ratio of 13 dB and more.
//
// Strings. A string rings on after the note, so its pauses do hold a decay, and
// Agreement and Rest let it pass. Its partials do not fall along straight lines
// either: each is a pair of modes, one per direction in which the string
// vibrates (Weinreich 1977), that differ slightly in frequency and decay, and beats.
// An estimate that Agreement and Rest bear out is therefore refused as well, with
// StatusSourceDecay, in three cases:
//
//   - RoomEstimate.ModeResidual is below −15 dB and RoomEstimate.Undershoot above
//     0.07. The first says that two modes explain the decays at single frequencies,
//     where a room has thousands: the values of a frequency over the frames of an
//     STFT, over a fall of 15 dB, are predicted from the two before. The second says
//     that much of the recording falls faster than the reverberation that
//     the estimate predicts, frequency by frequency, which nothing in a room can do. Each
//     alone would refuse rooms: soft notes and strings the first, voices and
//     clicks at a high DRR the second.
//   - No band has a T60 from both estimators, more than one octave band has none
//     from either, and those there are scatter over the bands by a standard deviation
//     of more than 0.55 octaves. A room decays in every band, and at rates that vary
//     smoothly with the frequency. This is what most bowed strings fail.
//   - Two channels have a coherence above 0.99 at a delay, not without it, and
//     noises that differ. They are two microphones that hear one signal, so
//     nothing reverberates. Copies have no delay, or share their noise.
//
// The first two are not applied to a pair whose coherence is below 0.94, which
// proves the reverberation. The limits come from a development set of bench
// (TestStringDevelopment): of its dry guitar phrases with one channel the nearest to
// passing read −19.4 dB and 0.098. The reverberant recording nearest to being refused
// reads 0.068 with a residual of −17.8 dB.
//
// Gap. The autocorrelations of the events, whitened, are averaged: the response
// is the same in each, the source is not. The first lag that stands out is a
// reflection, and the gap is not longer than that. This needs a broadband
// source that is not periodic, a ratio above 0 dB and a reflection of a tenth
// of the direct sound. In all other recordings nothing narrows the gap, and
// the interval is the range of plausible rooms (RoomEstimate.GapHeard).
//
// # Intervals
//
// The intervals are meant to hold the true value in 90 % of the cases.
//
//   - DRR and EnergyRatio: ± factor·√(floor² + Spread²) around the energy
//     ratio, with a floor and a factor of their own for one and for two
//     channels. Spread, the part that comes from the recording, is the
//     standard deviation of the common level of step 2. It does not know how
//     far a room is from the model. That part is calibrated: the factor is
//     the 90 % quantile (split conformal) of the errors over the tails or
//     the rooms of a development set of bench, whichever is larger
//     (TestParamsDRRCalibration), so it is right for recordings like those. A
//     median interval is 14 dB wide for one channel and 11 dB for two, of
//     which the Spread alone, at ±1.6 of it, would explain 4 and 3 dB. On the
//     rooms of bench.Grid, some with a DRR far below −10 dB in their band, the
//     intervals hold 73 % of the true values, on its halls 80 %.
//   - Gap: 1 to 16 ms, the range of plausible rooms and not of this one. Only
//     the upper end can come from the recording.
//   - ChannelDelay: the lags at which the coherence reaches 85 % of its
//     largest value. This is not calibrated; it held the true delay of about
//     three in four pairs of the bench. A periodic source leaves several lags.
//
// # Deviations of EstimateRoom from the papers
//
// Habets, Gannot and Cohen (2009) derive an estimator of the late spectral
// variance per STFT bin and frame from the T60 and the DRR, which they take as
// given. Here the DRR is the unknown, the energy is that of octave bands, and
// the source is a set of shapes. Jeub, Nelke, Beaugeant and Vary (2011) and
// Schwarz and Kellermann (2015) estimate the coherent-to-diffuse ratio per bin
// and frame, with the coherence sinc(2πfd/c) of a diffuse field for the known
// spacing d. Here the spacing is not known, the diffuse coherence is taken as 0
// and the low bands are trusted less, and one value is formed over the whole
// recording, because the sum over many bins is what makes the reflections of
// one response cancel. The bias of the coherence estimators at high ratios is
// described by Braun et al. (2018), a paper that was available here only as
// its abstract. The task and its difficulty for one channel are those of the ACE
// challenge (Eaton et al. 2016), whose best single-channel methods were
// trained, and of Mack, Deng and Habets (2020), who train a network that
// estimates masks of the direct and the reverberant part; nothing of that is
// used here.
//
// # Deviations of the T60 estimators from the papers
//
// Wen, Habets and Naylor (2008) fit a line to the log energy of every STFT
// bin over short spans, take the variance of the negative side of the
// distribution of all slopes and map it to the T60 by a polynomial trained on
// speech. (This paper was available here only as Eaton et al. describe it.)
// The variance depends on how much of the recording is decay, hence on the
// source; the position of the mode does not. So the mode replaces the
// variance and the trained mapping, the energy is that of the octave band,
// whose slopes scatter less than those of a bin, and the span follows the
// T60. Eaton, Gaubitch and Naylor (2013) average the bins into Mel bands for
// the same reason, and select slopes by the SNR against noise; here the bands
// are octaves, and the noise is subtracted. Lim, Thomas and Tashev (2015)
// read the decay as a one-sided blur of the spectrogram along time and fit
// its modulation spectrum in frames selected for decay; it is the same model
// of the energy, and nothing of its method is used.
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
//
// EstimateRoom inherits these limits, since it takes the T60 as known. Its own:
// one channel holds little about the DRR, with a median error of 2.3 dB on the
// tails and 3.5 dB in the rooms of the sweep of bench, against 1.1 and 1.9 dB
// for two. Reflections within the first 10 ms merge with the direct sound, so
// the DRR of rooms reads about 1 dB high, and more where it is below −7 dB. A
// noise that fades out cannot be told from noise in a room, in one channel. A
// room whose DRR is above about 8 dB can pass for dry if the source decays on
// its own, or if the source hardly pauses, so that the reverberation is never
// heard alone; so can any room whose T60 or ratio is misread by far, since
// Rest compares with what they predict. In the other direction, a dry source
// all of whose sounds fade at one rate like a room still reads as one, and so,
// rarely, does a dry voice: of 135 dry recordings of two speakers that the
// limits were not chosen on, 13 had a ratio fitted and 2 kept it
// (TestVoiceSpeechReverberant of bench). Rest says little about a short T60 with
// a low ratio, because the energy then lies near the prediction while the
// source plays.
//
// A string and a room are separable where the string shows itself: in a note that is
// stopped or played again while others ring, in partials that fall at different rates,
// or in bands without a common T60. What stays misread: bowed strings that play without a
// pause, where the T60 of the bands agree by chance (4 of 28 dry viol segments of the
// test set, all with one channel, and 5 of 29 of the development set, that had an
// estimate before); a few long notes that hardly overlap, whose undershoot can be as low
// as 0.02; and a held brass tone now and then. The other way round, strings with
// one channel are refused in a room now and then at any DRR (11 of 97 of the test set, most
// of them at 2.5 dB and more), more often in a recording of a few seconds, and mostly if they
// ring several times longer than the room decays (TestStringRefused), where the T60
// read is that of the strings. So are sustained chords with one channel, about one in five of
// those that had an estimate. A mono recording of a room that reaches two channels with a delay and
// a noise of their own reads as two microphones without a room. A caller who knows
// better has deconvolve.Options.Dry.
//
// A delay between the channels beyond 1.7 ms makes the pair read
// as strongly reverberant. The result depends slightly on the level of the
// recording (0.02 to 0.4 dB for a factor of 1000), because EstimateT60 does.
package params
