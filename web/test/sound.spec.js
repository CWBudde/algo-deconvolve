// The sound: which signal is played, at which position and at which level, and that none
// is played when there should be none. The samples are those of the engine in node.
import { leadOf } from "../player.js";
import { MAX_FRAMES } from "../recording.js";
import { expect, test } from "./fixtures.js";
import {
  advance,
  expectHeard,
  frameAt,
  output,
  playOffline,
  RATE,
  states,
} from "./listen.js";
import {
  amount,
  expectNoRawValues,
  open,
  openFile,
  split,
  state,
} from "./page.js";
import { flacFile, loadEngine, wavFile } from "./support.js";

const radio = (page, name) => page.getByRole("radio", { name });
const RECORDING = /^The recording$/;
const DIRECT = /^The direct sound$/;
const ROOM = /^The direct sound in the estimated room$/;
const REMOVED = /^What was removed/;
const channel = (page) => page.getByLabel("Channel in the plots and the sound");
const play = (page, name = "playback") => page.locator(`#${name}-play`);
const time = (page, name = "playback") => page.locator(`#${name}-time`);
const position = (page, name = "playback") => page.locator(`#${name}-position`);
const slot = (page) => page.locator("#audition-state");
const contexts = (page) => page.evaluate(() => globalThis.contexts.length);

/** Opens a file in the slot of the audition and waits until the page is done with it. */
async function audition(page, name, content) {
  await page
    .getByLabel("Open a dry file")
    .setInputFiles({ name, mimeType: "", buffer: Buffer.from(content) });
  await expect(slot(page)).toHaveText(/^(Done in \d+\.\d s\.|Error: .*)$/);
}

/** The split of the built-in recording as the engine makes it, once per process. */
let builtIn;
const wanted = () =>
  (builtIn ??= loadEngine().then((engine) => {
    const recording = engine.example();

    return { recording, ...engine.split(recording) };
  }));

const peak = (...signals) =>
  signals.reduce(
    (top, x) => x.reduce((a, v) => Math.max(a, Math.abs(v)), top),
    0,
  );

/** Short bursts of noise, dry. */
const bursts = (n, level = 0.5) => {
  let seed = 1;

  return Float32Array.from({ length: n }, (_, i) => {
    seed = (seed * 48271) % 2147483647;

    return i % 6000 < 900 ? level * (seed / 1073741824 - 1) : 0;
  });
};

test("plays the four signals at one position, and goes on when they are switched", async ({
  page,
}) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const { recording, direct, sound } = await wanted();
  expect(sound.gain).toBe(1);

  await expect(radio(page, RECORDING)).toBeChecked();
  await expect(time(page)).toHaveText(
    `0.0 s of ${(sound.inRoom[0].length / RATE).toFixed(1)} s`,
  );
  await play(page).click();
  await expect(play(page)).toHaveText("Pause");

  await advance(page, 0.8);
  await expect(time(page)).toHaveText(/^0\.8 s of/);
  await radio(page, DIRECT).check();
  await advance(page, 1.6);
  await radio(page, ROOM).check();
  await advance(page, 2.4);
  await radio(page, REMOVED).check();
  await advance(page, 3.2);
  await expect(page.locator("#no-removed")).toBeHidden();
  await expect(radio(page, REMOVED)).not.toHaveAccessibleDescription(
    /channel 2/,
  );

  // Nothing was removed from channel 2: the page goes on with the recording.
  await channel(page).selectOption("Channel 2");
  await expect(radio(page, REMOVED)).toBeDisabled();
  await expect(radio(page, RECORDING)).toBeChecked();
  await expect(page.locator("#no-removed")).toBeVisible();
  await expect(radio(page, REMOVED)).toHaveAccessibleDescription(
    /Not for channel 2/,
  );
  await expect(play(page)).toHaveText("Pause");
  await advance(page, 3.6);
  await radio(page, ROOM).check();

  // The tail of the room goes on beyond the end of the recording, and then it stops.
  const out = await output(page);
  const parts = [
    [0, recording.channels[0]],
    [0.8, direct],
    [1.6, sound.inRoom[0]],
    [2.4, sound.removed],
    [3.2, recording.channels[1]],
    [3.6, sound.inRoom[1]],
  ].map(([from, signal]) => ({
    from: frameAt(from) / RATE,
    signal,
    at: frameAt(from),
  }));
  expectHeard(out, RATE, 1, parts);
  expect(peak(out.subarray(4 * RATE, 4.3 * RATE))).toBeGreaterThan(1e-3);

  await expect(play(page)).toHaveText("Play");
  await expect(time(page)).toHaveText(/^0\.0 s of/);
  await expect(position(page)).toHaveValue("0");
  expect(await states(page)).toEqual(["closed"]);

  // Back in channel 1 it can be chosen again.
  await channel(page).selectOption("Channel 1");
  await expect(radio(page, REMOVED)).toBeEnabled();
  await expect(page.locator("#no-removed")).toBeHidden();
  await expect(page.locator("#playback-gain")).toBeHidden();
  await expect(page.locator("#playback-message")).toHaveText("");
});

