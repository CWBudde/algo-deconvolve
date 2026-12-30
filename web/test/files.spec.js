// Recordings of the user: opening, dropping, refusing, and the downloads.
import { writeFile } from "node:fs/promises";
import { MAX_FRAMES } from "../recording.js";
import { expect, test } from "./fixtures.js";
import {
  download,
  expectNoRawValues,
  expectResult,
  open,
  openFile,
  split,
  state,
} from "./page.js";
import { flacFile, loadEngine, readWav, wavFile } from "./support.js";

/** Keeps what the page sends to its workers in globalThis.sent. */
const recordMessages = (page) =>
  page.addInitScript(() => {
    globalThis.sent = [];
    const { postMessage } = Worker.prototype;
    Worker.prototype.postMessage = function (message, transfer) {
      if (message.name === "split") {
        const [{ sampleRate, channels }, options] = message.args;
        globalThis.sent.push({
          sampleRate,
          channels: channels.map((x) => x.slice()),
          options,
        });
      }
      postMessage.call(this, message, transfer);
    };
  });

/** Keeps the object URLs and the timers that are in use in globalThis. */
const trackLeaks = (page) =>
  page.addInitScript(() => {
    const track = (object, make, end) => {
      const used = new Set();
      const { [make]: makeOne, [end]: endOne } = object;
      object[make] = (...args) => {
        const one = makeOne.apply(object, args);
        used.add(one);

        return one;
      };
      object[end] = (one) => {
        used.delete(one);
        endOne.call(object, one);
      };

      return used;
    };
    globalThis.urls = track(URL, "createObjectURL", "revokeObjectURL");
    globalThis.timers = track(globalThis, "setInterval", "clearInterval");
  });

/** Drags files over the page and drops them, as the browser gets it from outside. */
async function drop(page, target, paths, beforeDrop = async () => {}) {
  const cdp = await page.context().newCDPSession(page);
  const box = await target.boundingBox();
  const data = { items: [], files: paths, dragOperationsMask: 1 };
  for (const type of ["dragEnter", "dragOver", "drop"]) {
    if (type === "drop") await beforeDrop();
    await cdp.send("Input.dispatchDragEvent", {
      type,
      x: box.x + box.width / 2,
      y: box.y + box.height / 2,
      data,
    });
  }
}

/** Two channels of the built-in recording, as integers of so many bits or as they are. */
async function samples(channels, bits) {
  const example = (await loadEngine()).example().channels.slice(0, channels);
  if (!bits) return { written: example, exact: example };

  const scale = 2 ** (bits - 1);
  const written = example.map((x) =>
    Array.from(x, (v) => Math.round(v * scale)),
  );
  // The ends of the range, and small values of both signs.
  written.forEach((x) => x.splice(100, 5, scale - 1, -scale, 1, -1, 3));

  return {
    written,
    exact: written.map((x) => Float32Array.from(x, (v) => v / scale)),
  };
}

const NO_AUDIO =
  "The browser cannot decode the file. It is no audio, or of a format or a length that the browser does not take.";

