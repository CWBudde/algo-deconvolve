import { Cancelled, compile, example, split } from "./engine.js";
import { openRecording } from "./recording.js";
import { hidePlots, showPlots } from "./plots.js";
import {
  hideSplit,
  showElapsed,
  showRecording,
  showSplit,
  showState,
} from "./view.js";

const byId = (id) => document.getElementById(id);

const area = byId("drop");
const input = byId("file");
const builtInButton = byId("built-in");
const options = byId("options");
const dry = byId("dry");
const amount = byId("amount");
const splitButton = byId("split");
const cancelButton = byId("cancel");

const STAGES = {
  room: "Step 1 of 4: estimating the room, which takes most of the time.",
  split: "Step 2 of 4: splitting the recording.",
  files: "Step 3 of 4: writing the files.",
  plots: "Step 4 of 4: computing the plots.",
};

let module;
let builtIn;
let recording;
// The split that runs, if one does.
let job;
// Whether the page loads, opens a file or splits: it does one of them at a time.
let busy = true;

// The option that had the focus when the options were disabled.
let focused;

function setBusy(value) {
  busy = value;
  // Not disabled: that would take the focus away from the one that was used.
  for (const control of [input, splitButton, builtInButton]) {
    if (busy) control.setAttribute("aria-disabled", "true");
    else control.removeAttribute("aria-disabled");
  }
  area.toggleAttribute("data-busy", busy);

  if (busy && options.contains(document.activeElement)) {
    focused = document.activeElement;
  }
  options.disabled = busy;
  if (!busy) {
    // Unless the focus has gone to something else meanwhile.
    if (document.activeElement === document.body) focused?.focus();
    focused = undefined;
  }
}

function hideResult() {
  hideSplit();
  hidePlots();
}

/** Runs work alone. Whatever was shown before belongs to something else then. */
async function alone(text, work) {
  if (busy) return;

  setBusy(true);
  hideResult();
  showState("working", text);

  try {
    await work();
  } catch (error) {
    if (error instanceof Cancelled) {
      showState("ready", error.message);
    } else {
      showState("error", `Error: ${error.message}`);
    }
  } finally {
    setBusy(false);
  }
}

function select(selected) {
  recording = selected;
  showRecording(recording);
  showState("ready", "Ready.");
}

const open = (file) =>
  alone("Reading the file.", async () => select(await openRecording(file)));

const splitRecording = () =>
  alone("Starting.", async () => {
    const started = performance.now();
    const seconds = () => (performance.now() - started) / 1000;
    const clock = setInterval(() => showElapsed(seconds()), 1000);
    const chosen = { dry: dry.checked, amount: amount.valueAsNumber };

    try {
      job = split(module, recording, chosen, (stage) =>
        showState("working", STAGES[stage]),
      );
      cancelButton.removeAttribute("aria-disabled");

      const result = await job.result;
      showSplit(result, { dry: chosen.dry, stem: recording.stem });
      showPlots(result);
      showState("done", `Done in ${seconds().toFixed(1)} s.`);
    } finally {
      job = undefined;
      cancelButton.setAttribute("aria-disabled", "true");
      clearInterval(clock);
      showElapsed();
    }
  });

function showOptions() {
  amount.disabled = dry.checked;
  byId("amount-note").hidden = !dry.checked;
  // A description is read out even if it is hidden.
  if (dry.checked) amount.setAttribute("aria-describedby", "amount-note");
  else amount.removeAttribute("aria-describedby");
  byId("amount-value").textContent = amount.valueAsNumber.toFixed(2);
}

options.addEventListener("input", () => {
  showOptions();
  // The result is that of the old options.
  hideResult();
  showState("ready", "Ready.");
});

input.addEventListener("click", (event) => {
  if (busy) event.preventDefault();
});
input.addEventListener("change", () => {
  const [file] = input.files;
  if (file) open(file);
  // So that choosing the same file again is a change.
  input.value = "";
});
builtInButton.addEventListener("click", () => {
  if (busy) return;

  hideResult();
  select(builtIn);
});
splitButton.addEventListener("click", splitRecording);
cancelButton.addEventListener("click", () => job?.cancel());

// On the whole window, because a browser leaves the page for a file that is dropped
// where nobody takes it.
const holdsFiles = (event) => event.dataTransfer?.types.includes("Files");
const isTarget = (event) => !busy && area.contains(event.target);

for (const type of ["dragenter", "dragover"]) {
  window.addEventListener(type, (event) => {
    if (!holdsFiles(event)) return;

    event.preventDefault();
    event.dataTransfer.dropEffect = isTarget(event) ? "copy" : "none";
    area.toggleAttribute("data-over", isTarget(event));
  });
}
window.addEventListener("dragleave", () => area.removeAttribute("data-over"));
window.addEventListener("drop", (event) => {
  area.removeAttribute("data-over");
  if (!holdsFiles(event)) return;

  event.preventDefault();
  if (!isTarget(event)) return;

  const { files } = event.dataTransfer;
  if (files.length === 1) {
    open(files[0]);
  } else {
    hideResult();
    showState("error", "Error: Drop one file at a time.");
  }
});

try {
  module = await compile("algo_deconvolve.wasm");
  builtIn = {
    name: "Built-in recording",
    stem: "built-in",
    note: "Short noise bursts in a synthetic room.",
    ...(await example(module)),
  };
  for (const element of [input, builtInButton, splitButton]) {
    element.disabled = false;
  }
  showOptions();
  select(builtIn);
  setBusy(false);
} catch (error) {
  showState("error", `Error: ${error.message}`);
}