test("pauses, goes on and moves, by keyboard as well", async ({ page }) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const { recording, direct, sound } = await wanted();
  const [y] = recording.channels;
  const length = sound.inRoom[0].length / RATE;

  // Tab goes from the signals to the button and on to the position.
  await radio(page, RECORDING).focus();
  await page.keyboard.press("Tab");
  await expect(play(page)).toBeFocused();
  await page.keyboard.press("Space");
  await advance(page, 0.8);
  await page.keyboard.press("Enter");
  await expect(play(page)).toHaveText("Play");
  const first = await output(page);
  // Pause fades within the time of a change, and there is silence after it.
  expectHeard(first, RATE, 1, [
    { from: 0, signal: y, at: 0 },
    { from: 0.8, signal: undefined },
  ]);
  await expect.poll(() => states(page)).toEqual(["closed"]);

  // It goes on where the fade began: a sample that was heard at less than its level is
  // heard again.
  const from = first.findLastIndex((v, i) => v !== 0 && v === y[i]);
  await page.keyboard.press("Space");
  await advance(page, 0.2);
  // Two steps of 0.1 s. Each is a change of its own.
  await page.keyboard.press("Tab");
  await expect(position(page)).toBeFocused();
  await expect(position(page)).toHaveAttribute("aria-valuetext", /^1\.1 s of/);
  await page.keyboard.press("Home");
  await expect(time(page)).toHaveText(/^0\.0 s of/);
  await advance(page, 0.7);
  // The page follows the playback in steps of 100 ms.
  await expect(time(page)).toHaveText(/^0\.4 s of/);
  await page.keyboard.press("PageUp");
  const moved = await position(page).inputValue();
  expect(Number(moved)).toBeGreaterThan(0.6);
  await radio(page, DIRECT).check();
  const second = await output(page, 1);
  const start = second.findIndex((v) => v !== 0);
  expect(start).toBeLessThan(0.3 * RATE);

  // After the fade-in it is the recording from there on.
  const k = 0.05 * RATE;
  const shift = [-2, -1, 0, 1, 2]
    .map((d) => from + d)
    .find((s) =>
      second.subarray(k, k + 2000).every((v, i) => v === y[s + k + i]),
    );
  expect(shift).toBeDefined();

  // The last change leads to the direct sound, at a place that the page has shown.
  const late = 1.2 * RATE;
  const at = Array.from({ length: 5 * RATE }, (_, s) => s).find(
    (s) =>
      [0, 1, 2, 900, 5000].every((i) => second[late + i] === direct[s + i]) &&
      peak(direct.subarray(s, s + 5000)) > 0,
  );
  expect(Math.abs(at / RATE - (Number(moved) + 0.5))).toBeLessThan(0.1);

  // While it rests, the position moves without a sound.
  await expect(play(page)).toHaveText("Play");
  expect(await contexts(page)).toBe(2);
  await position(page).fill("2.5");
  await expect(time(page)).toHaveText(/^2\.5 s of/);
  await radio(page, RECORDING).check();
  expect(await contexts(page)).toBe(2);
  await play(page).click();
  const third = await output(page, 2);
  expect(
    third
      .subarray(k, k + 20000)
      .every((v, i) => v === (y[2.5 * RATE + k + i] ?? 0)),
  ).toBe(true);

  // From the end it starts again, at its first sample and without a fade.
  await position(page).focus();
  await page.keyboard.press("End");
  expect(Number(await position(page).inputValue())).toBeGreaterThan(
    length - 0.11,
  );
  await play(page).click();
  await output(page, 3);
  await expect(play(page)).toHaveText("Play");
  await play(page).click();
  const again = await output(page, 4);
  expect(again.subarray(0, y.length).every((v, i) => v === y[i])).toBe(true);
});

