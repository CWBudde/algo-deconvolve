# Browser demo

A page that splits a recording of the user, or a short synthetic one, with the
library compiled to WebAssembly, plays and plots the result and offers it as WAV files.
It also puts another dry file of the user into the estimated room. All files stay in the
browser: nothing is uploaded. Plain HTML, CSS and ES modules: no framework, no bundler,
nothing from npm in the page and nothing loaded from another host.

The page of `main` is at <https://cwbudde.github.io/algo-deconvolve/>.

## Run

```bash
just web-demo        # builds, then serves http://127.0.0.1:8790
just web-demo 9000   # on another port
```

This needs Go and Python 3. The page has to come from a server; it does not work
from `file://`.

## Test

```bash
just web-install   # once: npm ci and the Chromium of Playwright
just web-check     # web-vet, web-lint and web-test; part of just ci
```

- `web-vet` runs `go vet` and golangci-lint for `js/wasm`. The checks of the
  library leave out `web/wasm`, which is behind a build constraint.
- `web-lint` runs eslint. The formatting is that of `just fmt` (treefmt with
  prettier), so npm installs no second prettier.
- `web-test` builds the module and runs `web/test/*.spec.js` in Chromium. Its
  server uses port 8791 and fails if something else is on it. The tests make their
  audio files themselves, and compare the page with the same module run in node. What
  is heard they compare sample by sample: the page gets an `AudioContext` that renders
  offline (`test/listen.js`). One test plays in a real one, into the fake sound device of
  Chromium, so that no test makes a sound.
- `go test ./internal/webdemo ./internal/wavfile` tests the engine and the WAV files
  without a browser.

## Deployment

`.github/workflows/pages.yml` publishes the page to GitHub Pages on every push to
`main`, after `test-web.yml` has passed. It copies `index.html` and the `*.css`, `*.js`
and `*.wasm` of this directory, not its subdirectories: a file of another kind or place
that the page loads has to be added there.

## Files

| File                       | What it does                                                                  |
| -------------------------- | ----------------------------------------------------------------------------- |
| `index.html`, `styles.css` | The page                                                                      |
| `app.js`                   | The controls and the order of the states; one thing at a time                 |
| `recording.js`             | Opens an audio file: header, limit, decoding, messages                        |
| `engine.js`                | Compiles the module and runs each call in a worker of its own                 |
| `worker.js`                | The worker: one call of the module, its stages and its result                 |
| `view.js`                  | Writes recording and result into the page, with words for NaN                 |
| `sound.js`                 | The two comparisons that can be heard, and what the channel does to them      |
| `player.js`                | Plays the signals of a comparison: play, pause, switch, move, one gain        |
| `plots.js`                 | What each plot shows, and the controls for channel and band                   |
| `canvas.js`                | Draws axes, lines, waveforms and spectrograms on a canvas                     |
| `wasm/main.go`             | Converts between JavaScript and Go; its comment lists the API                 |
| `../internal/webdemo`      | The engine: built-in recording, split by stages, summary, files, plots, sound |
| `../internal/wavfile`      | Writes WAV files of 32-bit float samples                                      |
| `build-wasm.sh`            | Builds the two files below, both ignored by git                               |
| `algo_deconvolve.wasm`     | The module: 6.6 MB, 1.8 MB gzipped                                            |
| `wasm_exec.js`             | The support code of the Go release that built the module                      |

`worker.js` is a module worker. `wasm_exec.js` is a classic script, but all it does is
to set a global, so that `import` loads it as well.

Go code that runs cannot be interrupted from outside, so Cancel ends the worker. Every
split and every audition gets a new one, which takes some 40 ms because the module is compiled only once.
That way no late result, no stopped engine and no memory of an earlier split is left:
the memory of a WebAssembly module never shrinks.

## What the page shows

- **The recording**: the built-in one, 4 s of noise bursts at 24 kHz in a synthetic
  room with two channels (`webdemo.Example`), or an audio file, opened or dropped.
  Its name, length, sample rate and channels are shown.
- **Two options**: `Options.Dry` and `Options.Dereverb.Amount`. As they stand at first,
  the page returns what `Split` returns with the zero value of `Options`. Another
  option or recording removes the result from the page.
- **Progress** by stage, as `EstimateRoom` and `SplitRoom` start, with the time so far.
  There is no percentage because the library does not give one.
