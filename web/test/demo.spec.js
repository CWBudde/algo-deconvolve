import { expect, test } from "./fixtures.js";
import {
  button,
  expectNoRawValues,
  expectResult,
  open,
  openFile,
  split,
  state,
} from "./page.js";
import { loadEngine, wavFile } from "./support.js";

/** Loads the module into the page itself, where a test can call it. */
const loadInPage = (page) =>
  page.evaluate(async () => {
    await import("/wasm_exec.js");
    const go = new globalThis.Go();
    const module = await fetch("/algo_deconvolve.wasm");
    go.run(
      (await WebAssembly.instantiateStreaming(module, go.importObject))
        .instance,
    );
  });

test("becomes ready without errors and without other hosts", async ({
  page,
  baseURL,
}) => {
  const requests = [];
  const failed = [];
  page.on("request", (request) => requests.push(request.url()));
  page.on("response", (response) => {
    if (!response.ok()) failed.push(response.url());
  });

  await open(page);

  await expect(state(page)).toHaveAttribute("data-state", "ready");
  await expect(button(page)).toBeEnabled();
  await expect(page.locator("#results")).toBeHidden();
  await expect(page.locator("#recording")).toHaveText(
    "Built-in recording: 4.0 s, 24 kHz, two channels",
  );
  await expect(page.locator("main")).toContainText("nothing is uploaded");
  await expect(page.getByRole("link", { name: "Repository" })).toHaveAttribute(
    "href",
    "https://github.com/cwbudde/algo-deconvolve",
  );
  await expect(page.getByRole("link", { name: "pkg.go.dev" })).toHaveAttribute(
    "href",
    "https://pkg.go.dev/github.com/cwbudde/algo-deconvolve",
  );

  // Without it a browser asks for /favicon.ico, a headless one does not.
  await expect(page.locator('link[rel="icon"]')).toHaveAttribute(
    "href",
    /^data:/,
  );

  const foreign = requests.filter(
    (url) => !url.startsWith(`${baseURL}/`) && !url.startsWith("data:"),
  );
  expect(foreign).toEqual([]);
  expect(failed).toEqual([]);
});

test("shows the numbers that the engine returns", async ({ page }) => {
  await open(page);

  // By keyboard; the button keeps the focus.
  await button(page).focus();
  await page.keyboard.press("Enter");
  await expect(state(page)).toHaveText(/^Done/, { timeout: 20_000 });
  await expect(button(page)).toBeFocused();

  const engine = await loadEngine();
  const want = engine.split(engine.example());

  expect(want.found).toBe(true);
  expect(want.status).toBe("ok");
  await expect(page.locator("#status")).toHaveText("ok");

  const drr = (await page.locator("#drr").innerText()).replace("\u2212", "-");
  expect(drr).toMatch(/^-?\d+\.\d dB$/);
  expect(Math.abs(parseFloat(drr) - want.drr)).toBeLessThanOrEqual(0.0501);

  const rows = page.locator("#bands tr");
  await expect(rows).toHaveCount(8);
  await expect(page.locator("#bands th")).toHaveText(
    "63 Hz,125 Hz,250 Hz,500 Hz,1 kHz,2 kHz,4 kHz,8 kHz".split(","),
  );
  expect(want.bands).toHaveLength(8);

  for (const [i, band] of want.bands.entries()) {
    const cells = await rows.nth(i).locator("td").allInnerTexts();
    // The last one is the T60 that the room of this recording was made with.
    expect(cells).toHaveLength(3);

    for (const [c, text] of cells.entries()) {
      expect(text).toMatch(/^\d\.\d\d s$/);
      const value = [...band.t60, want.truth.t60[i]][c];
      expect(Math.abs(parseFloat(text) - value)).toBeLessThan(0.0051);
    }
  }

  await expectNoRawValues(page);
});