test("follows a drag, and is silent as soon as it pauses", async ({ page }) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const { recording, direct } = await wanted();
  const [y] = recording.channels;

  // Far more moves than there are fades in the time.
  const drag = (to) =>
    position(page).evaluate((input, to) => {
      for (let k = 100; k >= 0; k -= 1) {
        input.value = to + k / 100;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      }
    }, to);
  // Before the first sample is heard, the last place counts.
  await play(page).click();
  await drag(0);
  await advance(page, 0.5);
  await drag(2);
  // The signal changes where the drag has ended.
  await radio(page, DIRECT).check();
  await advance(page, 1);
  await drag(1);
  await play(page).click();
  const out = await output(page);
  const settled = 0.08 * RATE;
  expect(out.subarray(0, frameAt(0.5)).every((v, i) => v === y[i])).toBe(true);
  const from = frameAt(0.5) + settled;
  const at = Array.from({ length: 2 * settled }, (_, i) => 2 * RATE + i).find(
    (s) => out.subarray(from, frameAt(1)).every((v, i) => v === direct[s + i]),
  );
  expect(at).toBeDefined();
  expect(peak(out.subarray(from, frameAt(1)))).toBeGreaterThan(0);
  expect(peak(out.subarray(frameAt(1) + settled))).toBe(0);
  await expect.poll(() => states(page)).toEqual(["closed"]);

  // The browser may stop the context during the last fade.
  await play(page).click();
  await advance(page, 0.2);
  await play(page).click();
  await page.evaluate(() => globalThis.contexts[1].set("suspended"));
  await expect.poll(() => states(page)).toEqual(["closed", "closed"]);

  // The end comes while the pointer holds the position.
  await position(page).fill("0");
  await play(page).click();
  await position(page).scrollIntoViewIfNeeded();
  const box = await position(page).boundingBox();
  await page.mouse.move(box.x + 0.7 * box.width, box.y + box.height / 2);
  await page.mouse.down();
  await expect(time(page)).toHaveText(/^3\.\d s of/);
  await output(page);
  await expect(time(page)).toHaveText(/^0\.0 s of/);
  await page.mouse.up();
  await expect(position(page)).toHaveValue("0");
});

test("lowers all signals by one gain if one of them exceeds full scale", async ({
  page,
}) => {
  // Channel 2 is the earlier one, by 9 samples, and the loudest signal is above 1.
  const engine = await loadEngine();
  const example = engine.example();
  const n = example.channels[0].length - 9;
  const channels = [
    example.channels[0].map((v) => 2.4 * v).subarray(0, n),
    example.channels[1].map((v) => 2.4 * v).subarray(9),
  ];
  const want = engine.split({ sampleRate: RATE, channels });
  expect(want.preDelay).toEqual([9, 0]);

  const { direct, sound } = want;
  const all = [...channels, direct, sound.removed, ...sound.inRoom];
  expect(sound.gain).toBeCloseTo(1 / peak(...all), 6);
  const dB = 20 * Math.log10(peak(...all));
  expect(dB).toBeGreaterThan(1);

  await playOffline(page);
  await open(page);
  await openFile(page, "loud.wav", wavFile(RATE, channels));
  await split(page);
  await expect(page.locator("#playback-gain")).toHaveText(
    `All of these signals are played ${dB.toFixed(1)} dB lower, because the loudest one would exceed full scale otherwise. The levels between them stay.`,
  );

  // Every signal of both channels has that gain, the quiet ones too.
  await play(page).click();
  const times = [0, 0.8, 1.2, 1.6, 2.4, 2.8];
  const steps = [
    () => radio(page, DIRECT).check(),
    () => radio(page, ROOM).check(),
    () => radio(page, REMOVED).check(),
    () => channel(page).selectOption("Channel 2"),
    () => radio(page, ROOM).check(),
  ];
  for (const [k, step] of steps.entries()) {
    await advance(page, times[k + 1]);
    await step();
  }
  const out = await output(page);
  const played = [
    channels[0],
    direct,
    sound.inRoom[0],
    sound.removed,
    channels[1],
    sound.inRoom[1],
  ];
  const parts = played.map((signal, k) => {
    const at = frameAt(times[k]);

    return { from: at / RATE, signal, at };
  });
  expectHeard(out, RATE, sound.gain, parts);
  expect(peak(out)).toBeLessThanOrEqual(1);

  // The downloads are not lowered: the engine hands them over before.
  expect(peak(direct)).toBeCloseTo(
    peak(engine.split({ sampleRate: RATE, channels }).direct),
    6,
  );

  // An audition has a gain of its own.
  await audition(page, "quiet.wav", wavFile(RATE, [bursts(RATE, 0.1)]));
  await expect(page.locator("#audition-gain")).toBeHidden();
  const loud = bursts(RATE, 3);
  await audition(page, "loud.wav", wavFile(RATE, [loud]));
  const heard = engine.audition(
    { sampleRate: RATE, channels: [loud] },
    { sampleRate: RATE, channels: want.ir },
  );
  const top = peak(loud, ...heard.inRoom);
  await expect(page.locator("#audition-gain")).toContainText(
    `played ${(20 * Math.log10(top)).toFixed(1)} dB lower`,
  );
  await play(page, "audition").click();
  await advance(page, 0.5);
  await radio(page, "The dry file in the estimated room").check();
  const at = frameAt(0.5);
  expectHeard(await output(page), RATE, heard.gain, [
    { from: 0, signal: loud, at: 0 },
    { from: at / RATE, signal: heard.inRoom[1], at },
  ]);
});

