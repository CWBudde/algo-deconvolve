# PLAN

Open work of `algo-deconvolve`. Each checkbox is one pull request. What was decided and
what was accepted as it is stands in [docs/decisions.md](docs/decisions.md). Section
numbers (§) refer to [docs/research.md](docs/research.md).

An item keeps its number for good, because comments, commits and pull requests cite it.
Gaps in the numbering are finished items: those that decided something are in
docs/decisions.md under the same number, the rest is in git. When an item is done, take
it out here, and record there what stays true: the criterion, what was accepted as a
miss, known limits.

An item carries up to three lines:

- **Refs**: the papers the item implements, as author and year. The full entries
  are in §10. Read them before writing the code; the notes in §5 are a reading
  list, not a specification.
- **Reuse**: the sibling packages the item must build on (§9.1). A need that no
  sibling covers is an upstream item (0.x), not code in this repo.
- **Done when**: the bench result that closes the item. The numbers are first
  targets, taken from the just-noticeable differences in §7. Revise them after
  the first bench run, in the pull request that produces the numbers.

**Order**: 5.1 comes next among the methods, 4.4 waits for it, and 9.1 waits for all
of them. 4.7 to 4.9 depend on nothing. An upstream item is done when an item that names it needs it.

## Web demo

The showcase and the integration test of the public API, at
<https://cwbudde.github.io/algo-deconvolve/>. Every public layer is either shown in the
demo or listed in [web/README.md](web/README.md) as out of scope; every later item adds
its layer to it.

- [ ] 3.5 `web` — Keep the room estimate for a second split of the same recording.
      Found in 3.2: with another `Amount` or `Dry` the page estimates the room again,
      which is about 90 % of the time. `SplitRoom` takes an estimate that exists; the
      obstacle is that every split gets a worker of its own, so the estimate has to
      leave the worker and come back.
- [ ] 3.6 `web` — Offer `Options.Subtract` (docs/decisions.md 4.6) for files with two
      channels: off at first, and without effect where there is no room estimate, which the
      page should say. Measure time and memory in the browser first: natively three minutes
      take 30 s instead of 18 s. `Direct * IR[0]` can then be quieter than the recording, which
      the page plays and plots.
- [ ] 3.7 `web` — Show `informed` (docs/decisions.md 4.5): a second file for the dry signal, and
      the measured response in the plots and the convolution. Natively 13 s take 7 s with one channel, and
      three minutes need 2.5 GB, which is close to the 4 GB of WebAssembly, so the page needs a
      limit. `SolverWiener` takes a tenth of the time. Show `Result.Explained`.

## Parametric layer and scorer (§5.1)

- [ ] 1.8 `metrics`, `synth` — The cost of the calibrated synthesis. Found in
      2.4: `go test ./synth/` takes 108 s where it took 9 s, and the session
      measured 523 ms for one mono response of 3 s at 48 kHz against 43 ms,
      about a third of it in `metrics.Measure`, which works out the decay of
      its octave filters anew on every call. Proposed: keep that limit per
      sample rate in `metrics`, and let the tests of `synth` that do not
      test the calibration run without it. No number of the bench may move.
- [ ] 1.9 `metrics` — Decide whether `C50` and `C80` get a twin in the band that `s`
      excites, as NPM, `DRR` and the spectral distances have (1.6). On the band-limited
      kinds the oracle source reads its `C50` 1.4–8.8 dB and its `C80` 1.1–10.4 dB low.
      The EDC distance, the decay times, SI-SDR and the re-synthesis error have no twin
      either.
- [ ] 1.10 `metrics`, `params`, `synth` — One definition of the octave bands. `metrics`
      (`measure.go`), `params` (`t60.go`), `synth` (`params.go`) and the engine of the
      demo (`internal/webdemo/plots.go`) each build the same `bank.Octave` from bounds of
      their own.
- [ ] 2.7 `dereverb` — The parameter-free alternative as a comparison: the
      late-reverb PSD from relative convolutive transfer functions, tracked
      without `T60` or `DRR`. Split off from 2.5. It could also
      serve recordings without a room estimate, if it leaves the dry controls
      and the sustained chords alone.
      **Refs:** Braun 2016.
      **Done when:** it is scored next to 2.5 on the same scenarios.
