# Decisions and findings

What was decided for `algo-deconvolve`, why, and what was accepted as it is. The
theory is in [research.md](research.md), the methods and their limits are in the
package comments, and open work is in [PLAN.md](../PLAN.md).

The numbers of the items are those that comments in the code cite ("docs/decisions.md
item 2.5"). They share one numbering with PLAN.md: an item is in one of the two, and
no number is used again. Measured numbers are those of the pinned tests that are
named with them; where the two differ, the test is right.

## General

- **Definition of "direct sound"** (research §3): A, the anechoic source, so the
  impulse response includes a unit direct path. The bench stores its truth by A and
  `Split` returns A. Definition B follows from that pair; it is a later option (PLAN
  2.9).
- **Scope of v0.1**: mono and stereo recordings of one source in one room (research §4,
  cases a to c). Full mixes only after source separation, and `algo-separate` is a
  skeleton.
- **Module layout**: the scenario generator is the nested module `bench/`, so that
  `algo-acoustics` stays out of the `go.mod` of the library. The consequence: packages
  of the root module cannot import the bench in their tests, so scoring runs live in
  `bench/`.
- **Linear algebra** has a home of its own, the public module
  `github.com/cwbudde/algo-linalg`. Not chosen: a package in `algo-vecmath`, or
  `internal/linalg` here, which would be a third copy.
- **Scale of an impulse response**: the sample at `PreDelay` is 1.0, whatever arrives on
  it. See item 1.4.
- **Learned prior**: in scope only if the classical layers plateau (PLAN 9.1).
- **How a criterion is judged**: it is decided before the test set is run. Settings are
  chosen on a development set that shares no seed with the test set, and a missed part
  is pinned to what is measured, not tuned away.

## Bench and scorer

### Item 1.1: synthetic ground truth

Package `bench` generates everything from seeds; see [bench/doc.go](../bench/doc.go) and
`Grid`. Two choices are not obvious:

- Stereo is a spaced pair of omnidirectional microphones, not `Renderer.RenderStereo` of
  `algo-acoustics`, which is binaural and needs a set of HRTFs.
- The six small rooms keep walls that scatter little (0.1) as the case of a field that
  is not diffuse. They decay more slowly than Eyring's formula and are logged without a
  criterion. Raising the scattering would change their responses and every pinned
  score.

### Item 1.2: scorer

Package `metrics` holds `Score` and `Table`, `bench.Run` fills the table. The responses
are compared from their direct paths, the pre-delay error is a number of its own, and no
lag is searched. A value that does not exist is NaN (`null` in JSON). The re-synthesis
error of the truth itself is the noise level, not zero. The window of the `DRR` sits at
`PreDelay` and not at the largest sample, which can be a reflection.

### Item 1.3: floor and ceilings

Every score is read against three baselines: (a) `TrivialSplit`, `ĥ = δ` and `ŝ = y`,
the floor; (b) `OracleParams`, a synthesised `ĥ` from the true `T60` and `DRR`, the
ceiling of a parametric `ĥ`; (c) `OracleSource`, `ĥ` by Wiener deconvolution of `y` by
the true `s`.

None of them is a ceiling of every score. For band-limited sources the oracle source is
one for the decay times only (item 1.6). The NPM of a synthesised tail is no better than
that of the floor, because it shares no sample with the true one.

### Item 1.4: spectral distance, filter limit, scale

- (a) The log-spectral distances are reported raw and smoothed in octaves. On raw bins
  two realisations of one tail are 7 to 8 dB apart, so a perfect parametric response
  could not read near 0.
- (b) A decay time shorter than three times that of the octave filter itself is marked,
  not changed (`T60FilterLimited`, `EDTFilterLimited`).
- (c) A reflection that falls on the sample of the direct path is part of it: that
  sample is 1.0. Not chosen: dividing by the gain of the direct image source, which
  would change definition A for these cases. It matters only where a reflection is less
  than a sample behind the direct path (`TestRoomIRReflectionOnTheDirectSample`).
  `RoomIR` refuses geometries close to two walls whose absorption depends on the
  frequency, until PLAN 0.12 is done.

### Item 1.5: halls

The three halls of `Grid` hold the `T30` to Eyring's formula with the air term within
10 % from 63 Hz to 4 kHz; it reads within 3.7 %. The 8 kHz band is logged and not held:
it reads up to 11.4 % long because energy of the slower 4 kHz band reaches it (PLAN
0.15). `RoomIR` works around two findings in the late field of `algo-acoustics`, and
`TestLateFieldFindingsOfAlgoAcoustics` fails once they are fixed (PLAN 0.11).

### Item 1.6: scores in the band that the source excites

NPM, `DRR` and the log-spectral distances have a twin restricted to the band that `s`
excites, since no method recovers `h` where `s` has no energy (research §1.2, §7; the
definition is in [metrics/doc.go](../metrics/doc.go)). Not chosen: a broadband variant
of each dry kind, which grows the grid and leaves the band-limited cases without a
ceiling. The band distances of the oracle are a scale, not a ceiling at 0.

### Item 1.7: a band next to one that decays more slowly

The octave filters of order 4 pass enough of a slower neighbour that a band reads long.
In the rooms this happens at 8 kHz. The scorer stays as it is: steeper filters (order 8
and 12) were measured and made the oracle worse, because the decay of the filter itself
grows at 63 Hz while the leak falls only slowly. Two consequences:

- Truth and estimate are read the same way, so estimators are scored against that
  reading.
- No response can be made to read a target that steps down next to a slower band.

## Parametric layer

"Sparse" means the five dry kinds of `Grid` other than the sustained chords. They count
from 30 dB SNR on. Sustained chords and lower SNR are reported without a limit. A
missing estimate counts as an infinite error. Bands that the source does not excite over
at least half their width do not count for the `T60`.

### Item 2.1: `T60` from free decays

- **Criterion**: a median error of at most 10 % per octave band, judged on the fused
  estimate of item 2.2.
- **Accepted miss**: 250 Hz, with 11.8 % on `Grid`. The other seven bands hold, 125 Hz
  by only 0.2 points (`TestParamsT60Fused`). Not chosen: another fusion rule picked for
  that number, which would tune to the bench, or a target without the plucked tones.
- **What limits it**: sources that decay on their own read long; in the halls the next
  event comes before the decay has shown enough range; and the floor of minimum
  statistics reads low in the bands at 63 and 125 Hz (PLAN 0.9).

### Item 2.2: `T60` from the distribution of the slopes, and the fusion

- **Criterion**: in each class (tails, rooms, halls) the fused median is at most one
  point above the better single estimator. It holds, and the fused one is the best in
  all three. In single bands it is not always (250 Hz, 500 Hz to 2 kHz).
- Nothing is trained: the mode of the slopes is the decay rate by the model itself.
- **Known limit**: the confidence orders the errors, but it does not see a source that
  decays on its own. Both estimators then agree on the wrong decay. The checks of items
  2.6 and 2.8 exist for that. Decays above 5 s are out of reach.

### Item 2.3: `DRR`, gap and channel delay

- **Criterion**, per class (tails, rooms) on a sweep that spreads the `DRR` from about
  −10 to +10 dB: (a) a median error of at most 3 dB and (b) at most half that of the
  best constant guess; (c) the true value in the interval in 90 % of the cases; (d) a
  median width of at most 10 dB; (e) the same coverage for the gap. The `DRR` is that of
  the band that `s` excites. `Grid` alone would prove little, because most of its tails
  sit at 0 dB and a constant guess does well there.
- **Accepted misses**: (b) in the rooms, 2.59 against 2.54 dB, which is within the
  scatter of the seeds; and (d) with about 11 dB in both classes, given up for (c)
  (`TestParamsDRRCriterion`).
- **Known limits**: one channel is much weaker than two, 2.3 and 3.5 dB against 1.1 and
  1.9 dB, with intervals of 14 dB. The gap is mostly the prior of 1 to 16 ms. The
  pre-delay in the sense of the travel time to the microphone cannot be known blindly.

### Item 2.4: synthesis

- **Criterion**, with oracle parameters per class of `Grid` and octave band: a median
  `T60` error within 5 %, the largest within 15 %, the `DRR` within 1 dB. It holds
  (`TestOracleParamsDoneWhen`). A limit of 5 % for every response is out of reach: a
  decaying noise is one realisation, and a narrow band of a short decay has few
  independent values.
- `synth` interpolates the `T60` over third-octave bands and calibrates the response
  against `metrics.Measure`, so `Params.T60` is by definition the reading of that
  function and not the time constant of an envelope. Neither half is enough alone.
- The response goes up to half the sample rate, since one for a convolution reverb
  should have no hole at the top. Not chosen: an end at the top band, or an option.
- An echo-density check belongs upstream (PLAN 0.16).

### Item 2.5: dereverberation and `Split`

- **Criterion** on the SI-SDR of `ŝ` over the 85 sparse scenarios with a `DRR` below
  5 dB: (a) each improves; (b) the median gain is at least half that of the same
  suppression told the true room; (c) no dry control falls; (d) no sustained chord falls
  by more than 0.5 dB.
- **Accepted miss** of (a): 82 of 85 improve. The hard and the soft notes in the hall of
  1.2 s hardly correlate with the source, and there the suppression told the room makes
  them worse too. The soft notes in the tail of 0.3 s get no estimate and come back
  unchanged (`splitMissed` in `TestSplitCriterion`).
- The gains are small, about 1 dB, and knowing the true room adds little. More has to
  come from linear prediction (items 4.1 and 4.2, PLAN 4.4 and later).

### Item 2.6: a dry voice is no room

- `EstimateRoom` takes an estimate back unless `Agreement` and `Rest` bear it out; see
  [params/doc.go](../params/doc.go).
- **Criterion**: no dry voice of the test set, synthetic or of EARS, gets an estimate or
  falls; at most 5 % of the reverberant voices lose theirs; items 2.3 and 2.5 hold and
  miss the same parts. It holds (`TestVoiceCriterion`, `TestVoiceSpeech`). The voice has
  scenarios of its own, so that `Grid` and its pinned values stay.
- **Known limit**: dry speech is not always caught. Of 135 dry recordings of two
  speakers that the limits were not chosen on, 2 keep an estimate, and `Split` lowers
  them by 19 and 21 dB (`TestVoiceSpeechReverberant`). The margin is narrow. Some true
  rooms with a `T60` of 0.1 to 0.2 s and a `DRR` of −7 dB and less are refused.

### Item 2.8: a dry string instrument is no room

- An estimate is also taken back when two modes explain the decays, when no band
  confirms it and those there scatter, or when two microphones hear one signal. A caller
  who knows better has `Options.Dry`.
- **Criterion**: (a) at most 5 % of the dry guitar phrases have an estimate; (b) at
  least half of the dry viol segments that had one lose it; (c) at most 25 % of the
  reverberant strings and (d) at most 5 % of all other reverberant recordings lose
  theirs; (e) items 2.3, 2.5 and 2.6 hold as before, which goes first. It holds
  (`TestStringCriterion`): 0 of 60, 24 of 28, 11 of 97 and 0 of 310.
- The test set was not unseen for one rule: a first form broke (e), and the rule was
  chosen again on the development set.
- **Known limits**: some bowed viols with one channel still read as a room, and `Split`
  lowers them by 8 to 40 dB. Strings with one channel in a room lose their estimate now
  and then. A mono recording of a room on two channels, with a delay and separate noise,
  reads as dry.

## Linear prediction and informed deconvolution

### Item 4.1: late reverberation from delayed linear prediction

- `wpe.Suppress` predicts every bin of the complex STFT from its own past and hands the
  power of the prediction to the gain stage of `dereverb` (`internal/gainstage`). Kinoshita
  2009 predicts the waveform; that needs a solver for large Toeplitz systems, which no
  sibling has, and shares nothing with 4.2. Mahkonen's magnitude model is not implemented.
- **Criterion** on the 85 sparse scenarios of item 2.5: the median gain in SI-SDR is above
  0 dB for tails and for rooms. It holds (`TestWPECriterion`): +0.58 and +0.76 dB, 81 of 85
  improve. Item 2.5 reaches +0.91 and +1.11 dB.
- **It is a baseline.** `Split` and the web demo do not use it.
- **How the settings are chosen matters more than any one of them.** By the medians alone
  the development set picks a frame of 5 ms, because impulses, chirps and noise gain a lot
  and hide that tonal sources lose. Counting first how many recordings improve, as in 2.5,
  picks 171 ms.
- On 36 cases outside the repository's tests (12 anechoic recordings of OpenAIR in three
  synthetic tails) the frame of 5 ms lost 0.75 dB in the median and improved 6; the default
  gains 0.43 dB and improves 26.