for (const { how, rate, channels, format, bits, extensible, facts } of [
  {
    how: "opened",
    rate: 44100,
    channels: 2,
    format: "float",
    facts: "2.2 s, 44.1 kHz, two channels",
  },
  {
    how: "dropped",
    rate: 32000,
    channels: 1,
    format: "pcm16",
    bits: 16,
    facts: "3.0 s, 32 kHz, one channel",
  },
  {
    how: "opened",
    rate: 32000,
    channels: 2,
    format: "pcm8",
    bits: 8,
    extensible: true,
    facts: "3.0 s, 32 kHz, two channels",
  },
  {
    how: "dropped",
    rate: 44100,
    channels: 1,
    format: "pcm24",
    bits: 24,
    extensible: true,
    facts: "2.2 s, 44.1 kHz, one channel",
  },
]) {
  test(`splits a WAV file as it is: ${how}, ${rate} Hz, ${channels} × ${format}`, async ({
    page,
  }, testInfo) => {
    const { written, exact } = await samples(channels, bits);
    const file = wavFile(rate, written, { format, extensible });
    await recordMessages(page);
    await open(page);

    if (how === "opened") {
      await openFile(page, "song.wav", file);
    } else {
      const path = testInfo.outputPath("song.wav");
      await writeFile(path, file);
      await drop(page, page.locator("#drop"), [path]);
    }
    await expect(page.locator("#recording")).toHaveText(`song.wav: ${facts}`);
    await expect(state(page)).toHaveText("Ready.");
    await expect(page.locator("#note")).toBeHidden();

    // Nothing leaves the browser: the page only asks for the files of the worker.
    const requests = [];
    page.on("request", (request) => requests.push(request));
    await split(page);
    for (const request of requests) {
      expect(request.method()).toBe("GET");
      expect(request.url()).toMatch(/\/(worker|wasm_exec)\.js$/);
    }

    // The engine gets the samples of the file.
    const same = await page.evaluate(
      ([want, sampleRate]) => {
        const [{ channels, ...sent }] = globalThis.sent;

        return (
          sent.sampleRate === sampleRate &&
          channels.length === want.length &&
          channels.every(
            (x, c) =>
              x.length === want[c].length &&
              x.every((v, i) => v === want[c][i]),
          )
        );
      },
      [exact.map((x) => Array.from(x)), rate],
    );
    expect(same).toBe(true);

    await expectResult(page, "song", { sampleRate: rate, channels: exact });
  });
}

test("offers downloads that hold the result to the last bit", async ({
  page,
}) => {
  await open(page);
  await split(page);
  const want = await expectResult(page, "built-in");

  const bits = (channels) =>
    channels.map((x) => Buffer.from(x.buffer, x.byteOffset, x.byteLength));
  const read = async (name) => {
    const { rate, channels } = readWav(await download(page, name));
    expect(rate).toBe(24000);

    return bits(channels);
  };

  expect(await read("built-in-direct.wav")).toEqual(bits([want.direct]));
  expect(await read("built-in-ir.wav")).toEqual(bits(want.ir));

  const wet = want.ir.map((x) => x.slice());
  wet.forEach((x, c) => {
    expect(x[want.preDelay[c]]).toBeGreaterThan(0);
    x[want.preDelay[c]] = 0;
  });
  expect(await read("built-in-ir-wet.wav")).toEqual(bits(wet));
});

test("applies the options and shows no result of other ones", async ({
  page,
}) => {
  await trackLeaks(page);
  const urls = () => page.evaluate(() => globalThis.urls.size);
  const expectNoResult = async () => {
    await expect(page.locator("#results")).toBeHidden();
    await expect(state(page)).toHaveText("Ready.");
    expect(await urls()).toBe(0);
    expect(await page.evaluate(() => globalThis.timers.size)).toBe(0);
  };
  const slider = page.getByRole("slider");
  const dry = page.getByRole("checkbox");

  await open(page);
  await expect(slider).toHaveValue("1");
  await expect(slider).toHaveAccessibleDescription("");
  await expect(dry).not.toBeChecked();
  await split(page);
  expect(await urls()).toBe(3);

  await slider.fill("0.5");
  await expectNoResult();
  await expect(page.locator("#amount-value")).toHaveText("0.50");
  await split(page);
  await expectResult(page, "built-in", undefined, { amount: 0.5 });

  await dry.check();
  await expectNoResult();
  await expect(slider).toBeDisabled();
  await expect(page.locator("#amount-note")).toBeVisible();
  await expect(slider).toHaveAccessibleDescription(/^No effect/);
  await split(page);
  // The engine has found a room, but it was not asked for.
  const want = await expectResult(page, "built-in", undefined, { dry: true });
  expect(want.found).toBe(true);
  await expect(page.locator("#reason")).toHaveText(
    "The recording was treated as dry, as you asked: no room was taken out.",
  );
  await expect(page.locator("#room")).toBeHidden();
  expect(await urls()).toBe(2);

  await dry.uncheck();
  await expectNoResult();
  await expect(slider).toBeEnabled();
  await expect(slider).toHaveAccessibleDescription("");
  await split(page);
  await openFile(page, "x.wav", wavFile(24000, [new Float32Array(24000)]));
  await expectNoResult();
  await split(page);
  await page.getByRole("button", { name: "Use the built-in" }).click();
  await expectNoResult();
});

