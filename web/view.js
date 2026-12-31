// Writes a recording and its split into the page. This is the one place that turns
// numbers into text, NaN and Infinity included.

const byId = (id) => document.getElementById(id);

/** x with a fixed number of digits, never "-0.0". */
const fixed = (x, digits) =>
  (Number(x.toFixed(digits)) + 0).toFixed(digits).replace("-", "\u2212");

/** The DRR in dB. */
export function formatDRR(drr) {
  return Number.isFinite(drr) ? `${fixed(drr, 1)} dB` : "no estimate";
}

/** The T60 in seconds, NaN in a band without an estimate, whose status says why. */
export function formatT60(t60, status) {
  return Number.isFinite(t60) ? `${fixed(t60, 2)} s` : `none: ${status}`;
}

export function formatHz(hz) {
  return hz < 1000 ? `${hz} Hz` : `${hz / 1000} kHz`;
}

/** A length in seconds, to a tenth. */
export function formatLength(seconds) {
  const tenths = Math.round(10 * seconds);
  const minutes = Math.floor(tenths / 600);
  const rest = `${((tenths % 600) / 10).toFixed(1)} s`;

  return minutes > 0 ? `${minutes} min ${rest}` : rest;
}

export function formatRate(rate) {
  return rate < 1000 ? `${rate} Hz` : `${rate / 1000} kHz`;
}

/** Says by how much a gain below 1 lowers what is played, and why. */
export function formatLowering(gain, several) {
  const dB = -20 * Math.log10(gain);
  const by = dB < 0.05 ? "less than 0.1 dB" : `${fixed(dB, 1)} dB`;

  return several
    ? `All of these signals are played ${by} lower, because the loudest one would exceed full scale otherwise. The levels between them stay.`
    : `The recording is played ${by} lower, because it would exceed full scale otherwise.`;
}

export function formatChannels(n) {
  return n === 1 ? "one channel" : `${n === 2 ? "two" : n} channels`;
}

function cell(tag, text, scope) {
  const element = document.createElement(tag);
  element.textContent = text;
  if (scope) element.scope = scope;

  return element;
}

function row(...cells) {
  const element = document.createElement("tr");
  element.append(...cells);

  return element;
}

// The name of a file is text of somebody else: it goes into the page as
// textContent, never as HTML.

const formatFacts = ({ sampleRate, channels }) =>
  [
    formatLength(channels[0].length / sampleRate),
    formatRate(sampleRate),
    formatChannels(channels.length),
  ].join(", ");

/** Shows a recording as openRecording returns it. */
export function showRecording(recording) {
  const { name, note } = recording;
  byId("name").textContent = name;
  byId("facts").textContent = formatFacts(recording);
  byId("recording").hidden = false;
  byId("note").textContent = note;
  byId("note").hidden = note === "";
}

/** Shows the file of an audition as openDry returns it. */
export function showDry(file) {
  byId("audition-name").textContent = file.name;
  byId("audition-facts").textContent = formatFacts(file);
  byId("audition-note").textContent = file.note;
  byId("audition-note").hidden = file.note === "";
  byId("audition").hidden = false;
}

export function hideDry() {
  byId("audition").hidden = true;
}

/** Shows the numbers of a room. */
function showRoom(split) {
  const names = split.ir.length === 1 ? ["T60"] : ["Channel 1", "Channel 2"];
  // The T60 that the room was made with, for the built-in recording only.
  const truth = split.truth?.t60;
  if (truth) names.push("True T60");

  byId("status").textContent = split.status;
  byId("drr").textContent = formatDRR(split.drr);
  byId("bands-head").replaceChildren(
    row(
      cell("th", "Octave band", "col"),
      ...names.map((name) => cell("th", name, "col")),
    ),
  );
  byId("bands").replaceChildren(
    ...split.bands.map((band, i) =>
      row(
        cell("th", formatHz(band.hz), "row"),
        ...band.t60.map((t60, c) => cell("td", formatT60(t60, band.status[c]))),
        ...(truth ? [cell("td", formatT60(truth[i]))] : []),
      ),
    ),
  );
}

// The object URLs of the downloads that are shown. The browser keeps the data of
// each until it is revoked.
let urls = [];

function download(name, bytes, text) {
  const url = URL.createObjectURL(new Blob([bytes], { type: "audio/wav" }));
  urls.push(url);

  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.textContent = name;

  const item = document.createElement("li");
  item.append(link, document.createElement("br"), text);

  return item;
}

/**
 * Shows what algoDeconvolve.split returned: the numbers of the room, or why there is
 * none. dry is the option it was called with, and the names of the downloads begin
 * with stem.
 */
export function showSplit(split, { dry, stem }) {
  hideSplit();

  const room = split.found && !dry;
  byId("room").hidden = !room;
  byId("reason").hidden = room;

  if (room) {
    showRoom(split);
  } else {
    byId("reason").textContent = dry
      ? "The recording was treated as dry, as you asked: no room was taken out."
      : `No room was found, and none was taken out. The reason: ${split.status}.`;
  }

  const { direct, ir, irWet } = split.files;
  const items = [
    download(
      `${stem}-direct.wav`,
      direct,
      room
        ? "The direct sound, one channel."
        : "The first channel of the recording, unchanged.",
    ),
    download(
      `${stem}-ir.wav`,
      ir,
      room
        ? "The impulse response of the room, direct path included."
        : "A single impulse, which stands for no room.",
    ),
  ];

  if (irWet) {
    items.push(
      download(
        `${stem}-ir-wet.wav`,
        irWet,
        "The impulse response without its direct path, for a reverb on a send.",
      ),
    );
  }

  byId("downloads").replaceChildren(...items);
  byId("results").hidden = false;
}

export function hideSplit() {
  byId("results").hidden = true;
  byId("downloads").replaceChildren();
  urls.forEach((url) => URL.revokeObjectURL(url));
  urls = [];
}

/**
 * Returns what writes a state line, whose elements have the ids state and elapsed:
 *
 * - showState(state, text), where state is loading, ready, working, done or error;
 * - showElapsed(seconds), the whole seconds that a job has taken, or nothing.
 */
export function stateLine(state, elapsed) {
  const line = byId(state);

  return {
    showState(name, text) {
      line.dataset.state = name;
      // Writing the same text again could have it read out again.
      if (line.textContent !== text) line.textContent = text;
    },
    showElapsed(seconds) {
      // Outside the live region, which would be read out every second.
      byId(elapsed).textContent =
        seconds === undefined ? "" : `${Math.floor(seconds)} s`;
    },
  };
}
