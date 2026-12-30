// The plots. Where something belongs on a canvas is read from the axes that the page
// draws itself: every text on a canvas is kept with its place, in pixels of the canvas.
import { expect, test } from "./fixtures.js";
import { expectNoRawValues, open, openFile, split, state } from "./page.js";
import { loadEngine, wavFile } from "./support.js";

const ROOM = ["t60-plot", "decay-plot", "response-plot"];
const RECORDING = ["recording-wave", "recording-spectrogram"];
const DIRECT = ["direct-wave", "direct-spectrogram"];

test.beforeEach(({ page }) =>
  page.addInitScript(() => {
    const { fillText } = CanvasRenderingContext2D.prototype;
    const width = Object.getOwnPropertyDescriptor(
      HTMLCanvasElement.prototype,
      "width",
    );
    // Setting the width empties a canvas.
    Object.defineProperty(HTMLCanvasElement.prototype, "width", {
      ...width,
      set(value) {
        this.texts = [];
        width.set.call(this, value);
      },
    });
    CanvasRenderingContext2D.prototype.fillText = function (text, x, y) {
      const at = this.getTransform().transformPoint({ x, y });
      this.canvas.texts.push({
        text,
        x: at.x,
        y: at.y,
        align: this.textAlign,
        colour: this.fillStyle,
      });
      fillText.call(this, text, x, y);
    };
  }),
);

/**
 * Returns a canvas of the page as { width, height, texts, pixel, x, y }. pixel(x, y)
 * is [r, g, b]. x and y turn a value into a place by the ticks next to it; log says
 * that the axis is logarithmic.
 */
async function read(page, id) {
  const { width, height, texts, data } = await page.evaluate((id) => {
    const canvas = document.getElementById(id);
    const { width, height, texts } = canvas;
    const image = canvas.getContext("2d").getImageData(0, 0, width, height);
    let data = "";
    for (let i = 0; i < image.data.length; i += 30000) {
      data += String.fromCharCode(...image.data.subarray(i, i + 30000));
    }

    return { width, height, texts, data: btoa(data) };
  }, id);
  const bytes = Buffer.from(data, "base64");
  const value = (text) => {
    const [, number, kilo] = /^([\d.\u2212e+-]+)(k?)( dB)?$/.exec(text) ?? [];

    return (
      number && Number(number.replaceAll("\u2212", "-")) * (kilo ? 1000 : 1)
    );
  };
  const scale =
    (align, place) =>
    (v, log = false) => {
      const f = log ? Math.log : (u) => u;
      const ticks = texts
        .filter((t) => t.align === align && value(t.text) !== undefined)
        .filter((t) => !t.text.endsWith("dB"))
        .map((t) => ({ at: f(value(t.text)), place: t[place] }));
      const [a, b] = [ticks[0], ticks.at(-1)];

      return a.place + ((f(v) - a.at) / (b.at - a.at)) * (b.place - a.place);
    };

  return {
    width,
    height,
    texts,
    pixel: (x, y) => {
      const i = 4 * (Math.floor(y) * width + Math.floor(x));

      // What is not painted is transparent, and shows the page.
      return bytes[i + 3] === 0 ? undefined : [...bytes.subarray(i, i + 3)];
    },
    x: scale("center", "x"),
    y: scale("right", "y"),
  };
}

/** A colour of styles.css as [r, g, b]. */
const colour = (page, name) =>
  page.evaluate(
    (name) =>
      getComputedStyle(document.body)
        .getPropertyValue(`--${name}`)
        .match(/[\da-f]{2}/gi)
        .map((v) => parseInt(v, 16)),
    name,
  );

const isLike = (a, b, by = 30) =>
  a !== undefined && a.every((v, i) => Math.abs(v - b[i]) <= by);

/** Whether a colour is within reach pixels of a place. */
function isNear(canvas, x, y, wanted, reach = 2) {
  for (let dx = -reach; dx <= reach; dx += 1) {
    for (let dy = -reach; dy <= reach; dy += 1) {
      if (isLike(canvas.pixel(x + dx, y + dy), wanted)) return true;
    }
  }

  return false;
}