- **Known limits**: it does not know whether there is a room. Dry tonal recordings at 40 dB SNR
  come out at 10 to 15 dB, held tones fall by 6 to 9 dB. What arrives in the first tenth of
  a second mostly stays.

### Item 4.2: weighted prediction error with one or more channels

- `wpe.Subtract` subtracts the prediction instead of turning it into a gain, for every
  channel from the past of all. The shape `p` of the weights goes from the Gaussian model of
  NARA-WPE (0) to the Laplacian of Jukić 2015 (1). `wpe.Suppress` stays as it is, to the bit.
- **Criterion** on the sparse scenarios of item 2.5, SI-SDR of channel 0: the median gain
  is above 0 dB for tails and for rooms with one channel, and for rooms with two. It holds
  (`TestWPESubtractCriterion`): +0.39, +0.25 and +0.55 dB. Parity with NARA-WPE holds to
  1.1e-14 (`TestParity`, a small file and the script that made it).
- **It pays with two channels.** With one, `Split` and `Suppress` gain more on `Grid`.
  `Split` offers it as an option that is off by default (item 4.6).
- **Outside the repository's tests** it does better: on 40 real binaural recordings of
  music in four rooms (DIFFRIR, 13 s each), scored against the dry signal through the
  first 5 ms of the measured response, the median gain is +0.89 dB with two channels (39 of
  40 improve), +0.49 dB with one, +0.54 dB for `Suppress` and +0.42 dB for `Split`,
  which improves 24 and leaves 12 unchanged. In the median the part after 128 ms falls by
  8.9 dB with two channels and by 4.1 dB with one, what comes before by less than 1 dB.