- **The room**: the status of the estimate (`Room.Status`), the direct-to-reverberant
  ratio of the impulse response (`Result.DRR`) and the reverberation time per octave
  band and channel (`Room.T60`). A band without a `T60` says why. Without a room, or
  with `Dry`, the page says only that: single bands can have a `T60` then, but not that
  of a room.
- **Plots**, drawn on canvases in the colours of `styles.css`, for one channel at a time.
  The engine reduces every signal to about the size of its plot (`webdemo.Plot`):

| Plot               | What is drawn                                                                                                                                                                                                                                                                                                         |
| ------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `T60(f)`           | `FusedBand.T60` per octave band, with a bar between the two estimates that it comes from, `Decays.T60` and `Distribution.T60`. Their agreement is no confidence interval. A hollow point has only one of the two                                                                                                      |
| Energy decay curve | The Schroeder integral of `Result.IR` in one octave band, from the direct path on, with the filters that `metrics` uses. Both channels of `Result.IR` decay with the mean `T60` of the two, and a band without a `T60` with that of its neighbours, so a curve need not fall as fast as the table says of its channel |
| Impulse response   | The largest magnitude of `Result.IR` per column in dB, because its tail is some 30 dB below the direct path. Time 0 is the direct path                                                                                                                                                                                |
| Waveforms          | The smallest and the largest sample per column of the recording and of `Result.Direct`, on the same axes                                                                                                                                                                                                              |
| Spectrograms       | The same two signals over a logarithmic frequency axis up to half the sample rate, from frames of 83 to 167 ms. Both have the same colours, over 80 dB below the loudest spot                                                                                                                                         |

For the built-in recording the room is known: its impulse response, the decay curves of
that and the `T60` that it was made with are drawn over the estimate. Without a room, or
with `Dry`, there are only the waveform and the spectrogram of the recording.

- **Sound**: see below.
- **Downloads**, WAV files of 32-bit float samples, neither clipped nor scaled:

| File           | Content                                                                                                                                |
| -------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `…-direct.wav` | `Result.Direct`                                                                                                                        |
| `…-ir.wav`     | `Result.IR`: the direct path of channel 1 of the file is 1.0 at `PreDelay[0]`                                                          |
| `…-ir-wet.wav` | The same with the direct path of every channel set to 0, for a reverb on a send. Not offered without a room, where it would be silence |

The built-in recording takes 1.1 s in Chromium (Apple M5 Pro, Go 1.27.1).

## What the page plays

One signal at a time, for the channel that is chosen above the plots. The engine computes
the samples (`webdemo.Listen`), and the page plays them with Web Audio at the sample rate
of the recording.

| Signal                                 | What it is                                                                       |
| -------------------------------------- | -------------------------------------------------------------------------------- |
| The recording                          | `y`                                                                              |
| The direct sound                       | `Result.Direct`                                                                  |
| The direct sound in the estimated room | `Result.Direct * Result.IR[c]`, on the time axis of the recording, tail included |
| What was removed                       | `y − Result.Direct`, for channel 1 only                                          |

- **One time axis.** Another signal, or another channel, goes on at the same position,
  with a linear fade of 10 ms that begins some 50 ms after the click (130 ms at 3 kHz).
  All signals last as long as the longest one, which is that in the room: the others end
  with silence.
- **True levels.** Nothing is normalised and the loudness is not matched. Only if a sample
  of any of the four signals, in either channel, is beyond ±1, all of them are played with
  one common gain that brings the largest sample to 1. The page gives that gain in dB.
  Otherwise it is exactly 1. The downloads are never scaled.
- **Channel 2 has no "what was removed".** The direct sound is taken from channel 1, so
  that in channel 2 the rest is mostly the difference between the channels: on the built-in
  recording it is −1.4 dB relative to `y`, against −9.8 dB in channel 1. If it is
  being played when the channel is switched, the page goes on with the recording.
- **`y − Direct * IR` is left out** (docs/decisions.md item 3.3). The tail of the impulse
  response is noise with the right decay and not the true response, so that this rest says
  nothing about the split: on the built-in recording it is −2.4 dB relative to `y` in
  channel 1 and +0.8 dB in channel 2.
