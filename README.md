# algo-deconvolve

Blind deconvolution of reverberant audio in Go. A recording made in a room goes
in. Two things come out: the **direct sound** (the recording with the room
removed) and an **impulse response** that a convolution reverb can load to put any
other dry signal into the same space.

**Try it in the browser**: <https://cwbudde.github.io/algo-deconvolve/>

**Module**: `github.com/cwbudde/algo-deconvolve`

> **Status: research.** `deconvolve.Split` splits a recording of one source with
> one or two channels end to end, by the parametric layer: it estimates the room,
> attenuates the late reverberation and synthesises an impulse response with the
> estimated parameters. The effect on the direct sound is still small: on the 85
> scenarios of the bench with a sparse source and a direct-to-reverberant ratio
> below 5 dB, the SI-SDR rises in 82, by 1.1 dB in the median, and in a hall
> where the recording hardly correlates with the source it can fall.
> Recordings without a room estimate, such as dry ones and most held chords, come
> back unchanged. The parts:
> [dereverb/](dereverb/doc.go) suppresses the late reverberation from `T60` and
> `DRR` by a gain per frequency and frame (Habets 2009, Lebart 2001);
> [wpe/](wpe/doc.go) does the same without a room estimate, from what delayed
> linear prediction finds in the recording itself (Kinoshita 2009): a baseline that
> is not part of `Split` and also lowers held tones and dry recordings; its
> `wpe.Subtract` is the weighted prediction error method for one or more channels
> (Nakatani 2010, Jukić 2015), which pays with two channels of one room and removes a tone
> that is held to the end of the recording; `Split` runs it before the suppression if
> `Options.Subtract` is set;
> [params/](params/doc.go) estimates the `T60` per octave band from one
> channel of a recording, by a maximum-likelihood fit of its free decays
> (Ratnam 2003, Löllmann 2010, Kendrick 2008) and, independently, from the
> distribution of the slopes of its energy (Wen 2008, Eaton 2013), and fuses
> the two with a confidence value from their agreement
> (`params.EstimateT60Fused`). `params.EstimateRoom` adds the `DRR`, the gap
> before the first reflection and the delay between two channels, each with
> an interval (Habets 2009; for stereo also the coherence, Jeub 2011).
> [synth/](synth/doc.go) synthesises
> an impulse response from a `T60` per octave band, a `DRR` and a pre-delay
> (band-filtered noise or velvet noise, a generic sparse early part, mono or
> decorrelated stereo, direct path 1.0 at the pre-delay).
> [joint/](joint/doc.go) models the recording as a source of a few spectra in a room whose energy per
> third octave is read from the recording (Mohammadiha & Doclo 2016): on the same 85 scenarios the
> SI-SDR rises by 2.4 dB in the synthetic tails and 1.8 dB in the rooms, where `Split` gains 0.9 and
> 1.1 dB, but on 28 real recordings of music it is no better than `Split`. It is a package of its
> own and not part of `Split`;
> [informed/](informed/doc.go) is for the case where the dry signal is at hand:
> `informed.Estimate` finds it in the recording and returns the measured impulse
> response, robust against other sounds in the room (Lee 2025) and against a drift between the
> clocks of two devices, with a synthetic decay below the noise. What else exists is
> the bench that every estimator will be scored by: the synthetic ground truth in
> [bench/](bench/doc.go) (dry signals, impulse responses and their noisy
> convolution, generated from seeds; Polack tails of 0.3 s to 3 s and
> ray-traced rooms with a `T30` of 0.37 s to 3.02 s at 1 kHz and a `DRR` of
> −11.5 dB to +7.9 dB), the scorer in [metrics/](metrics/doc.go)
> (errors of `T60`, EDT, `DRR`, `C50` and `C80` with a mark for decay times
> that are those of the octave filter, distances of the decay curve, the
> waveform and the spectrum of the impulse response, the latter also smoothed
> in octaves, NPM, `DRR` and the spectral distances also restricted to the
> band that the source excites, SI-SDR of the direct
> sound, re-synthesis error; one table with a row per estimator and scenario, as text
> and JSON, filled by `bench.Run`), the floor and two ceilings of every score
> (`bench.TrivialSplit`, ĥ = δ and ŝ = y; `bench.OracleSource`, ĥ by
> deconvolution of y by the true source; `bench.OracleParams`, ĥ synthesised
> by `synth` from the true `T60` per band and `DRR`) and the downloader for real
> recordings in `cmd/corpus`. The literature review, the theory and the recommended approach
> are in [docs/research.md](docs/research.md); what was decided and why is in
> [docs/decisions.md](docs/decisions.md), and open work in [PLAN.md](PLAN.md).