- **The rule of choice stays that of 4.1**: first how many recordings improve, then by how
  much. It picks `p` = 0.25 over 0.5, which gains a third more on the development set. On
  the real recordings 0.5 gains 0.17 dB more, and on dry tonal ones it loses 6 dB more.
- **Sustain loss** (`bench.MeasureSustain`, no published measure exists): chords in rooms
  lose 3.0 dB of the source and 3.4 dB of the late reverberation with one channel, 3.6 and
  12.7 dB with two. One gain for all of the reverberation would mislead, so the measure
  divides it by arrival time.
- **Known limits**: it does not know whether there is a room; dry soft notes, plucked tones and
  chords at 40 dB SNR come out at 20 to 34 dB. A tone that is held until the recording ends
  falls by 29 dB. Digital silence between the notes stops the method, because those frames
  outweigh all others.
- **Silence after the end protects held tones**, not built in: with 0.34 s of zeros
  appended the median loss of three dry tonal recordings falls from 9.7 to 2.0 dB, and the gain
  on the real recordings from 0.89 to 0.70 dB with two channels and from 0.49 to 0.23 dB
  with one.
- A filter that is shorter at low frequencies (§5.2) did not raise the number of
  improvements. The option exists, the default does not use it.

### Item 4.3: a source model for the weights, not kept

