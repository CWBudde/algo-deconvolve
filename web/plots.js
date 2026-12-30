// The plots of a split: what each shows, and the two controls. The engine has reduced
// the numbers already (webdemo.Plots), and canvas.js draws axes and marks.
import {
  colourMap,
  drawArea,
  drawAxes,
  drawLine,
  drawMatrix,
  drawNote,
  drawScale,
  drawWave,
  inside,
  isStale,
  roundTicks,
  shortHz,
  surface,
} from "./canvas.js";
import { formatHz, formatT60 } from "./view.js";

const byId = (id) => document.getElementById(id);

const channelSelect = byId("channel");
const bandSelect = byId("band");

/** The lowest level of the decay curves, in dB: a decay by 60 dB defines the T60. */
const DECAY_FLOOR = -60;

/** The lowest frequency that gets a tick, in Hz. */
const LOWEST_TICK = 63;

// What algoDeconvolve.split returned, while its plots are shown.
let shown;

const channel = () => channelSelect.selectedIndex;
const band = () => bandSelect.selectedIndex;

/** The channel in words, for a recording that has two. */
const ofChannel = () =>
  shown.plots.recording.length === 1 ? "" : `, channel ${channel() + 1}`;

const timeAxis = (low, high) => ({
  low,
  high,
  title: "Time in s",
  ticks: (length) => roundTicks(Math.max(0, low), high, length / 4),
});

const levelAxis = (low, high) => ({
  low,
  high,
  title: "Level in dB",
  ticks: () => roundTicks(low, high, Math.ceil((high - low) / 20)),
});

/** The T60 per octave band with the two estimates that it comes from. */
function drawT60(on) {
  const { context, em, colour } = on;
  const c = channel();
  const truth = shown.truth?.t60;
  // Over both channels, so that the axis stays when the channel is switched.
  const longest = Math.max(
    ...[
      ...shown.bands.flatMap((b) => [...b.t60, ...b.decays, ...b.distribution]),
      ...(truth ?? []),
    ].filter(Number.isFinite),
  );
  const axes = drawAxes(
    on,
    {
      low: 0,
      high: shown.bands.length,
      title: "Octave band in Hz",
      ticks: () =>
        shown.bands.map(({ hz }, i) => ({ at: i + 0.5, text: shortHz(hz) })),
    },
    {
      low: 0,
      high: 1.1 * longest,
      title: "T60 in s",
      ticks: (length) => roundTicks(0, 1.1 * longest, length / 2.5),
    },
  );
  const x = (i) => axes.x(i + 0.5);

  if (truth) {
    drawLine(
      on,
      truth.map((t60, i) => [x(i), axes.y(t60)]),
      colour("truth"),
      { dash: [6, 4] },
    );
  }

  const radius = 0.35 * em;
  let found = false;

  // Returns each band in words: the plot has more than the table above it.
  const words = shown.bands.map((b, i) => {
    const t60 = b.t60[c];
    if (!Number.isFinite(t60)) return `${formatHz(b.hz)} none`;

    found = true;
    const ends = [b.decays[c], b.distribution[c]];
    const both = ends.every(Number.isFinite);

    if (both) {
      const [from, to] = ends.map(axes.y);
      drawLine(
        on,
        [
          [x(i), from],
          [x(i), to],
        ],
        colour("estimate"),
      );
      for (const y of [from, to]) {
        drawLine(
          on,
          [
            [x(i) - radius, y],
            [x(i) + radius, y],
          ],
          colour("estimate"),
        );
      }
    }

    context.beginPath();
    context.arc(x(i), axes.y(t60), radius, 0, 2 * Math.PI);
    context.fillStyle = colour(both ? "estimate" : "page");
    context.fill();
    context.strokeStyle = colour("estimate");
    context.lineWidth = 2;
    context.stroke();

    const source = both
      ? ends.map((v) => formatT60(v)).join(" and ")
      : "one estimate only";

    return `${formatHz(b.hz)} ${formatT60(t60)} from ${source}`;
  });

  if (!found) {
    drawNote(on, axes, "No T60 in this channel");

    return `Reverberation time${ofChannel()}: none was found`;
  }

  return `Reverberation time per octave band${ofChannel()}: ${words.join("; ")}${truth ? "; and the true values" : ""}`;
}

