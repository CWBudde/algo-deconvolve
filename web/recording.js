// Opens an audio file of the user. Every error that leaves this file has a message
// that can be shown.
import { formatChannels, formatLength, formatRate } from "./view.js";

/**
 * The most samples per channel that the page splits: 3 minutes at 48 kHz. One channel
 * needs about as much memory as two of the same length. See web/README.md.
 */
export const MAX_FRAMES = 8_640_000;

/**
 * The largest file that is read, in bytes: it is in memory as a whole while it is
 * decoded. The longest recording takes 138 MB with two channels of 64 bits.
 */
export const MAX_BYTES = 200_000_000;

/** How long the page waits for the browser to read the length of a file, in ms. */
const LENGTH_TIMEOUT = 10_000;

/** The rate at which a recording is decoded whose own rate the page does not know. */
const DECODE_RATE = 48_000;

/** The formats of a WAV file whose samples have a fixed size. */
const PCM = 1;
const FLOAT = 3;
const A_LAW = 6;
const MU_LAW = 7;
const EXTENSIBLE = 0xfffe;

/**
 * Returns { name, stem, sampleRate, channels, note } of an audio file with one or
 * two channels, a Float32Array each. note says what has to be known about the
 * sample rate, or is "".
 */
export async function openRecording(file) {
  const { ownRate, ...opened } = await open(file, DECODE_RATE);

  return {
    ...opened,
    stem: file.name.replace(/\.[^.]*$/, "") || "recording",
    note: ownRate
      ? ""
      : `Converted to ${formatRate(DECODE_RATE)}, unless the file has that rate already. Only a WAV file is split at its own rate.`,
  };
}

/**
 * Returns { name, sampleRate, channels, note } of an audio file for an audition at the
 * given sample rate. A WAV file comes at its own rate, which the engine converts. Any
 * other file is decoded at the given one, so that none is converted twice.
 */
export async function openDry(file, rate) {
  const { ownRate, ...opened } = await open(file, rate);
  const { sampleRate, channels } = opened;
  const notes = [];

  if (!ownRate) {
    notes.push(
      `Converted by the browser to ${formatRate(rate)}, the rate of the recording, unless the file has that rate already.`,
    );
  } else if (sampleRate !== rate) {
    const frames = Math.round((channels[0].length * rate) / sampleRate);
    // The engine says so if none is left.
    if (frames > 0) checkLength(frames, rate);
    notes.push(`Converted to ${formatRate(rate)}, the rate of the recording.`);
  }
  if (channels.length === 2) {
    notes.push("Only the first of its two channels is used.");
  }

  return { ...opened, note: notes.join(" ") };
}

/**
 * Returns { name, sampleRate, channels, ownRate } of an audio file. ownRate says that
 * it has its own sample rate, which only that of a WAV file is known to be. Any other
 * file has the given one.
 */
async function open(file, rate) {
  if (file.size === 0) throw new Error("The file is empty.");

  const wav = await reading(() => readWavHeader(file));

  return {
    name: file.name,
    ...(await (wav ? openWav(file, wav) : openOther(file, rate))),
    ownRate: wav !== undefined,
  };
}

/** Runs read, which reads from the file, and says so if that fails. */
async function reading(read) {
  try {
    return await read();
  } catch {
    throw new Error("The file could not be read.");
  }
}

function checkChannels(channels) {
  if (channels !== 1 && channels !== 2) {
    throw new Error(
      `The file has ${formatChannels(channels)}. Only one or two can be split.`,
    );
  }
}

// Rounded so that a length above the limit never reads like the limit.
const limit = (rate) => formatLength(Math.floor((10 * MAX_FRAMES) / rate) / 10);
const above = (seconds) => formatLength(Math.ceil(10 * seconds) / 10);

/** Checks the length of a recording, which is unknown if frames is NaN. */
function checkLength(frames, rate) {
  if (frames === 0) throw new Error("The file holds no samples.");
  if (!(frames > MAX_FRAMES)) return;

  throw new Error(
    `The recording is ${above(frames / rate)} long. The limit is ${limit(rate)} at ${formatRate(rate)}.`,
  );
}

/**
 * Reads the header of a WAV file, chunk by chunk and nothing else of the file.
 * Returns undefined for another kind of file, and for one without a usable header.
 */