/** The number of pixels of a colour. */
function count(canvas, wanted) {
  let n = 0;
  for (let y = 0; y < canvas.height; y += 1) {
    for (let x = 0; x < canvas.width; x += 1) {
      if (isLike(canvas.pixel(x, y), wanted, 12)) n += 1;
    }
  }

  return n;
}

const visible = (page) =>
  page.$$eval("canvas", (all) =>
    all.filter((c) => c.getClientRects().length > 0).map((c) => c.id),
  );

/** Expects words and numbers on every canvas that is visible, and a name for it. */
async function expectReadable(page) {
  await expectNoRawValues(page);
  for (const id of await visible(page)) {
    const { texts } = await read(page, id);
    expect(texts.length, id).toBeGreaterThan(4);
    const name = await page.locator(`#${id}`).getAttribute("aria-label");
    for (const text of [name, ...texts.map((t) => t.text)]) {
      expect(text, id).toMatch(/\S/);
      expect(text, id).not.toMatch(/NaN|null|undefined|Infinity|\[object/);
    }
    await expect(page.getByRole("img", { name, exact: true })).toHaveId(id);
  }
}

/** A recording of sines, { hz, amplitude, from, to } in seconds, one per channel. */
const sines = (rate, seconds, ...channels) =>
  channels.map(({ hz, amplitude, from, to }) =>
    Float32Array.from({ length: rate * seconds }, (_, i) =>
      i >= from * rate && i < to * rate
        ? amplitude * Math.sin((2 * Math.PI * hz * i) / rate)
        : 0,
    ),
  );

test.describe("on a screen with two pixels per CSS pixel", () => {
  // So that a row of the spectrogram is wide enough to have a pixel of its own colour.
  test.use({ deviceScaleFactor: 2 });

  test("draws a known recording where its axes say", async ({ page }) => {
    await open(page);
    const channels = sines(
      48000,
      3,
      { hz: 1000, amplitude: 0.5, from: 1, to: 2 },
      { hz: 4000, amplitude: 0.125, from: 2, to: 3 },
    );
    await openFile(page, "sines.wav", wavFile(48000, channels));
    await split(page);
    await expect(page.locator("#reason")).toContainText("No room was found");

    // Without a room there is the recording and nothing else.
    expect(await visible(page)).toEqual(RECORDING);
    await expect(page.locator("#results h2").last()).toHaveText("Downloads");
    const shownTexts = await page
      .locator("#results")
      .locator("figure, h2, h3, label")
      .evaluateAll((all) =>
        all
          .filter((e) => e.getClientRects().length > 0)
          .map((e) => e.innerText),
      );
    expect(shownTexts).toContain("Recording");
    expect(shownTexts.join("\n")).not.toMatch(/T60|impulse|direct|decay/i);
    await expectReadable(page);

    const quiet = await colour(page, "quiet");
    const [low, high] = [0.5, 0.125];

    for (const [c, hz, seconds, amplitude, dB] of [
      [0, 1000, 1.5, low, 0],
      [1, 4000, 2.5, high, -12],
    ]) {
      await page.getByLabel("Channel in the plots").selectOption({ index: c });

      // The waveform reaches from peak to peak, and is a line without a sound. Not at
      // the half seconds, below which a tick has its text.
      const wave = await read(page, "recording-wave");
      const height = (t) => {
        const x = wave.x(t);
        const rows = Array.from({ length: wave.height }, (_, y) => y).filter(
          (y) => isLike(wave.pixel(x, y), quiet),
        );

        return [rows[0], rows.at(-1)];
      };
      const [top, bottom] = height(seconds + 0.2);
      expect(Math.abs(top - wave.y(amplitude))).toBeLessThanOrEqual(1.5);
      expect(Math.abs(bottom - wave.y(-amplitude))).toBeLessThanOrEqual(1.5);
      const [from, to] = height(0.7);
      expect(Math.abs(from - wave.y(0))).toBeLessThanOrEqual(1.5);
      expect(to - from).toBeLessThanOrEqual(1);

      // The spectrogram has its colour at the time and the frequency, and the scale has
      // the same colour at the level.
      const picture = await read(page, "recording-spectrogram");
      // The darkest of a few pixels: the line of a sine is about as wide as a row.
      const spot = (t, f) => {
        const [x, y] = [picture.x(t), picture.y(f, true)];
        const sum = (pixel) => pixel.reduce((all, v) => all + v);

        return [-2, -1, 0, 1, 2]
          .map((d) => picture.pixel(x, y + d))
          .reduce((a, z) => (sum(z) < sum(a) ? z : a));
      };
      const marks = Object.fromEntries(
        picture.texts
          .filter((t) => t.text.endsWith(" dB"))
          .map((t) => [t.text, t]),
      );
      const levelOf = (wanted) => {
        const [a, b] = [marks["\u221280 dB"], marks["0 dB"]];
        const y = a.y - 1.4 * 24;
        let best = { off: Infinity };
        for (let x = Math.ceil(a.x) + 2; x < b.x - 1; x += 1) {
          const off = picture
            .pixel(x, y)
            .reduce((sum, v, i) => sum + Math.abs(v - wanted[i]), 0);
          if (off < best.off) {
            best = { off, dB: -80 + (80 * (x - a.x)) / (b.x - a.x) };
          }
        }
        expect(best.off, `${wanted} is on the scale`).toBeLessThan(4);

        return best.dB;
      };
      expect(Math.abs(levelOf(spot(seconds, hz)) - dB)).toBeLessThan(2);

      for (const [t, f] of [
        [seconds, hz * 1.6],
        [seconds, hz / 1.6],
        [0.5, hz],
        [c === 0 ? 2.5 : 1.5, hz],
      ]) {
        expect(levelOf(spot(t, f)), `${t} s, ${f} Hz`).toBeLessThan(-60);
      }
    }

    // Half the sample rate is at the upper end, 63 Hz near the lower.
    const { texts } = await read(page, "recording-spectrogram");
    const ticks = texts.filter((t) => t.align === "right").map((t) => t.text);
    expect(ticks).toEqual(
      expect.arrayContaining(["24k", "63", "1k", "Time in s"]),
    );
  });
});

test("draws the built-in recording with the truth and a file without it", async ({
  page,
}) => {
  await open(page);
  await split(page);
  const engine = await loadEngine();
  const recording = engine.example();
  const want = engine.split(recording);
  const estimate = await colour(page, "estimate");
  const truth = await colour(page, "truth");
  const { response } = want.plots;

  expect(await visible(page)).toEqual([
    ...ROOM,
    "recording-wave",
    "direct-wave",
    "recording-spectrogram",
    "direct-spectrogram",
  ]);
  await expectReadable(page);
  await expect(page.locator("#bands-head th").last()).toHaveText("True T60");
  await expect(page.locator("#bands td:last-child")).toHaveText(
    [0.9, 0.85, 0.8, 0.75, 0.7, 0.65, 0.55, 0.45].map(
      (t60) => `${t60.toFixed(2)} s`,
    ),
  );

  /** Compares the plots of the room with what the engine returns. */
  const check = async (c, b, withTruth) => {
    const t60 = await read(page, "t60-plot");
    want.bands.forEach((band) => {
      const x = t60.texts.find(
        (t) => t.text === String(band.hz).replace("000", "k"),
      ).x;
      expect(isNear(t60, x + 3, t60.y(band.t60[c]), estimate), band.hz).toBe(
        true,
      );
    });

    // Every tenth point down to −55 dB, of which the dashes of the truth hide some.
    const decay = await read(page, "decay-plot");
    const share = (curve, wanted) => {
      const places = Array.from(curve, (v, k) => [k * response.decayStep, v])
        .filter(([, v], k) => k % 10 === 5 && v > -55)
        .map(([t, v]) => isNear(decay, decay.x(t), decay.y(v), wanted));
      expect(places.length).toBeGreaterThan(15);

      return places.filter(Boolean).length / places.length;
    };
    expect(share(response.channels[c].decay[b], estimate)).toBeGreaterThan(
      withTruth ? 0.6 : 0.99,
    );

    // The direct path is a column at 0 s, with nothing before it.
    const h = await read(page, "response-plot");
    expect(isNear(h, h.x(0) + 1, h.y(-3), withTruth ? truth : estimate)).toBe(
      true,
    );
    expect(isLike(h.pixel(h.x(0) - 4, h.y(-3)), estimate)).toBe(false);
    // The middle of the area under its level at 0.2 s.
    const k = Math.floor(0.2 / response.levelStep);
    const level = response.channels[c].levels[k];
    expect(isLike(h.pixel(h.x(0.2), h.y(level - 12)), estimate)).toBe(true);
    expect(isNear(h, h.x(0.2), h.y(level + 14), estimate, 0)).toBe(false);

    if (withTruth) {
      const curve = want.truth.channels[c].decay[b];
      expect(share(curve, truth)).toBeGreaterThan(0.6);
      expect(count(h, truth)).toBeGreaterThan(20);
      // Between two bands the line of the true T60 is on its own.
      const [a, z] = ["1k", "2k"].map(
        (n) => t60.texts.find((t) => t.text === n).x,
      );
      expect(isNear(t60, (a + z) / 2, t60.y(0.675), truth, 5)).toBe(true);
    } else {
      for (const canvas of [t60, decay, h])
        expect(count(canvas, truth)).toBe(0);
    }
  };

  let started = 0;
  page.on("worker", () => (started += 1));
  const channel = page.getByLabel("Channel in the plots");
  const band = page.getByLabel("Octave band", { exact: true });
  const direct = await Promise.all(DIRECT.map((id) => read(page, id)));

  await check(0, 4, true);
  // By keyboard, without another split.
  await band.focus();
  await page.keyboard.press("6");
  await expect(band).toHaveValue("63 Hz");
  await check(0, 0, true);
  await expect(page.locator("#decay-plot")).toHaveAccessibleName(
    "Energy decay curve at 63 Hz, channel 1: estimate and truth",
  );
  await channel.selectOption("Channel 2");
  await check(1, 0, true);
  await expect(page.locator("#t60-plot")).toHaveAccessibleName(/channel 2/);
  expect(started).toBe(0);

  // The direct sound is that of channel 1, whichever is shown, and the page says so.
  for (const [i, id] of DIRECT.entries()) {
    const now = await read(page, id);
    expect(now.texts).toEqual(direct[i].texts);
    for (let x = 60; x < now.width; x += 37) {
      expect(now.pixel(x, 100)).toEqual(direct[i].pixel(x, 100));
    }
  }
  await expect(
    page.locator("figcaption", { hasText: "one signal" }),
  ).toContainText("channel 1");

  // The same samples as a file of the user: the same room, and no truth.
  await openFile(page, "mine.wav", wavFile(24000, recording.channels));
  await split(page);
  await expect(page.locator("#bands-head th")).toHaveCount(3);
  await expect(
    page.locator('#results [data-needs="truth"]').first(),
  ).toBeHidden();
  expect(await page.locator("#results").innerText()).not.toMatch(
    /\btru(e|th)\b/i,
  );
  await expectReadable(page);
  // The controls keep what was chosen.
  await check(1, 0, false);
  for (const id of await visible(page)) {
    expect(await page.locator(`#${id}`).getAttribute("aria-label")).not.toMatch(
      /tru/,
    );
  }

  // And the other way round.
  await page.getByRole("button", { name: "Use the built-in" }).click();
  await split(page);
  await check(1, 0, true);
});

test("gives the recording and the direct sound the same axes and colours", async ({
  page,
}) => {
  await open(page);
  await split(page);

  for (const c of [0, 1]) {
    await page.getByLabel("Channel in the plots").selectOption({ index: c });
    for (const [i, id] of RECORDING.entries()) {
      const [y, s] = [await read(page, id), await read(page, DIRECT[i])];
      expect(s.texts).toEqual(y.texts);
      expect([s.width, s.height]).toEqual([y.width, y.height]);
    }
  }

  // The scale of the colours is the same, and grows in one direction in lightness.
  for (const scheme of ["light", "dark"]) {
    await page.emulateMedia({ colorScheme: scheme });
    const quiet = await colour(page, "quiet");
    const text = `#${quiet.map((v) => v.toString(16).padStart(2, "0")).join("")}`;
    const lightness = [];
    for (const id of ["recording-spectrogram", "direct-spectrogram"]) {
      // Drawn again in the colours of the scheme.
      await expect
        .poll(async () => {
          const { texts } = await read(page, id);

          return [...new Set(texts.map((t) => t.colour))];
        })
        .toEqual([text]);
      const picture = await read(page, id);
      const [a, b] = ["\u221280 dB", "0 dB"].map((text) =>
        picture.texts.find((t) => t.text === text),
      );
      lightness.push(
        Array.from({ length: 41 }, (_, k) => {
          const x = a.x + 3 + (k / 40) * (b.x - a.x - 6);
          const linear = picture
            .pixel(x, a.y - 17)
            .map((v) => (v / 255) ** 2.2);

          return 0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2];
        }),
      );
    }
    const [first, second] = lightness;
    expect(second).toEqual(first);
    const sign = scheme === "light" ? -1 : 1;
    first.slice(1).forEach((v, k) => {
      expect(sign * (v - first[k]), `${scheme}, ${k}`).toBeGreaterThan(0);
    });
    expect(Math.abs(first.at(-1) - first[0])).toBeGreaterThan(0.8);
  }
});

