//go:build !race

package wpe

// raceDetector reports whether the race detector is on, which changes the last bits of results.
const raceDetector = false