test("never exceeds its gain, whenever a signal is switched", async ({
  page,
}) => {
  // Silence and a constant, played at a tenth.
  await playOffline(page);
  await open(page);
  await page.evaluate(async (sampleRate) => {
    const { makePlayer } = await import("/player.js");
    const [button, position, time, message] = [
      "button",
      "input",
      "span",
      "p",
    ].map((name) => document.createElement(name));
    button.id = "test-play";
    document.body.prepend(button);
    const signals = [0, 1].map((v) => new Float32Array(8 * sampleRate).fill(v));
    const player = makePlayer({ button, position, time, message });
    const sound = { sampleRate, frames: 8 * sampleRate, gain: 0.1 };
    player.load(sound, signals[0]);
    globalThis.chooseSignal = (k) => player.choose(signals[k]);
  }, RATE);
  await page.locator("#test-play").click();
  for (let k = 1; k <= 70; k += 1) {
    await advance(page, 0.107 * k);
    await page.evaluate((k) => globalThis.chooseSignal(k), k % 2);
  }
  // A pause in the moment of a change.
  await advance(page, 7.7);
  await page.evaluate(() => globalThis.chooseSignal(1));
  await page.locator("#test-play").click();
  const out = await output(page);
  expect(peak(out)).toBeCloseTo(0.1, 6);
  // A fade over 10 ms has no larger step than this.
  const steps = out.map((v, i) => (i > 0 ? Math.abs(v - out[i - 1]) : 0));
  expect(peak(steps)).toBeLessThan(0.0005);
  expect(peak(out.subarray(7.8 * RATE))).toBe(0);
});

test("has words for every gain", async ({ page }) => {
  await open(page);
  const texts = await page.evaluate(async () => {
    const { formatLowering } = await import("/view.js");

    return [
      formatLowering(0.5, true),
      formatLowering(0.999, true),
      formatLowering(1e-6, false),
    ];
  });
  expect(texts[0]).toContain("played 6.0 dB lower");
  expect(texts[1]).toContain("played less than 0.1 dB lower");
  expect(texts[2]).toBe(
    "The recording is played 120.0 dB lower, because it would exceed full scale otherwise.",
  );
});

test("plays a dry file in the room, with the channel that is chosen", async ({
  page,
}) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const { ir } = await wanted();
  const engine = await loadEngine();

  // Two channels at another rate than the recording. The second one is not used.
  const x = bursts(44100);
  await audition(
    page,
    "drum.wav",
    wavFile(44100, [x, new Float32Array(44100).fill(0.9)]),
  );
  const want = engine.audition(
    { sampleRate: 44100, channels: [x] },
    { sampleRate: RATE, channels: ir },
  );
  expect(want.dry).toHaveLength(RATE);
  expect(want.inRoom[0]).toHaveLength(RATE + ir[0].length - 1);
  // Its room rings on, and in the two channels differently.
  expect(want.inRoom[0]).not.toEqual(want.inRoom[1]);
  expect(peak(want.inRoom[0].subarray(RATE))).toBeGreaterThan(1e-3);

  await expect(page.locator("#audition-about")).toHaveText(
    "drum.wav: 1.0 s, 44.1 kHz, two channels",
  );
  await expect(page.locator("#audition-note")).toHaveText(
    "Converted to 24 kHz, the rate of the recording. Only the first of its two channels is used.",
  );
  await expect(radio(page, "The dry file").first()).toBeChecked();
  expect(await contexts(page)).toBe(0);

  // One player at a time: the other one pauses, and keeps its place.
  await play(page).click();
  await advance(page, 0.5);
  let workers = 0;
  page.on("worker", () => (workers += 1));
  await play(page, "audition").click();
  await expect(play(page)).toHaveText("Play");
  await expect(play(page, "audition")).toHaveText("Pause");
  // The fade begins 50 ms after the click.
  await expect(time(page)).toHaveText(/^0\.6 s of/);

  await advance(page, 0.3);
  await radio(page, "The dry file in the estimated room").check();
  await advance(page, 0.7);
  await channel(page).selectOption("Channel 2");
  // It begins when the first player is silent: after the lead and the fade of its pause.
  const wait = frameAt((leadOf(RATE) + 0.01 * RATE) / RATE);
  const places = [wait, frameAt(0.3), frameAt(0.7)];
  const played = [want.dry, ...want.inRoom];
  const heard = await output(page);
  expect(peak(heard.subarray(0, wait))).toBe(0);
  expectHeard(
    heard,
    RATE,
    want.gain,
    played.map((signal, k) => ({
      from: places[k] / RATE,
      signal,
      at: places[k] - wait,
    })),
  );
  expect(workers).toBe(0);
  await expect(play(page, "audition")).toHaveText("Play");

  // The first player has been silent since the second one began.
  const before = await output(page, 0);
  expect(peak(before.subarray(frameAt(0.5) + wait))).toBe(0);
  await expectNoRawValues(page);
});

