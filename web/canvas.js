// Draws axes and marks on a canvas. Nothing here knows what a plot shows: that is
// plots.js.

/** The number with a real minus sign, for a tick. */
const text = (x) => String(x).replaceAll("-", "\u2212");

/**
 * Returns at most count + 1 round values from low to high, steps of 1, 2 or 5 times
 * a power of ten, as ticks { at, text }.
 */
export function roundTicks(low, high, count) {
  const least = (high - low) / Math.max(1, count);
  const power = 10 ** Math.floor(Math.log10(least));
  const step = [1, 2, 5, 10].find((m) => m * power >= least * 0.999999) * power;
  const ticks = [];

  for (
    let k = Math.ceil(low / step - 1e-9);
    k * step <= high + 1e-9 * step;
    k += 1
  ) {
    // Not 0.30000000000000004.
    const at = Number((k * step).toPrecision(12));
    ticks.push({ at, text: text(at) });
  }

  return ticks;
}

/** A frequency as short as a tick needs it: 125, 2k, 22.05k. */
export const shortHz = (hz) => (hz < 1000 ? `${hz}` : `${hz / 1000}k`);

/**
 * Sets the canvas to the pixels of the screen, empties it and returns what the
 * functions below draw with, in units of CSS pixels. Returns undefined for a canvas
 * that has no size, because it is hidden.
 */
export function surface(canvas) {
  const { width, height } = canvas.getBoundingClientRect();
  if (width === 0 || height === 0) return undefined;

  const ratio = window.devicePixelRatio;
  canvas.width = Math.round(width * ratio);
  canvas.height = Math.round(height * ratio);

  const style = getComputedStyle(canvas);
  const context = canvas.getContext("2d");
  context.scale(ratio, ratio);
  context.font = `${style.fontSize} ${style.fontFamily}`;

  return {
    context,
    width,
    height,
    ratio,
    em: parseFloat(style.fontSize),
    /** The value of a variable of styles.css. */
    colour: (name) => style.getPropertyValue(`--${name}`).trim(),
    /** The nearest edge of a pixel of the screen. */
    snap: (v) => Math.round(v * ratio) / ratio,
  };
}

/** Whether the canvas has other pixels than its size and the screen ask for. */
export function isStale(canvas) {
  const { width, height } = canvas.getBoundingClientRect();
  const ratio = window.devicePixelRatio;

  return (
    canvas.width !== Math.round(width * ratio) ||
    canvas.height !== Math.round(height * ratio)
  );
}

/** Draws a line with sharp edges, one CSS pixel wide, along x or along y. */
function hairline({ context, ratio, snap, colour }, x, y, width, height) {
  // Also where a pixel of the screen is more than one of CSS.
  const thin = Math.max(1 / ratio, snap(1));
  context.fillStyle = colour("line");
  context.fillRect(snap(x), snap(y), snap(width) || thin, snap(height) || thin);
}

/**
 * Draws the axes and returns { x, y, left, right, top, bottom }: x and y turn a value
 * into a position, and the others are the edges of the area between the axes. An axis
 * is { low, high, title, log, ticks }, where ticks is a function of the length of the
 * axis in em. below leaves room under the axes, in em.
 */
export function drawAxes(on, xAxis, yAxis, below = 0) {
  const { context, width, height, em, snap, colour } = on;
  const top = snap(2 * em);
  const bottom = snap(height - (3 + below) * em);
  const yTicks = yAxis.ticks((bottom - top) / em);
  const widest = Math.max(
    ...yTicks.map((tick) => context.measureText(tick.text).width),
  );
  const left = snap(Math.max(2 * em, widest + 0.75 * em));
  const right = snap(width - 1.25 * em);
  const xTicks = xAxis.ticks((right - left) / em);

  const position = ({ low, high, log }, from, to) => {
    const f = log ? Math.log : (v) => v;

    return (v) => from + ((f(v) - f(low)) / (f(high) - f(low))) * (to - from);
  };
  const x = position(xAxis, left, right);
  const y = position(yAxis, bottom, top);

  context.textBaseline = "middle";
  context.textAlign = "right";
  for (const tick of yTicks) {
    hairline(on, left - 0.3 * em, y(tick.at), right - left + 0.3 * em, 0);
    context.fillStyle = colour("quiet");
    context.fillText(tick.text, left - 0.5 * em, y(tick.at));
  }

  context.textAlign = "center";
  for (const tick of xTicks) {
    hairline(on, x(tick.at), bottom, 0, 0.3 * em);
    context.fillStyle = colour("quiet");
    context.fillText(tick.text, x(tick.at), bottom + em);
  }
  hairline(on, left, bottom, right - left, 0);

  context.fillStyle = colour("quiet");
  context.textAlign = "left";
  context.fillText(yAxis.title, 0, 0.75 * em);
  context.textAlign = "right";
  context.fillText(xAxis.title, right, bottom + 2.25 * em);

  return { x, y, left, right, top, bottom };
}

/** Runs draw with everything outside the axes cut off. */
export function inside({ context }, { left, right, top, bottom }, draw) {
  context.save();
  context.beginPath();
  context.rect(left, top, right - left, bottom - top);
  context.clip();
  draw();
  context.restore();
}

