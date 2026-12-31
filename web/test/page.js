// What the tests do with the page.
import { readFile } from "node:fs/promises";
import { expect } from "@playwright/test";
import { loadEngine } from "./support.js";

export const state = (page) => page.getByRole("status");
export const button = (page) =>
  page.getByRole("button", { name: "Split the recording" });
export const cancel = (page) =>
  page.getByRole("button", { name: "Cancel", exact: true });
/** The option for the suppression. The players have sliders too. */
export const amount = (page) =>
  page.getByRole("slider", { name: "Suppression of the reverberation" });

/** Opens the page and waits until it is ready. */
export async function open(page) {
  await page.goto("/");
  await expect(state(page)).toHaveText("Ready.");
}

/** Splits the recording of the page by the button. */
export async function split(page) {
  await button(page).click();
  await expect(state(page)).toHaveText(/^Done in \d+\.\d s\.$/, {
    timeout: 25_000,
  });
}

/** Opens a file with the file input and waits until the page is done with it. */
export async function openFile(page, name, content) {
  await page
    .getByLabel("Open an audio file")
    .setInputFiles({ name, mimeType: "", buffer: Buffer.from(content) });
  await expect(state(page)).toHaveText(/^(Ready\.$|Error: )/);
}

/** Expects that the page shows no value that is none. */
export async function expectNoRawValues(page) {
  expect(await page.locator("body").innerText()).not.toMatch(
    /NaN|null|undefined|Infinity|\[object/,
  );
}

/** Clicks a download and returns the file. */
export async function download(page, name) {
  const [file] = await Promise.all([
    page.waitForEvent("download"),
    page.getByRole("link", { name, exact: true }).click(),
  ]);
  expect(file.suggestedFilename()).toBe(name);

  return readFile(await file.path());
}

/**
 * Expects that the page shows and offers exactly what the engine returns for a
 * recording, the built-in one if none is given. stem begins the names of the files.
 */
export async function expectResult(page, stem, recording, options) {
  const engine = await loadEngine();
  const want = engine.split(recording ?? engine.example(), options);
  const files = {
    [`${stem}-direct.wav`]: want.files.direct,
    [`${stem}-ir.wav`]: want.files.ir,
  };
  if (want.files.irWet) files[`${stem}-ir-wet.wav`] = want.files.irWet;

  await expect(page.locator("#downloads a")).toHaveText(Object.keys(files));

  for (const [name, bytes] of Object.entries(files)) {
    const got = await download(page, name);
    expect(got.equals(Buffer.from(bytes)), name).toBe(true);
  }

  if (want.found && !options?.dry) {
    await expect(page.locator("#drr")).toHaveText(
      `${want.drr.toFixed(1)} dB`.replace("-", "\u2212"),
    );
  }

  return want;
}
