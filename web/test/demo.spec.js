import { expect, test } from "@playwright/test";

const state = (page) => page.getByRole("status");
const button = (page) =>
  page.getByRole("button", { name: "Split the recording" });

// The console errors of the page of a test. A test that provokes one empties it.
let errors;

test.beforeEach(({ page }) => {
  errors = [];
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });
  page.on("pageerror", (error) => errors.push(String(error)));
});

test.afterEach(() => {
  expect(errors).toEqual([]);
});

/** Opens the page and waits until it is ready. */
async function open(page) {
  await page.goto("/");
  await expect(state(page)).toHaveText("Ready.");
}

/** Splits the built-in recording by the button. */
async function split(page) {
  await button(page).click();
  await expect(state(page)).toHaveText(/^Done in \d+\.\d s\.$/, {
    timeout: 20_000,
  });
}

/** Expects that the page shows no value that is none. */
async function expectNoRawValues(page) {
  expect(await page.locator("body").innerText()).not.toMatch(
    /NaN|null|undefined|Infinity|\[object/,
  );
}

/** Makes the page split what the function returns instead of the example. */
const replaceExample = (page, source) =>
  page.evaluate((body) => {
    const api = globalThis.algoDeconvolve;
    globalThis.builtIn ??= api.example;
    api.example = new Function(`return ${body}`);
  }, source);

const restoreExample = (page) =>
  page.evaluate(() => {
    globalThis.algoDeconvolve.example = globalThis.builtIn;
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

  const want = await page.evaluate(() => {
    const api = globalThis.algoDeconvolve;
    const { drr, status, found, bands } = api.split(api.example());

    return { drr, status, found, bands };
  });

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
    expect(cells).toHaveLength(2);

    for (const [c, text] of cells.entries()) {
      expect(text).toMatch(/^\d\.\d\d s$/);
      expect(Math.abs(parseFloat(text) - band.t60[c])).toBeLessThan(0.0051);
    }
  }

  await expectNoRawValues(page);
});

test("paints the state before the split and runs one at a time", async ({
  page,
}) => {
  await open(page);
  await button(page).focus();
  await page.evaluate(() => {
    const api = globalThis.algoDeconvolve;
    const line = document.getElementById("state");
    const real = api.split;
    let laidOut = false;
    globalThis.calls = [];
    globalThis.clicks = [];
    addEventListener(
      "click",
      (event) => globalThis.clicks.push(event.timeStamp),
      true,
    );

    new MutationObserver((_, self) => {
      self.disconnect();
      // A second click before the split starts.
      document.getElementById("split").click();
      // A ResizeObserver reports a new target in the next frame, after its
      // animation callbacks and its layout. A task that runs later than that
      // runs after the paint of this frame.
      new ResizeObserver(() => (laidOut = true)).observe(line);
    }).observe(line, { childList: true });

    api.split = (recording) => {
      const call = {
        laidOut,
        state: line.dataset.state,
        from: performance.now(),
      };
      const out = real(recording);
      // Blocks the page until the test has sent its input, see below.
      const request = new XMLHttpRequest();
      request.open("GET", "/blocked", false);
      request.send();
      globalThis.calls.push({ ...call, to: performance.now() });

      return out;
    };
  });

  // Input as the operating system gives it, with the time at which it was made.
  // The mouse and the keyboard of Playwright wait until the page responds.
  const cdp = await page.context().newCDPSession(page);
  const box = await button(page).boundingBox();
  const timestamp = () => Date.now() / 1000;
  const mouse = (type) =>
    cdp.send("Input.dispatchMouseEvent", {
      type,
      x: box.x + 10,
      y: box.y + 10,
      button: "left",
      clickCount: 1,
      timestamp: timestamp(),
    });
  const enter = (type) =>
    cdp.send("Input.dispatchKeyEvent", {
      type,
      key: "Enter",
      code: "Enter",
      windowsVirtualKeyCode: 13,
      text: type === "keyDown" ? "\r" : undefined,
      timestamp: timestamp(),
    });

  let held = [];
  await page.route("**/blocked", async (route) => {
    held = [
      mouse("mousePressed"),
      mouse("mouseReleased"),
      enter("keyDown"),
      enter("keyUp"),
    ];
    // The clocks of the test and of the browser agree to about a millisecond.
    await new Promise((resolve) => setTimeout(resolve, 50));
    await route.fulfill({ body: "" });
  });

  await button(page).click();
  await expect(state(page)).toHaveText(/^Done/, { timeout: 20_000 });
  await Promise.all(held);
  await expect(button(page)).toBeEnabled();

  const { calls, clicks } = await page.evaluate(() => ({
    calls: globalThis.calls,
    clicks: globalThis.clicks,
  }));
  expect(calls).toHaveLength(1);
  expect(calls[0]).toMatchObject({ laidOut: true, state: "working" });
  expect(clicks).toHaveLength(4);
  for (const at of clicks.slice(2)) {
    expect(at).toBeGreaterThan(calls[0].from);
    expect(at).toBeLessThan(calls[0].to);
  }

  // A new click works at once.
  await split(page);
  await expect.poll(() => page.evaluate(() => globalThis.calls.length)).toBe(2);
});

