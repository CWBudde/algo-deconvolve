// The worker: the page responds, Cancel, one split at a time, an engine that stops.
import { readFile } from "node:fs/promises";
import { expect, test } from "./fixtures.js";
import {
  button,
  cancel,
  expectNoRawValues,
  expectResult,
  open,
  openFile,
  split,
  state,
} from "./page.js";
import { limitMemory, loadEngine, wavFile } from "./support.js";

/**
 * A recording of the given length in seconds: the built-in one, over and over. The
 * split of 60 s takes 7 s in Chromium on Apple silicon (M5 Pro).
 */
async function longRecording(seconds) {
  const { sampleRate, channels } = (await loadEngine()).example();
  const n = seconds * sampleRate;

  return {
    sampleRate,
    channels: channels.map((x) =>
      Float32Array.from({ length: n }, (_, i) => x[i % x.length]),
    ),
  };
}

const openLong = async (page, seconds) => {
  const { sampleRate, channels } = await longRecording(seconds);
  await openFile(page, "long.wav", wavFile(sampleRate, channels));
  await expect(state(page)).toHaveText("Ready.");
};

const ESTIMATING = /^Step 1 of 4: estimating the room/;

test("responds during a split, and Cancel ends it at once", async ({
  page,
}) => {
  await open(page);
  await split(page);
  await openLong(page, 60);
  await expect(page.locator("#results")).toBeHidden();

  await button(page).click();
  await expect(state(page)).toHaveText(ESTIMATING);

  // Go is within the call now. The frames of the page go on, and so does its clock.
  const texts = await page.evaluate(async () => {
    const seen = new Set();
    for (let i = 0; i < 30; i += 1) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
      seen.add(document.getElementById("state").textContent);
    }

    return [...seen];
  });
  expect(texts).toHaveLength(1);
  expect(texts[0]).toMatch(ESTIMATING);
  await expect(page.locator("#elapsed")).toHaveText(/^[1-9]\d* s$/);

  // Handled before the split is over: the state is still that of its first step.
  await expect(state(page)).toHaveText(ESTIMATING);
  expect(page.workers()).toHaveLength(1);
  await cancel(page).click();
  await expect(state(page)).toHaveText("Cancelled.");
  await expect(page.locator("#elapsed")).toHaveText("");
  await expect(page.locator("#results")).toBeHidden();
  await expect.poll(() => page.workers().length).toBe(0);

  // The next split is that of its own recording.
  await page.getByRole("button", { name: "Use the built-in" }).click();
  await split(page);
  await expectResult(page, "built-in");
});

test("drops a result that is on its way when Cancel is clicked", async ({
  page,
}) => {
  // The worker says when it has sent the result, and the page is blocked until then.
  let sent;
  const wasSent = new Promise((resolve) => (sent = resolve));
  await page.route("**/worker.js", async (route) => {
    const response = await route.fetch();
    const body = (await response.text()).replace(
      "postMessage({ out }, buffersOf(out));",
      '$& await fetch("/sent");',
    );
    expect(body).toContain("/sent");
    await route.fulfill({ response, body });
  });
  let splitting = false;
  await page.route("**/sent", async (route) => {
    if (splitting) sent();
    await route.fulfill({ body: "" });
  });
  await page.route("**/blocked", async (route) => {
    await wasSent;
    await route.fulfill({ body: "" });
  });

  await open(page);
  await page.evaluate(() => {
    const line = document.getElementById("state");
    globalThis.states = [];
    new MutationObserver((_, self) => {
      if (!line.textContent.startsWith("Step 3")) return;

      self.disconnect();
      const request = new XMLHttpRequest();
      request.open("GET", "/blocked", false);
      request.send();
      document.getElementById("cancel").click();
      new MutationObserver(() =>
        globalThis.states.push(line.textContent),
      ).observe(line, { childList: true });
    }).observe(line, { childList: true });
  });
  splitting = true;
  await button(page).click();
  await expect(state(page)).toHaveText("Cancelled.");

  // The result was in the queue before the click. Ten frames later it would be here.
  await page.evaluate(async () => {
    for (let i = 0; i < 10; i += 1) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
    }
  });
  expect(await page.evaluate(() => globalThis.states)).toEqual(["Cancelled."]);
  await expect(page.locator("#results")).toBeHidden();

  // With another option than the split that was cancelled.
  await page.getByRole("slider").fill("0.5");
  await split(page);
  await expectResult(page, "built-in", undefined, { amount: 0.5 });
});

