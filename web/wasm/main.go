//go:build js && wasm

// Command wasm is the WebAssembly module of the browser demo. It converts
// between JavaScript and package internal/webdemo and does nothing else.
//
// It sets one object on globalThis and uses neither document nor window, so that
// it runs in a page and in a worker:
//
//	algoDeconvolve.example()
//	  -> { sampleRate, channels, builtIn }
//	algoDeconvolve.split({ sampleRate, channels, builtIn }, { dry, amount }, onStage)
//	  -> { sampleRate, direct, ir, preDelay, drr, status, found, bands, files, plots, sound, truth }
//	algoDeconvolve.audition({ sampleRate, channels }, { sampleRate, channels })
//	  -> { sampleRate, dry, inRoom, gain }
//
// example returns the built-in recording, and split takes any recording: one or two
// channels of equal length, each a Float32Array. direct is a Float32Array, and ir
// holds one per channel, normalised as deconvolve.Result says (definition A of
// docs/research.md §3): the direct path of channel 0 is exactly 1.0 at preDelay[0].
// drr is in dB. bands is an array of { hz, t60, decays, distribution, status }, low to
// high, whose fields but hz are arrays with one element per channel: t60 is in seconds,
// and so are the two estimates that it comes from (webdemo.Band). files holds WAV
// files, each a Uint8Array: direct, ir and, if a room was taken out, irWet, which is ir
// with its direct paths set to 0 (webdemo.Files).
//
// plots holds what the page draws (webdemo.Plots, where each number is explained), with
// every array of numbers a Float32Array:
//
//	{ seconds, peak, recording, grid, direct, response }
//	recording: [{ min, max, levels }], one per channel; direct is one such object
//	grid: { columns, rows, step, low, high, range }
//	response: { seconds, levelStep, decayStep, floor, channels: [{ levels, decay }] }
//
// where decay is an array with one curve per band. Without a room there is neither
// direct nor response. truth is { t60, channels }, with t60 per band and channels as in
// response. It is there only if a room was taken out and builtIn is true, by which the
// caller says that the recording is the one of example; with another one that is an
// error.
//
// sound holds what the page plays besides the recording and direct (webdemo.Sound):
// { inRoom, removed, gain }, with a Float32Array per channel in inRoom and one in
// removed. Without a room there is only gain.
//
// audition puts the first channel of a file, its first argument, into the room whose
// impulse responses are the channels of the second one, as split returns them in ir
// (webdemo.Audition). dry is a Float32Array at the sample rate of the room, and inRoom
// holds one per channel of the room. gain is that of webdemo.Sound: no signal here is
// scaled by it.
//
// The second and the third argument of split, and both fields of the second, can be
// left out. dry is deconvolve.Options.Dry and amount, from 0 to 1, is
// dereverb.Options.Amount. onStage is called during the call with the name of each
// stage as it starts: "room", "split", "files" and "plots" (webdemo.Stage). If it throws, the
// split ends with an error.
//
// Numbers without a value stay NaN (the T60 of a band without an estimate) or
// Infinity (the DRR without a room); see package webdemo.
//
// All functions return { error: "..." } instead if anything goes wrong, panics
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
	"runtime"
	"syscall/js"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/internal/webdemo"
)