test("refuses what it cannot split and splits after it", async ({ page }) => {
  await recordMessages(page);
  await open(page);

  const second = new Float32Array(48000);
  // One byte per sample, so that the files stay small.
  const mono = (frames) =>
    wavFile(48000, [new Uint8Array(frames)], { format: "pcm8" });
  const noFormat = wavFile(48000, [second]);
  noFormat.write("junk", 12);
  // Frames of 0 bytes, with samples of 0 bits.
  const noSize = wavFile(48000, [second]);
  noSize.writeUInt32LE(0, 32);

  for (const [name, content, message] of [
    ["empty.wav", "", "The file is empty."],
    ["notes.txt", "no audio", NO_AUDIO],
    ["broken.wav", noFormat, NO_AUDIO],
    ["size.wav", noSize, NO_AUDIO],
    ["header.wav", wavFile(48000, [[]]), "The file holds no samples."],
    [
      "three.wav",
      wavFile(48000, [second, second, second]),
      "The file has 3 channels. Only one or two can be split.",
    ],
    [
      "three.flac",
      flacFile(48000, 3, 1),
      "The file has 3 channels. Only one or two can be split.",
    ],
    [
      "low.wav",
      wavFile(2000, [second]),
      "The file has a sample rate of 2 kHz, which this browser does not decode.",
    ],
    [
      "zero.wav",
      wavFile(0, [second]),
      "The file has a sample rate of 0 Hz, which this browser does not decode.",
    ],
    [
      "long.wav",
      mono(MAX_FRAMES + 1),
      "The recording is 3 min 0.1 s long. The limit is 3 min 0.0 s at 48 kHz.",
    ],
    // 37 kB, refused before it is decoded.
    [
      "hour.flac",
      flacFile(48000, 1, 2637),
      "The recording is 60 min 0.4 s long. The limit is 3 min 0.0 s at 48 kHz.",
    ],
    // Known to be too long only after it is decoded.
    [
      "stream.flac",
      flacFile(48000, 2, 176, { saysLength: false }),
      "The recording is 4 min 0.3 s long. The limit is 3 min 0.0 s at 48 kHz.",
    ],
  ]) {
    await openFile(page, name, content);
    await expect(state(page), name).toHaveText(`Error: ${message}`);
    await expect(state(page)).toHaveAttribute("data-state", "error");
    // The recording from before is still there, and shown to be.
    await expect(page.locator("#name")).toHaveText("Built-in recording");
    await expectNoRawValues(page);
  }
  expect(await page.evaluate(() => globalThis.sent)).toEqual([]);

  // A recording of the largest length is taken.
  await openFile(page, "limit.wav", mono(MAX_FRAMES));
  await expect(page.locator("#facts")).toHaveText(
    "3 min 0.0 s, 48 kHz, one channel",
  );

  const { written, exact } = await samples(2);
  await openFile(page, "song.wav", wavFile(44100, written));
  await split(page);
  await expectResult(page, "song", { sampleRate: 44100, channels: exact });
});

