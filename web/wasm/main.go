//go:build js && wasm

// Command wasm is the WebAssembly module of the browser demo. It converts
// between JavaScript and package internal/webdemo and does nothing else.
//
// It sets one object on globalThis and uses neither document nor window, so that
// it runs in a page and in a worker:
//
//	algoDeconvolve.example()
//	  -> { sampleRate, channels }
//	algoDeconvolve.split({ sampleRate, channels })
//	  -> { sampleRate, direct, ir, preDelay, drr, status, found, bands }
//
// example returns the built-in recording, and split takes any recording: one or two
// channels of equal length, each a Float32Array. direct is a Float32Array, and ir
// holds one per channel, normalised as deconvolve.Result says (definition A of
// docs/research.md §3): the direct path of channel 0 is exactly 1.0 at preDelay[0].
// drr is in dB. bands is an array of { hz, t60, status }, low to high, where t60 (in
// seconds) and status are arrays with one element per channel.
//
// Numbers without a value stay NaN (the T60 of a band without an estimate) or
// Infinity (the DRR without a room); see package webdemo.
//
// Both functions return { error: "..." } instead if anything goes wrong, panics
// included, and can be called again after that. What recover cannot catch ends
// the program: running out of memory, a stack overflow and the other fatal errors of
// the runtime. The call then returns undefined, every later one throws, and the
// module has to be loaded again. An exception that JavaScript throws while Go
// reads a property, from a getter or a proxy, is no panic either: it goes past Go to
// the caller, and later calls work.
package main

import (
	"errors"
	"fmt"
	"math"
	"syscall/js"

	"github.com/cwbudde/algo-deconvolve/internal/webdemo"
)

func main() {
	js.Global().Set("algoDeconvolve", js.ValueOf(map[string]any{
		"example": export(example),
		"split":   export(split),
	}))

	// The functions work only as long as the program runs.
	select {}
}

// export makes a function of JavaScript out of f, which neither an error nor a
// panic leaves other than as { error }.
func export(f func(args []js.Value) (js.Value, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) any {
		out, err := webdemo.Guard(func() (js.Value, error) { return f(args) })
		if err != nil {
			return map[string]any{"error": err.Error()}
		}

		return out
	})
}

func example([]js.Value) (js.Value, error) {
	rec, err := webdemo.Example(2)
	if err != nil {
		return js.Undefined(), err
	}

	return js.ValueOf(map[string]any{
		"sampleRate": rec.SampleRate,
		"channels":   float32Arrays(rec.Channels),
	}), nil
}

func split(args []js.Value) (js.Value, error) {
	rec, err := recording(args)
	if err != nil {
		return js.Undefined(), err
	}

	out, err := webdemo.Split(rec)
	if err != nil {
		return js.Undefined(), err
	}

	return js.ValueOf(map[string]any{
		"sampleRate": out.Split.SampleRate,
		"direct":     float32Array(out.Split.Direct),
		"ir":         float32Arrays(out.Split.IR),
		"preDelay":   array(out.Split.PreDelay),
		"drr":        out.Summary.DRR,
		"status":     out.Summary.Status,
		"found":      out.Summary.Found,
		"bands":      bands(out.Summary.Bands),
	}), nil
}

// recording converts the argument of split. What it does not check itself, such
// as the lengths and the range of the sample rate, deconvolve.Split does.
func recording(args []js.Value) (webdemo.Recording, error) {
	var rec webdemo.Recording

	if len(args) != 1 || args[0].Type() != js.TypeObject {
		return rec, errors.New("split needs one argument, { sampleRate, channels }")
	}

	rate := args[0].Get("sampleRate")
	if rate.Type() != js.TypeNumber || rate.Float() != math.Trunc(rate.Float()) || math.Abs(rate.Float()) > math.MaxInt32 {
		return rec, errors.New("sampleRate must be a whole number in Hz")
	}

	rec.SampleRate = rate.Int()

	channels := args[0].Get("channels")
	if !channels.InstanceOf(js.Global().Get("Array")) {
		return rec, errors.New("channels must be an array of Float32Array")
	}

	// Checked before anything is copied.
	if n := channels.Length(); n != 1 && n != 2 {
		return rec, fmt.Errorf("a recording has one or two channels, not %d", n)
	}

	for c := range channels.Length() {
		x := channels.Index(c)
		if !x.InstanceOf(js.Global().Get("Float32Array")) {
			return rec, fmt.Errorf("channel %d is no Float32Array", c)
		}

		b := make([]byte, x.Get("byteLength").Int())
		js.CopyBytesToGo(b, bytesOf(x))
		rec.Channels = append(rec.Channels, webdemo.DecodeSamples(b))
	}

	return rec, nil
}

// bytesOf returns a Uint8Array on the memory of the typed array x.
func bytesOf(x js.Value) js.Value {
	return js.Global().Get("Uint8Array").New(x.Get("buffer"), x.Get("byteOffset"), x.Get("byteLength"))
}

func float32Array(x []float64) js.Value {
	out := js.Global().Get("Float32Array").New(len(x))
	js.CopyBytesToJS(bytesOf(out), webdemo.EncodeSamples(x))

	return out
}

func float32Arrays(channels [][]float64) []any {
	out := make([]any, len(channels))
	for c, x := range channels {
		out[c] = float32Array(x)
	}

	return out
}

// array returns x as js.ValueOf takes it: an Array in JavaScript.
func array[T any](x []T) []any {
	out := make([]any, len(x))
	for i, v := range x {
		out[i] = v
	}

	return out
}

func bands(x []webdemo.Band) []any {
	out := make([]any, len(x))
	for i, b := range x {
		out[i] = map[string]any{"hz": b.Hz, "t60": array(b.T60), "status": array(b.Status)}
	}

	return out
}