async function readWavHeader(file) {
  const read = async (from, length) =>
    new DataView(await file.slice(from, from + length).arrayBuffer());
  const text = (view, at) =>
    Array.from({ length: 4 }, (_, i) =>
      at + i < view.byteLength
        ? String.fromCharCode(view.getUint8(at + i))
        : "",
    ).join("");

  const head = await read(0, 12);
  if (!["RIFF", "RF64"].includes(text(head, 0)) || text(head, 8) !== "WAVE") {
    return undefined;
  }

  let format;
  // The size of the samples in an RF64 file, whose chunk "data" says 2³²−1.
  let longSize;

  // No file has as many chunks as that before its samples.
  for (let at = 12, n = 0; at + 8 <= file.size && n < 1000; n += 1) {
    const chunk = await read(at, 48);
    const size = chunk.getUint32(4, true);

    if (text(chunk, 0) === "fmt " && size >= 16 && chunk.byteLength >= 24) {
      const u16 = (offset) => chunk.getUint16(8 + offset, true);
      const extended = u16(0) === EXTENSIBLE && size >= 40;
      format = {
        // The first two bytes of the GUID of an extended format are the format.
        tag: extended && chunk.byteLength === 48 ? u16(24) : u16(0),
        channels: u16(2),
        sampleRate: chunk.getUint32(12, true),
        frameBytes: u16(12),
        bits: u16(14),
      };
    }

    if (text(chunk, 0) === "ds64" && chunk.byteLength >= 24) {
      longSize = Number(chunk.getBigUint64(16, true));
    }

    if (text(chunk, 0) === "data") {
      if (!format) return undefined;

      const { tag, channels, frameBytes, bits } = format;
      const from = at + 8;
      const rest = file.size - from;
      // A program that streams its output, or that crashed, leaves 0 or 2³²−1.
      const said = size === 0xffffffff ? (longSize ?? rest) : size || rest;
      const bytes = Math.min(said, rest);
      const fixed =
        [PCM, FLOAT, A_LAW, MU_LAW].includes(tag) &&
        frameBytes > 0 &&
        frameBytes * 8 === channels * bits;

      return {
        ...format,
        from,
        // undefined for a compressed format.
        frames: fixed ? Math.floor(bytes / frameBytes) : undefined,
      };
    }

    // A chunk of odd length is followed by a padding byte.
    at += 8 + size + (size % 2);
  }

  return undefined;
}

async function openWav(file, wav) {
  const { tag, bits, sampleRate } = wav;
  checkChannels(wav.channels);

  // Its range of sample rates holds for all WAV files, so that the range does not
  // depend on the format of the samples.
  let context;
  try {
    context = new OfflineAudioContext(1, 1, sampleRate);
  } catch {
    throw new Error(
      `The file has a sample rate of ${formatRate(sampleRate)}, which this browser does not decode.`,
    );
  }

  const frames = wav.frames ?? Math.ceil((await durationOf(file)) * sampleRate);
  checkLength(frames, sampleRate);

  if (tag === PCM && (bits === 8 || bits === 16) && wav.frames !== undefined) {
    return { sampleRate, channels: await readIntegers(file, wav) };
  }

  return decode(file, context);
}

/**
 * Reads samples of 8 or 16 bits. decodeAudioData of Chromium does not return
 * them exactly: it divides by 128 or 32768 below zero and by 127 or 32767 above.
 */
async function readIntegers(file, wav) {
  const { from, frames, frameBytes, bits } = wav;
  const bytes = await reading(() =>
    file.slice(from, from + frames * frameBytes).arrayBuffer(),
  );
  const samples = bits === 8 ? new Uint8Array(bytes) : new Int16Array(bytes);
  const zero = bits === 8 ? 128 : 0;
  const scale = bits === 8 ? 128 : 32768;

  return Array.from({ length: wav.channels }, (_, c) => {
    const x = new Float32Array(frames);
    for (let i = 0; i < frames; i += 1) {
      x[i] = (samples[i * wav.channels + c] - zero) / scale;
    }

    return x;
  });
}

/** Opens a file that is no WAV file. The browser converts it to the given rate. */
async function openOther(file, rate) {
  // A compressed file can be small and hours long, so its length is asked for
  // before it is decoded.
  checkLength((await durationOf(file)) * rate, rate);

  return decode(file, new OfflineAudioContext(1, 1, rate));
}

/**
 * Returns the length in seconds that the browser reads from the start of the file,
 * or NaN if the file does not say, or says 0, or cannot be played. Rejects if the
 * browser gives no answer.
 */
async function durationOf(file) {
  const url = URL.createObjectURL(file);
  const audio = new Audio();
  let timer;

  try {
    return await new Promise((resolve, reject) => {
      timer = setTimeout(
        () => reject(new Error("The browser did not read the file in time.")),
        LENGTH_TIMEOUT,
      );
      audio.onloadedmetadata = () =>
        resolve(
          audio.duration > 0 && audio.duration < Infinity
            ? audio.duration
            : NaN,
        );
      audio.onerror = () => resolve(NaN);
      audio.preload = "metadata";
      audio.src = url;
    });
  } finally {
    clearTimeout(timer);
    audio.onloadedmetadata = null;
    audio.onerror = null;
    audio.removeAttribute("src");
    URL.revokeObjectURL(url);
  }
}

/** Decodes the file at the sample rate of the context. */
async function decode(file, context) {
  if (file.size > MAX_BYTES) {
    throw new Error(
      `The file has ${Math.ceil(file.size / 1e6)} MB. The limit is ${MAX_BYTES / 1e6} MB.`,
    );
  }

  const bytes = await reading(() => file.arrayBuffer());

  let buffer;
  try {
    buffer = await context.decodeAudioData(bytes);
  } catch {
    throw new Error(
      "The browser cannot decode the file. It is no audio, or of a format or a length that the browser does not take.",
    );
  }

  const { sampleRate, numberOfChannels, length } = buffer;
  checkChannels(numberOfChannels);
  checkLength(length, sampleRate);

  return {
    sampleRate,
    channels: Array.from({ length: numberOfChannels }, (_, c) =>
      buffer.getChannelData(c),
    ),
  };
}