- **An `AudioContext` exists only while something plays.** A click on Play makes it, and
  nothing plays by itself. If the browser stops it, does not start it or does not take its
  sample rate, the page says so. Chromium plays 3 to 768 kHz, all that it decodes.
- Without a room, or with `Dry`, only the recording can be played.

**Another sound in this room.** A second file, taken as dry, is convolved with the whole
impulse response of each channel, direct path included (`webdemo.Audition`), in a worker
of its own and without another split. It is played dry and in the room, in the way above,
with a gain of its own that holds for the dry file and both channels.

- Its first channel is used.
- It is converted once to the sample rate of the recording. A WAV file is decoded at its
  own rate and converted by the engine, which keeps the level up to 0.9 of the lower of
  the two half rates to 0.01 dB, and leaves less than −80 dB of what lies above half the
  new rate. Any other file is decoded by the browser at the rate of the recording,
  because the browser does not tell the rate of the file. The page says which it was.
- The limits below hold for it too, and that of the length also after the conversion. A
  file of 3 minutes takes 1.5 s at 48 kHz, and 4.5 s if it is converted from 44.1 kHz.
  The module needs 340 MiB for it, and the page holds 100 MiB more.

## Audio files

- A **WAV file** is split at its own sample rate, which is read from the header, and
  the browser decodes it at that rate. PCM of 8 to 32 bits and 32-bit float keep exactly
  their samples, as far as a float32 holds them. The page reads those of 8 and 16 bits
  itself, because Chromium scales the ones above zero by 128/127 and 32768/32767; it
  does so with A-law and µ-law too, which the page leaves to it. Chromium does not
  decode 64-bit float.
- **Every other format** that the browser decodes is converted to 48 kHz, because the
  browser does not tell the rate of the file. The page says so.
- **Sample rates**: Chromium decodes 3 to 768 kHz, and `Split` takes that whole range.
  Outside it the page refuses the file.
- **One or two channels.** More are refused.
- **At most 200 MB** (`MAX_BYTES`), because a file is in memory as a whole while it is
  decoded. A compressed file that does not say how long it is, as recordings made in a
  browser often do not, is decoded before its length is checked: it can take much
  memory if it is hours long.
- **At most 8 640 000 samples per channel**, `MAX_FRAMES` in `recording.js`: 3 minutes
  at 48 kHz. Two channels of that length take 41 to 51 s and 1.9 to 2.2 GiB in Chromium
  (Apple M5 Pro), the plots and the sound 3 s of it, of the 4 GiB that a WebAssembly
  module can have. The page itself then holds 234 MiB of samples. One channel gets no
  more than two, because it needs about as much memory: 1.7 GiB at 48 kHz, and 2.7 GiB
  for the 18 minutes at 8 kHz (in node). With twice the length the memory ran out at
  32 kHz and below. If an engine stops all the same, the page says so and goes on with a
  new one. A longer WAV file is refused by its header, another file by the length that
  the browser reads from its start, before it is decoded, and again by its samples after
  that.

## What it does not show

AGENTS.md rule 7: every public layer is shown here or listed below.

| Layer                                                                 | Where                                                                    |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| `Result.Direct * Result.IR` against the recording                     | Played; the residual `y − Direct * IR` is left out, see above            |
| `Result.PreDelay`                                                     | In the files, and as time 0 of the plots; not shown as a number          |
| `params`: `FusedBand.Confidence`                                      | As the two estimates themselves, in the plot of `T60(f)`; not as a ratio |
| `params`: the intervals, `Gap`, `ChannelDelay` and the other readings | Out of scope                                                             |
| `Options.Seed` and the other fields of `Options.Dereverb`             | Out of scope; the page uses the defaults                                 |
| `SplitRoom` with other options for the same room                      | Out of scope; the page estimates the room again for each split           |
| `dereverb`, `synth` and the estimators of `params` by themselves      | Out of scope; `Split` runs them                                          |
| `Options.Subtract`                                                    | Not shown yet; the page leaves it off, as is the default                 |
| `wpe` by itself                                                       | Out of scope; `Split` runs `Subtract` with the option above only         |
| `informed`                                                            | Not shown yet; it needs the dry signal of the recording as a second file |
| `joint`                                                               | Not shown yet; it is a package of its own and not part of `Split`        |
| `metrics`                                                             | Out of scope; it scores against a known truth                            |
