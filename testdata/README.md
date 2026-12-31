# Test audio

Real recordings for testing: dry signals, reverberant signals and impulse
responses.

Nothing audible is committed (AGENTS.md rule 4). [sources.json](sources.json)
records where every file comes from and under which licence, `cmd/corpus`
downloads it into `testdata/external/`, and
[external.sha256](external.sha256) pins the result. Both directories below are
ignored by git:

- `testdata/external/`: downloaded material, 733 MB with all sets.
- `testdata/generated/`: wet signals rendered locally from the above.

The parity fixture of package `wpe` is synthetic and small and lives next to its test, with
its source and licence in [wpe/testdata/README.md](../wpe/testdata/README.md).

## Commands

```bash
just corpus-fetch             # every set that is free to use with attribution
just corpus-fetch -set ears   # one set by name; the only way to get a restricted set
just corpus-list              # sets, licences, what is on disk
just corpus-verify            # compare with external.sha256
```

The big archives are not downloaded whole: `cmd/corpus` reads single members
with HTTP range requests. A full fetch transfers about 1.8 GB (the OpenAIR
archive has to be read front to back, 550 MB) out of 60 GB of archives.

## Sets

| Set       | Content                                                        | Files | Size   | Licence                      |
| --------- | -------------------------------------------------------------- | ----- | ------ | ---------------------------- |
| `diffrir` | Music played and recorded in four rooms, with the measured IR  | 168   | 500 MB | CC BY 4.0                    |
| `arni`    | Measured IRs of one room at five absorption settings           | 15    | 6 MB   | CC BY 4.0                    |
| `egfxset` | Guitar notes, direct and through plate, spring and hall reverb | 120   | 83 MB  | CC BY 4.0                    |
| `openair` | Anechoic instruments, singing voice, starter pistol            | 12    | 105 MB | CC BY-SA 4.0 (see below)     |
| `ears`    | Anechoic speech, four speakers                                 | 16    | 39 MB  | CC BY-NC 4.0, **restricted** |

### `diffrir`: real dry / IR / wet triplets

