# /// script
# requires-python = ">=3.11,<3.14"
# dependencies = ["nara-wpe==0.0.11", "numpy==2.6.0"]
# ///
"""Writes nara_wpe.json: a synthetic spectrogram and what NARA-WPE makes of it.

    uv run wpe/testdata/make_fixture.py

NARA-WPE (https://github.com/fgnt/nara_wpe, MIT licence, see README.md) has the
Gaussian weights only, shape 0: those outputs are wpe_v8 as it is. For shape 1 its own
functions are called in the order of wpe_v6, with the inverse power raised to
1 - shape/2. The input is made here and holds no recording.
"""

import json
import pathlib

import numpy as np
from nara_wpe import wpe as nara

CHANNELS, BINS, FRAMES = 2, 3, 80
TAPS, DELAY = 4, 2


def source_and_rooms():
    """Complex noise under a power that changes from frame to frame, in two rooms."""
    rng = np.random.default_rng(42)

    def noise(*shape):
        return (rng.normal(size=shape) + 1j * rng.normal(size=shape)) / np.sqrt(2)

    level = 10 ** rng.uniform(-1, 0, size=(BINS, FRAMES))
    source = level * noise(BINS, FRAMES)
    room = noise(BINS, CHANNELS, 9) * 0.75 ** np.arange(9)
    room[:, :, 0] = [1, 0.7 - 0.4j]
    y = np.stack([
        [np.convolve(source[k], room[k, c])[:FRAMES] for c in range(CHANNELS)]
        for k in range(BINS)
    ])
    # Few digits, so that both sides read the same numbers from a small file.
    return np.round(y + 0.03 * noise(*y.shape), 6)


def weighted(y, shape, iterations, loading=0.0):
    """wpe_v6 of one bin with the weights max(power, floor) ** (shape/2 - 1)."""
    x, past = y, nara.build_y_tilde(y, TAPS, DELAY)
    for _ in range(iterations):
        weights = nara.get_power_inverse(x) ** (1 - shape / 2)
        r, p = nara.get_correlations_v6(y, past, weights)
        r = r + loading * np.trace(r).real / len(r) * np.eye(len(r))
        x = y - nara.hermite(nara._stable_solve(r, p)) @ past
    return x


def sensitivity(y, shape, iterations):
    """How much more the output changes than the input or the loading, relative to the peak.

    The tolerances of TestParity rest on these two numbers.
    """
    step, rng, x = 1e-9, np.random.default_rng(1), weighted(y, shape, iterations)
    change = [0.0]
    for _ in range(20):
        moved = y * (1 + step * rng.choice([-1, 1], size=y.shape))
        change.append(np.abs(weighted(moved, shape, iterations) - x).max())
    loaded = np.abs(weighted(y, shape, iterations, step) - x).max()
    return max(change) / step / np.abs(y).max(), loaded / step / np.abs(y).max()


def numbers(x):
    return np.stack([x.real, x.imag], axis=-1).tolist()


def main():
    y = source_and_rooms()
    cases = []
    for channels, shape, iterations in [(1, 0, 3), (1, 1, 3), (2, 0, 3), (2, 1, 5)]:
        moves = np.array([sensitivity(y[k, :channels], shape, iterations) for k in range(BINS)])
        print(f"{channels} channels, shape {shape}: sensitivity to the input {moves[:, 0].max():.0f},"
              f" to the loading {moves[:, 1].max():.0f}")
        own = np.stack([weighted(y[k, :channels], shape, iterations) for k in range(BINS)])
        out = own
        if shape == 0:
            out = nara.wpe_v8(y[:, :channels], taps=TAPS, delay=DELAY, iterations=iterations)
            assert np.array_equal(out, own)
        cases.append({"channels": channels, "shape": shape, "iterations": iterations, "output": numbers(out)})

    result = {
        "source": "nara-wpe 0.0.11, numpy 2.6.0, make_fixture.py; arrays are bin, channel, frame, (re, im)",
        "delay": DELAY, "taps": TAPS, "input": numbers(y), "cases": cases,
    }
    path = pathlib.Path(__file__).with_name("nara_wpe.json")
    path.write_text(json.dumps(result, separators=(",", ":")) + "\n")


if __name__ == "__main__":
    main()
