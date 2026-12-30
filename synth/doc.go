// Package synth synthesises a room impulse response from a few parameters:
// a reverberation time per octave band, a direct-to-reverberant ratio and a
// pre-delay (docs/decisions.md item 2.4, docs/research.md §5.1). It is the synthesis half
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
// The bands are the third-octave bands of algo-dsp/dsp/filter/bank
// (Butterworth filters of order 4) that tile the octave bands of Bands, three
// per octave band (at 48 kHz the 24 bands from 50 Hz to 10 kHz, from the
// lower edge of the 63 Hz band, 44.668 Hz, to the upper edge of the 8 kHz
// band, 11220.18 Hz), plus a lowpass of the same order at the lower edge and
// a highpass at the upper edge. So the response covers 0 Hz to half the
// sample rate, and the two outer bands decay with the T60 of the outer
// octave bands. A response for a convolution reverb should not stop at
// 11.2 kHz; at 48 kHz the highpass band holds more than half the energy at
// the start of a white tail. ResolutionOctave synthesises in the octave
// bands of Bands instead, which is the construction before the third-octave
// bands: without calibration it gives the same samples as that
// construction.
//
// # Interpolation
//
// Params.T60 holds one value per octave band. The T60 of a third-octave
// band is interpolated linearly in log T60 over log frequency between the
// centres of the two octave bands around its centre: the middle band of an
// octave takes the octave value, the band below it lies two thirds of the
// way from the octave value below, the band above it a third of the way to
// the octave value above. Below the lowest and above the highest octave
// centre the outer octave value is held. In a room the decay time changes
// smoothly with the frequency; with one T60 per octave band it steps at the
// band edges, and the late part of the decay of a band is taken over by the
// slowest decay inside and next to it. Over the profiles of the tests (20
// seeds) the interpolation alone does not lower the error of the reading in
// most bands: it moves the reading of a band towards its neighbours, and in
// the low bands of short decays it raises the scatter (63 Hz of a decay of
// 0.3 s: 37 % at most, against 19 % with octave bands), since the analysis
// band then holds three independent narrow carriers that beat against each
// other. What it gives is a decay curve without steps, which the
// calibration can make read the target: with octave bands the reading of a
// band whose neighbour decays more slowly does not follow its own envelope
// (docs/decisions.md item 1.7), and a calibration on octave bands did not converge there.
//
// The third-octave filters of order 4 overlap far more than the octave
// filters: three of them together pass 0.73 dB more power of a white noise
// than the octave band they tile (at 48 kHz, from 63 Hz to 1 kHz; less near
// half the sample rate). Each group of three is scaled to the power of its
// octave band, so that the tail starts as white as with octave bands.
//
// # Calibration
//
// The T60 of a band in Params is the decay time that metrics.Measure reads
// from the response (the noise-compensated T30, else T20, of the octave
// band), not the time constant of an envelope. After the first synthesis of
// a channel, each calibration pass reads the response with metrics.Measure
// with its default options, multiplies the T60 asked of every octave band
// by the target over the reading, and synthesises again with the same
// carriers, so that only the envelopes change. A band keeps its value where
// the reading is not a positive finite number or carries the mark of the
// octave filter (metrics.BandMeasurement.T60FilterLimited). The value asked
// of a band stays within 0.5 to 2 times its target: in the band of a step
// between neighbours the reading rises as the value falls (see below), and
// without the bound the value fell to 0.05 of the target in four passes.
// The channels are calibrated each from its own reading. Two passes is the
// default (Options.Calibration); IR.T60 holds the values the response was
// made from and IR.Passes the passes applied. A pass whose synthesis would
// make a sample reach the direct path (ErrPeak) ends the calibration with
// the values of the pass before, so a calibrated synthesis does not fail
// where the first synthesis succeeds; IR.Passes then says so.
//
// The passes are measured on responses long enough for twice the longest
// T60 of Params (the bound), and the response that Synthesize returns is as
// long as its longest calibrated T60 needs, but not shorter than Params
// needs: a band asked for a longer T60 than the longest of Params would
// otherwise be cut before it has decayed by DecayDB, and its reading can
// fail (a flat T60 of 0.3 s asked 0.42 s of its 63 Hz band, cut after
// 43 dB, and the reading of that band was NaN).
//
// The calibration ties the response to one way of reading a decay time,
// that of metrics.Measure, which is the definition of Params.T60: another
// analysis (other band filters, a fit over another range) reads other
// values from the same response. Over the profiles of the tests at a DRR of
// 0 dB (flat T60 of 0.3 to 3 s, the tilted profile of bench.Grid; 20 seeds,
// both tails) the reading after two passes lies within 8.6 % of the target
// in every band, with medians within 1 %. Where the decay time steps between
// neighbouring bands, the band of the step is out of reach: a band of 0.3 s
// next to bands of 0.6 s reads 73 to 84 % long after two passes, longer
// than without calibration (47 to 70 %), because the octave filter of the
// analysis passes the slower neighbour, whose decay sets the reading
// whatever is asked of the band.
//
// Neither the interpolation, the gain of the third-octave bands nor the
// calibration is in Moorer (1979), Polack (1988) or Välimäki et al. (2017);
// they are choices of this package.
//
// # Carriers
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
// periods of the centre of the band, so that the energy of a band follows
// the exponential more closely than that of a stationary noise does. A
// decaying noise is one realisation of a random process, and in a narrow
// band of a short decay it has few independent values: with octave bands
// and no calibration, the 63 Hz octave of a decay of 0.3 s read a T60 in
// measure/ir up to 46 % off with the plain carrier (CarrierPlain) and up to
// 30 % with the equalised one (noise tail, 40 seeds). A carrier of constant
// envelope, such as a sinusoid per band, reads within 1 %, but it is tonal;
// a band signal whose envelope is flattened by iteration reads no better
// than the equaliser once the analysis filters it again. For a third-octave
// band the window of four periods is shorter than the correlation time of
// its carrier (about 4.3 periods), so the equaliser flattens its envelope
// almost completely. A window of twelve periods, about as many correlation
// times as four periods are for an octave band, was measured over the
// profiles of the tests (20 seeds, two passes): it is neither better nor
// worse overall, lowering the largest error in some rows (noise tail, 0.3 s:
// 8.1 % to 6.9 %; tilted: 5.5 % to 2.8 %) and raising it in others (velvet
// tail, 0.6 s: 4.6 % to 7.5 %), so the window stays four periods. The power to which a band is equalised is
// that of its filter for a white noise, a third of that of an octave band
// for a third-octave band, so the white start holds per band.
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
// One T60 per octave band and an exponential decay per synthesis band: dark
// velvet noise and the non-exponential decays it models (J. Fagerström,
// S. J. Schlecht, V. Välimäki, 2024) are not implemented, nor are a double
// slope, a decay that changes its spectrum other than through the
// interpolated T60, or modulation.
//
// # Randomness
//
// All randomness comes from dsp/signal generators whose seeds are derived
// from Options.Seed, the channel and the band; there is no global random
// source. Equal parameters, options and seeds give equal samples on one
// platform. The calibration draws nothing: its passes reuse the carriers of
// the first synthesis.
package synth