func main() {
	js.Global().Set("algoDeconvolve", js.ValueOf(map[string]any{
		"example":  export(example),
		"split":    export(split),
		"audition": export(audition),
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
		"builtIn":    true,
	}), nil
}

func split(args []js.Value) (js.Value, error) {
	rec, err := recording(args, 0)
	if err != nil {
		return js.Undefined(), err
	}

	opts, err := options(args)
	if err != nil {
		return js.Undefined(), err
	}

	progress, err := onStage(args)
	if err != nil {
		return js.Undefined(), err
	}

	out, err := webdemo.Split(rec, opts, progress)
	if err != nil {
		return js.Undefined(), err
	}

	if progress != nil {
		progress(webdemo.StagePlots)
	}

	var truth *webdemo.Truth

	if args[0].Get("builtIn").Truthy() {
		truth, err = webdemo.ExampleTruth(rec)
		if err != nil {
			return js.Undefined(), err
		}
	}

	p, err := webdemo.Plot(rec, out.Split, truth)
	if err != nil {
		return js.Undefined(), err
	}

	// What is garbage by now makes room for the signals to come. Without this the memory
	// of the module, which never shrinks, grows by 14 % for a recording of 3 minutes.
	runtime.GC()

	s, err := webdemo.Listen(rec, out.Split)
	if err != nil {
		return js.Undefined(), err
	}

	result := map[string]any{
		"sampleRate": out.Split.SampleRate,
		"direct":     float32Array(out.Split.Direct),
		"ir":         float32Arrays(out.Split.IR),
		"preDelay":   array(out.Split.PreDelay),
		"drr":        out.Summary.DRR,
		"status":     out.Summary.Status,
		"found":      out.Summary.Found,
		"bands":      bands(out.Summary.Bands),
		"files":      files(out.Files),
		"plots":      plots(p),
		"sound":      sound(s),
	}

	if p.Truth != nil {
		result["truth"] = map[string]any{"t60": array(truth.T60), "channels": responses(p.Truth)}
	}

	return js.ValueOf(result), nil
}

func audition(args []js.Value) (js.Value, error) {
	file, err := recording(args, 0)
	if err != nil {
		return js.Undefined(), err
	}

	room, err := recording(args, 1)
	if err != nil {
		return js.Undefined(), err
	}

	out, err := webdemo.Audition(file, room)
	if err != nil {
		return js.Undefined(), err
	}

	return js.ValueOf(map[string]any{
		"sampleRate": room.SampleRate,
		"dry":        float32Array(out.Dry),
		"inRoom":     float32Arrays(out.InRoom),
		"gain":       out.Gain,
	}), nil
}

// recording converts argument i, a recording or a room. What it does not check itself,
// such as the lengths and the range of the sample rate, deconvolve.Split and
// webdemo.Audition do.
func recording(args []js.Value, i int) (webdemo.Recording, error) {
	var rec webdemo.Recording

	if len(args) <= i || args[i].Type() != js.TypeObject {
		return rec, fmt.Errorf("argument %d must be { sampleRate, channels }", i+1)
	}

	rate := args[i].Get("sampleRate")
	if rate.Type() != js.TypeNumber || rate.Float() != math.Trunc(rate.Float()) || math.Abs(rate.Float()) > math.MaxInt32 {
		return rec, errors.New("sampleRate must be a whole number in Hz")
	}

	rec.SampleRate = rate.Int()

	channels := args[i].Get("channels")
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

// options converts the second argument of split. The range of amount is checked by
// deconvolve.SplitRoom.
func options(args []js.Value) (deconvolve.Options, error) {
	var opts deconvolve.Options

	if len(args) < 2 || args[1].IsUndefined() {
		return opts, nil
	}

	if args[1].Type() != js.TypeObject {
		return opts, errors.New("the options must be an object, { dry, amount }")
	}

	switch dry := args[1].Get("dry"); dry.Type() {
	case js.TypeUndefined:
	case js.TypeBoolean:
		opts.Dry = dry.Bool()
	default:
		return opts, errors.New("dry must be true or false")
	}

	switch amount := args[1].Get("amount"); amount.Type() {
	case js.TypeUndefined:
	case js.TypeNumber:
		v := amount.Float()
		opts.Dereverb.Amount = &v
	default:
		return opts, errors.New("amount must be a number")
	}

	return opts, nil
}

// onStage converts the third argument of split. An exception in the function of
// JavaScript is a panic here, which export makes an error of.
func onStage(args []js.Value) (func(webdemo.Stage), error) {
	if len(args) < 3 || args[2].IsUndefined() {
		return nil, nil
	}

	if args[2].Type() != js.TypeFunction {
		return nil, errors.New("onStage must be a function")
	}

	return func(s webdemo.Stage) { args[2].Invoke(string(s)) }, nil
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

func uint8Array(b []byte) js.Value {
	out := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(out, b)

	return out
}

func files(f webdemo.Files) map[string]any {
	out := map[string]any{"direct": uint8Array(f.Direct), "ir": uint8Array(f.IR)}
	if f.IRWet != nil {
		out["irWet"] = uint8Array(f.IRWet)
	}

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
		out[i] = map[string]any{
			"hz": b.Hz, "t60": array(b.T60), "decays": array(b.Decays),
			"distribution": array(b.Distribution), "status": array(b.Status),
		}
	}

	return out
}

func plots(p *webdemo.Plots) map[string]any {
	recording := make([]any, len(p.Recording))
	for c, s := range p.Recording {
		recording[c] = signal(s)
	}

	out := map[string]any{
		"seconds":   p.Seconds,
		"peak":      p.Peak,
		"recording": recording,
		"grid": map[string]any{
			"columns": p.Grid.Columns, "rows": p.Grid.Rows, "step": p.Grid.Step,
			"low": p.Grid.LowHz, "high": p.Grid.HighHz, "range": p.Grid.RangeDB,
		},
	}

	if p.Direct != nil {
		out["direct"] = signal(*p.Direct)
		out["response"] = map[string]any{
			"seconds": p.ResponseSeconds, "levelStep": p.LevelStep, "decayStep": p.DecayStep,
			"floor": webdemo.ResponseFloorDB, "channels": responses(p.Estimate),
		}
	}

	return out
}

func sound(s *webdemo.Sound) map[string]any {
	out := map[string]any{"gain": s.Gain}
	if s.InRoom != nil {
		out["inRoom"] = float32Arrays(s.InRoom)
		out["removed"] = float32Array(s.Removed)
	}

	return out
}

func signal(s webdemo.Signal) map[string]any {
	return map[string]any{"min": float32Array(s.Min), "max": float32Array(s.Max), "levels": float32Array(s.Levels)}
}

func responses(x []webdemo.Response) []any {
	out := make([]any, len(x))
	for c, r := range x {
		out[c] = map[string]any{"levels": float32Array(r.Levels), "decay": float32Arrays(r.Decay)}
	}

	return out
}