/** The energy decay curve of the band that is chosen. */
function drawDecay(on) {
  const { colour } = on;
  const { seconds, decayStep, channels } = shown.plots.response;
  const axes = drawAxes(on, timeAxis(0, seconds), levelAxis(DECAY_FLOOR, 0));
  const curve = ({ decay }, name, style) =>
    drawLine(
      on,
      Array.from(decay[band()], (v, k) => [axes.x(k * decayStep), axes.y(v)]),
      colour(name),
      style,
    );
  const what = `Energy decay curve at ${formatHz(shown.bands[band()].hz)}${ofChannel()}`;

  if (channels[channel()].decay[band()].length === 0) {
    drawNote(on, axes, "No energy in this channel");

    return `${what}: no energy`;
  }

  inside(on, axes, () => {
    curve(channels[channel()], "estimate");
    if (shown.truth) {
      curve(shown.truth.channels[channel()], "truth", { dash: [6, 4] });
    }
  });

  return `${what}: ${shown.truth ? "estimate and truth" : "estimate"}`;
}

/** The level of the impulse response over time. */
function drawResponse(on) {
  const { colour } = on;
  const { seconds, levelStep, floor, channels } = shown.plots.response;
  const own = channels[channel()].levels;
  const all = [...channels, ...(shown.truth?.channels ?? [])];
  // A second channel can be louder than the first, which has 0 dB at its peak.
  const loudest = Math.max(0, ...all.map(({ levels }) => Math.max(...levels)));
  const axes = drawAxes(
    on,
    // The direct path stands clear of the axis.
    timeAxis(-0.02 * seconds, seconds),
    levelAxis(floor, loudest),
  );
  const what = `Level of the impulse response${ofChannel()}`;

  // A second channel that is silent, or nearly.
  if (own.every((level) => level <= floor)) {
    const least = `below \u2212${-floor} dB`;
    drawNote(on, axes, `This channel is ${least}`);

    return `${what}: ${least}`;
  }

  inside(on, axes, () => {
    drawArea(on, axes, own, levelStep, colour("estimate"));

    if (shown.truth) {
      const { levels } = shown.truth.channels[channel()];
      // Not along the axis, once it has fallen below it for good.
      const end = levels.findLastIndex((level) => level > floor) + 1;
      drawLine(
        on,
        Array.from(levels.subarray(0, end), (level, k) => [
          axes.x((k + 0.5) * levelStep),
          axes.y(level),
        ]),
        colour("truth"),
        { width: 1 },
      );
    }
  });

  return `${what}: ${shown.truth ? "estimate and truth" : "estimate"}`;
}

/** A waveform. Those of a split have the same axes. */
function drawWaveform(on, signal, colour) {
  const { seconds, peak } = shown.plots;
  const high = peak || 1;
  const axes = drawAxes(on, timeAxis(0, seconds), {
    low: -high,
    high,
    title: "Sample value",
    ticks: (length) => roundTicks(-high, high, length / 2.5),
  });
  drawWave(on, axes, signal, on.colour(colour));
}

/**
 * The ticks of a frequency axis of the given length: half the sample rate, and the
 * octaves from 63 Hz that find room below it.
 */
function octaveTicks(low, high, length) {
  const least = (1.3 / length) * Math.log(high / low);
  const ticks = [{ at: high, text: shortHz(high) }];
  let last = 0;

  for (const octave of Array.from({ length: 24 }, (_, k) => k - 4)) {
    const at = 1000 * 2 ** octave;
    if (Math.log(at / last) >= least && Math.log(high / at) >= least) {
      ticks.push({
        at,
        text: shortHz(octave === -4 ? LOWEST_TICK : Math.trunc(at)),
      });
      last = at;
    }
  }

  return ticks;
}