- **What was tried**: the variance behind each weight of `wpe.Subtract` from an
  Itakura-Saito NMF of the power spectrogram (Jukić, Mohammadiha et al. 2015, without a trained
  dictionary), as an option. The code is in pull request #27, which was closed.
- **Criterion**: at an equal reduction of the late reverberation (`sustainCurve` in
  `bench`), held chords lose less in the median than with the weights of 4.2, with one channel on
  `Grid` and with two in 14 new stereo rooms. It held, with +0.38 dB (13 of 22 better) and +1.48 dB
  (17 of 19).
- **Why it was not kept all the same**: the setting chosen for it has a frame of 341 ms, and
  much of the gain is that of the frame. Against the same frame without a model +0.16 and +0.48 dB
  are left. On the 40 real recordings of item 4.2 the model keeps 0.06 dB (one channel) and 0.09 dB
  (two) more of the early sound than 4.2 at an equal reduction. As the session measured, three
  minutes with one channel take 34 s instead of 3.5 s, the number of components has to grow with the length, and dry
  chords lose 8.2 dB where 4.2 takes 0.3 dB.
- **Likely why it gains so little**: its activations are free in every frame, so it can follow
  the decay of the room as it follows the source. Weights from the power of the true dry source show
  what a better model could reach: on 14 chords of the development set, in a probe outside the
  repository, they lose 0.4 dB of the chord at −11 dB of late reverberation with one channel,
  and nothing at −20 dB with two (7 of the 14).