- [ ] 2.9 `deconvolve` — Definition B as an option of `Split`: the direct sound keeps
      the first milliseconds and `ĥ` holds what follows (§3, `EarlyCutMs`). The default
      stays A.
- [ ] 2.10 `params` — The dry speech that still reads as a room (2.6): 2 of 135
      recordings of p002 and p004. Needs new held-out speech first, since those two
      speakers have been looked at.

## Linear prediction and pseudo-intrusive IR (§5.2)

- [ ] 4.4 `ir` — Pseudo-intrusive `ĥ` without the dry signal: an estimate `ŝ` goes into
      `informed.Estimate` (docs/decisions.md 4.5) in its place. **Waits for 5.1**: no `ŝ` that
      exists today is good enough. Probes on a third of the development set, 55 recordings with two
      channels: the best variant with `ŝ` from `Split`, `wpe.Subtract` or both beats the
      synthesised response of 2.4 in the early spectrum (`LSDEarlySmoothedBand`) in at most 15, and the source
      with the first 128 ms of the room, which is the best that linear prediction can return, in 10. `T60` and the late part get worse. With the true dry signal it is ahead in 51. The other
      route of this item, a log sweep through the filters of 4.2, is dropped: its recursion
      diverges in 43 of 62 recordings with two channels and in 30 of 57 with one.
      `Result.Explained` is a check of `ŝ`; an `ŝ` that holds reverberation leaves a residual that
      is not sparse.
      **Refs:** Wang & Li 2025 (Rec-RIR, second stage); Lee 2025 (AnyRIR).
      **Done when:** early log-spectral distance beats the synthesised IR of 2.4,
      with no loss in per-band `T60` error.
- [ ] 4.7 `informed` — Correct the drift between the clocks of the two files. Found in 4.5: half a
      sample from start to end costs most of the accuracy (NPM −59 to −11 dB in a probe at
      16 kHz), and two devices with clocks of their own reach that within about a second. So today
      the dry signal has to be played and recorded by one device. Estimate the ratio of the clocks
      from the delay along the recording, and resample the dry signal.
      **Reuse:** `algo-dsp/dsp/resample` (see 0.24 for its level at high frequencies).
      **Done when:** on recordings of `Grid` with a drift of 10 to 100 ppm `NPMBand` is within 1 dB
      of that without drift in the median, and recordings without drift do not get worse.
- [ ] 4.8 `informed` — The level of the direct path behind a loudspeaker, the miss of 4.5: on
      DIFFRIR the response is 4.4 dB too quiet against the measured one, because the direct path is
      taken to be flat outside of the 30 dB band of the dry signal. Two repairs failed: the
      frequencies that the solver knows in place of that band (0.7 instead of 7.3 dB with a chain made up for
      it, but up to 0.8 dB instead of 0.01 dB on ordinary recordings), and a wider band (at
      best 1.6 dB at 50 dB on 16 real recordings, 0.2 dB instead of 0.01 dB on ordinary ones). Not tried:
      the colour of the direct path from the first milliseconds of the fitted response, where
      the noise of the other 2.5 s does not count.
      **Done when:** (d) of 4.5 holds, a median `LSDEarlySmoothedBand` of at most 1 dB on DIFFRIR,
      and (a) to (c) as well.
- [ ] 4.9 `informed` — Continue the bands in which no decay stands out of the noise
      (`DecayNotMeasured`) with the decay time of the bands next to them, as is done where the dry
      signal excites nothing. With other sounds in the recording that is most bands, and today the
      response keeps its noise there. `Decay.Status` still marks them, and an option leaves them as
      they were fitted. Open: from where on the decay takes over, and at which level.
      **Done when:** with the bursts of `TestInformedBursts` the late distance
      (`LSDLateSmoothedBand`) falls in the median at both levels, and (a) to (c) of 4.5 hold.

## Joint refinement (§5.4)

- [ ] 5.1 `joint` — Non-negative CTF + NMF source model, in the integrated and
      the weighted form, with the weight as a bench parameter. Initialised from
      the parametric layer and 4.x. An NMF with activations that are free in every frame
      can explain the decay of the room as source (docs/decisions.md 4.3), so the two have to be
      kept apart by more than the rank.
      **Refs:** Kameoka 2009; Mohammadiha 2015; Mohammadiha & Doclo 2016.
      **Reuse:** `algo-dsp/dsp/separate.NMF`; `dsp/stft`; `algo-vecmath` block
      primitives.
