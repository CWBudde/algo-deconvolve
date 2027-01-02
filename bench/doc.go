// Package bench generates the synthetic ground truth of algo-deconvolve: a dry
// signal s, an impulse response h and the observation y = s * h + v that an
// estimator is given (docs/research.md §7, docs/decisions.md item 1.1).
//
// A Scenario names a dry signal (Dry), an impulse response (PolackIR or
// RoomIR, or none for the dry control) and a noise level; Scenario.Generate
// renders it into a Case. Grid returns the committed set of scenarios and
// ExternalGrid a set on real dry recordings, which exists only where the
// corpus of cmd/corpus has been downloaded. Everything is generated in code
// from seeds: nothing audible is stored, and equal scenarios give equal
// samples.
//
// # Convention
//
// The truth follows definition A of docs/research.md §3. S is the anechoic
// source. H contains the direct path as a unit impulse: 1.0 at sample
// PreDelay[0] of channel 0, with zeros before it. A stereo impulse response
// keeps the level and the delay of channel 1 relative to channel 0. Definition
// B (direct sound plus early reflections) and the wet-only response follow
// from the pair (S, H) by moving the first milliseconds of H.
//
// # Methods
//
// Tails follow Polack's statistical model (J.-D. Polack, 1988; J. A. Moorer,
// 1979): per octave band, noise under an exponential energy envelope. Rooms
// are shoeboxes rendered by algo-acoustics: image sources for the early part
// and a ray-traced energy histogram for the late part. PolackIR and RoomIR
// state where they deviate from the model and from algo-acoustics.
//
// With scattering walls the decay of a room follows Eyring's formula
// (C. F. Eyring, 1930) with the absorption of the air (H. Kuttruff, Room
// Acoustics, 6th ed., 2016, chapter 5), which RoomConfig.EyringT60 computes: in the three
// halls of Grid, of 1.2 s, 2 s and 3 s, the T30 of every octave band from
// 63 Hz to 4 kHz is within 3.7 % of it. The six rooms of docs/decisions.md item 1.1 have
// walls that scatter little and decay more slowly than the formula. The
// rooms of Grid reach a T30 of 0.37 s to 3.02 s at 1 kHz and a DRR of
// −11.5 dB to +7.9 dB.
//
// # Scoring
//
// An Estimator turns a Case into an estimate of the dry signal and of the
// impulse response. Run generates a set of scenarios, scores every estimator
// on each with the metrics package of the library and returns one table, to
// be written as text or JSON (docs/decisions.md item 1.2). Case.Truth hands the ground
// truth to the scorer for a single case.
//
// Three estimators give every score a scale (docs/decisions.md item 1.3). TrivialSplit is
// the floor: ĥ = δ and ŝ = y, what a method scores that does nothing.
// OracleSource is the ceiling of a method that is told the dry signal:
// ŝ = s, and ĥ by Wiener deconvolution of y by s. It is no perfect score:
// where s has no energy, deconvolution cannot recover h, and the noise in y
// stays in ĥ. On Grid it comes close to the truth in every score only for
// the impulse train. For the band-limited dry signals it gets the decay
// times right, but not the NPM, the DRR or the spectra, and the floor can
// score a better NPM and early spectrum than it. OracleParams is the
// ceiling of a parametric method that is told the room: it measures the
// T60 per octave band, the DRR and the pre-delay of the true h with
// metrics.Measure and synthesises ĥ from them with the package synth of the
// library (docs/decisions.md item 2.4), keeping ŝ = y. Its DRR is exact. synth
// calibrates its response against metrics.Measure, so its decay times read
// close to the truth by construction: on Grid, per class and octave band,
// the median error is within 3.9 % and the largest within 12.6 % (63 Hz on
// the tails, 8 kHz in the rooms). The shape of the decay and the spectra are
// those of a generic synthesised tail. A synthesised tail shares no sample
// with the true one, so its NPM is no better than the floor's.
//
// TestParamsT60Criterion and TestParamsT60Guard score the blind T60 estimator
// of package params (docs/decisions.md item 2.1) on Grid and on a second set of 72 tails
// that Grid does not hold. TestParamsT60Fused and TestParamsT60FusedGuard
// score the second estimator and the fusion of the two (docs/decisions.md item 2.2) on the
// same cells. TestParamsDRRCriterion and TestParamsDRRGrid score the blind DRR
// and the blind gap (docs/decisions.md item 2.3) on a sweep of the DRR and on Grid, and
// TestParamsDRRCalibration derives their intervals on a development set.
//
// Split is the first blind estimator of both ŝ and ĥ, deconvolve.Split of the
// library (docs/decisions.md item 2.5). TestSplitCriterion scores its ŝ on Grid against
// TrivialSplit and against the same suppression told the true room,
// TestSplitScores its ĥ next to the baselines, and TestSplitDevelopment compares
// its settings on the development set.
//
// WPE is the estimator of package wpe of the library, a second suppression of the
// late reverberation that needs no room estimate (docs/decisions.md item 4.1).
// TestWPECriterion scores its ŝ on Grid next to that of Split, and
// TestWPEDevelopment compares its settings on the development set.
//
// WPESubtract is the second estimator of that package, the weighted prediction error
// method for one channel or several, which subtracts the prediction (docs/decisions.md item 4.2).
// TestWPESubtractCriterion scores its ŝ on Grid next to those of WPE and Split,
// TestWPESustain measures with MeasureSustain what held chords lose of the source and of
// their late reverberation, and
// TestWPESubtractDevelopment compares its settings on the development set.
// TestWPELongFrame compares a longer frame with it at an equal reduction of the late
// reverberation, on the chords of Grid and on those in the 14 rooms of stereoRooms, a set for methods
// with two channels that is not part of Grid (docs/decisions.md item 4.3).
//
// TestSplitSubtractCriterion scores Split with wpe.Subtract as an option on the same rooms, next to
// Split without it (docs/decisions.md item 4.6). With ALGO_DECONVOLVE_CALIBRATE=1 it does so
// for Subtract alone and for the longer frame too, and the other tests of that name run: on held
// chords, on the two-channel recordings of Grid and of the development set, on dry ones, and
// on the real binaural recordings of DIFFRIR.
//
// Informed is the estimator that is told the dry signal, informed.Estimate of the library
// (docs/decisions.md item 4.5): what OracleSource does, without the power of the noise and with the steps
// that make an impulse response of it. TestInformedGrid scores its ĥ on Grid next to that of Split and to
// plain Wiener deconvolution, TestInformedBursts with a second sound in the recording, and
// TestInformedReal on the real recordings of DIFFRIR against the measured response. A part of
// Grid that was fixed before the first run is scored always, and all of it with
// ALGO_DECONVOLVE_CALIBRATE=1. TestInformedDevelopment compares its settings on the development set.
// TestInformedDrift, TestInformedDriftBursts, TestInformedDriftReal and TestInformedDriftDevelopment do
// the same for a dry signal that one clock played and another one recorded (docs/decisions.md item
// 4.7). The drift is put into the recording by a conversion that shares nothing with the one that
// takes it out.
//
// Joint is the blind estimator of package joint of the library (PLAN.md item 5.1): a source of a few
// spectra in a room whose energy per third octave is read from the recording. TestJointCriterion
// scores its ŝ and ĥ on Grid next to those of Split: a part that was fixed before the first run always,
// and all of it with ALGO_DECONVOLVE_CALIBRATE=1. TestJointDevelopment compares its settings, the two forms of the
// cost among them, on the development set, TestJointSubtractDevelopment puts wpe.Subtract before it,
// TestJointDry runs it on dry voices and strings that read as a room, and TestJointReal on the real
// recordings of DIFFRIR.
//
// Voice is a synthetic voice, a dry source of its own next to those of Dry and
// not part of DryKinds or Grid (docs/decisions.md item 2.6). TestVoiceCriterion and
// TestVoiceSpeech check that a dry voice, synthetic or read by a person, does not
// read as a room and that one in a room does; TestVoiceDevelopment shows how the
// limits of package params against it were chosen, and TestVoiceStability how
// steady the decision is.
//
// # Module
//
// The package is a module of its own, so that algo-acoustics does not become a
// dependency of the library (docs/decisions.md, General). It uses the library
// module from the directory above it (the replace directive in go.mod), not a
// released version.
package bench