- **A frame of 341 ms without a model** is ahead of 4.2 by +0.12 dB in tails, +0.41 dB in rooms
  and +0.48 dB in the stereo rooms, 19 of 19 (`TestWPELongFrame`), at no extra time. By itself
  it is no better default: it reduces about half as much, in dB, and the sparse recordings of
  the criterion of 4.2 gain +0.11, +0.15 and +0.24 dB instead of +0.39, +0.25 and +0.55 dB. On the
  real recordings it gains 0.28 dB with two channels instead of 0.89 dB. Dry impulses and hard
  notes, which 4.2 leaves alone, lose 5.6 and 3.0 dB of their SI-SDR of 40 dB.
- **The stereo rooms stay** as a test set for methods with two channels (`stereoRooms`). No
  setting may be chosen on them.

### Item 4.5: the impulse response from a recording and its dry signal

- `informed.Estimate` takes a recording with one or two channels and the dry signal, finds the
  one in the other, and returns a response per channel by definition A, the level and the offset
  of the dry signal, the excited band, and what became of the decay in every octave band. The
  residual counts by a Huber loss in the time-frequency domain (Lee 2025, AnyRIR);
  plain Wiener deconvolution is an option.
- **Criteria**, fixed before the first run on the test sets, settings from the development set only:
  - (a) Against `Split` on the 100 sparse recordings of `Grid` with a room and at least 30 dB SNR
    (`TestInformedGrid`): held. The early spectral distance is lower in all of them, 0.02 against 1.52 dB,
    the `T60` error 0.8 % against 9.2 %.
  - (b) With bursts of another sound 10 and 0 dB below the recording ahead of the best Wiener filter in
    `NPMBand` in at least 80 % (`TestInformedBursts`): held, 95 and 82 of 100. The second is
    close: an earlier version of the solver read 76, and half a sample in the place of the window
    turns single recordings. The seven that CI scores cannot tell 80 % and are only pinned.
  - (c) Without bursts at most 1 dB behind Wiener: held, 4.8 dB ahead.
  - (d) On the 40 binaural recordings of DIFFRIR a median early distance of at most 1 dB
    against the measured response (`TestInformedReal`): **missed, 4.49 dB**, and accepted for now.
- **Why (d) is missed**: the level, not the shape. At its best level the distance is 0.62 dB. The
  package takes the direct path to be flat where the dry signal excites nothing, and a
  loudspeaker is not. A probe that scaled both responses by their largest sample read 0.6 dB on half of these
  recordings, but on band-limited sources that makes the response up to 12 dB too loud. PLAN 4.8.
- **What made the robust solver work** without bursts, where a probe was 7 dB behind Wiener: a response
  of limited length instead of a filter over the whole recording, about 10 dB; a threshold that also
  follows the predicted signal and falls from pass to pass; a start from the best of seven Wiener
  filters per frequency; and the level from the excited band instead of from the largest sample.
- **The tail** below the noise is a synthetic decay with the decay times measured above it. It hardly
  changes the scores. What it gives is a response without a noise floor.
- **Where no decay is measured the response keeps its noise**, and `Decay.Status` says so. With bursts
  that is most bands. PLAN 4.9 continues them.
- **The returned response explains less than `Explained`**, which is that of the fit. On one real
  recording the dry signal through `IR` explains 0.982 and 0.964 of the two channels, and
  `Explained` reads 0.993 and 0.995: what the 30 dB band leaves out, the filled gaps and the
  synthetic tail make the difference.
