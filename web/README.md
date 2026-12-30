# Browser demo

A page that splits a recording of the user, or a short synthetic one, with the
library compiled to WebAssembly, plots the result and offers it as WAV files. The
recording stays in the browser: nothing is uploaded. Plain HTML, CSS and ES modules: no framework, no bundler,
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
  audio files themselves, and compare the page with the same module run in node.
- `go test ./internal/webdemo ./internal/wavfile` tests the engine and the WAV files
  without a browser.

## Deployment

`.github/workflows/pages.yml` publishes the page to GitHub Pages on every push to
`main`, after `test-web.yml` has passed. It copies `index.html` and the `*.css`, `*.js`
and `*.wasm` of this directory, not its subdirectories: a file of another kind or place
that the page loads has to be added there.

## Files

| File                       | What it does                                                                          |
| -------------------------- | ------------------------------------------------------------------------------------- |
| `index.html`, `styles.css` | The page                                                                              |
| `app.js`                   | The controls and the order of the states; one thing at a time                         |
| `recording.js`             | Opens an audio file: header, limit, decoding, messages                                |
| `engine.js`                | Compiles the module and runs each call in a worker of its own                         |
| `worker.js`                | The worker: one call of the module, its stages and its result                         |
| `view.js`                  | Writes recording and result into the page, with words for NaN                         |
| `plots.js`                 | What each plot shows, and the controls for channel and band                           |
| `canvas.js`                | Draws axes, lines, waveforms and spectrograms on a canvas                             |
| `wasm/main.go`             | Converts between JavaScript and Go; its comment lists the API                         |
| `../internal/webdemo`      | The engine: built-in recording, split by stages, summary, files, numbers of the plots |
| `../internal/wavfile`      | Writes WAV files of 32-bit float samples                                              |
| `build-wasm.sh`            | Builds the two files below, both ignored by git                                       |
| `algo_deconvolve.wasm`     | The module: 6.5 MB, 1.7 MB gzipped                                                    |
| `wasm_exec.js`             | The support code of the Go release that built the module                              |

`worker.js` is a module worker. `wasm_exec.js` is a classic script, but all it does is
to set a global, so that `import` loads it as well.

Go code that runs cannot be interrupted from outside, so Cancel ends the worker. Every
split gets a new one, which takes some 40 ms because the module is compiled only once.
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

- **Downloads**, WAV files of 32-bit float samples, neither clipped nor scaled:

| File           | Content                                                                                                                                |
| -------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `…-direct.wav` | `Result.Direct`                                                                                                                        |
| `…-ir.wav`     | `Result.IR`: the direct path of channel 1 of the file is 1.0 at `PreDelay[0]`                                                          |
| `…-ir-wet.wav` | The same with the direct path of every channel set to 0, for a reverb on a send. Not offered without a room, where it would be silence |

The built-in recording takes 1.1 s in Chromium (Apple M5 Pro, Go 1.27.1).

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
  at 48 kHz. Two channels of that length take 43 s and 2.2 GiB in Chromium (Apple M5
  Pro), the plots 1.6 s of it, of the 4 GiB that a WebAssembly module can have. One channel gets no more than
  two, because it needs about as much memory: 1.7 GiB at 48 kHz, and 2.7 GiB for the
  18 minutes at 8 kHz (in node). With twice the length the memory ran out at 32 kHz
  and below. If an engine stops all the same, the page says so and goes on with a new
  one. A longer WAV file is refused by its header, another file by the length that the
  browser reads from its start, before it is decoded, and again by its samples after
  that.

## What it does not show

AGENTS.md rule 7: every public layer is shown here or listed below.

| Layer                                                                 | Where                                                                    |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| `Result.Direct`, `Result.IR`: playback, `Direct * IR`, the residual   | PLAN 3.3; the page plots them and offers them as files                   |
| `Result.IR` for another recording                                     | PLAN 3.3: an audition slot                                               |
| `Result.PreDelay`                                                     | In the files, and as time 0 of the plots; not shown as a number          |
| `params`: `FusedBand.Confidence`                                      | As the two estimates themselves, in the plot of `T60(f)`; not as a ratio |
| `params`: the intervals, `Gap`, `ChannelDelay` and the other readings | Out of scope                                                             |
| `Options.Seed` and the other fields of `Options.Dereverb`             | Out of scope; the page uses the defaults                                 |
| `SplitRoom` with other options for the same room                      | Out of scope; the page estimates the room again for each split           |
| `dereverb`, `synth` and the estimators of `params` by themselves      | Out of scope; `Split` runs them                                          |
| `metrics`                                                             | Out of scope; it scores against a known truth                            |
