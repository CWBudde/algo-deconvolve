# Browser demo

A page that splits a short synthetic recording with `deconvolve.Split`, compiled
to WebAssembly. Plain HTML, CSS and ES modules: no framework, no bundler,
nothing from npm in the page and nothing loaded from another host.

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
- `web-test` builds the module and runs `web/test/demo.spec.js` in Chromium. Its
  server uses port 8791 and fails if something else is on it.
- `go test ./internal/webdemo` tests the engine without a browser.

## Files

| File                       | What it does                                                    |
| -------------------------- | --------------------------------------------------------------- |
| `index.html`, `styles.css` | The page                                                        |
| `app.js`                   | The button and the order of the states                          |
| `engine.js`                | Loads the module, calls it, turns `{ error }` into an exception |
| `view.js`                  | Writes a result into the page, with words for NaN and Infinity  |
| `wasm/main.go`             | Converts between JavaScript and Go; its comment lists the API   |
| `../internal/webdemo`      | The engine: recording, split, summary, panics to errors         |
| `build-wasm.sh`            | Builds the two files below, both ignored by git                 |
| `algo_deconvolve.wasm`     | The module: 6.1 MB, 1.6 MB gzipped                              |
| `wasm_exec.js`             | The support code of the Go release that built the module        |

## What the page shows

The status of the room estimate (`Room.Status`), the direct-to-reverberant ratio
of the impulse response (`Result.DRR`) and the reverberation time per octave band and
channel (`Room.T60`), for the built-in recording: 4 s of noise bursts at 24 kHz
in a synthetic room, two channels (`webdemo.Example`). A band without a `T60`
says why, and a recording without a room has "no reverberation found" for its
`DRR`.

Making and splitting it takes 1.7 s in WebAssembly and 0.6 s natively (Apple
silicon, Go 1.27.1; the split alone 1.5 s and 0.56 s), with the same numbers to
within 1e-10. The page does not respond during that time.

## What it does not show

AGENTS.md rule 7: every public layer is shown here or listed below.

| Layer                                                                 | Where                                                                          |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------------ |
| `Split` of a recording of the user                                    | PLAN 3.2; the module takes any recording already                               |
| `Result.Direct`, `Result.IR`, `Result.PreDelay`                       | PLAN 3.2 (download) and 3.3 (views, playback); the module returns them already |
| `params`: `FusedBand.Confidence`                                      | PLAN 3.3, with the plot of `T60(f)`                                            |
| `params`: the intervals, `Gap`, `ChannelDelay` and the other readings | Out of scope                                                                   |
| `Options` (`Dry`, `Seed`, `Dereverb`) and `SplitRoom`                 | Out of scope until a plan item asks for controls; the page uses the defaults   |
| `dereverb`, `synth` and the estimators of `params` by themselves      | Out of scope; `Split` runs them                                                |
| `metrics`                                                             | Out of scope; it scores against a known truth                                  |