test("returns errors for wrong arguments and works after them", async ({
  page,
}) => {
  await open(page);
  await loadInPage(page);

  const messages = await page.evaluate(() => {
    const { audition, split } = globalThis.algoDeconvolve;
    const second = () => new Float32Array(24000);
    const detached = second();
    structuredClone(detached.buffer, { transfer: [detached.buffer] });

    // A Float32Array to instanceof, but none to its getters: the conversion
    // panics, which only recover can turn into an error.
    const fake = Object.create(Float32Array.prototype, {
      byteLength: { value: "many" },
    });

    const of = (sampleRate, ...channels) => split({ sampleRate, channels });
    const recording = { sampleRate: 24000, channels: [second()] };

    return {
      nothing: split(),
      null: split(null),
      text: split("recording"),
      empty: split({}),
      rateText: of("24000", second()),
      rateNaN: of(NaN, second()),
      rateFraction: of(44100.5, second()),
      rateNegative: of(-1, second()),
      noArray: split({ sampleRate: 24000, channels: second() }),
      plainArray: of(24000, [0, 0, 0]),
      float64: of(24000, new Float64Array(24000)),
      threeChannels: of(24000, second(), second(), second()),
      noChannels: of(24000),
      unequal: of(24000, second(), new Float32Array(23999)),
      short: of(24000, new Float32Array(10)),
      notFinite: of(24000, second().fill(NaN)),
      detached: of(24000, detached),
      panic: of(24000, fake),
      notBuiltIn: split({ ...recording, builtIn: true }),
      optionsText: split(recording, "dry"),
      optionsNull: split(recording, null),
      dryNumber: split(recording, { dry: 1 }),
      amountText: split(recording, { amount: "1" }),
      amountHigh: split(recording, { amount: 1.01 }),
      amountNaN: split(recording, { amount: NaN }),
      auditionOfNothing: audition(),
      auditionWithoutRoom: audition(recording),
      auditionText: audition(recording, "room"),
      auditionPlainRoom: audition(recording, {
        sampleRate: 24000,
        channels: [[1]],
      }),
      auditionEmpty: audition(
        { ...recording, channels: [new Float32Array()] },
        recording,
      ),
      auditionEmptyRoom: audition(recording, {
        sampleRate: 24000,
        channels: [new Float32Array()],
      }),
      auditionNotFinite: audition(
        { sampleRate: 24000, channels: [second().fill(NaN)] },
        recording,
      ),
      auditionNoRate: audition({ ...recording, sampleRate: 0 }, recording),
      onStageText: split(recording, {}, "stage"),
      onStageThrows: split(recording, {}, (stage) => {
        throw new Error(`thrown at ${stage}`);
      }),
    };
  });

  for (const [name, out] of Object.entries(messages)) {
    expect(Object.keys(out), name).toEqual(["error"]);
    expect(out.error.length, name).toBeGreaterThan(10);
  }

  expect(messages.panic.error).toContain("panic");
  expect(messages.notBuiltIn.error).toContain("not the built-in one");
  expect(messages.unequal.error).toContain("equal length");
  expect(messages.onStageThrows.error).toContain("thrown at room");

  // The module works after all of these, and calls onStage during the call.
  const after = await page.evaluate(() => {
    const { example, split } = globalThis.algoDeconvolve;
    const stages = [];
    const out = split(example(), { dry: false }, (stage) => stages.push(stage));

    return { drr: out.drr, stages };
  });
  const engine = await loadEngine();
  expect(after.drr).toBe(engine.split(engine.example()).drr);
  expect(after.stages).toEqual(["room", "split", "files", "plots"]);
});

test("shows an error of the engine and splits again after it", async ({
  page,
}) => {
  // While broken is set, the conversion of the recording panics in Go.
  let broken = false;
  await page.route("**/worker.js", async (route) => {
    const response = await route.fetch();
    const panic =
      'Object.defineProperty(Object.getPrototypeOf(Float32Array.prototype), "byteLength", { get: () => "many" });';
    await route.fulfill({
      response,
      body: (await response.text()) + (broken ? panic : ""),
    });
  });
  await open(page);
  await split(page);

  broken = true;
  await button(page).click();
  await expect(state(page)).toHaveText(/^Error: .*panic/);
  await expect(state(page)).toHaveAttribute("data-state", "error");
  await expect(page.locator("#results")).toBeHidden();
  await expectNoRawValues(page);
  broken = false;

  // Recordings that deconvolve.Split refuses.
  for (const [samples, message] of [
    [new Float32Array(10), /^Error: .*shorter/],
    [new Float32Array(24000).fill(NaN, 5, 6), /^Error: .*NaN/],
  ]) {
    await openFile(page, "x.wav", wavFile(24000, [samples]));
    await button(page).click();
    await expect(state(page)).toHaveText(message);
    await expect(page.locator("#results")).toBeHidden();
  }

  await page.getByRole("button", { name: "Use the built-in" }).click();
  await split(page);
  await expectResult(page, "built-in");
});

