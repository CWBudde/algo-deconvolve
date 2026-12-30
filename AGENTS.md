# AGENTS.md

Guidance for coding agents (Claude Code and others) working in this repository.

## Project overview

`algo-deconvolve` is a pure-Go library for blind deconvolution of reverberant
audio: one recording in, the direct sound and a convolution-ready impulse
response out.

**Module**: `github.com/cwbudde/algo-deconvolve`

Read [docs/research.md](docs/research.md) before writing any algorithm. It
defines the signal model, the normalisation of the output IR (§3), the
identifiability limits (§1.2) and the chosen method layers (§9). The roadmap is
[PLAN.md](PLAN.md), which lists open work only. What was decided, and why, is in
[docs/decisions.md](docs/decisions.md); a comment that cites one of its items means
that file.

## Commands

```bash
just test   # go test ./... in the library module and in bench/ (a module of its own)
just lint   # golangci-lint
just fmt    # treefmt: gofumpt, gci, shfmt, prettier
just ci     # everything CI runs

just web-install   # once: npm tools and Chromium for web-check, which ci runs
just web-demo      # build the browser demo and serve it
just web-check     # vet, lint and browser test of the demo

just corpus-fetch    # download the real test audio into testdata/external/
just corpus-verify   # compare it with testdata/external.sha256
```

## Rules

1. **Bench before methods.** Every estimator is scored by the synthetic bench
   in `bench/` with the metrics of docs/research.md §7. A method change that
   is not measured there is not done.
2. **Reuse the siblings.** FFT, convolution and correlation come from
   `algo-fft`; STFT, filter banks, HPSS, onsets, Wiener deconvolution, sweeps and
   IR metrics come from `algo-dsp`; ground-truth IRs from `algo-acoustics`;
   minimum phase from `algo-mixedphase`; block arithmetic from `algo-vecmath`.
   docs/research.md §9.1 lists the exact packages and the known gaps. Do not
   reimplement them here. A generic building block that no sibling has (linear
   algebra, NMF, noise tracking, IR analysis) is added upstream first
   (PLAN, upstream items), then used here.
3. **Document the split convention.** Every public function that returns an IR
   states its normalisation (direct path = 1.0 at `PreDelay`) and which
   definition of "direct sound" (research §3) it implements.
4. **No committed audio without a licence check.** `testdata/` holds only
   synthetic signals or material whose licence is recorded next to it. Real
   recordings are not committed at all: they are listed with their licence in
   `testdata/sources.json` and fetched by `cmd/corpus` into the git-ignored
   `testdata/external/` (see [testdata/README.md](testdata/README.md)). A test
   that needs them skips when they are absent.
5. Technical text (code comments, docs, commits) is in English.
6. **Cite the method.** A package that implements a published algorithm names
   the paper (author, year) in its package comment, as listed in
   docs/research.md §10, and says where it deviates.
7. **The web demo follows the API.** A new public layer is either shown in `web/`
   or listed in `web/README.md` as out of scope.
