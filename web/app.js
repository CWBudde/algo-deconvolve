import { call, load } from "./engine.js";
import { hideSplit, showSplit, showState } from "./view.js";

const button = document.getElementById("split");

let running = false;
// When the last split ended, on the clock of Event.timeStamp.
let ended = 0;

/**
 * Resolves after the browser has painted: an animation frame comes before the
 * paint, the task that it queues comes after it.
 */
const painted = () =>
  new Promise((resolve) => {
    requestAnimationFrame(() => setTimeout(resolve));
  });

async function splitExample(event) {
  // The page is blocked during a split, and the browser delivers a click that was
  // made meanwhile when it is over, with the time at which it was made. That
  // click must not start another split.
  if (running || event.timeStamp < ended) return;

  running = true;
  // Not disabled: that would take the focus away from the button.
  button.setAttribute("aria-disabled", "true");
  showState(
    "working",
    "Working. The page does not respond until the split is done.",
  );
  await painted();

  try {
    const started = performance.now();
    const split = call("split", call("example"));
    const seconds = (performance.now() - started) / 1000;

    showSplit(split);
    showState("done", `Done in ${seconds.toFixed(1)} s.`);
  } catch (error) {
    hideSplit();
    showState("error", `Error: ${error.message}`);
  } finally {
    ended = performance.now();
    running = false;
    button.removeAttribute("aria-disabled");
  }
}

try {
  await load("algo_deconvolve.wasm");
  button.addEventListener("click", splitExample);
  button.disabled = false;
  showState("ready", "Ready.");
} catch (error) {
  showState("error", `Error: ${error.message}`);
}