Wang et al., "Hearing Anything Anywhere", CVPR 2024,
[zenodo.org/records/11195833](https://zenodo.org/records/11195833).

```text
diffrir/<room>/mono<row>_ir.wav            measured IR, 1 channel, 671884 samples
diffrir/<room>/mono<row>_song<k>_dry.wav   loopback of the signal sent to the loudspeaker
diffrir/<room>/mono<row>_song<k>_wet.wav   recording at the microphone
diffrir/<room>/bin<row>_...                the same with a binaural microphone: IR and wet have 2 channels
diffrir/<room>/xyzs.npy, bin_xyzs.npy      all microphone positions of the room in metres
```

Rooms: `classroom`, `dampened`, `hallway`, `complex`. Rows: 0 and 5 (mono), 0
and 1 (binaural). Five songs of 13 s per position, except the mono positions of
the classroom, which have one. Everything is 48 kHz, 32-bit float, in the
original scale.

The files are time-aligned so that `dry * ir` estimates `wet`. Checked with
`corpus check` on all 72 triplets (112 channels): the best lag is 0 for 108
channels and 1 sample for 4, the least-squares gain is 0.78 to 1.08, and the
signal-to-error ratio of `wet` against `dry * ir` is:

| Room      | Mono, median (range) | Binaural, median (range) |
| --------- | -------------------- | ------------------------ |
| classroom | 21 dB (21 to 21)     | 23 dB (13 to 25)         |
| dampened  | 25 dB (22 to 28)     | 18 dB (11 to 25)         |
| hallway   | 20 dB (19 to 21)     | 16 dB (13 to 17)         |
| complex   | 22 dB (20 to 24)     | 13 dB (5 to 16)          |

That ratio is the ceiling for any estimate on this material: the measured IR
itself explains the recording only this well (noise, loudspeaker
non-linearity, slow changes in the room).

Limits:

- The dry signal is produced music from the Free Music Archive. It has reverb
  of its own, so it is the reference for "what went into the room", not an
  anechoic source.
- The IR includes the loudspeaker.
- The per-track licences of the music clips are not listed in the record.

### `arni`: measured IRs with a controlled reverberation time

Prawda, Schlecht, Välimäki, Aalto Acoustics Lab,
[zenodo.org/records/6985104](https://zenodo.org/records/6985104).

`arni/IR_numClosed_<n>_numComb_<c>_mic_<m>_sweep_1.wav`: 2.4 s, 44.1 kHz,
32-bit float, not normalised (peak near 0.01, direct sound 42 to 49 ms after
the start). `n` is the number of the 55 wall panels in the reflective state.
Broadband `T20` measured on these files, mean of the three receivers:

| Closed panels | 0      | 5      | 25     | 45     | 55     |
| ------------- | ------ | ------ | ------ | ------ | ------ |
| `T20`         | 0.44 s | 0.46 s | 0.59 s | 0.84 s | 1.21 s |

Receivers 1, 3 and 5 for each. One room, same source and receivers, only the
absorption changes: the set for testing whether an estimator tracks `T60`.

### `egfxset`: real dry / wet pairs without an IR

Pedroza, Meza, Roman, [zenodo.org/records/7044411](https://zenodo.org/records/7044411).

`egfxset/{clean,plate,spring,hall}/<string>-<fret>.wav`: 30 guitar notes (six
strings, frets 0, 3, 7, 12, 19, middle pickup), 5 s, 48 kHz, 24 bit. `clean` is
the direct signal of the instrument and has no room in it. The others are the
same notes through the reverb section of an Orange CR-60 amplifier, so they
also carry the amplifier's colouration.

The pairs are **not sample-aligned**: the clean files differ in length, and on
three notes that were compared the onsets lie 0 to 5 ms apart. Align by
cross-correlation before comparing.

### `openair`: anechoic sources

Snapshot of the OpenAIR anechoic database,
[zenodo.org/records/1186905](https://zenodo.org/records/1186905).

Bass viol (piece, pizzicato), tenor viol (pizzicato), bassoon (piece, scale),
natural trumpet (fanfare, piece), cornet (piece, scale), one part of a viol
consort (130 s), singing voice (5 s) and a starter pistol shot (1 s). Mono,
96 kHz (the voice 48 kHz).

Licence: the record is tagged CC BY-SA 4.0, but its description says the
originals are CC BY-SA or CC BY-NC and gives no per-file list. Treat the files
as non-commercial until checked at
[openair.hosted.york.ac.uk](https://www.openair.hosted.york.ac.uk).

### `ears`: anechoic speech (restricted)

Richter et al., Interspeech 2024,
[github.com/facebookresearch/ears_dataset](https://github.com/facebookresearch/ears_dataset).
CC BY-NC 4.0: **non-commercial use only**. `corpus fetch` skips it unless it is
named. Two read passages and two sentence blocks for each of four speakers,
48 kHz.

## Generating wet signals

Any dry file can be convolved with any IR:

```bash
go run ./cmd/corpus render \
  -dry testdata/external/openair/trumpet-fanfare.wav \
  -ir  testdata/external/arni/IR_numClosed_55_numComb_0_mic_1_sweep_1.wav \
  -rate 48000 -snr 40 \
  -out testdata/generated/trumpet-fanfare_arni55-mic1_snr40.wav
```

- The IR is used as stored, without normalisation. A stereo IR gives a stereo
  result.
- `-rate` resamples both inputs; without it the rate of the dry file is kept.
- `-snr` adds white noise with a fixed seed.
- If the result would exceed full scale, one gain is applied to all channels
  and printed; otherwise the gain is 1.

`corpus check -dry … -ir … -wet …` reports how well `dry * ir` explains `wet`.
On a rendered file without noise it returns about 130 dB, the precision of
32-bit float.

## Considered and not included

| Dataset                  | Why not                                                                                                                              |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------ |
| dEchorate                | CC BY 4.0, speech and noise played in a room with RIRs, but 25 GB in HDF5 files, which `cmd/corpus` cannot read in parts              |
| BUT ReverbDB             | CC BY 4.0, retransmitted LibriSpeech with RIRs, but tar archives of 8.7 GB and 117 GB                                                |
| Motus                    | CC BY 4.0, 64 GB of higher-order Ambisonic IRs; `arni` covers the same question in mono                                              |
| ACE Challenge corpus     | Registration required                                                                                                                |
| Aalto anechoic orchestra | "Free for academic research", no named licence; PHENICX-Anechoic derives from it                                                     |
| Haydn quartet, anechoic  | CC BY-NC 4.0 ([zenodo.org/records/4955282](https://zenodo.org/records/4955282))                                                      |
| VCTK                     | CC BY 4.0, but the download host answered a scripted request with a web page instead of the archive                                  |

## Adding a set

Add it to `sources.json` with its licence, record and citation, fetch it, and
run `go run ./cmd/corpus verify -update`. A set that is not free to use with
attribution gets a `restricted` text and is then skipped by default.

The WAV files of `diffrir` are converted from NumPy arrays, so their checksums
depend on the WAV encoder (`github.com/cwbudde/wav`). If an encoder update
changes them, check one triplet with `corpus check` and update the list.