test("tells two estimates from one and from none", async ({ page }) => {
  await open(page);
  await split(page);
  await page.evaluate(async () => {
    const { showPlots } = await import("/plots.js");
    const { compile, example, split } = await import("/engine.js");
    const module = await compile("/algo_deconvolve.wasm");
    const { sampleRate, channels } = await example(module);
    const recording = { sampleRate, channels };
    const out = await split(module, recording, {}, () => {}).result;
    const set = (i, t60, decays, distribution) =>
      Object.assign(out.bands[i], {
        t60: [t60, NaN],
        decays: [decays, NaN],
        distribution: [distribution, NaN],
      });
    set(0, 1, 1, 2);
    set(1, 1, 1.05, 0.95);
    set(2, 1, NaN, 1);
    set(3, 1, 1, NaN);
    for (const i of [4, 5, 6, 7]) set(i, NaN, NaN, NaN);
    showPlots(out);
  });

  const estimate = await colour(page, "estimate");
  const background = await colour(page, "page");
  const plot = await read(page, "t60-plot");
  const at = (band) => plot.texts.find((t) => t.text === band).x;
  const inColumn = (band) =>
    Array.from({ length: plot.height }, (_, y) => y).filter((y) =>
      isLike(plot.pixel(at(band), y), estimate),
    );

  // A bar from one estimate to the other, with the point on it.
  const bar = inColumn("63");
  expect(Math.abs(bar[0] - plot.y(2))).toBeLessThan(2);
  expect(Math.abs(bar.at(-1) - plot.y(1))).toBeLessThan(7);
  expect(bar.length).toBeGreaterThan(plot.y(1) - plot.y(2) - 2);
  expect(isLike(plot.pixel(at("125"), plot.y(1)), estimate)).toBe(true);

  // A hollow point, whichever of the two is missing.
  for (const band of ["250", "500"]) {
    expect(isLike(plot.pixel(at(band), plot.y(1)), background)).toBe(true);
    const ring = inColumn(band);
    expect(ring.length).toBeGreaterThan(2);
    expect(ring.at(-1) - ring[0]).toBeLessThan(13);
  }
  for (const band of ["1k", "2k", "4k", "8k"])
    expect(inColumn(band)).toEqual([]);

  // The same in words, for those who do not see the plot.
  await expect(page.locator("#t60-plot")).toHaveAccessibleName(
    "Reverberation time per octave band, channel 1: " +
      "63 Hz 1.00 s from 1.00 s and 2.00 s; " +
      "125 Hz 1.00 s from 1.05 s and 0.95 s; " +
      "250 Hz 1.00 s from one estimate only; " +
      "500 Hz 1.00 s from one estimate only; " +
      "1 kHz none; 2 kHz none; 4 kHz none; 8 kHz none",
  );

  await page.getByLabel("Channel in the plots").selectOption("Channel 2");
  const none = await read(page, "t60-plot");
  expect(none.texts.map((t) => t.text)).toContain("No T60 in this channel");
  expect(count(none, estimate)).toBe(0);
  await expect(page.locator("#t60-plot")).toHaveAccessibleName(
    /none was found/,
  );
  // The page has no word for what this is not.
  expect(await page.locator("main").innerText()).not.toMatch(/confidence/i);
});