test("takes silence, one sample and other formats, and says what it refuses", async ({
  page,
}) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const { ir } = await wanted();
  const engine = await loadEngine();
  const room = { sampleRate: RATE, channels: ir };
  const facts = page.locator("#audition-about");
  const note = page.locator("#audition-note");
  const done = /^Done in/;

  await audition(page, "silent.wav", wavFile(RATE, [new Float32Array(2400)]));
  await expect(slot(page)).toHaveText(done);
  await expect(note).toBeHidden();
  await play(page, "audition").click();
  expect(peak(await output(page))).toBe(0);
  await expect(play(page, "audition")).toHaveText("Play");

  // One sample is the impulse response itself.
  const one = new Float32Array([0.5]);
  await audition(page, "one.wav", wavFile(RATE, [one]));
  await expect(facts).toHaveText("one.wav: 0.0 s, 24 kHz, one channel");
  await radio(page, "The dry file in the estimated room").check();
  await play(page, "audition").click();
  const heard = await output(page);
  const want = engine.audition({ sampleRate: RATE, channels: [one] }, room);
  expectHeard(heard, RATE, 1, [{ from: 0, signal: want.inRoom[0], at: 0 }]);
  expect(Math.abs(heard[0] - 0.5)).toBeLessThan(1e-6);

  // A file whose rate the browser does not tell is decoded at that of the recording.
  await audition(page, "other.flac", flacFile(44100, 2, 1));
  await expect(facts).toHaveText("other.flac: 1.5 s, 24 kHz, two channels");
  await expect(note).toHaveText(
    "Converted by the browser to 24 kHz, the rate of the recording, unless the file has that rate already. Only the first of its two channels is used.",
  );

  const mono = (rate, frames) =>
    wavFile(rate, [new Uint8Array(frames)], { format: "pcm8" });
  for (const [name, content, message] of [
    ["empty.wav", "", "The file is empty."],
    ["text.txt", "no audio", "The browser cannot decode the file."],
    [
      "three.wav",
      wavFile(RATE, [one, one, one]),
      "The file has 3 channels. Only one or two can be split.",
    ],
    ["short.wav", wavFile(96000, [one]), "no sample of it is left"],
    ["nan.wav", wavFile(RATE, [[0, NaN, 0]]), "no finite number"],
    // Too long as it is, and too long only at the rate of the recording.
    ["long.wav", mono(48000, MAX_FRAMES + 1), "The limit is 3 min 0.0 s at 48"],
    [
      "slow.wav",
      mono(8000, MAX_FRAMES / 3 + 10),
      "The recording is 6 min 0.1 s long. The limit is 6 min 0.0 s at 24 kHz.",
    ],
  ]) {
    await audition(page, name, content);
    await expect(slot(page), name).toHaveText(/^Error: /);
    await expect(slot(page), name).toContainText(message);
    await expect(slot(page)).toHaveAttribute("data-state", "error");
    // The audition before is gone, and the split is not.
    await expect(page.locator("#audition")).toBeHidden();
    await expect(page.locator("#room")).toBeVisible();
    await expect(state(page)).toHaveText(done);
    await expectNoRawValues(page);
  }
});

