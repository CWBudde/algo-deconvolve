// What a playback sounds like, sample by sample. The page gets an AudioContext that
// renders offline and stops at the times that a test asks for, so that a click falls on a
// known moment and the whole output can be read. It needs no sound device.
import { expect } from "@playwright/test";
import { leadOf } from "../player.js";

/** The length in seconds that a context renders, more than any playback here takes. */
const LENGTH = 9;

/** The sample rate of all that is played offline. */
export const RATE = 24000;

/** The silence before the sound in each context. All times here count from its end. */
const LEAD = leadOf(RATE);

/** The sample that is played when advance has reached a time in seconds. */
export const frameAt = (seconds) => 128 * Math.ceil((seconds * RATE) / 128);

/** Has the page play into offline contexts, which are kept in globalThis.contexts. */
export const playOffline = (page) =>
  page.addInitScript((length) => {
    globalThis.contexts = [];
    globalThis.AudioContext = class extends OfflineAudioContext {
      #state = "suspended";

      constructor({ sampleRate }) {
        super(1, length * sampleRate, sampleRate);
        globalThis.contexts.push(this);
        this.stopped = super.suspend(0);
      }

      // That it waits for the test is no state that the page is to know of.
      get state() {
        return this.#state;
      }

      set(state) {
        this.#state = state;
        this.dispatchEvent(new Event("statechange"));
      }

      async resume() {
        this.output = super.startRendering();
        this.set("running");
      }

      async close() {
        this.#state = "closed";
      }

      /** Renders up to a time in seconds, or to the end. */
      async advance(to) {
        await this.stopped;
        if (to !== undefined) this.stopped = super.suspend(to);
        super.resume();
        await (to === undefined ? this.output : this.stopped);
      }
    };
  }, LENGTH);

/** Lets the last context play up to a time in seconds. */
export const advance = (page, to) =>
  page.evaluate(
    (to) => globalThis.contexts.at(-1).advance(to),
    (LEAD + frameAt(to)) / RATE,
  );

export const states = (page) =>
  page.evaluate(() => globalThis.contexts.map(({ state }) => state));

/** Returns all that a context, the last one if n is not given, puts out. */
export async function output(page, n = -1) {
  const text = await page.evaluate(async (n) => {
    const context = globalThis.contexts.at(n);
    if (!context.whole) {
      await context.advance();
      context.whole = (await context.output).getChannelData(0);
    }
    const bytes = new Uint8Array(context.whole.buffer);
    let data = "";
    for (let i = 0; i < bytes.length; i += 30000) {
      data += String.fromCharCode(...bytes.subarray(i, i + 30000));
    }

    return btoa(data);
  }, n);
  const { buffer } = Uint8Array.from(Buffer.from(text, "base64"));

  const all = new Float32Array(buffer);
  expect(all.subarray(0, LEAD).every((v) => v === 0)).toBe(true);

  return all.subarray(LEAD);
}

/** The most frames from a click to the end of the change, in seconds. */
const REACTION = 0.08;

/**
 * Expects that out is heard as parts say, each { from, signal, at }: from the time from
 * in seconds on the signal is played, whose sample at stands at that time. A part without
 * a signal is silence. Between two parts there may be a change of at most 80 ms, whose
 * samples go from one part to the other without a gap or a step.
 */
export function expectHeard(out, rate, gain, parts) {
  const wanted = parts.map(({ from, signal, at }) => {
    const shift = at === undefined ? 0 : at - Math.round(from * rate);

    return (i) => gain * (signal?.[i + shift] ?? 0);
  });
  const starts = parts.map(({ from }) => Math.round(from * rate));

  for (const [k, want] of wanted.entries()) {
    const end = starts[k + 1] ?? out.length;
    const before = k > 0 ? wanted[k - 1] : undefined;
    const settled = before ? starts[k] + Math.ceil(REACTION * rate) : starts[k];
    let worst = 0;
    for (let i = settled; i < end; i += 1) {
      worst = Math.max(worst, Math.abs(out[i] - want(i)));
    }
    expect(end - settled, `length of part ${k}`).toBeGreaterThan(0);
    expect(worst, `part ${k}`).toBeLessThan(1e-6);

    if (!before) continue;

    // The share of the new part in each sample, where the two can be told apart. It
    // rises from 0 to 1, or nearly: a float32 holds no more digits.
    let last = 0;
    const wrong = [];
    const fade = [];
    for (let i = starts[k]; i < settled; i += 1) {
      const [a, b] = [before(i), want(i)];
      const share = (out[i] - a) / (b - a);
      const ok =
        Math.abs(b - a) < 1e-4
          ? Math.abs(out[i] - a) < 1.01e-4
          : share > last - 2e-3 && share < 1 + 2e-3;
      if (!ok) wrong.push({ i, a, b, out: out[i] });
      if (Math.abs(b - a) < 1e-4) continue;

      last = Math.max(last, share);
      if (share > 0.01 && share < 0.99) fade.push(i);
    }
    expect(wrong.slice(0, 3), `change ${k}`).toEqual([]);
    // Neither a step, which clicks, nor a long fade.
    const length = (fade.at(-1) - fade[0]) / rate;
    expect(length, `fade ${k}`).toBeGreaterThan(0.004);
    expect(length, `fade ${k}`).toBeLessThan(0.0101);
  }
}
