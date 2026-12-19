// Package bench generates the synthetic ground truth of algo-deconvolve: a dry
// signal s, an impulse response h and the observation y = s * h + v that an
// estimator is given (docs/research.md §7, PLAN item 1.1).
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
// # Scoring
//
// An Estimator turns a Case into an estimate of the dry signal and of the
// impulse response. Run generates a set of scenarios, scores every estimator
// on each with the metrics package of the library and returns one table, to
// be written as text or JSON (PLAN item 1.2). Case.Truth hands the ground
// truth to the scorer for a single case.
//
// # Module
//
// The package is a module of its own, so that algo-acoustics does not become a
// dependency of the library (PLAN, open decisions). It uses the library
// module from the directory above it (the replace directive in go.mod), not a
// released version.
package bench
