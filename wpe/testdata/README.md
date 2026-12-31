# Parity fixture of package wpe

`nara_wpe.json` holds a small synthetic spectrogram (complex noise in two random
rooms, 3 bins, 2 channels, 80 frames) and what NARA-WPE makes of it. `TestParity`
compares `wpe.Subtract` with it. Nothing in it is a recording.

- **Written by**: [make_fixture.py](make_fixture.py) with `nara-wpe` 0.0.11 and `numpy`
  2.6.0. `uv run wpe/testdata/make_fixture.py` writes the same file again, byte for byte
  on macOS on arm64; another platform may round the last digits differently. No test and no CI
  job runs Python.
- **Source**: <https://github.com/fgnt/nara_wpe> (L. Drude, J. Heymann, C. Boeddeker,
  R. Haeb-Umbach, "NARA-WPE: A Python package for weighted prediction error
  dereverberation in Numpy and Tensorflow for online and offline processing", ITG 2018).
  Its `wpe.py` in 0.0.11 is the same file as in commit 5fbfc36.
- **What is NARA-WPE's own**: the outputs of shape 0 are those of `wpe_v8`. NARA-WPE has no
  other shape. For shape 1 the script calls its functions in the order of `wpe_v6` and
  raises the inverse power to 1 − shape/2.
- **Licence**: the script calls NARA-WPE and holds no code of it. NARA-WPE is under the MIT
  licence:

> MIT License
>
> Copyright (c) 2018 Communications Engineering Group, Paderborn University
>
> Permission is hereby granted, free of charge, to any person obtaining a copy
> of this software and associated documentation files (the "Software"), to deal
> in the Software without restriction, including without limitation the rights
> to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
> copies of the Software, and to permit persons to whom the Software is
> furnished to do so, subject to the following conditions:
>
> The above copyright notice and this permission notice shall be included in all
> copies or substantial portions of the Software.
>
> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
> IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
> FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
> AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
> LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
> OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
> SOFTWARE.