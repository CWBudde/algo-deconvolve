# PLAN

Roadmap for `algo-deconvolve`. This file lists open work only. Each checkbox is
one pull request. Section numbers (§) refer to [docs/research.md](docs/research.md).

When an item is done, tick it and append a one-line note with the numbers the
bench reported.

Every item carries up to three lines:

- **Refs**: the papers the item implements, as author and year. The full entries
  are in §10. Read them before writing the code; the notes in §5 are a reading
  list, not a specification.
- **Reuse**: the sibling packages the item must build on (§9.1). A need that no
  sibling covers is a Phase 0 item, not code in this repo.
- **Done when**: the bench result that closes the item. The numbers are first
  targets, taken from the just-noticeable differences in §7. Revise them after
  the first bench run, in the pull request that produces the numbers.

## Open decisions

- **Default definition of "direct sound"**: A (anechoic, IR includes a unit
  direct path) or B (direct + early kept in the dry signal), §3. The proposal is
  A, with B as an option. Decided so far (2026-12-19): the bench stores its
  ground truth by A; B follows from that pair. The default of the public API is
  still open.
- **Scope of v0.1**: mono and stereo recordings of one source in one room (§4,
  cases a–c). Full mixes only after source separation; `algo-separate` is still
  a skeleton, so this is not near.
- **Home of the linear algebra** (item 0.5). No sibling exports Cholesky, least
  squares, an eigen-solver, L-BFGS or Levenberg–Marquardt, but `algo-mixedphase`
  and `algo-tom` each hold unexported copies. The proposal is one new shared
  module seeded from those copies. The alternatives are a package in
  `algo-vecmath`, or `internal/linalg` here, which would be a third copy.
- **Web stack** (Phase 3): the proposal follows `algo-dsp` (Go compiled to
  WebAssembly, plain HTML/CSS/JS, hand-drawn canvas plots, GitHub Pages) with
  the Web Worker and ES modules of `algo-mixedphase`. The alternative is the
  React/Vite/TypeScript stack of `algo-audio-editor`, which is much heavier.
- **`algo-acoustics` as a dependency** (item 1.1): decided (2026-12-19). The
  scenario generator is the nested module `bench/`, so `algo-acoustics` stays
  out of the library's `go.mod`. The consequence: packages of the root module
  cannot import the bench in their tests, so scoring runs live in `bench/`.
- **Learned prior** (Phase 9): in scope only if the classical layers plateau.
  `algo-tensor` cannot run a U-Net or a diffusion model today (§9.1).

## Phase 0: Upstream prerequisites

Work in sibling repositories. One checkbox is one pull request **there**. Each
item names the phase that needs it; nothing here blocks Phase 1 except 0.7.