test("runs one split at a time", async ({ page }) => {
  await open(page);
  await openLong(page, 60);

  let started = 0;
  page.on("worker", () => (started += 1));
  await button(page).click();
  await expect(state(page)).toHaveText(ESTIMATING);
  await expect(button(page)).toHaveAttribute("aria-disabled", "true");
  await expect(button(page)).toBeFocused();

  // Neither the button, by keyboard and by mouse, nor another recording.
  await page.keyboard.press("Enter");
  await button(page).click({ force: true });
  await page
    .getByRole("button", { name: "Use the built-in" })
    .click({ force: true });
  await page
    .getByLabel("Open an audio file")
    .setInputFiles({ name: "x.wav", mimeType: "", buffer: Buffer.from("x") });
  // Nor does the input open the dialog of the browser.
  const opens = await page
    .getByLabel("Open an audio file")
    .evaluate((input) =>
      input.dispatchEvent(new MouseEvent("click", { cancelable: true })),
    );
  expect(opens).toBe(false);
  await expect(page.getByLabel("Open an audio file")).toHaveAttribute(
    "aria-disabled",
    "true",
  );
  // Nor does a drop, which with two files would be an error.
  await page.locator("#drop").evaluate((area) => {
    const dataTransfer = new DataTransfer();
    dataTransfer.items.add(new File(["x"], "a.wav"));
    dataTransfer.items.add(new File(["x"], "b.wav"));
    area.dispatchEvent(new DragEvent("drop", { dataTransfer, bubbles: true }));
  });
  await expect(page.getByRole("checkbox")).toBeDisabled();
  await expect(page.getByRole("slider")).toBeDisabled();

  await expect(state(page)).toHaveText(ESTIMATING);
  await expect(page.locator("#name")).toHaveText("long.wav");
  expect(started).toBe(1);

  await cancel(page).click();
  await expect(state(page)).toHaveText("Cancelled.");
  await expect(page.getByRole("checkbox")).toBeEnabled();
  expect(started).toBe(1);

  // Cancel without a split does nothing.
  await cancel(page).click({ force: true });
  await expect(state(page)).toHaveText("Cancelled.");
});

test("goes on with a new engine after one has run out of memory", async ({
  page,
}) => {
  // 100 MiB: enough for the built-in recording and not for 60 s, which take 366 MiB.
  const wasm = await readFile(
    new URL("../algo_deconvolve.wasm", import.meta.url),
  );
  await page.route("**/*.wasm", (route) =>
    route.fulfill({
      contentType: "application/wasm",
      body: limitMemory(wasm, 1600),
    }),
  );
  const logs = [];
  page.on("console", (msg) => logs.push(msg.text()));

  await open(page);
  await openLong(page, 60);
  await button(page).click();
  await expect(state(page)).toHaveText(
    "Error: The engine has stopped, perhaps because the memory ran out. The next split starts a new one.",
    { timeout: 25_000 },
  );
  await expect(page.locator("#results")).toBeHidden();
  await expectNoRawValues(page);
  // It is the real thing.
  expect(logs.join("\n")).toContain("out of memory");
  await expect.poll(() => page.workers().length).toBe(0);

  await page.getByRole("button", { name: "Use the built-in" }).click();
  await split(page);
  await expectResult(page, "built-in");
});
