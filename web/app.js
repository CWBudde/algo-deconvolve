import { audition, Cancelled, compile, example, split } from "./engine.js";
import { openDry, openRecording } from "./recording.js";
import { hidePlots, showPlots } from "./plots.js";
import {
  hideAudition,
  hidePlayback,
  showAudition,
  showPlayback,
} from "./sound.js";
import {
  hideDry,
  hideSplit,
  showDry,
  showRecording,
  showSplit,
  stateLine,
} from "./view.js";

const byId = (id) => document.getElementById(id);

const area = byId("drop");
const input = byId("file");
const builtInButton = byId("built-in");
const options = byId("options");
const dry = byId("dry");
const amount = byId("amount");
const splitButton = byId("split");
const dryArea = byId("audition-open");
const dryInput = byId("audition-file");

// The two places of the page that start something: each has a line for its state, a
// button to cancel its job, and a result that a new start removes.
const main = {
  ...stateLine("state", "elapsed"),
  cancel: byId("cancel"),
  clear: hideResult,
};
const slot = {
  ...stateLine("audition-state", "audition-elapsed"),
  cancel: byId("audition-cancel"),
  clear: clearAudition,
};
const { showState } = main;

const STAGES = {
  room: "Step 1 of 4: estimating the room, which takes most of the time.",
  split: "Step 2 of 4: splitting the recording.",
  files: "Step 3 of 4: writing the files.",
  plots: "Step 4 of 4: computing the plots and the sound.",
};

let module;
let builtIn;
let recording;
// The room of the split that is shown, { sampleRate, channels }, if it has one.
let room;
// The split or the audition that runs, if one does.
let job;
// Whether the page loads, opens a file, splits or makes an audition: it does one of them
// at a time.
let busy = true;

// The option that had the focus when the options were disabled.
let focused;

function setBusy(value) {
  busy = value;
  // Not disabled: that would take the focus away from the one that was used.
  for (const control of [input, splitButton, builtInButton, dryInput]) {
    if (busy) control.setAttribute("aria-disabled", "true");
    else control.removeAttribute("aria-disabled");
  }
  area.toggleAttribute("data-busy", busy);
  dryArea.toggleAttribute("data-busy", busy);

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

function clearAudition() {
  hideAudition();
  hideDry();
  slot.showState("ready", "");
}

function hideResult() {
  room = undefined;
  hidePlayback();
  clearAudition();
  hideSplit();
  hidePlots();
}

/** Runs work alone. What its place showed before belongs to something else then. */
async function alone(place, text, work) {
  if (busy) return;

  setBusy(true);
  place.clear();
  place.showState("working", text);

  try {
    await work();
  } catch (error) {
    if (error instanceof Cancelled) {
      place.showState("ready", error.message);
    } else {
      place.showState("error", `Error: ${error.message}`);
    }
  } finally {
    setBusy(false);
  }
}

/**
 * Runs the job that start returns, with the time that it takes and its Cancel, and
 * hands the result to show.
 */
async function runJob(place, start, show) {
  const started = performance.now();
  const seconds = () => (performance.now() - started) / 1000;
  const clock = setInterval(() => place.showElapsed(seconds()), 1000);

  try {
    job = start();
    place.cancel.removeAttribute("aria-disabled");
    show(await job.result);
    place.showState("done", `Done in ${seconds().toFixed(1)} s.`);
  } finally {
    job = undefined;
    place.cancel.setAttribute("aria-disabled", "true");
    clearInterval(clock);
    place.showElapsed();
  }
}

function select(selected) {
  recording = selected;
  showRecording(recording);
  showState("ready", "Ready.");
}

const open = (file) =>
  alone(main, "Reading the file.", async () =>
    select(await openRecording(file)),
  );

const splitRecording = () =>
  alone(main, "Starting.", () => {
    const chosen = { dry: dry.checked, amount: amount.valueAsNumber };

    return runJob(
      main,
      () =>
        split(module, recording, chosen, (stage) =>
          showState("working", STAGES[stage]),
        ),
      (result) => {
        showSplit(result, { dry: chosen.dry, stem: recording.stem });
        // The plots fill the choice of the channel, which the sound follows.
        showPlots(result);
        showPlayback(recording, result);
        if (result.sound.inRoom) {
          room = { sampleRate: result.sampleRate, channels: result.ir };
        }
      },
    );
  });

const openAudition = (file) =>
  alone(slot, "Reading the file.", async () => {
    const opened = await openDry(file, room.sampleRate);
    slot.showState("working", "Putting the file into the room.");
    await runJob(
      slot,
      () => audition(module, opened, room),
      (result) => {
        showDry(opened);
        showAudition(result);
      },
    );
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

for (const [chooser, use] of [
  [input, open],
  [dryInput, openAudition],
]) {
  chooser.addEventListener("click", (event) => {
    if (busy) event.preventDefault();
  });
  chooser.addEventListener("change", () => {
    const [file] = chooser.files;
    if (file) use(file);
    // So that choosing the same file again is a change.
    chooser.value = "";
  });
}
builtInButton.addEventListener("click", () => {
  if (busy) return;

  hideResult();
  select(builtIn);
});
splitButton.addEventListener("click", splitRecording);
// Each is enabled only while a job of its place runs.
for (const { cancel } of [main, slot]) {
  cancel.addEventListener("click", () => {
    if (!cancel.hasAttribute("aria-disabled")) job?.cancel();
  });
}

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