test("runs an audition alone, and Cancel ends it", async ({ page }) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const cancel = page.getByRole("button", { name: "Cancel the audition" });
  await expect(cancel).toHaveAttribute("aria-disabled", "true");

  // 3 minutes at the highest rate that is converted here: some seconds of work.
  const name = "long.wav";
  const long = wavFile(48000, [new Int8Array(MAX_FRAMES).fill(72)], {
    format: "pcm8",
  });
  const input = page.getByLabel("Open a dry file");
  const start = async () => {
    await input.setInputFiles({ name, mimeType: "", buffer: long });
    await expect(slot(page)).toHaveText("Putting the file into the room.");
    await expect(cancel).not.toHaveAttribute("aria-disabled");
  };
  await start();

  // The page goes on: its frames, its playback, and its other controls.
  expect(page.workers()).toHaveLength(1);
  await play(page).click();
  await expect(play(page)).toHaveText("Pause");
  await play(page).click();
  await page.evaluate(async () => {
    for (let i = 0; i < 10; i += 1) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
    }
  });
  await expect(slot(page)).toHaveText("Putting the file into the room.");

  // One job at a time: neither a split nor another recording starts.
  const splitButton = page.getByRole("button", { name: "Split the recording" });
  await expect(splitButton).toHaveAttribute("aria-disabled", "true");
  await splitButton.click({ force: true });
  await page
    .getByRole("button", { name: "Use the built-in" })
    .click({ force: true });
  await expect(input).toHaveAttribute("aria-disabled", "true");
  await expect(amount(page)).toBeDisabled();
  await page.locator("#cancel").evaluate((element) => element.click());
  await expect(slot(page)).toHaveText("Putting the file into the room.");
  expect(page.workers()).toHaveLength(1);

  await cancel.click();
  await expect(slot(page)).toHaveText("Cancelled.");
  await expect.poll(() => page.workers().length).toBe(0);
  await expect(cancel).toHaveAttribute("aria-disabled", "true");
  await expect(page.locator("#audition")).toBeHidden();
  await expect(page.locator("#audition-elapsed")).toHaveText("");
  await expect(page.locator("#room")).toBeVisible();
  await expect(amount(page)).toBeEnabled();

  // The next one is that of its own file.
  await audition(page, "next.wav", wavFile(RATE, [bursts(2400)]));
  await expect(page.locator("#audition-name")).toHaveText("next.wav");
});

test("offers only the recording without a room", async ({ page }) => {
  await playOffline(page);
  await open(page);
  const { recording } = await wanted();
  const only = async () => {
    await expect(page.locator("#reason")).toBeVisible();
    await expect(page.locator("#playback-signals")).toBeHidden();
    await expect(page.locator("#audition-open")).toBeHidden();
    await expect(page.locator("#no-removed")).toBeHidden();
    await expect(page.getByRole("radio")).toHaveCount(0);
  };

  // A room is found and set aside. Both channels of the recording can be heard.
  await page.getByRole("checkbox").check();
  await split(page);
  await only();
  await expect(time(page)).toHaveText("0.0 s of 4.0 s");
  await channel(page).selectOption("Channel 2");
  await expect(page.locator("#no-removed")).toBeHidden();
  await play(page).click();
  expectHeard(await output(page), RATE, 1, [
    { from: 0, signal: recording.channels[1], at: 0 },
  ]);

  // None is found, and the recording is too loud.
  const clicks = new Float32Array(48000).map((_, i) =>
    i % 12000 === 6000 ? -2 : 0,
  );
  await openFile(page, "clicks.wav", wavFile(RATE, [clicks]));
  await split(page);
  await only();
  await expect(page.locator("#playback-gain")).toHaveText(
    "The recording is played 6.0 dB lower, because it would exceed full scale otherwise.",
  );
  await play(page).click();
  expectHeard(await output(page), RATE, 0.5, [
    { from: 0, signal: clicks, at: 0 },
  ]);
  await expectNoRawValues(page);
});

test("ends the sound of a result with the result", async ({ page }) => {
  await playOffline(page);
  await open(page);

  const builtInButton = page.getByRole("button", { name: "Use the built-in" });
  let n = 0;
  for (const [player, end] of [
    ["playback", () => amount(page).fill("0.5")],
    ["audition", () => builtInButton.click()],
    [
      "audition",
      () => page.getByRole("button", { name: "Split the recording" }).click(),
    ],
    [
      "playback",
      () => openFile(page, "x.wav", wavFile(RATE, [new Float32Array(RATE)])),
    ],
  ]) {
    if (n === 0 || (await state(page).innerText()) === "Ready.") {
      await split(page);
    }
    await audition(page, "dry.wav", wavFile(RATE, [bursts(4 * RATE)]));
    await play(page, player).click();
    await advance(page, 0.5);
    await end();
    await expect(page.locator("#results")).toBeHidden();
    const out = await output(page);
    expect(peak(out.subarray(0, 0.5 * RATE)), `sound ${n}`).toBeGreaterThan(0);
    expect(peak(out.subarray(0.6 * RATE)), `sound ${n}`).toBe(0);
    n += 1;
    await expect.poll(() => states(page)).toEqual(Array(n).fill("closed"));

    // Only the third one starts a split, whose result has no audition.
    if (n === 3) {
      await expect(state(page)).toHaveText(/^Done/, { timeout: 25_000 });
      await expect(page.locator("#audition")).toBeHidden();
      await expect(slot(page)).toHaveText("");
      await expect(time(page)).toHaveText(/^0\.0 s of/);
    }
  }
  // Nothing has started by itself.
  expect(await contexts(page)).toBe(n);
});

