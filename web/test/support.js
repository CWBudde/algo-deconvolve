// What the browser tests share: the engine without the page, as the reference, and
// audio files, which are made here because the repository holds none.
import { readFile } from "node:fs/promises";

const WASM = new URL("../algo_deconvolve.wasm", import.meta.url);

let engine;

/**
 * Loads the module into the process of the test and returns its functions (see
 * web/wasm/main.go). What it returns is what the page has to show: the arithmetic
 * of WebAssembly is the same everywhere.
 */
export function loadEngine() {
  engine ??= (async () => {
    await import("../wasm_exec.js");
    const go = new globalThis.Go();
    const { instance } = await WebAssembly.instantiate(
      await readFile(WASM),
      go.importObject,
    );
    go.run(instance);

    return globalThis.algoDeconvolve;
  })();

  return engine;
}

/** Makes a buffer from parts: text, or [bytes, value] for an unsigned number. */
function pack(littleEndian, ...parts) {
  return Buffer.concat(
    parts.map((part) => {
      if (typeof part === "string") return Buffer.from(part, "latin1");
      if (part instanceof Uint8Array) return part;

      const [bytes, value] = part;
      const out = Buffer.alloc(bytes);
      if (littleEndian) out.writeUIntLE(value, 0, bytes);
      else out.writeUIntBE(value, 0, bytes);

      return out;
    }),
  );
}

/** Writes a sample as "float", "pcm8", "pcm16" or "pcm24", and its size. */
const FORMATS = {
  float: [4, (out, x, at) => out.writeFloatLE(x, at)],
  pcm8: [1, (out, x, at) => out.writeUInt8(x + 128, at)],
  pcm16: [2, (out, x, at) => out.writeInt16LE(x, at)],
  pcm24: [3, (out, x, at) => out.writeIntLE(x, at, 3)],
};

/**
 * Returns a WAV file. The samples of the integer formats are integers around 0.
 * With extensible it has the longer header, an odd chunk before the samples and one
 * after them.
 */
export function wavFile(
  rate,
  channels,
  { format = "float", extensible = false } = {},
) {
  const [size, write] = FORMATS[format];
  const n = channels.length;
  const data = Buffer.alloc(size * n * channels[0].length);
  channels.forEach((x, c) =>
    x.forEach((v, i) => write(data, v, size * (n * i + c))),
  );

  const tag = format === "float" ? 3 : 1;
  const fields = [
    [2, extensible ? 0xfffe : tag],
    [2, n],
    [4, rate],
    [4, rate * n * size],
    [2, n * size],
    [2, 8 * size],
  ];
  const guid = Buffer.from("000000001000800000aa00389b71", "hex");
  const header = extensible
    ? pack(true, ...fields, [2, 22], [2, 8 * size], [4, 0], [2, tag], guid)
    : pack(true, ...fields);
  const [before, after] = extensible
    ? [pack(true, "odd ", [4, 3], "abc", [1, 0]), pack(true, "end ", [4, 0])]
    : [Buffer.alloc(0), Buffer.alloc(0)];
  const padding = Buffer.alloc(data.length % 2);
  const body = pack(
    true,
    "WAVE",
    before,
    "fmt ",
    [4, header.length],
    header,
    "data",
    [4, data.length],
    data,
    padding,
    after,
  );

  return pack(true, "RIFF", [4, body.length], body);
}

/** Returns { rate, channels } of a WAV file as the page writes it, or throws. */
export function readWav(file) {
  const channels = file.readUInt16LE(22);
  const ok =
    file.toString("latin1", 0, 4) === "RIFF" &&
    file.readUInt32LE(4) === file.length - 8 &&
    file.toString("latin1", 8, 16) === "WAVEfmt " &&
    file.readUInt32LE(16) === 16 &&
    file.readUInt16LE(20) === 3 &&
    file.readUInt32LE(28) === 4 * channels * file.readUInt32LE(24) &&
    file.readUInt16LE(32) === 4 * channels &&
    file.readUInt16LE(34) === 32 &&
    file.toString("latin1", 36, 40) === "data" &&
    file.readUInt32LE(40) === file.length - 44;
  if (!ok) throw new Error("no WAV file of 32-bit float samples");

  const frames = (file.length - 44) / 4 / channels;

  return {
    rate: file.readUInt32LE(24),
    channels: Array.from({ length: channels }, (_, c) =>
      Float32Array.from({ length: frames }, (_, i) =>
        file.readFloatLE(44 + 4 * (i * channels + c)),
      ),
    ),
  };
}