- **Known limits**: a drift between the clocks of the two files is corrected since item 4.7. A dry signal of another
  recording reads below 0.25 in `Explained`, but up to 0.65 if the recording is not much longer than
  the response. Sustained chords excite little between their partials: NPM −5.5 dB. Nobody has listened
  to a response.

### Item 4.6: `wpe.Subtract` as an option of `Split`

- With `Options.Subtract`, off by default, `wpe.Subtract` runs on both channels and then the
  suppression of item 2.5 on channel 0, with the room as it was estimated from the recording. The
  impulse response does not change. No setting was chosen for it: those of 4.2 and 2.5 hold.
- **Criterion**, fixed before the first run: on 95 recordings of sparse sources in the 14 stereo
  rooms the median gain in SI-SDR is higher with the option than without. It holds
  (`TestSplitSubtractCriterion`): +3.21 against +1.22 dB, ahead in 91 of 95.
- **The two stages add up.** `Subtract` alone gains 1.93 dB there. On the 28 of 40 real
  recordings with a room estimate `Split` gains 0.78 dB, `Subtract` alone 1.21 dB and both 1.75 dB
  (`TestSplitSubtractReal`, with ALGO_DECONVOLVE_CALIBRATE=1).
- **The room is not corrected** for what `Subtract` removed. In a probe on the development set a
  corrected ratio gained up to 0.2 dB less, and so did a second estimate from the output.
- **Only with a second channel and a room estimate.** With one channel both stages gain only 0.2
  to 0.5 dB more than `Split` on the development set, and held chords lose up to 3.0 dB instead of 0.4 dB. The
  12 real recordings without an estimate would gain 0.3 dB, but there `Subtract` also meets
  dry tonal recordings, which it harms.
- **Accepted: held chords lose more**, 9.4 dB of the chord instead of 4.4 dB in the median of
  the 12 stereo rooms that have an estimate, and nothing detects it. A switch on
  `params.FusedBand.Confidence` was tried on the development set: it catches one of the two worst
  chords, costs up to 0.7 dB in rooms, and would apply to half of the real recordings.
- **A frame of 341 ms** gains 2.19 dB in the stereo rooms and takes 6.0 dB of the chords. It is
  what the documentation names for such material, not the default.
- **Known limits**: `Direct * IR[0]` is more than 1 dB quieter than the recording in 26 of the 95
  recordings, in one without the option, because the response still holds all of the estimated room
  and `Direct` is never raised. Recordings that hardly correlate with their source can fall
  further than with `Split`, one by 23.8 dB from −25.9 dB. What arrives before 128 ms falls by 4.5 dB on
  the real recordings instead of 3.2 dB.

### Item 4.7: the drift between two clocks in `informed`

- `informed.Estimate` estimates one constant ratio between the clocks of the two files, converts the
  dry signal by it, and reports it as `Result.Drift` in ppm, positive if the dry signal takes longer
  in the recording than in its file. It always does, with both solvers; `Options.NoDrift` turns
  it off. Where nothing is corrected the result is that of `NoDrift` bit for bit.
- **Criteria**, fixed before the first run, on the 100 recordings of `TestInformedGrid`:
  - (a) With a drift of 10, 30 and 100 ppm the median of `NPMBand` is at most 1 dB above that
    without (`TestInformedDrift`): held, by 0.06 dB at most. Without the correction seven of them read
    −0.3 dB instead of −25 dB at 100 ppm.
  - (b) Without a drift nothing gets worse, as they are and with the bursts of 4.5 at both levels
    (`TestInformedDriftBursts`): held. No drift was corrected in any of the 300.
  - (c) The targets (a) to (c) of 4.5 hold: they do, by (b).
- **Three steps**: cross-correlations of blocks of half a second, brought together by a delay that
  grows with the time (Wang and Doclo 2016); Gauss-Newton steps on the robust loss of the residual; and
  a correction only if the steps end and the drift is five times its standard error.
- **Two ways to believe the first step.** The coherence of the blocks alone gave up drifts that it
  had found, where long notes ring into each other in a reverberant room: 13 of 24 made-up recordings
  of 8 to 30 s. There the best drift still stands out from all others by 11 times their spread or more, and
  by 6 at most with a dry signal of another recording, so that from 8 on it is believed as well.
  Neither `Grid` nor the development set holds such a signal; `TestEstimateDriftRinging` does.