## Example

```go
// recording is [][]float64, one or two channels of equal length.
res, err := deconvolve.Split(recording, 48000, deconvolve.Options{})
if err != nil {
	return err
}

fmt.Println(res.Room.Status, res.DRR) // why there is no room, or its ratio in dB

direct := res.Direct // ŝ, on the time axis of channel 0
ir := res.IR         // ĥ per channel; ir[0][res.PreDelay[0]] == 1
```

`Options.Dereverb.Amount` sets how much of the reverberation is attenuated, from
0 (the recording as it is) to 1 (the default). `deconvolve.SplitRoom` splits
again with other options without estimating the room again. `Options.Dry`
says that a recording holds no room: a string instrument that rings on can read as
one, and with this option it comes back unchanged, with a unit impulse.

For two channels, `Options.Subtract: &wpe.SubtractOptions{}` subtracts what can be predicted
of the late reverberation from the past of both before the rest is attenuated. On 95
synthetic recordings of sparse sources in 14 rooms the SI-SDR of the direct sound then rises by
3.2 dB in the median instead of 1.2 dB, and on 28 real ones by 1.7 dB instead of 0.8 dB. It is off by
default because held chords lose more of the chord with it: 9.4 dB instead of 4.4 dB in the
median. It has no effect with one channel, without a room estimate or with `Options.Dry`. The
[package comment](doc.go) has the details, and a setting that is gentler to chords.

## Browser demo

<https://cwbudde.github.io/algo-deconvolve/> runs the library, compiled to
WebAssembly, on an audio file of yours or on a built-in synthetic recording. It shows
the estimated room, plays the direct sound, the direct sound in the estimated room and
what was removed next to the recording, puts another dry file into that room, and offers
the direct sound and the impulse response as WAV files. The recording stays in the
browser: nothing is uploaded. It takes one or two channels of up to 3 minutes at 48 kHz.

`just web-demo` builds the page and serves it at <http://127.0.0.1:8790>; this needs Go
and Python 3. Every push to `main` publishes it once its browser test has passed. See
[web/README.md](web/README.md).

## The problem in one paragraph

A recording is `y = s * h + v`: the dry source `s` convolved with the room's
impulse response `h`, plus noise. Recovering both from `y` alone is ill-posed:
any filter can be moved from one factor to the other (docs/research.md §1.2).
`algo-deconvolve` therefore returns the most plausible split under explicit
priors: a unit direct path, an exponentially decaying late tail per frequency
band, and a temporally sparse source. With stereo recordings of a real room the
early part becomes identifiable from the cross-relation between the channels.

## Planned layers

1. Parametric room estimation (`T60(f)`, `DRR`, pre-delay) and a synthesised IR.
2. Linear-prediction dereverberation (WPE) and a "pseudo-intrusive" IR.
3. Joint refinement with a subband decay operator and an NMF source prior: package `joint` has the source and one
   energy per third octave.
4. Stereo refinement of the early reflections from the cross-relation.
5. An informed mode for the case where the dry signal is known: package `informed`.

Built on [algo-fft](https://github.com/cwbudde/algo-fft),
[algo-dsp](https://github.com/cwbudde/algo-dsp),
[algo-vecmath](https://github.com/cwbudde/algo-vecmath),
[algo-mixedphase](https://github.com/cwbudde/algo-mixedphase) and, for
ground-truth test IRs, [algo-acoustics](https://github.com/cwbudde/algo-acoustics).
docs/research.md §9.1 lists what each one provides and what is still missing.

## Licence

MIT. See [LICENSE](LICENSE).