- [ ] 5.2 `joint` — Constrain `|H|²` to the subband exponential-decay operator
      (per band: onset weight, decay rate, a few free early taps), with
      projections after each update: unit direct path, smooth `T60(f)`, and a
      minimum-phase lag.
      **Refs:** Moliner 2024 (BUDDy); Lemercier 2024/2025 (the extended version,
      for the projections).
      **Reuse:** `algo-mixedphase/mixedphase.MinimumPhase` (after 0.7);
      `optimize.LBFGS` of `algo-linalg`.
      **Done when:** re-synthesis error and per-band `T60` error both improve on
      the initialisation in every scenario class; if they do not, the layer
      stays off by default.

## Stereo (§5.3)

- [ ] 6.1 `crossrel` — Cross-relation in the CTF domain for a 1×2 system:
      identification from oversampled signals with critically sampled CTFs, a
      common-zero / order check that falls back to the monaural estimate, and
      refinement of the first 20–80 ms only.
      **Refs:** Xu 1995; Li, Gannot & Horaud 2017, 2018; Naylor 2008; Thomas 2012
      (noise sensitivity, for the test design).
      **Reuse:** `dsp/stft`; the least squares of `algo-linalg` (one right-hand side per
      solve); its `EigenHermitian`, which needs two to three times the sweeps when
      eigenvalues are heavily repeated; `dsp/conv.Correlate`.
      **Done when:** NPM of the early part improves over the monaural estimate on
      the stereo ISM scenarios at SNR ≥ 30 dB.
- [ ] 6.2 `echo` — Off-grid echo retrieval for the early part: a short list of
      `(delay, gain)` per channel from the frequency-domain cross-relation.
      **Refs:** Tukuljac 2018 (MULAN); Di Carlo 2020 (BLASTER); Di Carlo 2021
      (dEchorate, as the test set, after a licence check).
      **Done when:** recovered echo delays on the stereo ISM scenarios are within
      half a sample of the image-source ground truth for the first 3 echoes.

## Colouration and phase (§5.7)

- [ ] 7.1 `colour` — Homomorphic colouration stage: long-term log-spectral
      average against a prototype, to move long-term spectrum between `ŝ` and
      the early `ĥ` on purpose. Implements the convention of §1.2 (default: all
      colour in `ŝ`, early `ĥ` flat) as an adjustable step.
      **Refs:** Stockham 1975.
      **Reuse:** `algo-dsp/dsp/cepstrum`; `dsp/spectrum.SmoothFractionalOctave`.
- [ ] 7.2 `phase` — Kurtosis maximisation of the LP residual as a phase
      refinement of the early `ĥ`, for onset-rich material only.
      **Refs:** Gillespie 2001; Repetti 2015 (ℓ1/ℓ2 as the alternative sparsity
      measure).
      **Reuse:** `algo-dsp/dsp/lpc`.
      **Done when:** it improves NPM on the percussive scenarios; otherwise it is
      documented as a negative result and not merged.

## Tooling

- [ ] 8.1 `cmd/algo-deconvolve` — CLI: WAV in; `direct.wav`, `ir.wav`,
      `ir-wet.wav` and a JSON with the room parameters out. Flags for the
      layer, the direct-sound definition (2.9) and the informed mode (docs/decisions.md 4.5):
      the dry file, `LengthSeconds`, `MaxOffsetSeconds`, `NoTail`, `NoFill`. Print
      `Explained`, and warn below 0.4 if the recording is several times as long as the response.
      **Reuse:** `github.com/cwbudde/wav` for WAV input, as the siblings do;
      `internal/wavfile` for output.