test("refuses a large file and one whose length the browser does not read", async ({
  page,
}) => {
  await open(page);

  // A short recording behind 200 MB of something else. The file is made in the page
  // because Playwright hands over at most 50 MB.
  const header = wavFile(48000, [new Float32Array(480)]);
  const choose = (name, parts) =>
    page.evaluate(
      ([name, head, junk, tail]) => {
        const files = new DataTransfer();
        files.items.add(
          new File(
            [new Uint8Array(head), new Uint8Array(junk), new Uint8Array(tail)],
            name,
          ),
        );
        const input = document.getElementById("file");
        input.files = files.files;
        input.dispatchEvent(new Event("change"));
      },
      [name, ...parts],
    );
  const junk = Buffer.alloc(8);
  junk.write("JUNK");
  junk.writeUInt32LE(200_000_000, 4);
  await choose("junk.wav", [
    [...header.subarray(0, 12), ...junk],
    200_000_000,
    [...header.subarray(12)],
  ]);
  await expect(state(page)).toHaveText(
    "Error: The file has 201 MB. The limit is 200 MB.",
  );

  // A browser that never says how long a file is.
  await page.clock.install();
  await page.evaluate(() => {
    globalThis.Audio = class extends EventTarget {
      removeAttribute() {}
    };
  });
  // Not with openFile, which waits for the end of it.
  await page.locator("#file").setInputFiles({
    name: "stalled.flac",
    mimeType: "",
    buffer: flacFile(48000, 1, 1),
  });
  await expect(state(page)).toHaveText("Reading the file.");
  await page.clock.runFor(11_000);
  await expect(state(page)).toHaveText(
    "Error: The browser did not read the file in time.",
  );
  await expect(page.locator("#file")).not.toHaveAttribute("aria-disabled");
});

test("reads WAV files whose header gives no length or a wrong one", async ({
  page,
}) => {
  await open(page);
  const mono = wavFile(8000, [new Int16Array(12000)], { format: "pcm16" });

  // The last one stands for a file that was cut off: 30000 bytes of which 24000 exist.
  for (const size of [0, 0xffffffff, 30000]) {
    const file = Buffer.from(mono);
    file.writeUInt32LE(size, 40);
    await openFile(page, "stream.wav", file);
    await expect(page.locator("#facts")).toHaveText(
      "1.5 s, 8 kHz, one channel",
    );
  }

  // RF64 has its length in a chunk of its own; other chunks follow the samples.
  const ds64 = Buffer.alloc(36);
  ds64.write("ds64");
  ds64.writeUInt32LE(28, 4);
  ds64.writeBigUInt64LE(24000n, 16);
  const list = Buffer.alloc(8 + 16000);
  list.write("LIST");
  list.writeUInt32LE(16000, 4);
  const large = Buffer.concat([
    mono.subarray(0, 12),
    ds64,
    mono.subarray(12),
    list,
  ]);
  large.write("RF64");
  large.writeUInt32LE(0xffffffff, 4);
  large.writeUInt32LE(0xffffffff, 40 + ds64.length);
  await openFile(page, "large.wav", large);
  await expect(page.locator("#recording")).toHaveText(
    "large.wav: 1.5 s, 8 kHz, one channel",
  );
});

test("keeps the focus on an option while a file is read", async ({
  page,
}, testInfo) => {
  await open(page);
  const path = testInfo.outputPath("x.wav");
  await writeFile(path, wavFile(24000, [new Float32Array(24000)]));
  const slider = page.getByRole("slider");
  await slider.focus();
  await drop(page, page.locator("#drop"), [path]);
  await expect(page.locator("#name")).toHaveText("x.wav");
  await expect(state(page)).toHaveText("Ready.");
  await expect(slider).toBeFocused();
});

test("says that another format is converted to 48 kHz", async ({ page }) => {
  await trackLeaks(page);
  await open(page);
  await openFile(page, "song.flac", flacFile(44100, 2, 3));
  // 3 × 65535 samples at 44.1 kHz.
  await expect(page.locator("#recording")).toHaveText(
    "song.flac: 4.5 s, 48 kHz, two channels",
  );
  await expect(page.locator("#note")).toHaveText(
    "Converted to 48 kHz, unless the file has that rate already. Only a WAV file is split at its own rate.",
  );

  expect(await page.evaluate(() => globalThis.urls.size)).toBe(0);

  await split(page);
  await expect(page.locator("#reason")).toContainText("No room was found");
  await expect(page.locator("#downloads a")).toHaveText([
    "song-direct.wav",
    "song-ir.wav",
  ]);

  await page.getByRole("button", { name: "Use the built-in" }).click();
  await expect(page.locator("#note")).not.toContainText("Converted");
});