test("has words for a silent channel and no control for a single one", async ({
  page,
}) => {
  await open(page);
  const { channels } = (await loadEngine()).example();
  const silence = new Float32Array(channels[0].length);
  await openFile(page, "left.wav", wavFile(24000, [channels[0], silence]));
  await split(page);
  await expect(page.locator("#status")).toHaveText("ok");
  await page.getByLabel("Channel in the plots").selectOption("Channel 2");
  await expectReadable(page);
  const decay = await read(page, "decay-plot");
  expect(decay.texts.map((t) => t.text)).toContain("No energy in this channel");
  const response = await read(page, "response-plot");
  expect(response.texts.map((t) => t.text)).toContain(
    "This channel is below \u221280 dB",
  );

  await openFile(page, "mono.wav", wavFile(24000, [channels[0]]));
  await split(page);
  await expect(page.getByLabel("Channel in the plots")).toBeHidden();
  await expect(page.locator("#t60-plot")).toHaveAccessibleName(
    /^Reverberation time per octave band: /,
  );
  await expectReadable(page);

  // Nothing but zeros, and a peak that is far below 1.
  for (const scale of [0, 1e-9]) {
    const x = channels[0].map((v) => v * scale);
    await openFile(page, "quiet.wav", wavFile(24000, [x]));
    await split(page);
    await expectReadable(page);
  }
});