test("splits a recording that the caller brings", async ({ page }) => {
  await open(page);
  await loadInPage(page);

  const got = await page.evaluate(() => {
    const api = globalThis.algoDeconvolve;
    const example = api.example();
    // Part of a larger buffer, so that the offset counts.
    const n = 60001;
    const from = 7;
    const channels = example.channels.map((x) => x.subarray(from, from + n));
    const before = channels.map((x) => x.slice());
    const out = api.split({ sampleRate: example.sampleRate, channels });
    const whole = api.split({
      sampleRate: example.sampleRate,
      channels: before,
    });

    return {
      sampleRate: out.sampleRate,
      types: [out.direct, ...out.ir].map((x) => x.constructor.name),
      direct: out.direct.length,
      ir: out.ir.map((x) => x.length),
      peak: out.direct.reduce((a, x) => Math.max(a, Math.abs(x)), 0),
      preDelay: out.preDelay,
      directPath: out.ir[0][out.preDelay[0]],
      t60PerBand: out.bands.map((band) => band.t60.length),
      unchanged: channels.every((x, c) =>
        x.every((v, i) => v === before[c][i]),
      ),
      offsetCounts: out.direct.every((v, i) => v === whole.direct[i]),
    };
  });

  expect(got.sampleRate).toBe(24000);
  expect(got.types).toEqual(Array(3).fill("Float32Array"));
  expect(got.direct).toBe(60001);
  expect(got.ir).toHaveLength(2);
  expect(got.ir[0]).toBe(got.ir[1]);
  // The longest T60 is about 0.9 s.
  expect(got.ir[0]).toBeGreaterThan(0.5 * 24000);
  expect(got.ir[0]).toBeLessThan(2 * 24000);
  expect(got.peak).toBeGreaterThan(0.05);
  expect(got.preDelay).toHaveLength(2);
  expect(got.directPath).toBe(1);
  expect(got.t60PerBand).toEqual(Array(8).fill(2));
  expect(got.unchanged).toBe(true);
  expect(got.offsetCounts).toBe(true);
});

test("says only why there is no room", async ({ page }) => {
  // Two clicks per second, one channel, without a room.
  const clicks = new Float32Array(48000).map((_, i) =>
    i % 12000 === 6000 ? 0.5 : 0,
  );
  const engine = await loadEngine();
  const raw = engine.split({ sampleRate: 24000, channels: [clicks] });
  expect(raw.found).toBe(false);
  expect(raw.drr).toBe(Infinity);
  // One band has a T60 by chance. It is not that of a room, and not shown.
  expect(raw.bands.some((band) => Number.isFinite(band.t60[0]))).toBe(true);

  await open(page);
  await openFile(page, "clicks.wav", wavFile(24000, [clicks]));
  await split(page);
  await expect(page.locator("#reason")).toHaveText(
    "No room was found, and none was taken out. The reason: no free decay.",
  );
  await expect(page.locator("#room")).toBeHidden();
  await expect(page.locator("#downloads a")).toHaveText([
    "clicks-direct.wav",
    "clicks-ir.wav",
  ]);
  await expectNoRawValues(page);
});

test("has words for what has no number", async ({ page }) => {
  await open(page);

  const texts = await page.evaluate(async () => {
    const {
      formatChannels,
      formatDRR,
      formatHz,
      formatLength,
      formatRate,
      formatT60,
    } = await import("/view.js");

    return [
      formatDRR(-0.04),
      formatDRR(-3.26),
      formatDRR(NaN),
      formatDRR(-Infinity),
      formatT60(0.456, "ok"),
      formatT60(Infinity, "fit failed"),
      formatHz(500),
      formatHz(8000),
      formatLength(0.04),
      formatLength(59.94),
      formatLength(59.96),
      formatLength(3723),
      formatRate(500),
      formatRate(44100),
      formatChannels(1),
      formatChannels(2),
      formatChannels(6),
    ];
  });
  expect(texts).toEqual([
    "0.0 dB",
    "\u22123.3 dB",
    "no estimate",
    "no estimate",
    "0.46 s",
    "none: fit failed",
    "500 Hz",
    "8 kHz",
    "0.0 s",
    "59.9 s",
    "1 min 0.0 s",
    "62 min 3.0 s",
    "500 Hz",
    "44.1 kHz",
    "one channel",
    "two channels",
    "6 channels",
  ]);
});