- [ ] 0.1 `algo-dsp/measure/ir` — Band-wise analysis (compose with
      `dsp/filter/bank`), `DRR`, the Lundeby truncation point, a
      noise-compensated Schroeder integral, and a decay-plus-noise model fit
      `Σ A_i e^(−t/τ_i) + N` with one or two slopes. Needed by 1.2, 2.1, 4.4.
      **Refs:** Schroeder 1965; Lundeby 1995; Karjalainen 2002; Xiang & Goggans 2001, 2003; Götz 2022 (DecayFitNet, as the reference to compare against).
      **Reuse:** `algo-tom/physical/match` has an unexported Levenberg–Marquardt
      `decayFloorFit` to start from; `algo-acoustics/metrics` duplicates
      `measure/ir` and can switch to it afterwards.
      (2026-12-19) — partial: band-wise analysis (`AnalyzeBands`), `DRR`, the
      Lundeby truncation point and the noise-compensated Schroeder integral
      with its decay times are merged (algo-dsp#80) and released in `algo-dsp`
      v0.17.0. The Lundeby constants come from a secondary description
      (pyrato), not from the 1995 paper. What remains is the decay-plus-noise
      model fit, which waits for the Levenberg–Marquardt solver of 0.5.
- [x] 0.2 `algo-dsp` — Noise PSD tracking by minimum statistics, next to the
      mean-profile `restoration.NewNoiseProfile`. Needed by 2.1, 2.5.
      **Refs:** Martin 2001.
      (2026-12-19) — done in `algo-dsp` v0.17.0: `restoration.MinimumStatistics`,
      written from Martin 2001 alone (algo-dsp#81). On stationary white noise it
      reads 2–8 % low (the paper reports about 1 %); the cause is not found.
      The first attempt, written after VOICEBOX `v_estnoisem.m` (LGPL v3), is
      still on the local branch `feat/noise-minimum-statistics`, not pushed; it
      can be deleted now. The second tracker this item used to name, MCRA, is
      item 0.9.
- [x] 0.3 `algo-dsp/dsp/signal` — Velvet-noise generator (plain; dark velvet
      noise as a second step). Needed by 2.4.
      **Refs:** Välimäki 2017; Välimäki & Prawda 2021; Fagerström 2022, 2024.
      (2026-12-19) — done in `algo-dsp` v0.17.0: the plain generator
      (`VelvetNoise`, `VelvetNoisePulses`, algo-dsp#76) and dark velvet noise
      (`DarkVelvetNoise`, `DarkVelvetNoisePulses`, after Fagerström 2022
      eqs. 8–11, algo-dsp#79).
- [x] 0.4 `algo-dsp` — Public real and complex cepstrum, and Levinson–Durbin /
      LPC. The cepstrum exists unexported in `algo-mixedphase/mixedphase/fft.go`.
      Needed by 7.1, 7.2.
      (2026-12-19) — done in `algo-dsp` v0.17.0: the new packages
      `dsp/cepstrum` and `dsp/lpc` (algo-dsp#77).
- [ ] 0.5 Linear algebra (see the open decision) — Cholesky for real symmetric
      and complex Hermitian systems, real and complex least squares, L-BFGS,
      Levenberg–Marquardt. Needed by 0.1, 4.2, 5.2, 6.1.
      **Reuse:** unexported `normal.go`, `lbfgs.go`, `complexls.go` in
      `algo-mixedphase/mixedphase`; unexported `linalg.go` in
      `algo-tom/physical/match`.
- [x] 0.6 `algo-dsp/dsp/separate` — NMF with β-divergence multiplicative updates
      (KL and Itakura–Saito), with fixed or free dictionaries, next to HPSS.
      Needed by 4.3, 5.1.
      **Refs:** Févotte & Idier 2011; Smaragdis 2004 (NMFD).
      (2026-12-19) — done in `algo-dsp` v0.17.0: `separate.NMF` (any β, learned
      or fixed dictionary; no NMFD), algo-dsp#78.
- [ ] 0.7 `algo-acoustics` — Bump to the current `algo-dsp` (v0.15.0 changed the
      filter-design signatures) and tag a first release. Needed by 1.1. The same
      for `algo-mixedphase` (pins `algo-dsp` v0.5.1, `algo-fft` v0.6.10, no tag),
      needed by 5.2.
      (2026-12-19) — partial: the `algo-acoustics` half is done. v0.2.0 is its
      first tag; it pins `algo-dsp` v0.17.0 (algo-acoustics#19, #20, #21). The
      `algo-mixedphase` half is open. `algo-acoustics` uses
      `go-sofa` v0.3.1, released for this: v0.3.0 `Save` failed on Windows
      (go-sofa#43). The `algo-mixedphase` bump is on the local branch
      `chore/bump-siblings`, not pushed: it compiles with no code change, but 12
      golden tests fail because the FFT kernels since `algo-fft` v0.7.5 round
      differently. The goldens and the comparison CSVs have to be re-established
      before it can merge.
- [ ] 0.8 `algo-vecmath` — Complex dot product and multiply-accumulate on
      `complex128` blocks. Only when a profile of 4.2 asks for it.
- [ ] 0.9 `algo-dsp/dsp/effects/restoration` — Noise PSD tracking by improved
      minima-controlled recursive averaging, as a second tracker next to
      `MinimumStatistics` (0.2). Only when the bench shows that minimum
      statistics is the limit in 2.1 or 2.5: it follows a rising noise floor
      too slowly, or its low reading on stationary noise moves the `T60` or
      `DRR` estimate.
      **Refs:** Cohen 2003.
- [ ] 0.10 `algo-acoustics` — The ray tracer decays faster than Sabine or
      Eyring predict. Found while building 1.1, in a shoebox of 6 × 4.5 × 2.8 m
      with uniform walls: at an absorption of 0.05 the energy histogram of
      `raytrace.RayTracer` gives `T60` 0.6–0.9 s where Eyring gives 2.1 s; at
      0.3 it gives about 0.25 s against 0.30 s. The excess is 30–70 dB/s,
      larger in the high bands and about the same for every absorption and
      scattering coefficient tried. The cause is not investigated. It caps the
      room scenarios of 1.1 near 1 s. Two smaller findings on the same path,
      which `bench` works around: `RaytraceEngine.RenderMono` renders the late
      field as white noise from `t = 0`, so it puts energy ahead of the direct
      sound (1 % of the total in one probe) and drops the per-band decay; and
      `Renderer` left a step of about +5 dB at the crossover in a probe with
      scattering walls. Needed by 1.1 only for rooms with `T60` above 1 s.

## Phase 1: Bench

- [x] 1.0 `cmd/corpus` — Real test audio, fetched and not committed: a manifest
      with licences (`testdata/sources.json`), a downloader that reads single
      members of large archives by HTTP range requests, checksums, and the
      `render` and `check` commands. Sets: DIFFRIR (real dry / IR / wet
      triplets), Arni (IRs at five absorption settings), EGFxSet (dry / wet
      guitar pairs), OpenAIR anechoic instruments, EARS speech (opt-in,
      non-commercial). See [testdata/README.md](testdata/README.md).
      **Refs:** §7; Wang 2024 (DIFFRIR); Prawda 2022 (Arni); Pedroza 2022
      (EGFxSet); Richter 2024 (EARS).
      **Reuse:** `github.com/cwbudde/wav`; `algo-fft.ConvolveReal64`;
      `algo-dsp/dsp/resample`.
- [x] 1.1 `bench` — Synthetic ground truth: convolve dry signals with known IRs,
      add noise at a chosen SNR, and keep `s`, `h`, `y`. IRs: image-source and
      ray-traced shoebox rooms, mono and stereo pairs, plus Polack tails with a
      chosen `T60(f)` and `DRR`. Dry material: synthetic signals (impulse trains,
      chirps, notes with hard and soft offsets, sustained tones, decaying
      "plucked" tones) generated in code. Scenario axes: `T60` 0.3–3 s, `DRR`
      −5…+10 dB, SNR 10–60 dB, source density (sparse → sustained). Real
      material comes from the corpus of item 1.0 and is used only when
      `testdata/external/` is present, so the committed bench never depends on
      a download (§7).
      **Reuse:** `algo-acoustics` (`scene`, `ism.ISMSolver`, `ir.RenderMono`,
      `Renderer.RenderStereo`, `ir.RenderMonoPoisson`); `algo-dsp/dsp/signal`
      (noise, sweeps, impulses); `algo-fft.ConvolveReal64`.
      (2026-12-19) — done as the nested module `bench/`. `Grid` holds 120
      scenarios at 48 kHz (14 tail and control conditions and 6 room
      conditions, each with the 6 dry kinds) and renders in 8 s. Measured:
      `y − v` equals `s * h` to 2.6e-15 and the SNR is met to 0.0001 dB; the
      direct path is exactly 1.0 with zeros before it in all 120 cases; Polack
      tails meet the `DRR` to 0.001 dB and the per-band `T60` within 3.8 %
      (63 Hz–8 kHz) when `T60` is flat or falls by 10 % per octave. Where it
      falls by a third per octave, the band above reads up to 14 % long,
      because the octave filter of the analysis passes the slower band below.
      The rooms reach `T30` 0.32–0.49 s at 1 kHz and `DRR` −10.8…+8.0 dB;
      longer rooms wait for 0.10. Stereo is a spaced pair of omnidirectional
      microphones, not `Renderer.RenderStereo`, which is binaural and needs an
      HRTF set. Real dry signals come from `ExternalGrid` (12 OpenAIR files ×
      2 tails), which is skipped without the corpus.
- [x] 1.2 `metrics` — Scorer for an estimate `(ŝ, ĥ)`: per-band `T60`/EDT error,
      `DRR`, `C50`, `C80`, EDC distance, NPM, early/late log-spectral distance,
      SI-SDR of `ŝ`, and the re-synthesis error `‖y − ŝ * ĥ‖`. One table per
      estimator × scenario, as text and JSON.
      **Refs:** §7; Eaton 2016 (ACE protocol for `T60`/`DRR` scoring).
      **Reuse:** `algo-dsp/measure/ir` (after 0.1), `dsp/filter/bank.Octave`,
      `dsp/conv`.
      (2026-12-19) — done as the package `metrics` of the library module
      (`Score`, and `Table` as text and JSON) and `bench.Run` with the
      `Estimator` interface; `bench/go.mod` uses the library through a
      `replace`. `T60` (T30, else T20), EDT, `DRR`, `C50`, `C80` and the
      Schroeder curve come from `measure/ir`; NPM, SI-SDR, the log-spectral
      and the EDC distance are written here. The IRs are compared from their
      direct path, the pre-delay error is a number of its own, and no lag is
      searched. Measured: the truth against itself on all 120 `Grid` scenarios
      has every defined error at exactly 0, NPM −Inf and SI-SDR +Inf. Its
      re-synthesis error is the noise level ‖v‖/‖y‖, which is
      −10·log10(1 + 10^(SNR/10)): −10.41 dB at 10 dB SNR, and within 0.05 dB
      of −SNR only from 20 dB up. A `T60` 20 % longer reads +16.3…+24.9 % per
      band on Polack tails (3 pairs of seeds) and +19.99…+20.02 % on decaying
      tones; on Gaussian tails the bands below 1 kHz read +12.5…+23.3 %. A tail
      raised by 3 dB reads `DRR` −3.0000 dB; an orthogonal error at −20 dB
      reads NPM −20.043 dB, the exact value of the formula; noise at −15 dB
      reads SI-SDR 15.00000 dB; the late part doubled reads 6.0206 dB late and
      0 early. The window of the `DRR` sits at `PreDelay`, not at the largest
      sample: a reflection of 1.2 at 10 ms reads −2.88 dB, where
      `measure/ir.DRR` gives 5.77 dB. A value that does not exist is NaN
      (`null` in JSON): for the dry control these are `T60`, EDT, the late
      distance and the errors of `DRR`, `C50` and `C80`. Open points are in 1.4.
- [ ] 1.3 `bench` — Floor and ceiling estimators, so that every later number has
      a scale: (a) the trivial split `ĥ = δ, ŝ = y`; (b) oracle parameters: true
      `T60(f)`/`DRR` → 2.4 synthesis; (c) oracle source: `ĥ` by non-blind
      deconvolution of `y` by the true `s`.
      **Reuse:** `algo-dsp/dsp/conv.Deconvolve` (`DeconvWiener`).
- [ ] 1.4 `bench`, `metrics` — Open points from 1.1 and 1.2: (a) a log-spectral
      distance smoothed in fractional octaves: on raw bins two realisations of
      one statistical tail read 7.7 dB (late) and 6.8 dB (early), so a perfect
      parametric IR of 2.4 cannot read near 0; (b) a mark for decay times
      that are those of the octave filter: a unit impulse followed by zeros
      reads `T60` 0.07 s at 63 Hz down to 0.001 s at 8 kHz, which matters for
      the trivial split of 1.3 (a); (c) `RoomIR` close to two walls still
      fails with band-dependent absorption (the −60 dB pre-ringing guard), and
      a reflection that falls on the direct sample changes the scale of the IR;
      (d) render `Grid` once for the tests that walk it: the `bench` tests take
      24 s, 9 s before 1.2; (e) Morgan 1998 and Le Roux 2019 are missing in
      research §10.
      **Reuse:** `algo-dsp/dsp/spectrum.SmoothFractionalOctave`.

## Phase 2: Parametric layer (§5.1)

- [ ] 2.1 `params` — Blind `T60(f)` by ML decay fit, per octave band:
      pre-selection of candidate free decays (runs of falling sub-frame energy,
      helped by onset positions and the HPSS percussive part), ML fit with a
      noise term, aggregation that favours the **shortest** consistent decays,
      optional two-slope model.
      **Refs:** Ratnam 2003; Löllmann 2010; Kendrick 2007, 2008.
      **Reuse:** `dsp/filter/bank`, `measure/music/onset.Detect`,
      `measure/music/features` (`Extract`, `Silence`), `dsp/separate.NewHPSS`,
      `dsp/signal.EnvelopeFollower`; 0.1 for the fit, 0.2 for the noise floor.
      **Done when:** median per-band `T60` error ≤ 10 % on the sparse scenarios and
      the sustained ones are reported separately.
- [ ] 2.2 `params` — Blind `T60(f)` by spectral decay distributions, as an
      independent second estimator without segment detection; the disagreement
      with 2.1 is exported as a confidence value.
      **Refs:** Wen 2008; Eaton 2013; Lim 2015 (blur-kernel view of the same idea).
      **Reuse:** `dsp/stft`, `algo-vecmath.Power`.
      **Done when:** the fused estimate is no worse than the better of 2.1 and 2.2
      on every scenario class.
- [ ] 2.3 `params` — Blind `DRR` and pre-delay, each with an interval, not a
      point. Stereo input adds the inter-channel coherence estimate.
      **Refs:** Eaton 2016; Mack 2020 (the learned reference; states how hard the
      monaural case is); Braun 2018 (coherence-based estimators and where they
      fail).
      **Done when:** `DRR` error ≤ 3 dB median on synthetic scenarios, and the true
      value lies inside the reported interval in 90 % of the cases.
- [ ] 2.4 `synth` — IR synthesis from parameters: unit direct path at
      `PreDelay`, generic sparse early part, band-filtered Polack tail or
      velvet-noise tail, crossfade at the mixing time; mono and decorrelated
      stereo. Documents the normalisation (AGENTS.md rule 3).
      **Refs:** Moorer 1979; Polack 1988; Välimäki 2017; Fagerström 2024 (for
      non-exponential decays); Abel & Huang 2006 (echo density as the check that
      the tail is dense enough).
      **Reuse:** `dsp/signal` (noise; velvet noise after 0.3), `dsp/filter/bank`.
      **Done when:** with oracle parameters (1.3 b) the per-band `T60` of the
      synthesised IR is within 5 % and `DRR` within 1 dB of the target.
- [ ] 2.5 `dereverb` — Late-reverb PSD from `T60(f)` and `DRR`, and
      spectral-gain dereverberation for `ŝ` with a gain floor and an "amount"
      parameter. First end-to-end `Split`.
      **Refs:** Lebart 2001; Habets 2010; Braun 2016 (the parameter-free
      alternative, as a comparison); Tsilfidis & Mourjopoulos 2011 (act only
      where reverberation is audible; the reference for avoiding
      over-processing on music).
      **Reuse:** `dsp/stft`; `dsp/effects/restoration.NewNoiseReducer` for the gain
      rule if its interface fits, else extend it upstream.
      **Done when:** SI-SDR of `ŝ` improves over the trivial split on every
      scenario with `DRR < 5 dB`, and never falls on the dry control scenario.

## Phase 3: Web demo

A browser demo in the manner of the
[algo-dsp demo](https://cwbudde.github.io/algo-dsp/):
the showcase and the integration test of the public API. Every public layer is
either shown in the demo or listed in `web/README.md` as out of scope. Starts as
soon as 2.5 gives an end-to-end `Split`; every later phase adds its layer to it.

- [ ] 3.1 `web` skeleton — `web/` (`index.html`, `styles.css`, ES modules),
      `web/wasm/main.go` behind `//go:build js && wasm` exporting one global
      object, `internal/webdemo` for the engine with Go tests,
      `web/build-wasm.sh`, and the just targets `web-wasm`, `web-demo`,
      `web-vet`, `web-lint`, `web-test`, `web-check` (added to `ci`). npm for
      tooling only (eslint, prettier, Playwright); prettier for `*.js`, `*.html`,
      `*.css` in `treefmt.toml`; `recover()` at every exported function.
      **Reuse:** the layout of `algo-dsp/web` and `algo-dsp/justfile`.
- [ ] 3.2 `web` job runner and audio I/O — The WASM module runs in a Web Worker,
      because a split takes seconds to minutes: progress events, cancel, one
      job at a time. File open and drag-and-drop with `decodeAudioData`,
      transfer of whole buffers with `js.CopyBytesToGo` / `js.CopyBytesToJS`
      (not element-wise), WAV download of `direct`, `ir` and `ir-wet`. None of
      the siblings has upload or WAV export yet.
      **Reuse:** the worker pattern of `algo-mixedphase/web/design-worker.js`; the
      WAV encoder shared with 8.1.
- [ ] 3.3 `web` views — Waveform and spectrogram of `y` and `ŝ`; `ĥ` with its
      energy decay curve per band; `T60(f)` with the confidence band of 2.2;
      A/B playback of `y`, `ŝ`, `ŝ * ĥ` and the residual; an audition slot that
      convolves a second dry file with `ĥ`; and a built-in synthetic example
      from the bench, where the true `h` and `T60(f)` are drawn over the
      estimate. Hand-drawn canvas plots, as in the siblings.
      **Reuse:** `algo-dsp/dsp/effects/reverb.NewConvolutionReverb` for audition.
- [ ] 3.4 `web` deployment — `pages.yml` (GitHub Pages on push to `main`),
      `test-web.yml` (vet, WASM size in the step summary, Playwright smoke test
      in Chromium), link from the README.
      **Reuse:** `algo-dsp/.github/workflows/pages.yml`, `test-web.yml`.

## Phase 4: Linear prediction and pseudo-intrusive IR (§5.2)

- [ ] 4.1 `wpe` — Long-term multi-step linear prediction with spectral
      subtraction, single channel. The baseline that links 2.5 to WPE: the same
      gain stage, with the late-reverb estimate from prediction instead of from
      `T60`.
      **Refs:** Kinoshita 2009; Mahkonen 2013 (the same idea evaluated on music).
      **Reuse:** `dsp/stft`; 2.5; 0.5.
- [ ] 4.2 `wpe` — Single- and multi-channel WPE in the STFT domain (IRLS,
      prediction delay, filter order per band), with Gaussian and sparse
      (Laplacian) source priors.
      **Refs:** Nakatani 2010; Yoshioka & Nakatani 2012; Jukić 2015 (TASLP); Drude
      2018 (NARA-WPE, as the reference implementation for parity tests).
      **Reuse:** `dsp/stft`; complex Hermitian Cholesky from 0.5; 0.8 if profiled.
      **Done when:** parity with NARA-WPE on a fixed fixture within numerical
      tolerance, and a measured sustain loss on the sustained-tone scenarios (no
      published evaluation exists, §5.2).
- [ ] 4.3 `wpe` — NMF source model for the WPE weights, for music.
      **Refs:** Jukić, Mohammadiha et al. 2015 (ICASSP).
      **Reuse:** NMF from 0.6.
      **Done when:** sustain loss on the sustained-tone scenarios is lower than in
      4.2 at equal late-reverb reduction.
- [ ] 4.4 `ir` — Pseudo-intrusive `ĥ`, two routes. (a) Virtual measurement: a
      log sweep through the per-band prediction/CTF filters, then the inverse
      sweep filter. (b) Robust deconvolution of `y` by `ŝ` with an ℓ1 data term
      (IRLS), with Wiener as the baseline. Then direct-path alignment and
      normalisation (§3), the Lundeby point, and replacement of the tail below
      it by the Phase 2 decay.
      **Refs:** Wang & Li 2025 (Rec-RIR, second stage); Lee 2025 (AnyRIR); Lundeby
      1995; Avargel & Cohen 2007 (what the band-to-band model drops).
      **Reuse:** `measure/sweep.LogSweep` (`Generate`, `InverseFilter`,
      `Deconvolve`); `dsp/conv.Deconvolve`; `measure/ir.FindImpulseStart`; 0.1.
      **Done when:** early log-spectral distance beats the synthesised IR of 2.4,
      with no loss in per-band `T60` error.
- [ ] 4.5 `informed` — Public informed mode: the user supplies the dry signal,
      and 4.4 (b) returns the IR. The practical upper bound of the blind layers.
      **Refs:** Lee 2025 (AnyRIR).

## Phase 5: Joint refinement (§5.4)

- [ ] 5.1 `joint` — Non-negative CTF + NMF source model, in the integrated and
      the weighted form, with the weight as a bench parameter. Initialised from
      Phases 2 and 4.
      **Refs:** Kameoka 2009; Mohammadiha 2015; Mohammadiha & Doclo 2016.
      **Reuse:** NMF from 0.6; `dsp/stft`; `algo-vecmath` block primitives.
- [ ] 5.2 `joint` — Constrain `|H|²` to the subband exponential-decay operator
      (per band: onset weight, decay rate, a few free early taps), with
      projections after each update: unit direct path, smooth `T60(f)`, and a
      minimum-phase lag.
      **Refs:** Moliner 2024 (BUDDy); Lemercier 2024/2025 (the extended version,
      for the projections).
      **Reuse:** `algo-mixedphase/mixedphase.MinimumPhase` (after 0.7); L-BFGS
      from 0.5.
      **Done when:** re-synthesis error and per-band `T60` error both improve on
      the initialisation in every scenario class; if they do not, the layer
      stays off by default.

## Phase 6: Stereo (§5.3)

- [ ] 6.1 `crossrel` — Cross-relation in the CTF domain for a 1×2 system:
      identification from oversampled signals with critically sampled CTFs, a
      common-zero / order check that falls back to the monaural estimate, and
      refinement of the first 20–80 ms only.
      **Refs:** Xu 1995; Li, Gannot & Horaud 2017, 2018; Naylor 2008; Thomas 2012
      (noise sensitivity, for the test design).
      **Reuse:** `dsp/stft`; least squares from 0.5; `dsp/conv.Correlate`.
      **Done when:** NPM of the early part improves over the monaural estimate on
      the stereo ISM scenarios at SNR ≥ 30 dB.
- [ ] 6.2 `echo` — Off-grid echo retrieval for the early part: a short list of
      `(delay, gain)` per channel from the frequency-domain cross-relation.
      **Refs:** Tukuljac 2018 (MULAN); Di Carlo 2020 (BLASTER); Di Carlo 2021
      (dEchorate, as the test set, after a licence check).
      **Done when:** recovered echo delays on the stereo ISM scenarios are within
      half a sample of the image-source ground truth for the first 3 echoes.

## Phase 7: Colouration and phase (§5.7)

- [ ] 7.1 `colour` — Homomorphic colouration stage: long-term log-spectral
      average against a prototype, to move long-term spectrum between `ŝ` and
      the early `ĥ` on purpose. Implements the convention of §1.2 (default: all
      colour in `ŝ`, early `ĥ` flat) as an adjustable step.
      **Refs:** Stockham 1975.
      **Reuse:** cepstrum from 0.4; `dsp/spectrum.SmoothFractionalOctave`.
- [ ] 7.2 `phase` — Kurtosis maximisation of the LP residual as a phase
      refinement of the early `ĥ`, for onset-rich material only.
      **Refs:** Gillespie 2001; Repetti 2015 (ℓ1/ℓ2 as the alternative sparsity
      measure).
      **Reuse:** LPC from 0.4.
      **Done when:** it improves NPM on the percussive scenarios; otherwise it is
      documented as a negative result and not merged.

## Phase 8: Tooling

- [ ] 8.1 `cmd/algo-deconvolve` — CLI: WAV in; `direct.wav`, `ir.wav`,
      `ir-wet.wav` and a JSON with the room parameters out. Flags for the
      layer, the direct-sound definition and the informed mode.
      **Reuse:** `github.com/cwbudde/wav` for WAV I/O, as the siblings do.
- [ ] 8.2 `bench` — Real-data runs on the corpus of item 1.0, skipped when it is
      absent: (a) DIFFRIR triplets, scored against the measured IR; (b) Arni IRs
      convolved with OpenAIR and EGFxSet dry signals, for `T60` tracking over
      0.44–1.21 s; (c) EGFxSet reverb pairs, where no IR exists and only the
      re-synthesis error counts; (d) an ACE-style protocol for `T60`/`DRR`.
      **Refs:** Eaton 2016; Wang 2024; Prawda 2022.
      **Done when:** the report states each score next to the ceiling measured
      on the same file. For DIFFRIR that ceiling is the signal-to-error ratio
      of `dry * ir` against the recording: 20–25 dB median per room on the
      measurement microphone, 13–23 dB binaural.

## Phase 9: Learned prior (§5.5, §5.6), gated

Not started unless Phases 2–7 plateau on the bench, and not before
`algo-tensor` has GroupNorm, GELU and a weight reader (its own PLAN Phase 3).

- [ ] 9.1 Decide between a learned source prior for the joint stage (BUDDy
      style, dry-only training data) and a learned parameter estimator
      (`T60`/`DRR`). Write the decision, with bench numbers, into
      docs/research.md.
      **Refs:** Moliner 2024; Lemercier 2024/2025; Steinmetz 2021 (FiNS); Lin 2026
      (Gencho); Zang 2025 (RawStems, the only sizeable unprocessed music
      stems).