function crc(bytes, width, polynomial) {
  const top = 1 << (width - 1);
  let r = 0;
  for (const byte of bytes) {
    r ^= byte << (width - 8);
    for (let i = 0; i < 8; i += 1) r = r & top ? (r << 1) ^ polynomial : r << 1;
    r &= (1 << width) - 1;
  }

  return r;
}

/**
 * Returns a FLAC file in which every sample is 0: about 14 bytes for each 65535
 * samples, so that an hour of audio has some 40 kB. blocks counts these. Without
 * saysLength the header leaves the length open, as that of a stream does.
 */
export function flacFile(rate, channels, blocks, { saysLength = true } = {}) {
  const BLOCK = 65535;
  const info = Buffer.alloc(34);
  info.writeUInt16BE(BLOCK, 0);
  info.writeUInt16BE(BLOCK, 2);
  // 20 bits sample rate, 3 bits channels - 1, 5 bits sample size - 1, 36 bits length.
  info.writeBigUInt64BE(
    (BigInt(rate) << 44n) |
      (BigInt(channels - 1) << 41n) |
      (15n << 36n) |
      BigInt(saysLength ? blocks * BLOCK : 0),
    10,
  );

  const frames = Array.from({ length: blocks }, (_, k) => {
    // The number of the frame in the manner of UTF-8.
    const number = Buffer.from(String.fromCodePoint(k), "utf8");
    // Sync code; block size in 16 bits at the end, rate as in info; channels, 16 bits.
    const head = Buffer.concat([
      Buffer.from([0xff, 0xf8, 0x70, ((channels - 1) << 4) | 0x08]),
      number,
      pack(false, [2, BLOCK - 1]),
    ]);
    // Per channel a subframe of the constant 0.
    const frame = Buffer.concat([
      head,
      pack(false, [1, crc(head, 8, 0x07)]),
      Buffer.alloc(3 * channels),
    ]);

    return Buffer.concat([frame, pack(false, [2, crc(frame, 16, 0x8005)])]);
  });

  return Buffer.concat([pack(false, "fLaC", [4, 0x80000022]), info, ...frames]);
}

/**
 * Returns the module with a limit on its memory, in pages of 64 KiB, at which Go
 * runs out of memory as it does at the 4 GiB of WebAssembly.
 */
export function limitMemory(wasm, pages) {
  const leb = (value) => {
    const out = [];
    for (; value > 127; value = Math.floor(value / 128)) {
      out.push((value % 128) | 128);
    }

    return [...out, value];
  };
  const read = (at) => {
    let value = 0;
    for (let shift = 1; ; shift *= 128, at += 1) {
      value += (wasm[at] & 127) * shift;
      if (wasm[at] < 128) return [value, at + 1];
    }
  };

  // Sections of { id, size, content } after a header of 8 bytes.
  let at = 8;
  while (at < wasm.length) {
    const [size, from] = read(at + 1);
    // Memory, one of them, without a maximum.
    if (wasm[at] === 5 && wasm[from] === 1 && wasm[from + 1] === 0) {
      const [least] = read(from + 2);
      const content = [1, 1, ...leb(least), ...leb(pages)];

      return Buffer.concat([
        wasm.subarray(0, at),
        Buffer.from([5, ...leb(content.length), ...content]),
        wasm.subarray(from + size),
      ]);
    }
    at = from + size;
  }

  throw new Error("the module has no memory of its own");
}