- **The conversion is `dsp/resample`, twice**, by two ratios of some thousand whose product is the one
  wanted. One conversion alone needs a filter that grows with 1/drift, half a gigabyte at 1 ppm.
- **Accepted: clicks lose 9 to 10 dB** in the median and up to 31 dB, from about −51 dB. They hold
  energy up to half the sample rate, where no conversion is exact. What comes out of a converter does not.
- **Real recordings**: DIFFRIR has one clock, and no drift is found in 36 of the 40, at most
  0.14 ppm in the others. With dry files stretched by 50 ppm the drift
  is found in all 40, off by 0.13 ppm in the median and 0.87 ppm at most, which does not change the scores
  (`TestInformedDriftReal`). No recording with two real clocks was at hand.
- **Cost**: 13 s with one channel take 6 % longer without a drift and 70 % with one; two channels 25 and
  106 %.
- **Known limits**: a ratio that changes, samples left out, and more than 300 ppm. One of 40 recordings of
  the development set is not corrected at 2 ppm and loses 19 dB. Dense notes that ring for long can
  still be missed from about 200 ppm on. In all of these `Drift` reads 0 or a mean, and only
  `Explained` tells. A dry signal of another recording reads as one with a drift in 3 of 240 pairs.

## Browser demo

The page, its limits and its files are described in [web/README.md](../web/README.md).

### Item 3.1: stack and skeleton

- Go compiled to WebAssembly, plain HTML, CSS and ES modules, canvas plots drawn by
  hand, GitHub Pages: the way of `algo-dsp`, with the Web Worker of `algo-mixedphase`.
  npm is for tooling only. Not chosen: the React, Vite and TypeScript stack of
  `algo-audio-editor`, which is much heavier.
- prettier is not an npm package here. treefmt formats everything, so that two versions
  of prettier cannot disagree.
- The engine returns exactly what `Split` returns (`TestSplitIsDeconvolveSplit`).
- The built-in recording has two channels because the `DRR` of one reads too low on its
  noise bursts.

### Item 3.2: worker and audio files

- Every split gets a worker of its own, so that Cancel, a stopped engine and the memory
  of the split before are one case.
- Progress is by stage, which leaves the public API as it is.
- The page reads PCM of 8 and 16 bits itself, because `decodeAudioData` of Chromium
  scales positive samples.
- The limit is 3 minutes at 48 kHz, for one channel as for two, because of the 4 GiB
  that a WebAssembly module can have.
- `ir-wet` is the response with the direct path of every channel set to 0, timing and
  level unchanged. Without a room the page shows only the reason, no `T60`.

### Item 3.3: plots and sound

- Plots: the bar in the plot of `T60(f)` is the span of the two estimates that are fused,
  not a confidence.
- Four signals can be heard, one at a time: the recording, `ŝ`, `ŝ * ĥ` and `y − ŝ`, "what
  was removed". `y − ŝ * ĥ` is left out, because the tail of `ĥ` is noise with the right
  decay and not the true response: on the built-in recording it is −2.4 and +0.8 dB
  relative to `y`.
- "What was removed" exists for channel 1 only. `ŝ` is taken from that channel, and in
  channel 2 the rest is mostly the difference between the channels: −1.4 dB relative to
  `y`, against −9.8 dB in channel 1.
- True levels, no loudness matching. Only if a sample would exceed full scale, all signals
  of the comparison are lowered by one gain, which the page shows. Downloads are never
  scaled.
- The second, dry file goes to the sample rate of the recording. The engine converts a WAV
  file, though not with `ResampleAligned`, which loses level at high frequencies (PLAN
  0.24). The browser converts any other file while it decodes it.
- Limits: the sound is tested sample by sample, in Chromium only. The tests say nothing
  about how it sounds. For 3 minutes at 48 kHz the sound adds about 1.6 s to a split.

### Item 3.4: deployment

Only a page that passed `test-web.yml` is published. Upload and deployment are two jobs:
in one job, `deploy-pages` once did not find the artifact that the step before it had
uploaded.