test("returns errors for wrong arguments and works after them", async ({
  page,
}) => {
  await open(page);

  const messages = await page.evaluate(() => {
    const { split } = globalThis.algoDeconvolve;
    const second = () => new Float32Array(24000);
    const detached = second();
    structuredClone(detached.buffer, { transfer: [detached.buffer] });

    // A Float32Array to instanceof, but none to its getters: the conversion
    // panics, which only recover can turn into an error.
    const fake = Object.create(Float32Array.prototype, {
      byteLength: { value: "many" },
    });

    const of = (sampleRate, ...channels) => split({ sampleRate, channels });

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
    };
  });

  for (const [name, out] of Object.entries(messages)) {
    expect(Object.keys(out), name).toEqual(["error"]);
    expect(out.error.length, name).toBeGreaterThan(10);
  }

  expect(messages.panic.error).toContain("panic");
  expect(messages.unequal.error).toContain("equal length");

  await split(page);
});

test("shows an error and splits again after it", async ({ page }) => {
  await open(page);
  await split(page);

  for (const [recording, message] of [
    // Of the wrong type, and one that deconvolve.Split refuses.
    ["{ sampleRate: '24000', channels: [] }", /^Error: .*sampleRate/],
    [
      "{ sampleRate: 24000, channels: [new Float32Array(10)] }",
      /^Error: .*short/,
    ],
    // A panic in Go.
    [
      "{ sampleRate: 24000, channels: [Object.create(Float32Array.prototype, { byteLength: { value: 'many' } })] }",
      /^Error: .*panic/,
    ],
  ]) {
    await replaceExample(page, recording);
    await button(page).click();
    await expect(state(page)).toHaveText(message);
    await expect(state(page)).toHaveAttribute("data-state", "error");
    await expect(page.locator("#results")).toBeHidden();
    await expectNoRawValues(page);
  }

  await restoreExample(page);
  await split(page);
  await expect(page.locator("#results")).toBeVisible();
});

test("splits a recording that the caller brings", async ({ page }) => {
  await open(page);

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

test("says in words what has no number", async ({ page }) => {
  await open(page);
  // Two clicks per second, one channel, without a room.
  await replaceExample(
    page,
    "{ sampleRate: 24000, channels: [new Float32Array(48000).map((_, i) => (i % 12000 === 6000 ? 0.5 : 0))] }",
  );

  const raw = await page.evaluate(() => {
    const api = globalThis.algoDeconvolve;
    const { drr, found, bands } = api.split(api.example());

    return { drr, found, t60: bands.map((band) => band.t60[0]) };
  });
  expect(raw.found).toBe(false);
  expect(raw.drr).toBe(Infinity);
  expect(raw.t60).toContainEqual(NaN);

  await split(page);
  await expect(page.locator("#status")).toHaveText("no free decay");
  await expect(page.locator("#drr")).toHaveText("no reverberation found");
  await expect(page.locator("#bands tr")).toHaveCount(8);
  await expect(page.locator("#bands td")).toHaveCount(8);
  await expect(
    page.locator("#bands td", { hasText: /^none: [a-z ]+$/ }),
  ).toHaveCount(raw.t60.filter(Number.isNaN).length);
  await expectNoRawValues(page);

  const texts = await page.evaluate(async () => {
    const { formatDRR, formatHz, formatT60 } = await import("/view.js");

    return [
      formatDRR(-0.04),
      formatDRR(-3.26),
      formatDRR(NaN),
      formatDRR(-Infinity),
      formatT60(0.456, "ok"),
      formatT60(Infinity, "fit failed"),
      formatHz(500),
      formatHz(8000),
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

  // The longest status in every cell.
  await page.evaluate(async () => {
    const { showSplit } = await import("/view.js");
    const status = Array(2).fill("no energy above the noise");
    showSplit({
      status: "the source itself decays",
      drr: Infinity,
      ir: [0, 0],
      bands: [63, 8000].map((hz) => ({ hz, t60: [NaN, NaN], status })),
    });
  });
  expect(await overflow()).toBeLessThanOrEqual(0);

  await replaceExample(page, "{ sampleRate: 0.5 }");
  await button(page).click();
  await expect(state(page)).toHaveAttribute("data-state", "error");
  expect(await overflow()).toBeLessThanOrEqual(0);
});

test("is readable in light and dark", async ({ page }) => {
  await open(page);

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
      const all = ["h1", "dt", "a", "#state", "#split"].map((selector) =>
        contrast(document.querySelector(selector)),
      );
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

test("says so if the module cannot be loaded", async ({ page }) => {
  await page.route("**/*.wasm", (route) => route.fulfill({ status: 404 }));
  await page.goto("/");
  await expect(state(page)).toHaveText(
    "Error: algo_deconvolve.wasm could not be loaded (HTTP 404).",
  );
  await expect(button(page)).toBeDisabled();

  // Chromium reports the 404 itself.
  expect(errors).toHaveLength(1);
  errors = [];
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

test("asks for a reload once the Go program has ended", async ({ page }) => {
  // Keeps the instance of Go that the page makes. The flag is what wasm_exec.js
  // sets when the program ends, as it does when it runs out of memory.
  await page.addInitScript(() => {
    let Go;
    Object.defineProperty(globalThis, "Go", {
      get: () => Go,
      set: (Original) => {
        Go = class extends Original {
          constructor() {
            super();
            globalThis.program = this;
          }
        };
      },
    });
  });
  await open(page);
  await page.evaluate(() => {
    globalThis.algoDeconvolve.split = () => {
      globalThis.program.exited = true;
    };
  });

  // The call during which it ends, and one after that.
  for (let i = 0; i < 2; i += 1) {
    await button(page).click();
    await expect(state(page)).toHaveText(
      "Error: The engine has stopped. Reload the page to start it again.",
    );
  }
});