test("stays on the page if a file is dropped next to the area", async ({
  page,
}, testInfo) => {
  await open(page);
  const paths = ["a.wav", "b.wav"].map((name) => testInfo.outputPath(name));
  for (const path of paths) {
    await writeFile(path, wavFile(24000, [new Float32Array(24000)]));
  }
  const loads = [];
  page.on("framenavigated", (frame) => loads.push(frame.url()));

  const area = page.locator("#drop");
  await drop(page, page.locator("h1"), [paths[0]], () =>
    expect(area).not.toHaveAttribute("data-over"),
  );
  await expect(page.locator("#name")).toHaveText("Built-in recording");

  // A browser with a window would open the file, this one does nothing. So this looks
  // at what tells a browser not to: every event for a file is taken, and none for a
  // text that is dragged.
  const taken = await page.evaluate(() => {
    const file = new DataTransfer();
    file.items.add(new File(["x"], "x.wav"));
    const text = new DataTransfer();
    text.setData("text/plain", "x");
    const send = (type, dataTransfer) =>
      !document.querySelector("h1").dispatchEvent(
        new DragEvent(type, {
          dataTransfer,
          bubbles: true,
          cancelable: true,
        }),
      );

    return ["dragenter", "dragover", "drop"].map((type) => [
      send(type, file),
      send(type, text),
    ]);
  });
  expect(taken).toEqual(Array(3).fill([true, false]));

  await drop(page, page.locator("#drop"), paths);
  await expect(state(page)).toHaveText("Error: Drop one file at a time.");

  // It is still the same page, and it works.
  await drop(page, area, [paths[1]], () =>
    expect(area).toHaveAttribute("data-over"),
  );
  await expect(page.locator("#name")).toHaveText("b.wav");
  await expect(page.locator("#drop")).not.toHaveAttribute("data-over");
  expect(loads).toEqual([]);
  expect(page.context().pages()).toHaveLength(1);
});

test("opens a file by keyboard, the same one twice too", async ({ page }) => {
  await open(page);
  const input = page.getByLabel("Open an audio file");
  await page.getByRole("button", { name: "Use the built-in" }).focus();
  await page.keyboard.press("Shift+Tab");
  await expect(input).toBeFocused();

  const buffer = wavFile(24000, [new Float32Array(24000)]);
  for (let i = 0; i < 2; i += 1) {
    const [chooser] = await Promise.all([
      page.waitForEvent("filechooser"),
      page.keyboard.press("Enter"),
    ]);
    await chooser.setFiles({ name: "x.wav", mimeType: "audio/wav", buffer });
    await expect(page.locator("#name")).toHaveText("x.wav");
    await expect(input).toBeFocused();
    // An input that keeps its file does not tell when it is chosen again.
    await expect(input).toHaveValue("");
    await page.getByRole("button", { name: "Use the built-in" }).click();
    await expect(page.locator("#name")).toHaveText("Built-in recording");
    await input.focus();
  }
});

test("shows a file name as text only", async ({ page }) => {
  await open(page);
  const name = '<img src="x" onerror="alert(1)">.wav';
  await openFile(page, name, wavFile(24000, [new Float32Array(24000)]));
  await expect(page.locator("#name")).toHaveText(name);
  await split(page);
  await expect(page.locator("#downloads a").first()).toHaveText(
    '<img src="x" onerror="alert(1)">-direct.wav',
  );
  await expect(page.locator("img")).toHaveCount(0);

  // A name of nothing but an extension.
  await openFile(page, ".wav", wavFile(24000, [new Float32Array(24000)]));
  await split(page);
  await expect(page.locator("#downloads a").first()).toHaveText(
    "recording-direct.wav",
  );
});