- [ ] 8.2 `bench` — Real-data runs on the corpus of `cmd/corpus`, skipped when it is
      absent: (a) DIFFRIR triplets, scored against the measured IR; `readDiffrir` in
      `bench` reads the 40 binaural ones, `TestSplitSubtractReal` scores `ŝ` and `TestInformedReal` the
      `ĥ` of `informed` there, so what is left are the mono ones and the `ĥ` of `Split` (compare it
      at the best level too, `bestLevel`, until 4.8 is settled); (b) Arni IRs
      convolved with OpenAIR and EGFxSet dry signals, for `T60` tracking over
      0.44–1.21 s; (c) EGFxSet reverb pairs, where no IR exists and only the
      re-synthesis error counts; (d) an ACE-style protocol for `T60`/`DRR`.
      Look at the top end of `ĥ` there as well: `synth` fills it up to half the sample
      rate, which reads as +3.0 dB in the band `DRR` of the oracle parameters on the
      tails of `Grid`, whose truth ends at 11.3 kHz.
      **Refs:** Eaton 2016; Wang 2024; Prawda 2022.
      **Done when:** the report states each score next to the ceiling measured
      on the same file. For DIFFRIR that ceiling is the signal-to-error ratio
      of `dry * ir` against the recording: 20–25 dB median per room on the
      measurement microphone, 13–23 dB binaural.

## Learned prior (§5.5, §5.6), gated

Not started unless the layers above plateau on the bench, and not before
`algo-tensor` has GroupNorm, GELU and a weight reader (its own PLAN Phase 3).

- [ ] 9.1 Decide between a learned source prior for the joint stage (BUDDy
      style, dry-only training data) and a learned parameter estimator
      (`T60`/`DRR`). Write the decision, with bench numbers, into
      docs/research.md.
      **Refs:** Moliner 2024; Lemercier 2024/2025; Steinmetz 2021 (FiNS); Lin 2026
      (Gencho); Zang 2025 (RawStems, the only sizeable unprocessed music
      stems).

## Upstream

Work in sibling repositories. One checkbox is one pull request **there**.

### Needed by an item above

- [ ] 0.7 `algo-mixedphase` — Bump to the current siblings and tag a first release;
      needed by 5.2. It pins `algo-dsp` v0.5.1 and `algo-fft` v0.6.10 and has no tag.
      The bump is on the local branch `chore/bump-siblings`, not pushed: it compiles
      with no code change, but 12 golden tests fail because the FFT kernels since
      `algo-fft` v0.7.5 round differently. New goldens and comparison CSVs are not
      enough. With `algo-fft` v0.8.0 the iterative design depends on
      the platform. `TestIterativeCrossBuildDeterminism` reads an RMS of
      4.6092321467 natively on arm64 and 4.6092320407 in WebAssembly, against a
      tolerance of 2e-9; `TestIterativeConditioning/pass_6` reads 41.14 dB
      natively and 4.67 dB in WebAssembly; and
      `TestIterativeImprovesUncorrectedFactorisation` fails on arm64, where the
      corrected design reads 4.9138 dB against 4.7406 dB before the correction.
      The goldens were made on linux/amd64. The iteration amplifies the last
      bits of the FFT, so the open question is the conditioning of the
      iteration, not the kernels. `algo-fft` has the build tag `purego` to
      force its generic kernels, which would make the platforms agree but not
      make the design stable.
- [ ] 0.8 `algo-vecmath` — Hermitian rank-one update with a real weight on `complex128`
      (or on split real and imaginary parts), lower triangle: `normal.update` in `wpe`.
      The profile of 4.2 asks for it: the update is 60 % of the time of `Subtract` with
      one channel and 71 % with two, for 3 minutes at 48 kHz (3.9 s and
      11.8 s). Due when that time matters, as in the browser.
- [ ] 0.9 `algo-dsp/dsp/effects/restoration` — Noise PSD tracking by improved
      minima-controlled recursive averaging, as a second tracker next to
      `MinimumStatistics`. Only when the bench shows that minimum
      statistics is the limit in 2.1 or 2.5: it follows a rising noise floor
      too slowly, or its low reading on stationary noise moves the `T60` or
      `DRR` estimate.
      **Refs:** Cohen 2003.
      Evidence from 2.1: on
      `Grid` the floor of minimum statistics reads 0.17 and 0.41 of the true
      noise power in the 63 and 125 Hz bands, as the session measured, and
      with the true power the median `T60` error there falls by 3.5 and 4.3
      points. So the second half of the condition is met, the low reading on
      stationary noise in narrow bands; the first is not, nothing in 2.1
      shows a floor that rises too fast for the tracker. The one band that 2.1
      misses has been accepted without it.
