// Package webdemo is the engine of the browser demo in web/ (web/README.md): the
// built-in recording, deconvolve.Split step by step so that the page can show how far
// it is, the summary that the page shows, the split as WAV files, the split reduced to
// what the plots show, and the step that turns a panic into an error.
//
// It does not import syscall/js, so that it is compiled and tested on every
// platform. web/wasm converts between its types and those of JavaScript and does
// nothing else.
//
// # Values without an estimate
//
// NaN and +Inf are regular results: a band without a T60 is NaN, the DRR of a
// recording without a room is +Inf. They stay what they are, here and in
// JavaScript, whose numbers hold both and whose structured clone keeps them when a
// result is posted from a worker (JSON would not). The text for them is written
// in one place, web/view.js.
package webdemo