/** Draws a line through points [x, y]. */
export function drawLine(
  { context },
  points,
  colour,
  { width = 2, dash = [] } = {},
) {
  context.beginPath();
  points.forEach(([x, y]) => context.lineTo(x, y));
  context.strokeStyle = colour;
  context.lineWidth = width;
  context.lineJoin = "round";
  context.setLineDash(dash);
  context.stroke();
  context.setLineDash([]);
}

/** Writes a text in the middle of the area between the axes. */
export function drawNote(
  { context, colour },
  { left, right, top, bottom },
  note,
) {
  context.fillStyle = colour("quiet");
  context.textAlign = "center";
  context.textBaseline = "middle";
  context.fillText(note, (left + right) / 2, (top + bottom) / 2);
}

/**
 * Draws a waveform from the smallest and the largest value of columns of equal width.
 * Where a pixel holds more than one column it shows the extremes of all of them.
 */
export function drawWave({ context, ratio }, axes, { min, max }, colour) {
  const { left, right, y } = axes;
  const pixels = Math.round((right - left) * ratio);
  context.fillStyle = colour;

  for (let p = 0; p < pixels; p += 1) {
    const from = Math.floor((p * min.length) / pixels);
    const to = Math.max(from + 1, Math.ceil(((p + 1) * min.length) / pixels));
    const high = y(Math.max(...max.subarray(from, to)));
    const low = y(Math.min(...min.subarray(from, to)));
    // Silence is a line of one pixel.
    context.fillRect(
      left + p / ratio,
      high,
      1 / ratio,
      Math.max(1 / ratio, low - high),
    );
  }
}

/** Returns 256 colours [r, g, b] through the stops, a list of #rrggbb. */
export function colourMap(stops) {
  const parts = stops
    .split(",")
    .map((stop) => stop.match(/[\da-f]{2}/gi).map((v) => parseInt(v, 16)));

  return Array.from({ length: 256 }, (_, i) => {
    const at = (i / 255) * (parts.length - 1);
    const k = Math.min(Math.floor(at), parts.length - 2);

    return parts[k].map((v, j) => v + (at - k) * (parts[k + 1][j] - v));
  });
}

/**
 * Returns the first value that pixel i of n covers and the one after the last, of count
 * values of which all fit the pixels: a last one can stand for less than the others. If
 * the pixels are fewer than the values, every value belongs to one pixel.
 */
function covered(i, n, all, count) {
  const from = Math.min(Math.floor((i * all) / n + 1e-9), count - 1);
  const end = i === n - 1 ? count : Math.floor(((i + 1) * all) / n + 1e-9);

  return [from, Math.min(Math.max(from + 1, end), count)];
}

/**
 * Fills the area under levels from the lower axis up. Level k stands for the time from
 * k · step to (k + 1) · step. A pixel shows the highest level that it covers.
 */
export function drawArea({ context, ratio }, axes, levels, step, colour) {
  const from = Math.round(axes.x(0) * ratio);
  const pixels = Math.round(axes.x(levels.length * step) * ratio) - from;
  context.fillStyle = colour;

  for (let p = 0; p < pixels; p += 1) {
    const part = levels.subarray(
      ...covered(p, pixels, levels.length, levels.length),
    );
    const top = axes.y(Math.max(...part));
    context.fillRect((from + p) / ratio, top, 1 / ratio, axes.bottom - top);
  }
}

/** The colour of a level from low to 0. */
const colourOf = (map, level, low) => map[Math.round(255 * (1 - level / low))];

/**
 * Fills the area between the axes with a matrix of levels from low to 0, whose element
 * column · rows + row has row 0 at the bottom. cells is the number of columns that fit
 * the area, which need not be whole. A pixel shows the highest level of the cells that
 * it covers and nothing between two cells, so that each colour is one of the map.
 */
export function drawMatrix({ context, ratio }, axes, matrix, map) {
  const { levels, columns, rows, cells, low } = matrix;
  const { left, right, top, bottom } = axes;
  const width = Math.round((right - left) * ratio);
  const height = Math.round((bottom - top) * ratio);
  const image = new ImageData(width, height);

  const parts = Array.from({ length: height }, (_, y) =>
    covered(height - 1 - y, height, rows, rows),
  );

  for (let x = 0; x < width; x += 1) {
    const [first, end] = covered(x, width, cells, columns);

    parts.forEach(([from, to], y) => {
      let level = low;
      for (let column = first; column < end; column += 1) {
        for (let row = from; row < to; row += 1) {
          level = Math.max(level, levels[column * rows + row]);
        }
      }
      image.data.set(colourOf(map, level, low), 4 * (y * width + x));
      image.data[4 * (y * width + x) + 3] = 255;
    });
  }

  // In pixels of the screen, whatever the scale of the context.
  context.putImageData(
    image,
    Math.round(left * ratio),
    Math.round(top * ratio),
  );
}

/** Draws the scale of a colour map from left to right in a frame. */
export function drawScale(
  { context, ratio, colour },
  map,
  { left, right, y, height },
) {
  const pixels = Math.round((right - left) * ratio);

  for (let p = 0; p < pixels; p += 1) {
    const [r, g, b] = colourOf(map, (p + 0.5) / pixels - 1, -1);
    context.fillStyle = `rgb(${r} ${g} ${b})`;
    context.fillRect(left + p / ratio, y, 1 / ratio, height);
  }

  context.strokeStyle = colour("line");
  context.lineWidth = 1;
  context.strokeRect(left, y, right - left, height);
}