test("draws sharp plots at every width and on every screen", async ({
  page,
}) => {
  // The emulation changes devicePixelRatio and what matches, but sends no event as a
  // real screen does. So the test sends it to the list that the page listens to.
  await page.addInitScript(() => {
    const { matchMedia } = globalThis;
    globalThis.matchMedia = (query) => {
      const list = matchMedia(query);
      if (query.includes("resolution")) globalThis.pixels = list;

      return list;
    };
  });
  await open(page);
  await split(page);
  const cdp = await page.context().newCDPSession(page);
  const seen = [];

  for (const [width, ratio] of [
    [1000, 1],
    [1000, 2],
    [1000, 1.5],
    [360, 3],
    [360, 1],
    [500, 1.25],
    // Only the width changes.
    [420, 1.25],
    [300, 1.25],
    // A page that is zoomed out.
    [1000, 0.25],
  ]) {
    await cdp.send("Emulation.setDeviceMetricsOverride", {
      width,
      height: 800,
      deviceScaleFactor: ratio,
      mobile: false,
    });
    await page.evaluate(() => {
      const list = globalThis.pixels;
      if (!list.matches) list.dispatchEvent(new Event("change"));
    });

    for (const id of await visible(page)) {
      await expect
        .poll(() =>
          page.evaluate((id) => {
            const canvas = document.getElementById(id);
            const box = canvas.getBoundingClientRect();

            return [
              canvas.width - Math.round(box.width * devicePixelRatio),
              canvas.height - Math.round(box.height * devicePixelRatio),
            ];
          }, id),
        )
        .toEqual([0, 0]);

      // Every text lies on the canvas, and no tick touches the next one.
      const { texts, width: pixels, height } = await read(page, id);
      const em = 12 * ratio;
      for (const t of texts) {
        const half = 0.3 * em * t.text.length;
        const right = { left: 2 * half, center: half, right: 0 }[t.align];
        expect(t.x + right, `${id}: ${t.text}`).toBeLessThanOrEqual(pixels);
        expect(t.y).toBeGreaterThan(0.4 * em);
        expect(t.y).toBeLessThan(height - 0.4 * em);
      }
      const row = texts.filter((t) => t.align === "center");
      row.slice(1).forEach((t, k) => {
        const before = row[k];
        if (t.y !== before.y) return;
        expect(t.x - before.x, `${id}: ${t.text}`).toBeGreaterThan(
          0.3 * em * (t.text.length + before.text.length),
        );
      });
    }
    seen.push(await page.evaluate(() => devicePixelRatio));
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth,
      ),
    ).toBeLessThanOrEqual(0);
  }
  expect(seen).toEqual([1, 2, 1.5, 3, 1, 1.25, 1.25, 1.25, 0.25]);
  await expect(state(page)).toHaveText(/^Done/);
});