test("says so if the browser does not play, and goes on after it", async ({
  page,
}) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const message = page.locator("#playback-message");
  const { recording } = await wanted();

  // Only a click on Play makes a context.
  await radio(page, ROOM).check();
  await position(page).fill("1");
  await channel(page).selectOption("Channel 2");
  await channel(page).selectOption("Channel 1");
  await radio(page, RECORDING).check();
  await position(page).fill("0");
  expect(await contexts(page)).toBe(0);

  // The browser stops a playback: it goes on from there.
  await play(page).click();
  await advance(page, 1);
  await page.evaluate(() => globalThis.contexts[0].set("suspended"));
  await expect(message).toHaveText("The browser has stopped the playback.");
  await expect(play(page)).toHaveText("Play");
  await expect(time(page)).toHaveText(/^1\.0 s of/);
  await expect.poll(() => states(page)).toEqual(["closed"]);
  await play(page).click();
  await expect(message).toHaveText("");
  const at = frameAt(1);
  expect(
    (await output(page))
      .subarray(1000, 20000)
      .every((v, i) => v === recording.channels[0][at + 1000 + i]),
  ).toBe(true);

  // One that never starts.
  await page.evaluate(() => {
    globalThis.Playing = globalThis.AudioContext;
    globalThis.AudioContext = class extends globalThis.Playing {
      async resume() {
        throw new DOMException("", "InvalidStateError");
      }
    };
  });
  await play(page).click();
  await expect(message).toHaveText("The browser does not start the playback.");
  await expect(play(page)).toHaveText("Play");
  await expect(time(page)).toHaveText(/^0\.0 s of/);

  // A sample rate that it does not take.
  await page.evaluate(() => {
    globalThis.AudioContext = class {
      constructor() {
        throw new DOMException("", "NotSupportedError");
      }
    };
  });
  await play(page).click();
  await expect(message).toHaveText(
    "This browser cannot play sound with a sample rate of 24 kHz.",
  );
  await expect(play(page)).toHaveText("Play");

  await page.evaluate(() => (globalThis.AudioContext = globalThis.Playing));
  await play(page).click();
  await expect(message).toHaveText("");
  await expect(play(page)).toHaveText("Pause");
});

test("finishes a fade before the end, and before another playback begins", async ({
  page,
}) => {
  await playOffline(page);
  await open(page);
  // It ends at its full level.
  const x = new Float32Array(2 * RATE).fill(0.5);
  await openFile(page, "x.wav", wavFile(RATE, [x]));
  await page.getByRole("checkbox").check();
  await split(page);

  // A change to the end leaves one sample of the signal, and the fade is longer.
  await play(page).click();
  await advance(page, 0.5);
  await position(page).focus();
  await page.keyboard.press("End");
  const change = 0.5 + leadOf(RATE) / RATE;
  await advance(page, change + 0.005);
  // Time for an end that comes too early.
  await page.waitForTimeout(100);
  expect(await states(page)).toEqual(["running"]);
  await output(page);
  await expect.poll(() => states(page)).toEqual(["closed"]);
  await expect(time(page)).toHaveText(/^0\.0 s of/);

  // A playback that begins during the fade of a pause waits until that is over.
  await play(page).click();
  await advance(page, 0.5);
  await play(page).click();
  await expect(play(page)).toHaveText("Play");
  await play(page).click();
  await expect(play(page)).toHaveText("Pause");
  const paused = await output(page, 1);
  const next = await output(page, 2);
  const silent = paused.findLastIndex((v) => v !== 0) + 1 - frameAt(0.5);
  expect(silent).toBeGreaterThan(0);
  // The lead of its own, which output leaves out, comes on top.
  const start = next.findIndex((v) => v !== 0);
  expect(start).toBeGreaterThanOrEqual(silent);
  expect(start).toBeLessThan(silent + 256);
});

test("does not read out the position all the time", async ({ page }) => {
  await playOffline(page);
  await open(page);
  await split(page);
  const spoken = position(page);
  const at = (text) =>
    expect(spoken).toHaveAttribute("aria-valuetext", new RegExp(`^${text}`));

  await at("0.0 s of 4.9 s");
  // The text can be read at any time, and says nothing by itself.
  for (const name of ["playback", "audition"]) {
    const text = time(page, name);
    await expect(text).not.toHaveAttribute("aria-hidden");
    await expect(text).not.toHaveAttribute("aria-live");
  }
  await expect(spoken).toHaveAccessibleName("Position in the playback");
  await play(page).click();
  await advance(page, 1);
  await expect(time(page)).toHaveText(/^1\.0 s of/);
  await expect(spoken).toHaveValue("1");
  await at("0.0 s");
  // It is there when it is asked for.
  await spoken.focus();
  await at("1.0 s");
  await advance(page, 2);
  await expect(time(page)).toHaveText(/^2\.0 s of/);
  await at("1.0 s");
  await play(page).click();
  await at("2.1 s");
});