test("fits a width of 360 px", async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 740 });
  await open(page);

  const overflow = () =>
    page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );

  await split(page);
  expect(await overflow()).toBeLessThanOrEqual(0);

  // An audition with a file name without a space, and every sentence about the sound.
  await page.getByLabel("Channel in the plots").selectOption("Channel 2");
  await page.getByLabel("Open a dry file").setInputFiles({
    name: `${"x".repeat(200)}.wav`,
    mimeType: "",
    buffer: wavFile(44100, Array(2).fill(new Float32Array(4410).fill(5))),
  });
  await expect(page.locator("#audition-play")).toBeVisible();
  for (const id of ["no-removed", "audition-note", "audition-gain"]) {
    await expect(page.locator(`#${id}`)).toBeVisible();
  }
  expect(await overflow()).toBeLessThanOrEqual(0);

  // The longest status in every cell, and a file name without a space.
  await page.evaluate(async () => {
    const { showRecording, showSplit } = await import("/view.js");
    const status = Array(2).fill("no energy above the noise");
    const stem = "x".repeat(200);
    const file = new Uint8Array(1);
    showRecording({
      name: stem,
      sampleRate: 11025,
      channels: [[0], [0]],
      note: "",
    });
    showSplit(
      {
        status: "the source itself decays",
        found: true,
        drr: NaN,
        ir: [0, 0],
        bands: [63, 8000].map((hz) => ({ hz, t60: [NaN, NaN], status })),
        files: { direct: file, ir: file, irWet: file },
      },
      { dry: false, stem },
    );
  });
  await expect(page.locator("#room")).toBeVisible();
  expect(await overflow()).toBeLessThanOrEqual(0);

  await openFile(page, "x.txt", "x");
  await expect(state(page)).toHaveAttribute("data-state", "error");
  expect(await overflow()).toBeLessThanOrEqual(0);
});

test("is readable in light and dark", async ({ page }) => {
  await open(page);
  await split(page);

  /** The contrast ratio of WCAG 2 of each kind of text on the page. */
  const contrasts = () =>
    page.evaluate(() => {
      const luminance = (color) => {
        const [r, g, b] = color.match(/[\d.]+/g).map((v) => {
          const x = v / 255;
          return x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
        });

        return 0.2126 * r + 0.7152 * g + 0.0722 * b;
      };
      const page = getComputedStyle(document.body).backgroundColor;
      const contrast = (element) => {
        const { color, backgroundColor } = getComputedStyle(element);
        const behind = backgroundColor.startsWith("rgba")
          ? page
          : backgroundColor;
        const [low, high] = [luminance(color), luminance(behind)].sort(
          (a, b) => a - b,
        );

        return (high + 0.05) / (low + 0.05);
      };
      const line = document.getElementById("state");
      const button = document.getElementById("split");
      const all = [
        "h1",
        "dt",
        "a",
        "#state",
        "#split",
        "#drop",
        "#built-in",
        "#cancel",
        "legend",
        ".quiet",
        "#playback-play",
        "#audition-open",
        "#audition-cancel",
        "#no-removed",
        "#about-removed",
        "#downloads a",
      ].map((selector) => contrast(document.querySelector(selector)));
      const before = line.dataset.state;
      line.dataset.state = "error";
      button.setAttribute("aria-disabled", "true");
      all.push(contrast(line), contrast(button));
      line.dataset.state = before;
      button.removeAttribute("aria-disabled");

      return { page, lowest: Math.min(...all) };
    });

  await page.emulateMedia({ colorScheme: "light" });
  const light = await contrasts();
  await page.emulateMedia({ colorScheme: "dark" });
  const dark = await contrasts();

  expect(light.page).toBe("rgb(255, 255, 255)");
  expect(dark.page).toBe("rgb(22, 25, 28)");
  // The lowest ratio for text of this size in WCAG 2 AA.
  expect(light.lowest).toBeGreaterThan(4.5);
  expect(dark.lowest).toBeGreaterThan(4.5);
});

test("says so if the module cannot be loaded", async ({ page, errors }) => {
  await page.route("**/*.wasm", (route) => route.fulfill({ status: 404 }));
  await page.goto("/");
  await expect(state(page)).toHaveText(
    "Error: algo_deconvolve.wasm could not be loaded (HTTP 404).",
  );
  await expect(button(page)).toBeDisabled();

  // Chromium reports the 404 itself.
  expect(errors).toHaveLength(1);
  errors.length = 0;
});

for (const type of [
  "application/octet-stream",
  "application/wasm; charset=utf-8",
]) {
  test(`loads from a server that sends ${type}`, async ({ page }) => {
    await page.route("**/*.wasm", async (route) => {
      const response = await route.fetch();
      await route.fulfill({
        response,
        headers: { "Content-Type": type },
      });
    });
    await open(page);
  });
}

test("says so if the worker cannot be loaded", async ({ page, errors }) => {
  await page.route("**/worker.js", (route) => route.fulfill({ status: 404 }));
  await page.goto("/");
  await expect(state(page)).toHaveText(
    "Error: The engine could not be started.",
  );
  await expect(button(page)).toBeDisabled();
  errors.length = 0;
});