test("ticks are round", async ({ page }) => {
  await open(page);
  const ticks = await page.evaluate(async () => {
    const { roundTicks, shortHz } = await import("/canvas.js");
    const texts = (...args) => roundTicks(...args).map((t) => t.text);

    return [
      texts(0, 4, 8),
      texts(0, 0.93, 5),
      texts(-0.55, 0.55, 5),
      texts(-80, 0.4, 5),
      texts(0, 1080, 6),
      texts(-3e-9, 3e-9, 3),
      [63, 1000, 22050].map(shortHz),
    ];
  });
  expect(ticks).toEqual([
    ["0", "0.5", "1", "1.5", "2", "2.5", "3", "3.5", "4"],
    ["0", "0.2", "0.4", "0.6", "0.8"],
    ["\u22120.5", "0", "0.5"],
    ["\u221280", "\u221260", "\u221240", "\u221220", "0"],
    ["0", "200", "400", "600", "800", "1000"],
    ["\u22122e\u22129", "0", "2e\u22129"],
    ["63", "1k", "22.05k"],
  ]);
});

test("loses nothing where a pixel stands for several values", async ({
  page,
}) => {
  await open(page);
  // One loud value after the other in more columns, and more rows, than there are pixels.
  const lost = await page.evaluate(async () => {
    const { drawArea, drawMatrix, drawWave } = await import("/canvas.js");
    const canvas = document.createElement("canvas");
    canvas.width = 97;
    canvas.height = 41;
    const context = canvas.getContext("2d");
    const axes = {
      left: 0,
      right: 97,
      top: 0,
      bottom: 41,
      x: (v) => v,
      y: (v) => 20 - 20 * v,
    };
    const map = Array.from({ length: 256 }, (_, i) => [i, i, i]);
    // The last column stands for less time than the others.
    const [columns, rows, low, cells] = [211, 90, -80, 210.3];
    const has = (wanted) => {
      const { data } = context.getImageData(0, 0, 97, 41);

      return data.some((v, i) => i % 4 === 0 && v === wanted);
    };
    const missing = [];

    for (let k = 0; k < columns; k += 1) {
      const row = (7 * k) % rows;
      const levels = new Float32Array(columns * rows).fill(low);
      levels[k * rows + row] = 0;
      drawMatrix(
        { context, ratio: 1 },
        axes,
        { levels, columns, rows, cells, low },
        map,
      );
      if (!has(255)) missing.push(`cell ${k}, ${row}`);

      const [min, max] = [new Float32Array(columns), new Float32Array(columns)];
      max[k] = 1;
      context.clearRect(0, 0, 97, 41);
      const isDrawn = () =>
        context.getImageData(0, 0, 97, 1).data.some((v) => v === 128);
      drawWave({ context, ratio: 1 }, axes, { min, max }, "#800000");
      if (!isDrawn()) missing.push(`sample ${k}`);

      context.clearRect(0, 0, 97, 41);
      drawArea({ context, ratio: 1 }, axes, max, 97 / columns, "#800000");
      if (!isDrawn()) missing.push(`level ${k}`);
    }

    return missing;
  });
  expect(lost).toEqual([]);
});