test("plays in a real context at every sample rate that it takes", async ({
  page,
}) => {
  // Everything that goes to the loudspeaker goes to an analyser as well.
  await page.addInitScript(() => {
    globalThis.contexts = [];
    const { AudioContext } = globalThis;
    globalThis.AudioContext = class extends AudioContext {
      constructor(options) {
        super(options);
        this.analyser = this.createAnalyser();
        this.analyser.fftSize = 32768;
        globalThis.contexts.push(this);
      }
    };
    const { connect } = AudioNode.prototype;
    AudioNode.prototype.connect = function (to, ...rest) {
      if (to === this.context.destination) {
        connect.call(this, this.context.analyser);
      }

      return connect.call(this, to, ...rest);
    };
  });
  await open(page);

  // The browser takes 3 to 768 kHz.
  for (const rate of [3000, 44100, 768000]) {
    const x = Float32Array.from(
      { length: 2 * rate },
      (_, i) => 0.5 * Math.sin(i / 7) * Math.cos(i / 1234.5),
    );
    await openFile(page, "x.wav", wavFile(rate, [x]));
    await page.getByRole("checkbox").check();
    await split(page);
    await play(page).click();
    await expect(time(page)).toHaveText(/^0\.[5-9] s of/);

    const got = await page.evaluate(() => {
      const context = globalThis.contexts.at(-1);
      const samples = new Float32Array(32768);
      context.analyser.getFloatTimeDomainData(samples);

      return {
        rate: context.sampleRate,
        state: context.state,
        now: context.currentTime,
        // The last samples, which are played whatever the rate.
        samples: Array.from(samples.subarray(-1000)),
      };
    });
    expect(got.rate).toBe(rate);
    expect(got.state).toBe("running");
    // They stand in the recording where the clock says, to 0.1 s.
    const near = Math.round(got.now * rate) - leadOf(rate) - 1000;
    let at;
    for (let d = 0; d < 0.1 * rate && at === undefined; d += 1) {
      at = [near + d, near - d].find((s) =>
        got.samples.every((v, i) => v === x[s + i]),
      );
    }
    expect(at, `${rate} Hz`).toBeDefined();

    // It stops by itself at the end.
    await expect(play(page)).toHaveText("Play");
    expect(await page.evaluate(() => globalThis.contexts.at(-1).state)).toBe(
      "closed",
    );
  }

  // The copy of a long signal takes some time, which must not make it late: the time
  // counts from the end of the copy. What a start has left when the browser is told
  // would depend on the machine. Here every copy takes longer than the lead.
  await page.evaluate(async () => {
    const { copyToChannel } = AudioBuffer.prototype;
    AudioBuffer.prototype.copyToChannel = function (...args) {
      copyToChannel.apply(this, args);
      const end = performance.now() + 100;
      while (performance.now() < end);
      for (const context of globalThis.contexts) {
        context.copied = context.currentTime;
      }
    };
    // How many frames after the copy every start is. The time of a context that is
    // made after the copy begins at 0.
    globalThis.leads = [];
    const { start } = AudioBufferSourceNode.prototype;
    AudioBufferSourceNode.prototype.start = function (when, ...rest) {
      const { copied = 0, sampleRate } = this.context;
      globalThis.leads.push(Math.round((when - copied) * sampleRate));

      return start.call(this, when, ...rest);
    };

    const { makePlayer } = await import("/player.js");
    const [button, position, time, message] = [
      "button",
      "input",
      "span",
      "p",
    ].map((name) => document.createElement(name));
    button.id = "long-play";
    position.type = "range";
    document.body.prepend(button, position, time, message);
    const frames = 10 * 48000;
    const signals = [1, 2].map(() => new Float32Array(frames).fill(0.1));
    const player = makePlayer({ button, position, time, message });
    player.load({ sampleRate: 48000, frames, gain: 1 }, signals[0]);
    position.value = 2;
    position.dispatchEvent(new Event("input"));
    globalThis.switchLong = () => player.choose(signals[1]);
  });
  const last = (name) =>
    page.evaluate((name) => globalThis.contexts.at(-1)[name], name);
  await page.locator("#long-play").click();
  await expect.poll(() => last("currentTime")).toBeGreaterThan(0.2);
  await page.evaluate(() => globalThis.switchLong());
  const leads = await page.evaluate(() => globalThis.leads);
  expect(leads).toHaveLength(2);
  expect(Math.min(...leads)).toBeGreaterThanOrEqual(leadOf(48000));
  await page.locator("#long-play").click();
  await expect.poll(() => last("state")).toBe("closed");
});
