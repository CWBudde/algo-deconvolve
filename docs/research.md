# Blind deconvolution of reverberant audio into direct sound and impulse response

Research notes for `algo-deconvolve`, written 2026-12-18 and deepened the same
day in a second pass (more of the classical literature checked, music-specific
work, newer RIR estimators, dataset licences).

Goal: take one reverberant recording `y` and return two things:

1. `ŝ`, an estimate of the **direct (dry) sound**;
2. `ĥ`, an **impulse response** that can be loaded into an ordinary convolution
   reverb, so that `ŝ * ĥ ≈ y` and, more usefully, `x * ĥ` puts any other dry
   signal `x` into the same space.

This document covers the problem, its theory, the families of methods in the
literature, what carries over from speech to music, how to evaluate results, and a
recommended path for a Go implementation. §10 lists the references. Entries marked
**[v]** were checked online when this was written: title, authors, venue and year
were confirmed against a publisher, index or author page, and the description
here follows the abstract. Only a few full texts were read, so treat algorithmic
details as a reading list, not as a specification. Entries without **[v]** are
well-established papers cited from domain knowledge: check their venue and year
before quoting them in a publication.

---

## 1. Problem statement

The standard model of a recording made in a room, for a single source and a
single microphone, is

```
y[n] = (s * h)[n] + v[n]
```

- `s`: the source signal as it would sound at the microphone in an anechoic room
  (the "direct sound");
- `h`: the room impulse response (RIR) from source to microphone;
- `v`: additive noise (microphone self-noise, background, and model error).

**Blind** deconvolution means estimating both `s` and `h` from `y` alone. In
non-blind (informed) deconvolution, one of them is known: if we know `h`, recovering
`s` is ordinary inverse filtering, and if we know `s` (a sweep, MLS, or any known
excitation), recovering `h` is ordinary IR measurement. Both of those already exist
in `algo-dsp` (`dsp/conv.Deconvolve`, `measure/sweep`).

For stereo, multi-microphone, or multi-source material, the model becomes MIMO:
`y_m = Σ_k s_k * h_{k,m} + v_m`. §5.3 shows why having more than one microphone
fundamentally changes the problem.

### 1.1 Structure of a room impulse response

The algorithms rely on a well-known decomposition of `h` into three parts:

| Part               | Time span (typical)                     | Character                                                                                 | What it allows                                           |
| ------------------ | --------------------------------------- | ----------------------------------------------------------------------------------------- | -------------------------------------------------------- |
| Direct path        | `t0` (propagation delay)                | One delayed, scaled, slightly low-passed impulse                                          | Defines the "direct sound" and fixes delay and gain      |
| Early reflections  | `t0` … mixing time `t_mix` (≈ 20–80 ms) | Sparse, discrete reflections; geometry-dependent                                          | Sparse priors; image-source models                       |
| Late reverberation | `t_mix` … several `T60`                 | Dense, diffuse, Gaussian-like; exponentially decaying per frequency band (Polack's model) | Low-dimensional parametric model: `T60(f)`, `DRR`, level |

**Polack's statistical model** for the late tail is

```
h_late(t) = b(t) · exp(−3 ln(10) · t / T60)        for t ≥ t_mix
```

where `b(t)` is zero-mean Gaussian noise. In practice the model is applied per
subband, giving a frequency-dependent `T60(f)`. Moorer (1979) already observed that
exponentially decaying filtered noise sounds like a convincing reverb tail, and the
FiNS network is built on that same observation [v]. Because of this, the
perceptually dominant part of a reverb IR has only a few dozen degrees of freedom,
not hundreds of thousands. Every successful blind method exploits it.

Typical sizes: `T60` from 0.3 s (living room) to 2–3 s (concert hall), up to 5+ s
(churches, plates). At 48 kHz, one second of IR is 48,000 taps. Direct
time-domain estimation of 100k+ taps is badly conditioned, which is why most
methods work in the STFT or subband domain (§2).

### 1.2 The identifiability problem (read this first)

Single-channel blind deconvolution is **fundamentally ambiguous**. For any
invertible filter `g`,

```
y = s * h = (s * g) * (g⁻¹ * h)
```

so `(s * g, g⁻¹ * h)` explains the data exactly as well as `(s, h)`. In particular:

- **Gain and delay** are ambiguous. That part is harmless: fix it by convention
  (the direct path has unit gain at `t = 0`).
- **Spectral colouration** is ambiguous. Is the recording dark because the
  instrument is dark or because the room absorbs highs? Data alone cannot say.
- **Phase** is ambiguous. With a single channel, a non-minimum-phase `h` cannot be
  distinguished from a re-phased one using second-order statistics alone. Higher-order
  statistics or non-Gaussian priors on `s` are needed.

So a blind "split" is always the **most plausible** split under a prior, never the
unique one. The design question is which priors to impose. Useful ones:

1. **The IR model** (§1.1): unit direct path, sparse early part, exponentially
   decaying stochastic tail whose `T60(f)` varies smoothly with frequency. This is the
   strongest and most generally valid prior.
2. **The source prior**: dry sound is temporally sparse and structured (onsets,
   harmonics, a spectrum that does not ring). Reverberation smears time and fills
   gaps. Examples: Laplacian or sparse priors (WPE variants), NMF (music), and a
   learned prior such as a diffusion model (BUDDy).
3. **Colouration convention**: put all long-term spectral colour into `s` and keep
   the **early** part of `h` spectrally flat. Only the decay (the frequency
   dependence of `T60`) belongs to the room. This convention makes the output
   predictable for a convolution-reverb user: `ĥ` adds space, not EQ.
4. **More channels** (§5.3): with two or more microphones whose IRs share no common
   zeros, the system becomes identifiable up to a single scalar gain, with no
   prior needed. This applies directly to stereo recordings.

**Consequence for the API.** The output should be named and documented
honestly: "an IR that, together with `ŝ`, explains `y` and has the following
normalisation", not "the room's IR". When the user wants only a plausible reverb
for convolution, a parametric tail (§5.1) is often more useful than a noisy,
exactly-fitted one.

---

## 2. Signal models used by the algorithms

| Model                                  | Equation                                                               | Valid when                                  | Used by                             |
| -------------------------------------- | ---------------------------------------------------------------------- | ------------------------------------------- | ----------------------------------- |
| Time-domain convolution                | `y = s * h`                                                            | Always (LTI)                                | Cross-relation, MINT, FiNS          |
| Multiplicative transfer function (MTF) | `Y(k,ℓ) ≈ H(k) S(k,ℓ)`                                                 | STFT window ≫ IR length: **not** for reverb | Classical spectral filtering        |
| Convolutive transfer function (CTF)    | `Y(k,ℓ) ≈ Σ_ℓ' H(k,ℓ') S(k,ℓ−ℓ')`                                      | Moderate frame overlap; ignores cross-band  | WPE, BUDDy, Rec-RIR, NMF-CTF        |
| Magnitude / power CTF (non-negative)   | `\|Y(k,ℓ)\|² ≈ Σ_ℓ' \|H(k,ℓ')\|² \|S(k,ℓ−ℓ')\|²`                       | Phase-incoherent approximation              | NMF deconvolution, Lebart           |
| Statistical late-reverb PSD            | `λ_late(k,ℓ) = e^(−2Δ(k)·N_e) λ_y(k,ℓ−N_e)`, `Δ = 3 ln10 / (T60 · fs)` | Diffuse tail, after `t_mix`                 | Lebart, Habets spectral subtraction |

The CTF model (Talmon, Cohen & Gannot 2009) is the practical workhorse: a
3-second IR at 48 kHz becomes, with a 1024/256 STFT, about 560 complex taps per
band. Those per-band filters are short, independent, and can be estimated by
least squares. The approximation drops the cross-band filters; Avargel & Cohen
(2007) [v] show that the number of cross-band filters worth estimating grows with
the input power and the length of the data, so for a short or noisy recording the
band-to-band model is not only cheaper but also the better estimator.

Converting a set of per-band filters back to a time-domain IR needs a
"pseudo-intrusive" step. Two forms exist:

- **Virtual measurement** (Rec-RIR [v]): pass a logarithmic sine sweep through
  the estimated CTF model, i.e. filter the sweep's STFT per band and invert, then
  convolve the result with the sweep's inverse filter, exactly as in a real
  swept-sine measurement. This needs only `Ĥ(k,ℓ')` and reuses
  `algo-dsp/measure/sweep`.
- **Deconvolution by the dry estimate**: compute `ĥ` by regularised (Wiener)
  deconvolution of `y` by `ŝ`. This needs `ŝ` and inherits its errors, but it is
  not limited by the band-to-band approximation.

---

## 3. What "direct sound" means here

The user-facing goal ("split into direct sound and impulse response") hides a
choice that has to be made explicitly:

- **Definition A, anechoic source**: `ŝ` is the source with the room fully
  removed, and `ĥ = δ(t) + h_room(t)` includes the direct path as a unit impulse.
  Convolving a new dry signal with `ĥ` puts it in the room at the original
  direct-to-reverberant ratio (DRR).
- **Definition B, direct + early**: `ŝ` keeps the first few milliseconds (direct
  path and very early reflections, i.e. the "body"). `ĥ` holds only what follows.
  This is perceptually more stable, because early reflections are nearly impossible
  to separate monaurally and removing them causes comb-filter artefacts. WPE
  realises this definition implicitly through its prediction delay [v].
- **Definition C, wet-only IR**: `ĥ_wet = ĥ − δ`, for use on a send/return bus with
  the dry signal mixed in separately. This is trivially derived from A or B.

Recommendation: return A by default, expose the split point (`EarlyCutMs`, default
≈ 0 for A, 5–10 ms for B), and always provide C as a convenience. Document `ĥ`'s
normalisation: direct-path peak = 1.0 at sample `PreDelay`.

---

## 4. Music versus speech

Almost all of the literature targets **speech**. Music changes several assumptions,
both for better and for worse.

| Aspect                     | Speech                                      | Music                                                             | Consequence                                                                                     |
| -------------------------- | ------------------------------------------- | ----------------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| Temporal sparsity          | High (pauses, plosives)                     | Low (sustained notes, legato, pads)                               | Blind `T60` from free decays works on speech; on music only at note offsets and final chords    |
| Spectral prior             | Well-studied; large dry corpora (VCTK etc.) | Very diverse; dry music is rare                                   | Learned priors trained on speech do not transfer; NMF/harmonic priors help                      |
| Stationarity of the source | Short-time stationary (20 ms)               | Long sustained tones look like reverb                             | Risk: the algorithm "removes" sustain or a natural decay (piano, cymbals) as if it were room    |
| Intrinsic decay            | Rare                                        | Piano, guitar, percussion **decay naturally**                     | Instrument decay vs. room decay is ambiguous (another case of §1.2)                             |
| Reverb type                | Real rooms                                  | Often **artificial** (plates, algorithmic, modulated)             | Modulated reverbs are time-variant: an LTI IR is only an approximation                          |
| Channels                   | Mono typical                                | Stereo typical; often a decorrelated stereo reverb                | Stereo IR (1×2 or 2×2) needed; inter-channel coherence is a useful cue                          |
| Mix                        | One talker                                  | Many sources at different positions with different (or no) reverb | A full mix has no single `h`. Separate first (`algo-separate`) or estimate a common send reverb |
| Bandwidth                  | 8–16 kHz                                    | 20 kHz; reverb tails up to 5 s                                    | Larger models, longer filters                                                                   |

Relevant music-specific work:

- Saito et al. (ICASSP 2023) [v]: unsupervised removal of **artificial** reverb from
  vocals with a diffusion prior. Since the reverb operator is unknown in practice,
  it is estimated jointly with the signal.
- ReverbFX (2025) [v]: a dataset of IRs taken from reverb **plugins**, for
  singing-voice dereverberation. The best available training/test material for the
  "artificial reverb on a music stem" case.
- BUDDy extended version (Lemercier, Moliner et al. 2024/2025) [v]: adds singing
  voice at 44.1 kHz and reports better generalisation to unseen rooms than
  supervised methods.
- Kendrick, Cox et al. (JASA 2008) [v]: room parameters (`T60`, EDT) estimated
  blindly from music and speech using an ML decay model on the decay phases at
  the ends of notes and utterances. Two details matter for music: the **shortest**
  decays are taken as the ones with the most impulsive stop and the least
  contamination, and Kendrick et al. (2007) fit a **multi-decay** ML model
  because a single exponential is too simple for real rooms. Reported accuracy
  for music is within the difference limen for `T60 < 4 s`.
- Tsilfidis & Mourjopoulos (JASA 2011; AES 2011) [v]: blind single-channel
  late-reverb suppression driven by an auditory masking model that acts only
  where the reverberation is audible. Evaluated on speech **and music**, on
  natural and artificial reverb, and tuned for sound-engineering use. It is the
  best classical reference for "do not over-process" (§8, pitfall 9).
- Mahkonen et al. (DAFx 2013) [v]: spectral subtraction steered by a
  time-frequency linear-prediction model, evaluated on heavily reverberated and
  compressed polyphonic **live music** (SDR and beat-tracking accuracy).
- Koo, Paik & Lee (ICASSP 2021) [v]: reverb **conversion** between mixed vocal
  tracks with a U-Net. Their motivation is a warning for this repo: production
  reverb is a black-box plugin, often on a send bus, with EQ and compression
  before and after it, so an explicit IR is only an approximation of the chain.
- Makris, Barják & Kaliakatsos-Papakostas (2026) [v]: cold diffusion for
  dereverberating **stereo drum stems** at 44.1 kHz, with metrics made for
  percussive audio. The only percussive-specific work found.
- Music Source Restoration (Zang et al. 2025; MSRBench; challenge summary 2026)
  [v]: a task and dataset (RawStems, 578 songs, 354 h, unprocessed stems in 8
  instrument groups) for undoing production effects per stem, reverb included.
  This is the first sizeable source of **truly unprocessed** music stems.
- AnyRIR (Lee, Meyer-Kahlen, Prawda, Välimäki & Schlecht 2025) [v]: **informed**,
  not blind: the RIR is estimated from background music whose clean reference is
  retrieved by music recognition, with an ℓ1 regression in the time-frequency
  domain that tolerates non-stationary interference. Relevant in two ways: it is
  the right tool when the dry track is available, and its robust ℓ1 solver is the
  right solver for the "deconvolve `y` by `ŝ`" step of §5.2, where the error in
  `ŝ` is impulsive and heavy-tailed.

No published method was found (December 2026) that estimates a **single convolution
IR from a full multi-instrument mix**. The realistic scopes are therefore: (a) a
solo instrument or vocal recorded in a room, (b) a stem with an artificial reverb, (c)
an ensemble recorded with one stereo pair in one room (one dominant `h` per
channel), and (d) a full mix after source separation.

---

## 5. Method families

### 5.1 Parametric / statistical estimation (estimate the room, synthesise the IR)

**Idea**: do not estimate `h` sample by sample. Estimate a handful of room
parameters blindly (`T60(f)` per octave or third-octave band, `DRR`, early energy,
pre-delay, optionally `t_mix`), then **synthesise** an IR that matches them: direct
impulse + sparse early part + Polack tail of band-filtered decaying noise.

- **Blind `T60`**, three classical families:
  - _ML decay fit on free-decay segments._ Ratnam et al. (2003) [v]: model the
    decay as exponentially damped Gaussian noise and estimate the decay constant
    by maximum likelihood in a sliding window, then take an order statistic of
    the estimates. Löllmann, Yilmaz, Jeub & Vary (2010) [v] make it practical:
    downsample, **pre-select** candidate decays (a run of sub-frames with falling
    energy) before running the ML fit, and track the result with a histogram.
    A MATLAB reference implementation is public (valid for roughly 0.2–1.2 s).
    Kendrick et al. (§4) is the music variant.
  - _Spectral decay distributions (SDD)._ Wen, Habets & Naylor (2008) [v]: fit a
    line to the log-energy envelope of every STFT band over short spans and map
    the **negative-side variance** of the histogram of slopes to `T60`. No
    explicit segment detection, hence attractive for dense music. Eaton,
    Gaubitch & Naylor (2013) [v] make it robust to noise (0–35 dB SNR) and
    cheaper.
  - _Blur kernel._ Lim, Thomas & Tashev (2015) [v] treat reverberation as a
    one-sided exponential blur of the spectrogram along time and estimate the
    kernel.
  - Eaton et al., **ACE Challenge** (2016) [v]: the reference benchmark for blind
    `T60` and `DRR` estimation, with a corpus and the results of many methods.
    A recurring finding around it: `T60` estimators are strongly biased by
    additive noise, so the noise floor has to be estimated first.
  - Learned estimators: Gamper & Tashev (2018); Götz, Tuna, Walther & Habets
    (2022) [v] (CRNN that tracks a **changing** `T60`); BERP (2024) [v] (room
    acoustic and physical parameters from noisy single-channel speech with a
    stochastic RIR model); DARAS (2025) [v].
- **Blind `DRR`**: from the coherence between channels (multi-mic), from the
  modulation spectrum, or learned. Monaural `DRR` is the weakest link of the
  classical chain: the best ACE-corpus result is a DNN that estimates direct and
  reverberant masks (Mack, Deng & Habets 2020) [v]. A classical estimator should
  therefore report `DRR` with a wide confidence interval and let the joint stage
  (§5.4) refine it.
- **Fitting a decay that has a noise floor**: do not fit a line to a Schroeder
  curve. Fit `Σ_i A_i e^(−t/τ_i) + N` directly: nonlinear regression with a noise
  term (Karjalainen et al. 2002), Bayesian estimation and model selection for the
  number of slopes (Xiang & Goggans 2001, 2003) [v], or DecayFitNet (Götz et al. 2022) [v], which is a small network trained on synthetic decays and is
  deterministic at inference. The same model serves the blind case (fit it to the
  pooled free decays) and the post-processing of §5.2 (fit it to the estimated
  IR).
- **Mixing time**: the normalised echo density of Abel & Huang (2006) [v] counts
  the samples outside one standard deviation in a sliding window and normalises
  by the Gaussian expectation; it reaches 1 where the response is fully mixed.
  It gives a data-driven split point between "early" and "late" for an estimated
  IR, and a check that a synthesised tail is dense enough.
- **Synthesising the tail**: band-filtered Gaussian noise (Moorer, Polack) is
  the baseline. Velvet noise is a cheaper, smoother-sounding alternative with a
  parametric form: filtered velvet noise (Välimäki et al. 2017) [v], interleaved
  velvet noise (Välimäki & Prawda 2021) [v], and dark velvet noise (Fagerström
  et al. 2022, 2024) [v], whose extended form fits **non-exponential** decays and
  a time-varying spectrum, i.e. exactly the cases where one `T60(f)` is not
  enough.
- **Dereverberation from the parameters**: Lebart et al. (2001) give the
  late-reverb PSD estimator in §2, which takes all energy older than the mixing
  time for reverberation; Habets (2009) generalises it to `T60` + `DRR`, which
  leaves the direct sound of a held note out of it.
  Spectral subtraction or Wiener gain with that PSD yields `ŝ`. Braun, Schwartz,
  Gannot & Habets (2016) [v] estimate the same PSD without `T60` or `DRR`, by
  tracking relative CTF coefficients with a Kalman filter, at similar quality.
  Braun et al. (2018) [v] classify and compare the late-PSD estimators; the
  spatial-coherence ones fail at high direct-to-diffuse ratios.

Pros: robust, cheap, needs little data, the output is always a clean,
noise-free IR, and it works well for music where the excitation is unknown and
dense. Cons: early reflections, the "fingerprint" of the room, are lost or must
be synthesised generically; the stereo image is not reproduced exactly; modulation
and non-exponential decays (coupled rooms, double slopes) need richer models
(e.g. multi-slope decay fitting, Götz, Schlecht et al., "DecayFitNet", 2022).

This is the closest to how a sound engineer would "match" a reverb, and it is the
best **first** deliverable.

### 5.2 Linear prediction / inverse filtering (estimate the direct sound first)

- **WPE**, weighted prediction error (Nakatani et al. 2010; Yoshioka & Nakatani 2012) [v]: in each STFT band, predict the late reverberation from frames that lie at
  least `D` frames in the past (the prediction delay), and subtract it. The
  prediction filter is found by iteratively reweighted least squares under a
  time-varying Gaussian source model. It is blind, linear (no musical noise), works
  with one or more channels, and preserves the direct + early part (definition B).
  Multi-channel WPE is the most widely used blind dereverberation in practice (used
  in production ASR front ends; open-source `nara_wpe`).
- **Variants**: Laplacian / sparse priors (Jukić, van Waterschoot, Gerkmann &
  Doclo 2015) [v]; WPE with an NMF model of the source power spectrogram instead
  of a free per-bin variance (Jukić, Mohammadiha et al. 2015) [v], which is the
  natural form for music; "convolutive prediction" (Wang, Wichern & Le Roux 2021) [v], which replaces WPE's statistical target with a DNN estimate.
- **Long-term multi-step linear prediction** (Kinoshita, Delcroix, Nakatani &
  Miyoshi 2009) [v]: the predecessor of WPE. Estimate the late reverberation by
  delayed linear prediction, then remove it by **spectral subtraction** instead
  of by subtracting the prediction. It is defined for one channel as well as
  for several, and it is the bridge between this section and the spectral-gain
  dereverberation of §5.1: the two differ only in where the late-reverb estimate
  comes from.
- **HERB** (Nakatani, Kinoshita & Miyoshi 2007) [v]: single-channel inverse
  filter designed from **harmonicity**: enhance the harmonic part of the signal,
  and take the average ratio of enhanced to observed spectrum as the
  dereverberation filter. It needs long observations and was built for speech,
  but its prior (harmonic partials do not smear in time) is a property of pitched
  instruments too, and `algo-transcribe` can supply the pitch tracks.
- **From `ŝ` to `ĥ`**: once a good `ŝ` exists, estimate `h` non-blindly by
  regularised (Wiener / Tikhonov) deconvolution of `y` by `ŝ`, per band, then
  synthesise the time-domain IR. In its plain form this "pseudo-intrusive" step is
  what `algo-dsp/dsp/conv.Deconvolve` does in its Wiener mode. Package `informed`
  does it with a robust loss and for a response of limited length, which matters as much:
  it takes the noise of all frequencies between two partials together
  ([decisions.md](decisions.md), item 4.5).

Pitfall: the IR obtained this way inherits the estimation error of `ŝ` as a noise
floor in the tail. Post-process it: detect the noise floor (Lundeby et al. 1995)
and replace the tail below it by the parametric decay of §5.1. Because the error
in `ŝ` is not Gaussian (missed onsets, musical noise), an ℓ1 data term (AnyRIR,
§4) is a better fit than the ℓ2 term behind Wiener deconvolution.

Pitfall for music: WPE's source model is a free variance per time-frequency bin.
A sustained note is predictable from its own past, so with a long filter WPE
removes part of the sustain together with the reverb. Counter-measures: a longer
prediction delay, a shorter filter at low frequencies, and a structured source
model (NMF). An NMF whose activations are free in every frame can still explain room
decay as source variance, and gained too little to be kept
([decisions.md](decisions.md), item 4.3). No published
evaluation of WPE on sustained instrument tones was found, so the bench has to
measure this itself (§7).

### 5.3 Multichannel blind system identification (the identifiable case)

With `M ≥ 2` channels and one source, `y_i * h_j = y_j * h_i` holds for every pair
(the **cross-relation**, Xu, Liu, Tong & Kailath 1995). Stacking these gives a linear
homogeneous system whose null space is `[h_1; h_2; …]`, unique up to one scalar,
**provided** that (a) the channel IRs share no common zeros, (b) the IR length is
known or not overestimated, and (c) the source is sufficiently exciting.

- Batch: SVD / least eigenvector of the cross-relation correlation matrix.
- Adaptive: MCLMS and the frequency-domain normalised MCFLMS (Huang & Benesty
  2002–2003), which can track long IRs.
- Inversion: MINT (Miyoshi & Kaneda 1988) inverts SIMO channels exactly with FIR
  filters even when each channel is non-minimum-phase, which is impossible with one
  channel. Partial MINT / relaxed variants are more robust to estimation error.

Reality check: for room IRs of thousands of taps, the cross-relation is very
sensitive to noise, near-common zeros (both mics see the same strong room modes)
and order overestimation, which produces a spurious common factor. Published
successes mostly use short IRs or high SNR. The Imperial College group documented
each failure mode: exact common zeros and a two-stage fix (Lin, Gaubitch & Naylor
2006), **near**-common zeros, which are the normal case for long acoustic
channels, and forced spectral diversity as a remedy (Naylor, Lin & Khong 2008;
Khong, Lin & Naylor 2008) [v], and the effect of sensor noise on the
cross-relation error (Thomas et al. 2012) [v]. Li, Gannot & Horaud (2017/2018)
[v] state it outright: the time-domain cross-relation is not suitable for room
IRs. Use it as a **refinement** of the early part (first 20–80 ms), where the IR
is short and the identifiability gain is large, not for the whole tail.

Two formulations survive that reality check and are the ones to implement:

- **Cross-relation in the CTF domain** (Li, Gannot & Horaud) [v]: per STFT band
  the channel is a short CTF, so the cross-relation system is small and
  well-conditioned. One trap: an oversampled STFT gives all channels the same
  common zeros, so the CTFs are identified from oversampled signals but with
  **critically sampled** filters. The source is then recovered by an ℓ1-minimal
  inverse with an ℓ2 fit tolerance tied to the noise power; the journal version
  uses CTF magnitudes only (non-negative equalisation).
- **Off-grid echo retrieval** (MULAN, Tukuljac et al. 2018; BLASTER, Di Carlo et
  al. 2020) [v]: do not estimate taps at all. Model the early part of each
  channel as a few echoes with continuous delays and amplitudes, and solve the
  frequency-domain cross-relation over a continuous dictionary. The output, a
  list of `(delay, gain)` per channel, is exactly the "sparse early part" of
  §1.1 and is not limited by the sampling grid. dEchorate (Di Carlo et al. 2021) [v] is the matching test set: 1800 RIRs with annotated echo timings.

For **stereo music** this matters: an A/B or ORTF pair in a real room is a SIMO
system with one dominant source, so the cross-relation constrains exactly the
early reflections the monaural methods cannot recover. It does **not** apply to
artificial stereo reverbs (two decorrelated, independent tails) or to multi-source
mixes.

### 5.4 Joint (alternating) optimisation with explicit priors

Formulate the split directly as an optimisation:

```
min_{s, h}  ‖y − s * h‖²  +  λ_s · R_s(s)  +  λ_h · R_h(h)
subject to  h[0] = 1 (direct path), h follows the decay model
```

and alternate: fix `h`, solve for `s` (a regularised inverse problem); fix `s`,
solve for `h` (least squares, usually per CTF band). Examples:

- Non-negative CTF + NMF source model: `|Y|² ≈ |H|² ⊛ (W·H_nmf)`. Robust,
  phase-free, and **especially natural for music** (NMF fits notes and
  harmonics).
  - Kameoka, Nakatani & Yoshioka (2009) [v]: blind deconvolution of the
    spectrogram with non-negativity and a sparsity regulariser; the update is a
    special case of non-negative matrix factor deconvolution. Fast, and robust to
    a moving source because the phase is dropped.
  - Mohammadiha, Smaragdis & Doclo (2015); Mohammadiha & Doclo (2016) [v]: N-CTF
    for the room plus NMF for the source, in two forms. _Integrated_: the NMF
    model replaces the source inside the N-CTF cost. _Weighted_: separate N-CTF
    and NMF costs are summed. The weighted form scored better, but its best
    weight depended on the room and the NMF model, so it has to be a bench
    parameter. A temporal-dependency extension helped only at long `T60`.
  - Mixed penalisation in convolutive NMF (2017) [v] and switching divergences
    (2018) [v] refine the penalty and the divergence of the same model.
  - Nigam (2016, posted 2025) [v]: NMFD applied to the NMF **activations**
    instead of the spectrogram, which makes the room filter one short
    non-negative kernel shared by all components. Gains were reported as
    inconsistent; worth one bench run because the model is tiny.
  - None of these constrains `|H|²` to a decay model. Adding the subband
    exponential-decay parametrisation of BUDDy (§5.6) to N-CTF + NMF is the
    combination proposed in §9 and, as far as this search found, unpublished.
  - Package `joint` has the decay of the parametric layer behind one free energy per
    third octave, and the NMF in both forms. What keeps room and source apart was
    the question, and a source that is free or has 12 to 40 spectra does not do it. On the
    development set of `bench`, updates of the room from the residual of the source model (per
    bin or per third octave, per lag or as one factor, with and without a prior) gained up to
    0.8 dB in the tails and lost up to 0.9 dB in the rooms when they started from the estimated room. From the
    energies that `joint` uses, the best of them gained 0.1 dB in both medians and improved two recordings
    fewer, and most lost. Misfit and sparsity of a free source (ℓ1, ℓ½ and
    the logarithm), over a grid of room energies, tell no more about the energy of a band than a
    constant does. What does is when the source stops: fitting held and stopped sources to the energy between two
    onsets, the event model of `params`, brings the median error per band from 2.6 to 2.1 dB in
    tails and from 4.4 to 4.1 dB in rooms.
  - Much of what the direct sound gains has nothing to do with the free energies. The
    estimated room as a smooth power filter, a free source and the gain of the paper, modelled
    source over modelled recording, gain 1.8 and 1.9 dB (tails and rooms) where the suppression
    of `dereverb` gains 1.1 and 1.1 dB. With the energies that the events give and the NMF it is 3.6 and 2.1 dB.
  - Oracles on synthetic rooms mislead here. With the true energies per third octave the
    gain is 4.1 dB, but in tails most of the difference comes from above 10 kHz, where those of
    `bench` end and a click or a noise does not, and in rooms from below 450 Hz, where the late
    field of the renderer steps up by 7 to 14 dB behind the image sources.
- Variational Bayes / EM with a Kalman-filtered source (Schmid, Enzner et al. 2014;
  Gannot and others).
- The 2020 joint dry-speech/system estimation of arXiv 2007.12581 [v].

- Sparse blind deconvolution outside audio: the smoothed ℓ1/ℓ2 ratio (SOOT,
  Repetti et al. 2015) [v] is scale-invariant, so it does not have the
  `h → δ` trivial minimum of a plain ℓ1 penalty (§8, pitfall 1). It was shown on
  seismic data, where the kernel is short and the reflectivity sparse. In audio
  the roles are reversed (the early IR is the sparse factor), and the method
  applies to the early part only.

These are attractive for a Go implementation because they need no training data,
and the priors can be tuned per material (speech, solo instrument, ensemble).

### 5.5 Supervised deep learning

Trained on synthetic pairs (`dry * rir → reverberant`):

- **FiNS** (Steinmetz, Ithapu & Calamia, WASPAA 2021) [v]: time-domain encoder →
  decoder that outputs direct sound + early reflections + filtered-noise late
  tail. Directly gives a convolution-ready IR, with perceptually good `T60` and
  `DRR`. Unofficial PyTorch code: `kyungyunlee/fins` [v].
- **SG-RIR** (Liao et al., Interspeech 2023) [v]: segmental generative network
  for the time-domain RIR.
- **DARAS** (2025) [v]: encoder + cross-attention fusion, monaural speech.
- **Rec-RIR** (Wang & Li, 2025; v2 January 2026, submitted to ICASSP 2026) [v]:
  a DNN maps the reverberant spectrum to a CTF filter, trained by reconstructing
  the reverberant spectrum; a virtual swept-sine measurement through that filter
  (§2) then gives the RIR. Evaluated on `RT60`, `DRR`, clarity; reported as state
  of the art; code is public (Audio-WestlakeU). Its second stage is network-free
  and reusable here as it is.
- **Yet another generative model for RIR estimation** (Lee, Choi & Lee, WASPAA 2023) [v] and **Gencho** (Lin, Su, Anand, Jin, Kim & Smaragdis, 2026) [v]:
  generative decoders (the latter a diffusion transformer producing a 48 kHz,
  1 s complex-spectrogram RIR) conditioned on an encoding of the reverberant
  speech. Gencho first extracts the early-reflected component with speech
  enhancement and encodes early and late parts separately. Gencho reports
  richer RIRs than non-generative baselines at similar standard metrics: a
  point estimate of an RIR is smoother than any real one.
- **Speech dereverberation constrained on RIR characteristics** (2024) [v].
- **Parametric reverb estimation**: Differentiable Artificial Reverberation (Lee,
  Choi & Lee 2021/2022) [v] estimates parameters of differentiable velvet-noise and
  FDN reverbs end to end. FDN matching with learned embeddings (2025) [v]. Blind
  audio-effect estimation with an auto-encoder + differentiable DSP (Peladeau &
  Peeters 2023) [v].

Weaknesses: they generalise poorly outside the training distribution, almost all are
trained on speech, and they need a training pipeline and weights, which conflicts
with the "pure Go, no Python at runtime" style of the sibling repos (the
`algo-separate` route, porting inference to Go on `algo-tensor`, is possible but
expensive).

### 5.6 Unsupervised generative priors (posterior sampling)

The current state of the art for the joint problem:

- **BUDDy** (Moliner, Lemercier, Welker, Gerkmann & Välimäki, IWAENC 2024) [v]:
  single-channel blind **joint** dereverberation and RIR estimation. A diffusion
  model trained only on **dry** audio is the source prior. The reverberation
  operator is a subband filter with exponential decay, and its parameters are
  optimised during posterior sampling. It outperforms earlier blind unsupervised
  methods and generalises better to unseen rooms than supervised ones. The extended
  version (arXiv 2408.07472) [v] adds 44.1 kHz singing voice and listening tests.
  Two details carry over to a network-free implementation. First, the operator is
  a band-to-band STFT filter, so it shares the CTF approximation error (it ignores
  leakage between bands). Second, after each update the RIR estimate is
  **projected** onto plausible RIRs; one projection enforces a minimum-phase lag
  with a Hilbert-transform method, which keeps the inverse filter stable.
  `algo-mixedphase` provides that projection.
- **GibbsDDRM** (Murata et al., ICML 2023): blind inverse problems with
  diffusion models; Saito et al. (2023) [v] apply DDRM-style sampling to vocal
  dereverberation.

This family is the closest published match to the exact goal of this repo:
it outputs both `ŝ` and a parametric `ĥ`, and it needs no paired data. It is also the
most expensive (hundreds of network evaluations per clip) and needs a trained
diffusion prior per signal domain. Its **operator model** (subband exponential
decay with learnable parameters) can be reused without the diffusion network,
inside the classical joint optimisation of §5.4.

### 5.7 Homomorphic and higher-order-statistics methods (the classical roots)

Two older lines are not competitive on their own but each contributes one
building block.

- **Homomorphic / long-term spectral averaging** (Stockham, Cannon &
  Ingebretsen 1975) [v]: the paper that named "blind deconvolution", and its
  test case was music: the restoration of acoustic Caruso recordings, with
  "reverberated and resonated sound" as the stated focus. In the log-spectral
  domain convolution is a sum. Averaging the log spectrum over many short frames
  that are shorter than the degradation separates the stationary factor (the
  system) from the changing one (the signal), given a **prototype** long-term
  spectrum of undegraded material of the same kind. This recovers only the
  magnitude response of a short `h`, i.e. the colouration. It is precisely the
  tool for the colouration convention of §1.2: it decides how much long-term
  spectrum goes to `s` and how much to the early `h`, and it makes the choice of
  prototype explicit.
- **Kurtosis maximisation** (Gillespie, Malvar & Florêncio 2001) [v]: the
  linear-prediction residual of a dry signal is peaky (glottal pulses, onsets);
  reverberation makes it more Gaussian. Adapt a subband inverse filter to
  **maximise the kurtosis of the LP residual**. This is one of the few
  single-channel criteria that responds to phase, so it can address the
  non-minimum-phase part that second-order methods cannot see (§1.2). In music
  it applies to onset-rich material (percussion, plucked strings), not to pads.

---

## 6. Comparison

| Family                       | Output `ĥ`                  | Needs training | Channels | Music suitability                    | Implementation effort (Go) |
| ---------------------------- | --------------------------- | -------------- | -------- | ------------------------------------ | -------------------------- |
| 5.1 Parametric               | Synthetic, clean            | No             | 1+       | Good (uses decays at offsets)        | Low                        |
| 5.2 WPE + pseudo-intrusive   | Measured-like, noisy tail   | No             | 1+       | Medium (sustain can be cut)          | Medium                     |
| 5.3 Cross-relation           | Exact early part            | No             | ≥ 2      | Good for real-room stereo recordings | Medium                     |
| 5.4 Joint optimisation (NMF) | Parametric or free          | No             | 1+       | Good (NMF fits music)                | Medium–high                |
| 5.5 Supervised DNN           | Direct (FiNS) or parametric | Yes, paired    | 1        | Poor unless retrained on music       | High (port + weights)      |
| 5.6 Diffusion posterior      | Parametric                  | Yes, dry only  | 1        | Good with a music prior              | Very high                  |
| 5.7 Homomorphic / kurtosis   | Colouration / phase only    | No             | 1        | Building blocks, not a full method   | Low                        |

---

## 7. Evaluation

Ground truth comes from **synthetic convolution**: take dry material and convolve it
with a known IR. Then compare.

**IR metrics** (`algo-dsp/measure/ir` already implements most of them):

- `T60` / `T30` / `T20` / EDT per octave band; error in % (just-noticeable
  difference ≈ 5 %);
- `DRR` (dB, JND ≈ 1–3 dB), `C50`, `C80`, `D50`, centre time `Ts`;
- energy decay curve (EDC, Schroeder integral) distance in dB;
- normalised projection misalignment (NPM; Morgan, Benesty & Sondhi 1998) for
  the exact-waveform case (5.3);
- log-spectral distance of early and late parts separately.

**Scores restricted to the band that `s` excites.** NPM, `DRR` and the
log-spectral distances compare the whole band, but no method, blind or told
`s`, recovers `h` where `s` has no energy (§1.2). On a band-limited source the
oracle that deconvolves `y` by the true `s` is then no ceiling of these
scores: on the `bench` grid its NPM stays at −5.2…−0.5 dB at any SNR, and the
trivial split `ĥ = δ` reads a lower one from a `DRR` of +5 dB on. The scorer
therefore reports each of these scores twice: over the whole band, and with
`h` and `ĥ` limited in the same way to the band that `s` excites. That band is
the set of frequencies at which the power spectrum of `s` (an averaged
periodogram after Welch 1967, segments of 1.46 Hz at 48 kHz), smoothed in
1/3 octave, is within 30 dB of its largest value. On the grid it covers all
of 44.7 Hz – 11.2 kHz for the impulse train, 63 % for the chirps, 44 % and
39 % for the hard and soft notes, 30 % for the plucked tones and 48 % for the
sustained chords. Restricted to it, the oracle reads a lower NPM than the
trivial split for every dry kind in every channel at 20 dB SNR and above, by
at least 16.7 dB (chirps), 4.6 and 3.5 dB (hard and soft notes), 8.2 dB
(plucked) and 1.1 dB (sustained chords), all at 20 dB SNR; at 10 dB the
sustained chords invert (−0.2 dB). The band `DRR` limits both responses to
the band before the window, so the truth is smeared as an ideal estimate is;
the oracle then reads it within 1.9 dB (sustained chords) and within 0.8 dB
for the other kinds at 40 dB SNR, where the whole-band `DRR` reads it
3.9…8.1 dB low. The band log-spectral distances of the oracle, smoothed, are
0.0…5.9 dB at 40 dB SNR where the whole-band ones are 1.5…9.6 dB: the band
reaches down to 30 dB below the largest power of `s`, where the Wiener
deconvolution of the oracle attenuates `ĥ`.

**Direct-sound metrics**: SI-SDR (scale-invariant signal-to-distortion ratio; Le
Roux, Wisdom, Erdogan & Hershey 2019), PESQ/STOI (speech only), SRMR
(speech-to-reverberation modulation ratio, non-intrusive), and for music the
frequency-weighted segmental SNR and listening tests (MUSHRA).

**Re-synthesis test** (the user-facing test): `‖y − ŝ * ĥ‖`, and the perceptual
test of convolving a **different** dry signal with `ĥ` and with the true `h`.

**Data** (check each licence before committing anything to `testdata/`):

| Kind                         | Source                                                                                                                                                                                                                                                         |
| ---------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| RIRs                         | OpenAIR; MIT IR Survey (Traer & McDermott 2016); ACE Challenge corpus; BUT ReverbDB; Aalto Arni; Motus; dEchorate; ReverbFX (plugin IRs) [v]; `algo-acoustics` simulation                                                                                      |
| Dry music                    | Aalto anechoic symphony recordings (Pätynen et al. 2008); Denon anechoic orchestral recordings; RawStems (unprocessed stems) [v]; MedleyDB / MUSDB18-HQ stems (**not truly dry**)                                                                              |
| Dry speech                   | VCTK, EARS, TIMIT (licensed)                                                                                                                                                                                                                                   |
| Real triplets (dry, IR, wet) | DIFFRIR (Wang et al. 2024): music played and recorded in four rooms, with the measured IR of the same path [v]; dEchorate (speech and noise played in the room, 25 GB HDF5) [v]; BUT ReverbDB (LibriSpeech test-clean retransmitted in five rooms, 117 GB) [v] |
| Real dry/wet pairs, no IR    | EGFxSet (Pedroza et al. 2022): direct guitar notes and the same notes through an amplifier's plate, spring and hall reverb [v]                                                                                                                                 |

Licences as found in December 2026. None of this is a substitute for reading the
licence file of the version actually downloaded (AGENTS.md rule 4):

| Dataset                      | Licence found                                                                                                                                                     | Usable in `testdata/`?          |
| ---------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------- |
| Arni (Aalto)                 | CC BY 4.0 per the Aalto research portal [v]; 5342 absorber configurations of one room                                                                             | Yes, with attribution           |
| Motus (Aalto)                | CC BY 4.0 per the Aalto research portal [v]; 3320 RIRs from 830 furnishings of one room                                                                           | Yes, with attribution           |
| dEchorate                    | CC BY 4.0 per Zenodo record 6576203 [v]                                                                                                                           | Yes, with attribution           |
| DIFFRIR                      | CC BY 4.0 per Zenodo record 11195833 [v]; the music clips are from the Free Music Archive, per-track licences not listed                                          | Local corpus yes; do not commit |
| EGFxSet                      | CC BY 4.0 per Zenodo record 7044411 [v]                                                                                                                           | Yes, with attribution           |
| BUT ReverbDB                 | CC BY 4.0 per the project page [v]; two tar archives of 8.7 GB and 117 GB                                                                                         | Yes, with attribution           |
| OpenAIR                      | Per file, CC BY-SA or CC BY-NC [v]; the anechoic snapshot on Zenodo (record 1186905) is tagged CC BY-SA 4.0 but repeats that caveat                               | Per file; never the NC ones     |
| EARS                         | CC BY-NC 4.0 [v]; 100 h anechoic speech at 48 kHz                                                                                                                 | No (NC); opt-in local path only |
| Aalto anechoic               | "Free for academic research", no named licence, MP3 [v]                                                                                                           | No; opt-in local path only      |
| PHENICX-Anechoic             | Zenodo record 840025 is tagged CC BY 4.0, but its own readme says CC BY-NC-SA 3.0, annotations non-commercial without redistribution, audio rights with Aalto [v] | No                              |
| ACE, MIT, ReverbFX, RawStems | Not checked                                                                                                                                                       | Check before use                |

The practical consequence: the committed bench runs on synthetic dry signals and
`algo-acoustics` IRs only. Real material is not committed. `cmd/corpus` fetches
a small corpus (733 MB) into the git-ignored `testdata/external/` from the
manifest `testdata/sources.json`, which records every licence
([testdata/README.md](../testdata/README.md)):

- **DIFFRIR**: real triplets of dry signal, measured IR and recording, mono and
  binaural, in four rooms.
- **Arni**: IRs of one room at five absorption settings (broadband `T20` 0.44 s
  to 1.21 s). Only the absorption changes, which is ideal for testing whether an
  estimator **tracks** `T60`.
- **EGFxSet**: guitar notes, direct and through an amplifier's plate, spring and
  hall reverb. Real pairs, no IR.
- **OpenAIR anechoic**: instruments, singing voice and a starter pistol, as dry
  sources for rendering.
- **EARS**: anechoic speech; non-commercial, so fetched only on request.

A measurement on the DIFFRIR triplets sets the scale for real data. Convolving
the dry signal with the measured IR reproduces the recording with a
signal-to-error ratio of 20 to 25 dB (median per room, measurement microphone)
and 13 to 23 dB (binaural). No estimate can do better on that material, so
real-data scores are read against this ceiling, not against the 60 dB and more
that a synthetic scenario allows. The dry signals of DIFFRIR are produced music
with reverb of their own. A blind method cannot tell that reverb from the
room's (§1.2), so on this set the IR estimate and the re-synthesis are scored
against the measurement, and `ŝ` against the dry signal only as a loose
indication.

`algo-acoustics` is a strong asset here: it can generate unlimited IRs with known
`T60`, `DRR` and geometry, including binaural and stereo pairs, which gives full
control over test difficulty without licence issues.

---

## 8. Practical pitfalls

1. **Ill-posedness (§1.2).** Without explicit priors, alternating minimisation
   converges to the trivial solution `h = δ, s = y`. Always initialise `h` with the
   parametric estimate of §5.1 and constrain the direct path.
2. **The source already contains reverb.** "Dry" recordings and sample libraries
   contain room sound; the algorithm can only remove reverb relative to its
   prior's idea of dry.
3. **Natural decays.** Piano, cymbals and plucked strings decay exponentially
   by themselves. Treat decays longer than the room's estimated `T60` with suspicion,
   and estimate `T60` from the **ensemble** of decays (median / ML across many offsets),
   not from one.
4. **Time variance.** Modulated algorithmic reverbs, moving sources and performers
   turning around break LTI. Estimate on segments and check consistency.
5. **Noise floor.** Background noise looks like an infinite reverb tail. Estimate
   the noise PSD first (minimum statistics) and cut the IR at the Lundeby point.
6. **Length and cost.** A 5 s IR at 48 kHz = 240k taps. Work in the CTF domain,
   and use `algo-fft` for every convolution and correlation.
7. **Early reflections monaurally.** Their exact timing is essentially
   unrecoverable from one channel and dense music. Do not promise it; offer stereo
   cross-relation (5.3) as the way to get it.
8. **Stereo reverbs.** Real rooms give correlated channel IRs; artificial reverbs are
   often deliberately decorrelated. Estimate a 1×2 IR (mono in, stereo out) for
   convolution use, plus inter-channel coherence as a diagnostic.
9. **Over-dereverberation** removes body and sounds thin and phasey. Definition B
   (§3) and a user-facing "amount" parameter avoid it.

---

## 9. Recommendation for `algo-deconvolve`

A layered design, each layer usable on its own and each improving the next:

1. **Bench first.** A Go test harness that convolves dry material with
   `algo-acoustics` and measured IRs and scores every estimator with the metrics
   of §7. Without it there is no way to compare methods.
2. **Parametric estimator (§5.1)**: two independent blind `T60(f)` estimators
   that fail differently, so that their disagreement is a confidence measure:
   the ML decay fit on pre-selected free decays (Ratnam, Löllmann; shortest
   decays and multi-decay model after Kendrick for music) and the spectral decay
   distribution (Wen, Eaton), which needs no segment detection. Decays are fitted
   with an explicit noise term. `DRR` and pre-delay with an honest uncertainty.
   Synthesise a Polack or velvet-noise IR. Late-reverb PSD (Lebart, Habets) →
   spectral-gain dereverberation gives `ŝ`. Deliverable: a clean, plausible IR
   from any reverberant recording.
3. **Linear prediction (§5.2)**: multi-step LP with spectral subtraction
   (Kinoshita) as the single-channel baseline, then WPE, single and
   multi-channel, with an NMF source model for music. Then the pseudo-intrusive
   `ĥ`, by a virtual sweep through the CTF estimate and by robust (ℓ1)
   deconvolution of `y` by `ŝ`, followed by noise-floor detection and tail
   replacement with the parametric model from layer 2. Deliverable: a
   "measured-like" IR whose early part is data-driven.
4. **Joint refinement (§5.4)**: N-CTF + NMF (Mohammadiha & Doclo) with `|H|²`
   constrained to BUDDy's subband exponential-decay operator, the minimum-phase
   projection, and initialisation from layers 2–3.
5. **Stereo refinement (§5.3)** of the early 20–80 ms for real-room stereo
   recordings: cross-relation in the CTF domain (Li, Gannot & Horaud) and
   off-grid echo retrieval (BLASTER), not the time-domain cross-relation.
6. **Colouration and phase (§5.7)**: a homomorphic stage that makes the
   colouration convention of §1.2 an explicit, adjustable step, and optionally a
   kurtosis-based phase refinement for onset-rich material.
7. **Informed mode**: when the user does have the dry signal, the same ℓ1
   deconvolution (AnyRIR) gives the IR directly: package `informed`. It is the
   upper bound against which the blind layers are scored.
8. **Optional learned prior (§5.5/5.6)**: only if layers 2–6 plateau on the bench.
   Would follow the `algo-separate` pattern (pure-Go inference on `algo-tensor`).

A browser demo (Go compiled to WebAssembly, as in `algo-dsp`) sits on top of the
public API: load a recording, run a layer, listen to `ŝ`, inspect `ĥ` and its
decay, and export both.

### 9.1 Sibling libraries: what exists and what is missing

Surveyed on 2026-12-18 from the local checkouts; the `algo-dsp` rows were
updated on 2026-12-20 for v0.19.0. Versions: `algo-fft` v0.8.0, `algo-dsp`
v0.19.0 in the library module and in `bench` (v0.15.0 changed the
filter-design signatures against v0.13), `algo-linalg` v0.1.0, `algo-vecmath`
v0.1.3, `algo-approx` v0.2.0, `algo-tensor` v0.5.0, `algo-pde` v0.3.0,
`algo-acoustics` v0.3.0 (it corrects the air absorption of the ray tracer and
pins `algo-dsp` v0.18.0).
`algo-mixedphase` has no tag and still pins `algo-dsp` v0.5.1.

| Need                                                                                | Package                                             | Identifiers                                                                                                  |
| ----------------------------------------------------------------------------------- | --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Real / complex FFT                                                                  | `algo-fft`                                          | `NewPlanReal64`, `NewPlan64`, `Forward`, `Inverse`                                                           |
| Fast convolution                                                                    | `algo-fft`, `algo-dsp/dsp/conv`                     | `ConvolveReal64`, `NewRealConvolver`; `conv.Convolve`, `OverlapAddConvolve`                                  |
| Correlation, lag search                                                             | `algo-dsp/dsp/conv`                                 | `Correlate`, `CorrelateNormalized`, `AutoCorrelate`, `FindPeak`                                              |
| Non-blind deconvolution                                                             | `algo-dsp/dsp/conv`                                 | `Deconvolve` (`DeconvWiener`, `DeconvRegularized`), `InverseFilter`                                          |
| STFT / ISTFT, windows                                                               | `algo-dsp/dsp/stft`, `dsp/window`                   | `stft.New`, `Forward`, `Inverse`; `window.Generate`                                                          |
| Octave and third-octave bands                                                       | `algo-dsp/dsp/filter/bank`                          | `Octave(fraction, fs)`, `Bank.ProcessBlock`                                                                  |
| Fractional-octave smoothing                                                         | `algo-dsp/dsp/spectrum`                             | `SmoothFractionalOctave`, `Power`, `PowerAverager`                                                           |
| Resampling                                                                          | `algo-dsp/dsp/resample`                             | `Resample`, `ResampleAligned`                                                                                |
| Broadband IR metrics, Schroeder EDC                                                 | `algo-dsp/measure/ir`                               | `Analyzer.Analyze`, `SchroederIntegral`, `Clarity`, `FindImpulseStart`                                       |
| Band-wise IR metrics, `DRR`, Lundeby truncation, noise-compensated EDC              | `algo-dsp/measure/ir`                               | `Analyzer.AnalyzeBands`, `DRR`, `Lundeby`, `CompensatedSchroederIntegral`, `CompensatedDecayTimes`           |
| Decay-plus-noise model fit, one or two slopes                                       | `algo-dsp/measure/ir`                               | `Analyzer.FitDecay`, `FitDecayFunction`                                                                      |
| Averaged periodogram (Welch)                                                        | `algo-dsp/dsp/stft`                                 | `Transform.Welch`, `WelchInto`                                                                               |
| Cholesky, least squares, Hermitian eigen-decomposition, L-BFGS, Levenberg–Marquardt | `algo-linalg` (`linalg`, `optimize`)                | `Cholesky`, `CholeskyComplex`, `SolveLeastSquares`, `EigenHermitian`; `optimize.LBFGS`, `LevenbergMarquardt` |
| Sweep measurement (for the virtual sweep)                                           | `algo-dsp/measure/sweep`                            | `LogSweep.Generate`, `InverseFilter`, `Deconvolve`                                                           |
| HPSS, soft masks                                                                    | `algo-dsp/dsp/separate`                             | `NewHPSS`, `SeparateSignal`, `SoftMasks`, `ApplyMask`                                                        |
| NMF with β-divergence, learned or fixed dictionary                                  | `algo-dsp/dsp/separate`                             | `NewNMF`, `NMF.Fit`, `FitActivations`, `FitInto`                                                             |
| Onsets, frame features, silence                                                     | `algo-dsp/measure/music/onset`, `.../features`      | `onset.Detect`, `features.Extract`, `features.Silence`                                                       |
| Spectral gain (Wiener, subtraction)                                                 | `algo-dsp/dsp/effects/restoration`                  | `NewNoiseProfile`, `NewNoiseReducer`                                                                         |
| Noise PSD tracking by minimum statistics                                            | `algo-dsp/dsp/effects/restoration`                  | `NewMinimumStatistics`, `MinimumStatistics.Update`, `NoiseInto`                                              |
| Noise, sweeps, impulses                                                             | `algo-dsp/dsp/signal`                               | `Generator.WhiteNoise`, `PinkNoise`, `LogSweep`, `Impulse`, `EnvelopeFollower`                               |
| Velvet and dark velvet noise                                                        | `algo-dsp/dsp/signal`                               | `Generator.VelvetNoise`, `VelvetNoisePulses`, `DarkVelvetNoise`, `DarkVelvetNoisePulses`                     |
| Real and complex cepstrum                                                           | `algo-dsp/dsp/cepstrum`                             | `cepstrum.New`, `Transform.Real`, `Complex`, `InverseComplex`, `MinimumPhase`                                |
| LPC, Levinson–Durbin                                                                | `algo-dsp/dsp/lpc`                                  | `lpc.Analyze`, `LevinsonDurbin`, `Residual`, `Synthesize`                                                    |
| Convolution reverb (audition)                                                       | `algo-dsp/dsp/effects/reverb`                       | `NewConvolutionReverb`                                                                                       |
| Shoebox and mesh IRs, stereo and binaural                                           | `algo-acoustics` (`scene`, `ism`, `raytrace`, `ir`) | `ism.ISMSolver.Solve`, `ir.RenderMono`, `Renderer.RenderStereo`                                              |
| Stochastic late tail from energy histograms                                         | `algo-acoustics/ir`, `hybrid`                       | `RenderMonoPoisson`, `HistogramToPoissonBuffer`                                                              |
| Minimum phase                                                                       | `algo-mixedphase/mixedphase`                        | `MinimumPhase`, `MinimumPhaseWith` (`MethodCepstrum`, `MethodHilbert`)                                       |
| SIMD block arithmetic                                                               | `algo-vecmath`                                      | `DotProduct`, `AddScaledBlockInPlace`, `MulBlock`, `Power`, `Magnitude`                                      |
| Fast `exp` / `log` in hot loops                                                     | `algo-approx`                                       | `FastExp`, `FastLog`, `FastExpBatch64`                                                                       |
| WAV I/O                                                                             | `github.com/cwbudde/wav`                            | `NewDecoder(...).FullPCMBuffer`, `NewEncoder(...).Write`                                                     |

Missing in every sibling, and therefore upstream work before the layer that
needs it (PLAN, upstream items):

- **IR analysis**: nothing is missing any more. `DRR`, Lundeby truncation,
  the noise-compensated EDC and band-wise metrics arrived with `algo-dsp`
  v0.17.0, the decay-plus-noise model fit with v0.19.0.
  `algo-acoustics/metrics` still re-implements `algo-dsp/measure/ir` and
  lacks them.
- **Linear algebra and optimisation**: a singular value decomposition. The
  rest arrived with `algo-linalg` v0.1.0 (see the table); WPE needs its
  complex Hermitian solve per band, the joint stage its L-BFGS.
  `algo-mixedphase` (`normal.go`, `lbfgs.go`, `complexls.go`) and
  `algo-tom/physical/match` (`linalg.go`, `decay.go`) still hold their
  unexported copies.
- **MCRA noise tracking**, **NMFD**, **offset / free-decay detection**, and a
  **parametric Polack tail** (`algo-piano/irsynth.GenerateRoom` is an ad-hoc
  one). NMF, minimum-statistics noise tracking, velvet noise, the cepstrum and
  Levinson–Durbin arrived with `algo-dsp` v0.17.0.
- **Not usable yet**: `algo-separate` is a skeleton; `algo-transcribe` has the
  model forward pass but no public note decoding, so pitch tracks for a
  harmonicity prior are not available; `algo-tensor` lacks GroupNorm, GELU and a
  weight reader, so no U-Net or diffusion prior can run.

The browser demo in [web/](../web/README.md) has the same build as `algo-dsp/web`
(Go → WebAssembly, `web/wasm/main.go`, plain JS, GitHub Pages) and the Web Worker of
`algo-mixedphase/web`.

API sketch (subject to design review):

```go
type Result struct {
    Direct   [][]float64 // per channel, ŝ
    IR       [][]float64 // per output channel; direct path = 1.0 at PreDelay
    WetIR    [][]float64 // IR without the direct path (definition C)
    PreDelay int         // samples
    Params   RoomParams  // T60 per band, DRR, EDT, C80, noise floor …
}

func Split(y [][]float64, fs float64, opts Options) (Result, error)
```

---

## 10. References

Theory and models

- J. A. Moorer, "About this reverberation business," _Computer Music Journal_ 3(2), 1979.
- J.-D. Polack, "La transmission de l'énergie sonore dans les salles," thesis, Le Mans, 1988.
- R. Talmon, I. Cohen, S. Gannot, "Relative transfer function identification using convolutive transfer function approximation," _IEEE TASLP_ 17(4), 2009.
- C. F. Eyring, "Reverberation time in 'dead' rooms," _JASA_ 1(2), 1930.
- H. Kuttruff, _Room Acoustics_, 6th ed., CRC Press, 2016 (chapter 5: the reverberation time with the absorption of the air).
- M. R. Schroeder, "New method of measuring reverberation time," _JASA_ 37, 1965.
- A. Lundeby et al., "Uncertainties of measurements in room acoustics," _Acustica_ 81, 1995.
- P. J. Huber, "Robust estimation of a location parameter," _Annals of Mathematical Statistics_ 35(1), 73–101, 1964; _Robust Statistics_, Wiley, 1981 (the loss of `informed`, and its solution by modified residuals).
- T. F. Chan, "An optimal circulant preconditioner for Toeplitz systems," _SIAM Journal on Scientific and Statistical Computing_ 9(4), 766–771, 1988.
- R. Martin, "Noise power spectral density estimation based on optimal smoothing and minimum statistics," _IEEE TSAP_ 9(5), 2001.
- B. W. Silverman, _Density Estimation for Statistics and Data Analysis_, Chapman & Hall, 1986 (section 3.4: the rule of thumb for the bandwidth of a kernel density, used by `params` to group decay times).
- I. Cohen, "Noise spectrum estimation in adverse environments: Improved minima controlled recursive averaging," _IEEE TSAP_ 11(5), 2003.
- G. Weinreich, "Coupled piano strings," _JASA_ 62(6), 1474–1484, 1977 (why the partial of a string is more than one mode, which `params` uses to tell a string from a room).
- G. E. Peterson, H. L. Barney, "Control methods used in a study of the vowels," _JASA_ 24(2), 175–184, 1952 (the formants of the synthetic voice of `bench`).
- A. E. Rosenberg, "Effect of glottal pulse shape on the quality of natural vowels," _JASA_ 49(2B), 583–590, 1971 (its glottal pulse).
- D. H. Klatt, "Software for a cascade/parallel formant synthesizer," _JASA_ 67(3), 971–995, 1980 (its cascade of resonators). https://www.fon.hum.uva.nl/david/ba_shs/2009/klatt-1980.pdf
- E. Campione, J. Véronis, "A large-scale multilingual study of silent pause duration," Speech Prosody 2002, 199–202 (its pauses). https://mail.sprosig.org/sp2002/pdf/campione-veronis.pdf
- C. Févotte, J. Idier, "Algorithms for nonnegative matrix factorization with the β-divergence," _Neural Computation_ 23(9), 2011.
- P. Smaragdis, "Non-negative matrix factor deconvolution; extraction of multiple sound sources from monophonic inputs," ICA 2004.
- Y. Avargel, I. Cohen, "System identification in the short-time Fourier transform domain with crossband filtering," _IEEE TASLP_ 15(4), 1305–1319, 2007. [v] https://webee.technion.ac.il/Sites/People/IsraelCohen/Publications/TASL_May2007.pdf
- J. S. Abel, P. Huang, "A simple, robust measure of reverberation echo density," AES 121st Convention, paper 6985, 2006. [v] https://www.aes.org/e-lib/browse.cfm?elib=13819

Parametric and statistical estimation

- R. Ratnam, D. L. Jones, B. C. Wheeler, W. D. O'Brien Jr., C. R. Lansing, A. S. Feng, "Blind estimation of reverberation time," _JASA_ 114(5), 2877–2892, 2003. [v] https://www.ee.columbia.edu/~dpwe/papers/Ratnam03-reverb.pdf
- H. W. Löllmann, E. Yilmaz, M. Jeub, P. Vary, "An improved algorithm for blind reverberation time estimation," IWAENC 2010. [v] https://www.iks.rwth-aachen.de/publikationen/publications-detail//loellmann10a · MATLAB reference: https://mathworks.com/matlabcentral/fileexchange/35740-blind-reverberation-time-estimation
- J. Y. C. Wen, E. A. P. Habets, P. A. Naylor, "Blind estimation of reverberation time based on the distribution of signal decay rates," ICASSP 2008, 329–332, doi 10.1109/ICASSP.2008.4517613. [v] https://cris.fau.de/publications/212147359
- J. Eaton, N. D. Gaubitch, P. A. Naylor, "Noise-robust reverberation time estimation using spectral decay distributions with reduced computational cost," ICASSP 2013, 161–165. [v] https://www.commsp.ee.ic.ac.uk/~ndg/papers/Eaton2013.pdf
- F. Lim, M. R. P. Thomas, I. J. Tashev, "Blur kernel estimation approach to blind reverberation time estimation," ICASSP 2015, 41–45. [v] https://microsoft.com/en-us/research/wp-content/uploads/2015/04/Lim2015.pdf; follow-up: F. Lim, M. R. P. Thomas, P. A. Naylor, I. J. Tashev, "Acoustic blur kernel with sliding window for blind estimation of reverberation time," WASPAA 2015. [v] https://microsoft.com/en-us/research/wp-content/uploads/2017/04/Acoustic-Blur-Kernel-with-Sliding-Window-for-Blind-Estimation-of-Reverberation-Time-1.pdf
- J. Eaton, N. D. Gaubitch, A. H. Moore, P. A. Naylor, "Estimation of room acoustic parameters: The ACE Challenge," _IEEE/ACM TASLP_ 24(10), 2016. [v] results report: https://arxiv.org/abs/1606.03365 · https://www.imperial.ac.uk/a-z-research/speech-audio-processing/projects/ace-challenge/
- P. Kendrick, T. J. Cox, F. F. Li, Y. Zhang, J. A. Chambers, "Monaural room acoustic parameters from music and speech," _JASA_ 124(1), 278–287, 2008, doi 10.1121/1.2931960. [v] https://salford-repository.worktribe.com/output/1465753/monaural-room-acoustic-parameters-from-music-and-speech
- P. Kendrick, F. F. Li, T. J. Cox, Y. Zhang, J. A. Chambers, "Blind estimation of reverberation parameters for non-diffuse rooms," _Acta Acustica united with Acustica_ 93(5), 760–770, 2007. [v] https://salford-repository.worktribe.com/output/1473896/blind-estimation-of-reverberation-parameters-for-non-diffuse-rooms
- P. Götz, C. Tuna, A. Walther, E. A. P. Habets, "Blind reverberation time estimation in dynamic acoustic conditions," ICASSP 2022, 581–585. [v] https://arxiv.org/abs/2202.11790
- "BERP: A blind estimator of room acoustic and physical parameters," 2024. [v] https://arxiv.org/abs/2405.04476
- W. Mack, S. Deng, E. A. P. Habets, "Single-channel blind direct-to-reverberation ratio estimation using masking," Interspeech 2020. [v] https://www.isca-archive.org/interspeech_2020/mack20_interspeech.html
- K. Lebart, J.-M. Boucher, P. N. Denbigh, "A new method based on spectral subtraction for speech dereverberation," _Acta Acustica_ 87, 2001.
- E. A. P. Habets, "Speech dereverberation using statistical reverberation models," in _Speech Dereverberation_, Springer, 2010.
- E. A. P. Habets, S. Gannot, I. Cohen, "Late reverberant spectral variance estimation based on a statistical model," _IEEE SPL_ 16(9), 770–773, 2009, doi 10.1109/LSP.2009.2024791 (the energy model with the direct path that `params` solves for the `DRR` and `dereverb` runs forward). [v] https://webee.technion.ac.il/Sites/People/IsraelCohen/Publications/SPL_Sep2009.pdf
- M. Jeub, C. Nelke, C. Beaugeant, P. Vary, "Blind estimation of the coherent-to-diffuse energy ratio from noisy speech signals," EUSIPCO 2011, 1347–1351. [v] https://www.iks.rwth-aachen.de/fileadmin/publications/jeub11d.pdf
- A. Schwarz, W. Kellermann, "Coherent-to-diffuse power ratio estimation for dereverberation," _IEEE/ACM TASLP_ 23(6), 1006–1018, 2015. [v] https://arxiv.org/abs/1502.03784
- S. Braun, B. Schwartz, S. Gannot, E. A. P. Habets, "Late reverberation PSD estimation for single-channel dereverberation using relative convolutive transfer functions," IWAENC 2016. [v] https://www.microsoft.com/en-us/research/?p=502652
- S. Braun, A. Kuklasiński, O. Schwartz, O. Thiergart, E. A. P. Habets, S. Gannot, S. Doclo, J. Jensen, "Evaluation and comparison of late reverberation power spectral density estimators," _IEEE/ACM TASLP_, 2018. [v] https://www.microsoft.com/en-us/research/?p=502616
- M. Karjalainen, P. Antsalo, A. Mäkivirta, T. Peltonen, V. Välimäki, "Estimation of modal decay parameters from noisy response measurements," _JAES_ 50(11), 2002.
- N. Xiang, P. M. Goggans, "Evaluation of decay times in coupled spaces: Bayesian parameter estimation," _JASA_ 110, 1415–1424, 2001; "…: Bayesian decay model selection," _JASA_ 113, 2685–2697, 2003. [v]
- G. Götz, R. Falcón Pérez, S. J. Schlecht, V. Pulkki, "Neural network for multi-exponential sound energy decay analysis" (DecayFitNet), _JASA_ 152(2), 2022. [v] https://arxiv.org/abs/2205.09644
- V. Välimäki, B. Holm-Rasmussen, B. Alary, H.-M. Lehtonen, "Late reverberation synthesis using filtered velvet noise," _Applied Sciences_ 7(5), 483, 2017. [v] https://mdpi.com/2076-3417/7/5/483
- V. Välimäki, K. Prawda, "Late-reverberation synthesis using interleaved velvet-noise sequences," _IEEE/ACM TASLP_ 29, 2021. [v] https://acris.aalto.fi/ws/portalfiles/portal/94807831/Late_Reverberation_Synthesis_Using_Interleaved_Velvet_Noise_Sequences.pdf
- J. Fagerström, N. Meyer-Kahlen, S. J. Schlecht, V. Välimäki, "Dark velvet noise," DAFx 2022 [v] https://acris.aalto.fi/ws/portalfiles/portal/89271748/Fagerstr_m_et_alii_DARK_VELVET_NOISE.pdf; J. Fagerström, S. J. Schlecht, V. Välimäki, "Non-exponential reverberation modeling using dark velvet noise," 2024. [v] https://arxiv.org/abs/2403.20090

Music-specific dereverberation and reverb estimation

- A. Tsilfidis, J. Mourjopoulos, "Blind single-channel suppression of late reverberation based on perceptual reverberation modeling," _JASA_ 129, 1439–1451, 2011 [v]; music post-processing version at the AES 130th Convention, 2011. [v] https://aes.org/publications/elibrary-page/?id=15897
- K. Mahkonen, A. Eronen, T. Virtanen, E. Helander, V. Popa, J. Leppänen, I. D. D. Curcio, "Music dereverberation by spectral linear prediction in live recordings," DAFx 2013. [v] https://homepages.tuni.fi/tuomas.virtanen/papers/Mahkonen_DAFX2013.pdf
- J. Koo, S. Paik, K. Lee, "Reverb conversion of mixed vocal tracks using an end-to-end convolutional deep neural network," ICASSP 2021. [v] https://arxiv.org/abs/2103.02147
- D. Makris, A. Barják, M. Kaliakatsos-Papakostas, "A cold diffusion approach for percussive dereverberation," 2026. [v] https://arxiv.org/abs/2605.10256
- Y. Zang, Z. Dai, M. D. Plumbley, Q. Kong, "Music source restoration," 2025 [v] https://arxiv.org/abs/2505.21827; MSRBench [v] https://arxiv.org/abs/2510.10995; challenge summary [v] https://arxiv.org/abs/2601.04343
- K. Y. Lee, N. Meyer-Kahlen, K. Prawda, V. Välimäki, S. J. Schlecht, "AnyRIR: Robust non-intrusive room impulse response estimation in the wild," 2025. [v] https://arxiv.org/abs/2510.17788
- L. Wang, S. Doclo, "Correlation maximization-based sampling rate offset estimation for distributed microphone arrays," _IEEE/ACM TASLP_ 24(3), 571–582, 2016 (the search for the drift between two clocks in `informed`). [v] https://uol.de/fileadmin/user_upload/mediphysik/ag/sigproc/download/papers/SP2015_47.pdf

Homomorphic and higher-order statistics

- T. G. Stockham, T. M. Cannon, R. B. Ingebretsen, "Blind deconvolution through digital signal processing," _Proc. IEEE_ 63(4), 678–692, 1975, doi 10.1109/PROC.1975.9800. [v]
- B. W. Gillespie, H. S. Malvar, D. A. F. Florêncio, "Speech dereverberation via maximum-kurtosis subband adaptive filtering," ICASSP 2001, doi 10.1109/ICASSP.2001.940646. [v] https://www.microsoft.com/en-us/research/?p=158065
- A. Repetti, M. Q. Pham, L. Duval, E. Chouzenoux, J.-C. Pesquet, "Euclid in a taxicab: Sparse blind deconvolution with smoothed ℓ1/ℓ2 regularization," _IEEE SPL_ 22, 539–543, 2015. [v] https://arxiv.org/abs/1407.5465

Linear prediction

- T. Nakatani et al., "Speech dereverberation based on variance-normalized delayed linear prediction," _IEEE TASLP_ 18(7), 2010.
- T. Yoshioka, T. Nakatani, "Generalization of multi-channel linear prediction methods for blind MIMO impulse response shortening," _IEEE TASLP_ 20(10), 2012.
- A. Jukić, T. van Waterschoot, T. Gerkmann, S. Doclo, "Multi-channel linear prediction-based speech dereverberation with sparse priors," _IEEE/ACM TASLP_ 23(9), 2015. [v] https://www.inf.uni-hamburg.de/en/inst/ab/sp/publications/paper-in-journals-pdf/2015-jukic-et-al-ieee-acm-trans-audio-speech-language-process.pdf
- Z.-Q. Wang, G. Wichern, J. Le Roux, "Convolutive prediction for monaural speech dereverberation and noisy-reverberant speaker separation," 2021. [v] https://arxiv.org/abs/2108.07376
- A. Jukić, N. Mohammadiha, T. van Waterschoot, T. Gerkmann, S. Doclo, "Multi-channel linear prediction-based speech dereverberation with low-rank power spectrogram approximation," ICASSP 2015. [v] https://www.inf.uni-hamburg.de/en/inst/ab/sp/publications/paper-for-conf-pdf/2015-jukic-mohammadiha-vanwaterschoot-gerkmann-doclo-ieee-int-conf-acoust-speech-signal-process-icassp-brisbane-australia-apr2015.pdf
- K. Kinoshita, M. Delcroix, T. Nakatani, M. Miyoshi, "Suppression of late reverberation effect on speech signal using long-term multiple-step linear prediction," _IEEE TASLP_ 17(4), 534–545, 2009. [v] https://www.ee.columbia.edu/~dpwe/papers/KinDNM09-dereverb.pdf
- T. Nakatani, K. Kinoshita, M. Miyoshi, "Harmonicity-based blind dereverberation for single-channel speech signals," _IEEE TASLP_ 15(1), 80–95, 2007. [v]
- L. Drude et al., "NARA-WPE: A Python package for weighted prediction error dereverberation," ITG 2018.
- R. Haeb-Umbach, T. Nakatani et al., Interspeech 2019 tutorial on dereverberation. [v] https://ei.uni-paderborn.de/fileadmin/elektrotechnik/fg/nth/Forschung/Publications/Interspeech_2019_Tutorial/IS2019_dereverberation.pdf

Multichannel blind identification and inversion

- G. Xu, H. Liu, L. Tong, T. Kailath, "A least-squares approach to blind channel identification," _IEEE TSP_ 43(12), 1995.
- Y. Huang, J. Benesty, "A class of frequency-domain adaptive approaches to blind multichannel identification," _IEEE TSP_ 51(1), 2003.
- M. Miyoshi, Y. Kaneda, "Inverse filtering of room acoustics," _IEEE TASSP_ 36(2), 1988.
- X. S. Lin, N. D. Gaubitch, P. A. Naylor, two-stage blind identification of SIMO systems with common zeros, 2006. [v] https://www.commsp.ee.ic.ac.uk/~xl404/papers/Lin2006.pdf
- P. A. Naylor, X. Lin, A. W. H. Khong, near-common zeros in blind identification of SIMO acoustic systems, 2008 [v] https://www.commsp.ee.ic.ac.uk/~xl404/papers/Naylor2008.pdf; A. W. H. Khong, X. Lin, P. A. Naylor, clustering of near-common zeros, 2008. [v] https://www.commsp.ee.ic.ac.uk/~xl404/papers/Khong2008.pdf (exact titles to be taken from the PDFs)
- M. R. P. Thomas et al., effect of additive sensor noise on cross-relation-based SIMO blind system identification, 2012. [v] https://www.commsp.ee.ic.ac.uk/~ndg/papers/Thomas2012.pdf (exact title to be taken from the PDF)
- X. Li, S. Gannot, R. Horaud, "Blind multichannel identification and equalization for dereverberation and noise reduction based on convolutive transfer function," 2017 [v] https://arxiv.org/abs/1706.03652; journal version "Multichannel identification and nonnegative equalization for dereverberation and noise reduction based on convolutive transfer function," _IEEE/ACM TASLP_ 26(10), 1755–1768, 2018. [v]
- H. Peic Tukuljac, A. Deleforge, R. Gribonval, "MULAN: A blind and off-grid method for multichannel echo retrieval," NeurIPS 2018. [v] https://arxiv.org/abs/1810.13338
- D. Di Carlo, C. Elvira, A. Deleforge, N. Bertin, R. Gribonval, "BLASTER: An off-grid method for blind and regularized acoustic echoes retrieval," ICASSP 2020. [v] https://hal.univ-lorraine.fr/hal-02469901v3

Joint estimation with priors

- H. Kameoka, T. Nakatani, T. Yoshioka, "Robust speech dereverberation based on non-negativity and sparse nature of speech spectrograms," ICASSP 2009, 45–48. [v] https://doi.ieeecomputersociety.org/10.1109/ICASSP.2009.4959516
- N. Mohammadiha, P. Smaragdis, S. Doclo, "Joint acoustic and spectral modeling for speech dereverberation using non-negative representations," ICASSP 2015, 4410–4414. [v]
- N. Mohammadiha, S. Doclo, "Speech dereverberation using non-negative convolutive transfer function and spectro-temporal modeling," _IEEE/ACM TASLP_ 24(2), 276–289, 2016, doi 10.1109/TASLP.2015.2501724. [v] https://arxiv.org/abs/1709.05557
- "Mixed penalization in convolutive nonnegative matrix factorization for blind speech dereverberation," 2017. [v] https://arxiv.org/abs/1706.00114
- "Switching divergences for spectral learning in blind speech dereverberation," 2018. [v] https://arxiv.org/abs/1809.07375
- D. Nigam, "Single channel blind dereverberation of speech signals" (M.Tech. dissertation, IIT Bombay, 2016; posted 2025). [v] https://arxiv.org/abs/2512.23322
- D. Schmid, G. Enzner, S. Malik, D. Kolossa, R. Martin, "Variational Bayesian inference for multichannel dereverberation and noise reduction," _IEEE/ACM TASLP_ 22(8), 2014.
- "Dereverberation using joint estimation of dry speech signal and acoustic system," 2020. [v] https://arxiv.org/abs/2007.12581

Supervised deep learning

- C. J. Steinmetz, V. K. Ithapu, P. Calamia, "Filtered noise shaping for time domain room impulse response estimation from reverberant speech," WASPAA 2021. [v] https://arxiv.org/abs/2107.07503 · https://facebookresearch.github.io/FiNS · unofficial code https://github.com/kyungyunlee/fins
- Z. Liao et al., "Blind estimation of room impulse response from monaural reverberant speech with segmental generative neural network," Interspeech 2023. [v] https://www.isca-archive.org/interspeech_2023/liao23_interspeech.html
- "DARAS: Dynamic audio-room acoustic synthesis for blind room impulse response estimation," 2025. [v] https://arxiv.org/abs/2507.08135
- P. Wang, X. Li, "Rec-RIR: Monaural blind room impulse response identification via DNN-based reverberant speech reconstruction in STFT domain," 2025 (v2 2026). [v] https://arxiv.org/abs/2509.15628
- S. Lee, H.-S. Choi, K. Lee, "Yet another generative model for room impulse response estimation," WASPAA 2023. [v] https://arxiv.org/abs/2311.02581 · https://sh-lee97.github.io/neural-ir-est
- J. Lin, J. Su, N. Anand, Z. Jin, M. Kim, P. Smaragdis, "Gencho: Room impulse response generation from reverberant speech and text via diffusion transformers," 2026. [v] https://arxiv.org/abs/2602.09233 · https://linjac.github.io/Gencho
- "Speech dereverberation constrained on room impulse response characteristics," 2024. [v] https://arxiv.org/abs/2407.08657
- S. Lee, H.-S. Choi, K. Lee, "Differentiable artificial reverberation," 2021/2022. [v] https://arxiv.org/abs/2105.13940
- "Matching reverberant speech through learned acoustic embeddings and feedback delay networks," 2025. [v] https://arxiv.org/abs/2510.23158
- C. Peladeau, G. Peeters, "Blind estimation of audio effects using an auto-encoder approach and differentiable signal processing," 2023. [v] https://arxiv.org/abs/2310.11781
- J. Lin, G. Götz, S. J. Schlecht, "DECOR: Deep late reverberation completion," 2024. [v] https://arxiv.org/abs/2402.00859
- "Dereverberation using binary residual masking with time-domain consistency," 2025. [v] https://arxiv.org/abs/2510.00356

Generative / unsupervised

- E. Moliner, J.-M. Lemercier, S. Welker, T. Gerkmann, V. Välimäki, "BUDDy: Single-channel blind unsupervised dereverberation with diffusion models," IWAENC 2024. [v] https://arxiv.org/abs/2405.04272
- J.-M. Lemercier, E. Moliner, S. Welker, V. Välimäki, T. Gerkmann, "Unsupervised blind joint dereverberation and room acoustics estimation with diffusion models," 2024/2025. [v] https://arxiv.org/abs/2408.07472
- K. Saito et al., "Unsupervised vocal dereverberation with diffusion-based generative models," ICASSP 2023. [v] https://arxiv.org/abs/2211.04124
- N. Murata et al., "GibbsDDRM: A partially collapsed Gibbs sampler for solving blind inverse problems with denoising diffusion restoration," ICML 2023.

Evaluation metrics

- D. R. Morgan, J. Benesty, M. M. Sondhi, "On the evaluation of estimated impulse responses," _IEEE SPL_ 5(7), 174–176, 1998, doi 10.1109/97.700920 (normalised projection misalignment). [v] https://doi.org/10.1109/97.700920
- J. Le Roux, S. Wisdom, H. Erdogan, J. R. Hershey, "SDR – half-baked or well done?," ICASSP 2019, 626–630, doi 10.1109/ICASSP.2019.8683855 (scale-invariant SDR). [v] https://arxiv.org/abs/1811.02508
- P. D. Welch, "The use of fast Fourier transform for the estimation of power spectra: A method based on time averaging over short, modified periodograms," _IEEE Transactions on Audio and Electroacoustics_ 15(2), 70–73, 1967, doi 10.1109/TAU.1967.1161901 (averaged periodogram; the spectrum of `s` that defines the band of the band-restricted scores).

Data

- J. Richter et al., "ReverbFX: A dataset of room impulse responses derived from reverb effect plugins for singing voice dereverberation," 2025. [v] https://arxiv.org/abs/2505.20533
- J. Traer, J. H. McDermott, "Statistics of natural reverberation enable perceptual separation of sound and space," _PNAS_ 113(48), 2016 (MIT IR Survey).
- J. Pätynen, V. Pulkki, T. Lokki, "Anechoic recording system for symphony orchestra," _Acta Acustica united with Acustica_ 94(6), 2008.
- M. L. Wang, R. Sawata, S. Clarke, R. Gao, S. Wu, J. Wu, "Hearing anything anywhere," CVPR 2024 (DIFFRIR dataset). [v] https://arxiv.org/abs/2406.07532 · https://zenodo.org/records/11195833
- H. Pedroza, G. Meza, I. R. Roman, "EGFxSet: Electric guitar tones processed through real effects of distortion, modulation, delay and reverb," ISMIR 2022 late-breaking demo. [v] https://zenodo.org/records/7044411
- I. Szöke, M. Skácel, L. Mošner, J. Paliesek, J. Černocký, "Building and evaluation of a real room impulse response dataset," _IEEE JSTSP_ 13(4), 2019 (BUT ReverbDB). [v] https://arxiv.org/abs/1811.06795 · https://speech.fit.vut.cz/software/but-speech-fit-reverb-database
- OpenAIR library, https://www.openair.hosted.york.ac.uk; snapshot of its anechoic recordings, https://zenodo.org/records/1186905 [v]
- K. Prawda, S. J. Schlecht, V. Välimäki, "Dataset of impulse responses from variable acoustics room Arni at Aalto Acoustic Labs," 2022. [v] https://zenodo.org/records/6985104
- "Motus: A dataset of higher-order Ambisonic room impulse responses and 3D models measured in a room with varying furniture," Aalto, 2021. [v] https://zenodo.org/records/4923187
- D. Di Carlo, P. Tandeitnik, C. Foy, N. Bertin, A. Deleforge, S. Gannot, "dEchorate: A calibrated room impulse response dataset for echo-aware signal processing," _EURASIP JASMP_, 2021, doi 10.1186/s13636-021-00229-0. [v] https://zenodo.org/records/6576203
- J. Richter et al., "EARS: An anechoic fullband speech dataset benchmarked for speech enhancement and dereverberation," Interspeech 2024. [v] https://arxiv.org/abs/2406.06185 · https://sp-uhh.github.io/ears_dataset/
- Aalto anechoic symphonic recordings, https://users.aalto.fi/~ktlokki/Sinfrec/sinfrec.html [v]; PHENICX-Anechoic, https://zenodo.org/records/840025 [v]