/** A spectrogram and the scale of its colours. Those of a split have both in common. */
function drawSpectrogram(on, { levels }) {
  const { context, em, colour, width } = on;
  const { seconds, grid } = shown.plots;
  const { columns, rows, step, low, high, range } = grid;
  const below = 3;
  const axes = drawAxes(
    on,
    timeAxis(0, seconds),
    {
      low,
      high,
      log: true,
      title: "Frequency in Hz",
      ticks: (length) => octaveTicks(low, high, length),
    },
    below,
  );
  const map = colourMap(colour("levels"));
  const { left, right, bottom } = axes;
  const cells = seconds / step;
  drawMatrix(on, axes, { levels, columns, rows, cells, low: -range }, map);

  const y = on.snap(bottom + 3.5 * em);
  const at = (level) => left + (1 + level / range) * (right - left);
  drawScale(on, map, { left, right, y, height: on.snap(0.75 * em) });
  context.fillStyle = colour("quiet");
  context.textAlign = "center";
  for (const tick of roundTicks(-range, 0, 4)) {
    const label = `${tick.text} dB`;
    const half = context.measureText(label).width / 2;
    context.fillText(label, Math.min(at(tick.at), width - half), y + 1.75 * em);
  }
}

const recorded = () => shown.plots.recording[channel()];

/** What is drawn on each canvas. A function returns the text for its canvas. */
const PLOTS = {
  "t60-plot": drawT60,
  "decay-plot": drawDecay,
  "response-plot": drawResponse,
  "recording-wave": (on) => {
    drawWaveform(on, recorded(), "quiet");

    return `Waveform of the recording${ofChannel()}`;
  },
  "direct-wave": (on) => {
    drawWaveform(on, shown.plots.direct, "estimate");

    return "Waveform of the direct sound";
  },
  "recording-spectrogram": (on) => {
    drawSpectrogram(on, recorded());

    return `Spectrogram of the recording${ofChannel()}`;
  },
  "direct-spectrogram": (on) => {
    drawSpectrogram(on, shown.plots.direct);

    return "Spectrogram of the direct sound";
  },
};

function draw(id) {
  if (!shown) return;

  // One that is hidden has no size, and may have no numbers either.
  const canvas = byId(id);
  const on = surface(canvas);
  if (on) canvas.setAttribute("aria-label", PLOTS[id](on));
}

const drawAll = () => Object.keys(PLOTS).forEach(draw);

/** Fills a select, and keeps what was chosen if it is there again. */
function setOptions(select, names, first) {
  const before = select.value;
  select.replaceChildren(...names.map((name) => new Option(name)));
  select.value = names.includes(before) ? before : first;
}

/** Shows the plots of what algoDeconvolve.split returned. */
export function showPlots(split) {
  shown = split;
  const has = {
    room: Boolean(split.plots.response),
    truth: Boolean(split.truth),
  };
  for (const element of document.querySelectorAll("[data-needs]")) {
    element.hidden = !has[element.dataset.needs];
  }

  const channels = split.plots.recording.map((_, c) => `Channel ${c + 1}`);
  byId("channel-control").hidden = channels.length === 1;
  setOptions(channelSelect, channels, channels[0]);

  const bands = split.bands.map(({ hz }) => formatHz(hz));
  setOptions(bandSelect, bands, bands.includes("1 kHz") ? "1 kHz" : bands[0]);

  drawAll();
}

export function hidePlots() {
  shown = undefined;
}

channelSelect.addEventListener("change", drawAll);
bandSelect.addEventListener("change", () => draw("decay-plot"));

// The width of the page, and the first time that a canvas is visible.
const sizes = new ResizeObserver((entries) => {
  for (const { target } of entries) if (isStale(target)) draw(target.id);
});
Object.keys(PLOTS).forEach((id) => sizes.observe(byId(id)));

matchMedia("(prefers-color-scheme: dark)").addEventListener("change", drawAll);

/** Draws again when the pixels of the screen change: by zoom, or on another screen. */
function watchPixels() {
  matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`).addEventListener(
    "change",
    () => {
      drawAll();
      watchPixels();
    },
    { once: true },
  );
}
watchPixels();