- [ ] 0.25 `algo-dsp/dsp/separate` — The speed and the memory of `NMF`. Found in 4.3: 15
      updates of 60 components on three minutes at 48 kHz take some 30 s on one processor.
      As the session measured, the block primitives of `algo-vecmath` in the updates halve the
      time, and not working out the cost when the tolerance is 0 saves another 6 %. Three
      scratch matrices of the size of the spectrogram make three quarters of the memory;
      working frame by frame would save them. Due when 5.1 needs it.

### `bench` works around it

- [ ] 0.11 `algo-acoustics` — The late field of the hybrid renderer.
      `EnergyHistogram.ToLateMono` (`raytrace/accumulate.go`) sums the bands of
      a bin and fills the whole 10 ms bin with white noise, which is the energy
      ahead of the direct sound (2.9–16.1 % of the late field in the halls of `Grid` on
      v0.3.0) and the lost per-band decay. `hybrid.AlignLateTail` (`hybrid/align.go`)
      compares an energy per event with an energy per sample, so the late
      field is too loud by about `10·lg(480 / N)` for `N` events in the 10 ms
      window (+8.3…+13.3 dB in those halls, where 16–79 image sources fall into it;
      +5.5 dB in a room of 202 m³, +6.8 dB in 432 m³, −0.4 dB in
      76 m³), which is the step at the crossover. Also open there:
      `MaxBounces: 40` in the validation tests and the mean free path assumed
      in `internal/pipeline` cut real decays in the larger rooms. Each fix
      moves the goldens of `algo-acoustics`. Nothing here needs it while
      `RoomIR` keeps its two workarounds.
      `TestLateFieldFindingsOfAlgoAcoustics` in `bench` fails once they are
      fixed.
- [ ] 0.12 `algo-acoustics` — Render the band gains of a reflection without
      energy ahead of it. `ir.RenderMono` (`renderMonoBanded`) weights the
      bands of each event by real, zero-phase band filters, so a reflection
      whose band gains differ is a pulse that is symmetric around its arrival.
      Found in 1.4 (c): close to two walls half of that pulse lies before the
      direct path, 14–30 dB below it, and `RoomIR` refuses the geometry
      (`TestRoomIRNearTwoWallsWithBandAbsorption`); these geometries come back with the
      fix. Proposed: an option in `ir.RenderConfig` for causal, minimum-phase band
      weights. A linear-phase filter with a delay does not help, because the
      ringing stays ahead of the reflection. Needed by those geometries only; in the
      rooms of `Grid` the ringing before the direct path is 82 dB down and more.
      **Reuse:** `algo-dsp/dsp/cepstrum` for the minimum phase.
- [ ] 0.15 `algo-acoustics` — The top band of a rendered room. Found in 1.5:
      `hybrid.HistogramToPoissonBuffer` sets the level of its band noise per
      10 ms bin, and the steps spill the slower 4 kHz band into the 8 kHz
      band, whose decay the air makes about twice as fast. The 8 kHz `T30`
      of the halls of `Grid` reads up to 11.4 % above Eyring with the air
      term, while the histogram is within 2.0 %. Proposed: a smooth envelope
      between the bins. Also there: the image sources (`ism`, `ir`) apply no
      air absorption, so before the mixing time the 8 kHz band is up to 7 dB
      too loud in the hall of 3 s. Needed to hold the 8 kHz band of 1.5 to
      Eyring's formula; nothing else here needs it.
- [ ] 0.18 `algo-dsp/dsp/filter/bank` — Fractional-octave banks whose bands
      add up in power. Found in 2.4: three third-octave filters of order 4
      pass 0.73 dB more white noise than the octave band they tile (0.46 dB
      at 8 kHz), as the session measured; `synth` scales each group of three
      itself. Also there: `bank.Octave` selects bands by a range of centre
      frequencies, so tiling a given octave band needs a margin against
      rounding. Nothing here needs it.

