// Writes a split into the page. This is the one place that turns its numbers
// into text, NaN and Infinity included.

const byId = (id) => document.getElementById(id);

/** x with a fixed number of digits, never "-0.0". */
const fixed = (x, digits) =>
  (Number(x.toFixed(digits)) + 0).toFixed(digits).replace("-", "\u2212");

/** The DRR in dB. It is Infinity if no room was found. */
export function formatDRR(drr) {
  if (drr === Infinity) return "no reverberation found";

  return Number.isFinite(drr) ? `${fixed(drr, 1)} dB` : "no estimate";
}

/** The T60 in seconds, NaN in a band without an estimate, whose status says why. */
export function formatT60(t60, status) {
  return Number.isFinite(t60) ? `${fixed(t60, 2)} s` : `none: ${status}`;
}

export function formatHz(hz) {
  return hz < 1000 ? `${hz} Hz` : `${hz / 1000} kHz`;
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

/** Shows what algoDeconvolve.split returned. */
export function showSplit(split) {
  const names = split.ir.length === 1 ? ["T60"] : ["Channel 1", "Channel 2"];

  byId("status").textContent = split.status;
  byId("drr").textContent = formatDRR(split.drr);
  byId("bands-head").replaceChildren(
    row(
      cell("th", "Octave band", "col"),
      ...names.map((name) => cell("th", name, "col")),
    ),
  );
  byId("bands").replaceChildren(
    ...split.bands.map((band) =>
      row(
        cell("th", formatHz(band.hz), "row"),
        ...band.t60.map((t60, c) => cell("td", formatT60(t60, band.status[c]))),
      ),
    ),
  );
  byId("results").hidden = false;
}

export function hideSplit() {
  byId("results").hidden = true;
}

/** Sets the state line; state is loading, ready, working, done or error. */
export function showState(state, text) {
  const line = byId("state");
  line.dataset.state = state;
  line.textContent = text;
}