- [ ] 0.24 `algo-dsp/dsp/resample` — `ResampleAligned` loses level at high frequencies.
      Found in 3.3, measured with v0.20.0: from 44.1 to 48 kHz a tone at 11 kHz comes
      out 2.4 dB low and one at 16 kHz 5.6 dB, from 48 to 24 kHz one at 6 kHz 2.0 dB
      and one at 9 kHz 5.0 dB. It takes the part of a sample in the delay of the filter
      out by linear interpolation. Its filter also has 32 taps per phase whatever the
      ratio, so that from 96 to 8 kHz a tone at 5 kHz, above the new band, is only
      13.8 dB down. Proposed: an alignment without that interpolation, and taps that grow
      with `down/up`. `internal/webdemo/sound.go` has a way around both (`toRate`).
      Due before 8.2. Needed by `bench/external.go` and `cmd/corpus`, which convert with it: a real
      source whose rate is not that of the bench comes out too dark. Scores that use such
      a source will move, so measure them before and after.

### Nothing here needs it

- [ ] 0.14 `algo-dsp/dsp/conv` — The default Wiener constant of `Deconvolve`.
      With `NoiseVariance` 0 it adds 0.01, whatever `SignalVariance` is,
      to `|S|²` of an unnormalised FFT, whatever the level of the signals, so
      for signals of some length it is close to plain division. Found in
      1.3 (c), which passes its own constant. Either document the unit of the
      two options or derive the default from the signal.
- [ ] 0.16 `algo-dsp/measure/ir` — Normalised echo density: the share of
      samples outside one standard deviation in a sliding window, over the
      Gaussian expectation erfc(1/√2). No sibling has it. Found in 2.4, which
      names it as the check that a synthesised tail is dense enough and
      ships without that check. It also gives a split between the early and
      the late part of an estimated IR (§5.1). Decided: it goes
      upstream, not into this repository.
      **Refs:** Abel & Huang 2006.
- [ ] 0.17 `algo-dsp/dsp/signal` — Gaussian white noise.
      `Generator.WhiteNoise` is uniform, so the noise tail of `synth` (2.4)
      is not the Gaussian noise of Polack's model. After the octave filters
      the session of 2.4 measured an excess kurtosis within 0.1 of zero for
      the stationary carrier.
- [ ] 0.19 `wav` — The `fact` chunk. Found in 3.2: the encoder writes files of
      32-bit float samples without the `fact` chunk (number of samples per
      channel) that the WAV specification asks for in every format but PCM.
      Still so in v0.1.5.
- [ ] 0.20 `algo-acoustics/metrics` — Switch to `algo-dsp/measure/ir`, which it
      duplicates.
- [ ] 0.21 `algo-mixedphase`, `algo-tom` — Switch to `algo-linalg` and drop the
      unexported copies: `normal.go`, `lbfgs.go`, `complexls.go` in
      `algo-mixedphase/mixedphase`; `linalg.go` and `decay.go` in
      `algo-tom/physical/match`. The difference Jacobian of
      `optimize.LevenbergMarquardt` needs `TypicalSize` for a parameter that starts near
      zero. One pull request each.
- [ ] 0.22 `algo-dsp` — Candidates from the `T60` estimator of 2.1: a fixed noise power
      for `measure/ir.FitDecayFunction`, a detector for free decays, and a relative gate
      for `onset.Detect`.
- [ ] 0.23 `algo-dsp/measure/ir` — Compare `Analyzer.FitDecay` with DecayFitNet.
      **Refs:** Götz 2022.
- [ ] 0.26 `algo-linalg` — An iterative solver for linear systems (conjugate gradients, LSMR). Found
      in 4.5, which uses `optimize.LBFGS` for a quadratic function: that takes about 1.35 evaluations
      per step where conjugate gradients take one, some 20 % of the time of `informed`.
- [ ] 0.27 `algo-fft` — The inverse real FFT rejects an imaginary part above 1e-12 at 0 Hz and at half the
      sample rate (`spectrumImagTol64`), whatever the level of the spectrum is, so the rounding of a
      loud one is an error. Found in 4.5, which clears it by hand. Make it relative.

## Later, out of scope for now

- Full mixes: only after source separation (`algo-separate` is a skeleton).
- Dark velvet noise, non-exponential decays and a double slope in `synth`. The noise
  generator is in `algo-dsp`.
  **Refs:** Fagerström 2022, 2024.
