// Plays the signals of a comparison with Web Audio, one at a time and all on one time
// axis. The samples come from the engine. The only thing done to them here is one gain
// for all signals of the comparison (webdemo.Sound), and a short fade at a change.
//
// Every start gets an AudioContext of its own at the sample rate of the signals, so
// that the graph converts nothing, and it is closed when the playback pauses. So a
// context exists only between a click on Play and the end of the sound, and nothing of
// an old result can go on in it.
import { formatLength, formatRate } from "./view.js";

/**
 * How long a signal fades into another one or into silence, in seconds: too short for a
 * gap, long enough not to click. The fades are linear and add up to 1. That keeps the
 * level of signals that are alike, as those of a split are, and no sample exceeds the
 * larger of the two that it is made of.
 */
const FADE = 0.01;

/** How far ahead of the sound a change is scheduled, in seconds and in frames. */
const AHEAD = 0.04;
const AHEAD_FRAMES = 256;

/** How long the browser has to start a playback, in ms. */
const START_TIMEOUT = 3000;

/** How often the position on the page follows the playback, in ms. */
const TICK = 100;

/** The player that plays, if one does. There is never more than one. */
let playing;

/**
 * Makes a player of a button, a range input and two elements for text. It returns
 * { load, choose, unload }: load takes a comparison, { sampleRate, frames, gain }, whose
 * signals have at most so many frames, and choose the signal to play, a Float32Array.
 */
export function makePlayer({ button, position, time, message }) {
  const self = { load, choose, unload, pause };
  let sound;
  let signal;
  // The sample at which the playback goes on, while it does not run.
  let rest = 0;
  // The playback that runs, { context, voice, fadeEnd, started, timers }. Its voice
  // plays sample offset of its buffer at the given frame of the context.
  let run;
  // Whether the pointer holds the position.
  let held = false;

  const now = () => Math.round(run.context.currentTime * sound.sampleRate);

  /** The sample that is played at a frame of the context. */
  const sampleAt = (frame) =>
    Math.min(
      sound.frames,
      run.voice.offset + Math.max(0, frame - run.voice.frame),
    );

  /** The next frame for a change: ahead of the sound, and after the last fade. */
  const nextFrame = () =>
    Math.max(
      now() + Math.ceil(AHEAD * sound.sampleRate) + AHEAD_FRAMES,
      run.fadeEnd,
    );

  /**
   * Shows the position. aloud says that a screen reader is to be told, which would
   * read it out all the time otherwise.
   */
  function showPosition(aloud) {
    const at = (run ? sampleAt(now()) : rest) / sound.sampleRate;
    const text = `${formatLength(at)} of ${formatLength(sound.frames / sound.sampleRate)}`;
    if (!held) position.value = at;
    time.textContent = text;
    if (aloud) position.setAttribute("aria-valuetext", text);
  }

  function say(text) {
    message.textContent = text;
  }

  /** The chosen signal, with silence after it up to the end of the longest one. */
  function makeBuffer(context) {
    const buffer = context.createBuffer(1, sound.frames, sound.sampleRate);
    buffer.copyToChannel(signal, 0);

    return buffer;
  }

  /** Plays a buffer from a sample on, at a frame of the context. */
  function startVoice(context, buffer, offset, frame, fade) {
    const source = context.createBufferSource();
    const level = context.createGain();
    const at = frame / sound.sampleRate;
    source.buffer = buffer;
    source.connect(level).connect(context.destination);

    if (fade) {
      // Its value is 1 otherwise up to the time at, which can be one sample too long.
      level.gain.value = 0;
      level.gain.setValueAtTime(0, at);
      level.gain.linearRampToValueAtTime(sound.gain, at + FADE);
    } else {
      level.gain.value = sound.gain;
    }

    source.onended = finish;
    source.start(at, offset / sound.sampleRate);

    return { source, level, signal, buffer, offset, frame };
  }

  function stopVoice({ source, level }, frame) {
    const at = frame / sound.sampleRate;
    level.gain.setValueAtTime(sound.gain, at);
    level.gain.linearRampToValueAtTime(0, at + FADE);
    source.stop(at + FADE);
  }

  /** Goes on with the chosen signal: at the sample to, or where the playback is. */
  function change(to) {
    const { context, voice } = run;
    const buffer = voice.signal === signal ? voice.buffer : makeBuffer(context);
    // After the buffer, which takes a while for a long signal.
    const frame = nextFrame();
    const offset = Math.min(to ?? sampleAt(frame), sound.frames - 1);

    voice.source.onended = null;
    stopVoice(voice, frame);
    run.voice = startVoice(context, buffer, offset, frame, true);
    run.fadeEnd = frame + Math.ceil(FADE * sound.sampleRate);
  }

  function play() {
    playing?.pause();
    say("");
    if (rest >= sound.frames) rest = 0;

    let context;
    try {
      context = new AudioContext({ sampleRate: sound.sampleRate });
      const buffer = makeBuffer(context);
      // A beginning is played as it is. It would lose its attack in a fade.
      const voice = startVoice(context, buffer, rest, 0, rest > 0);
      run = {
        context,
        voice,
        fadeEnd: Math.ceil(FADE * sound.sampleRate),
        started: false,
      };
    } catch {
      context?.close();
      say(
        `This browser cannot play sound with a sample rate of ${formatRate(sound.sampleRate)}.`,
      );

      return;
    }

    playing = self;
    context.onstatechange = () => {
      if (context.state === "running") run.started = true;
      else if (run.started) halt("The browser has stopped the playback.");
    };
    run.clock = setInterval(() => showPosition(false), TICK);
    run.timeout = setTimeout(() => {
      if (!run.started) halt("The browser does not start the playback.");
    }, START_TIMEOUT);
    button.textContent = "Pause";
    // Some browsers start a context only by this. It fails if that is closed before.
    context.resume().catch(() => {});
  }

  /** Forgets the playback that runs. It goes on at the sample at. */
  function forget(at) {
    clearInterval(run.clock);
    clearTimeout(run.timeout);
    run.context.onstatechange = null;
    run.voice.source.onended = null;
    run = undefined;
    playing = undefined;
    rest = at;
    button.textContent = "Play";
    showPosition(true);
  }

  /** The end of the signals. */
  function finish() {
    run.context.close();
    forget(0);
  }

  function pause() {
    if (!run) return;

    const { context, voice } = run;
    if (context.state !== "running") {
      forget(sampleAt(now()));
      context.close();

      return;
    }

    const frame = nextFrame();
    stopVoice(voice, frame);
    forget(sampleAt(frame));
    voice.source.onended = () => context.close();
  }

  function halt(text) {
    pause();
    say(text);
  }

  function load(next, first) {
    unload();
    sound = next;
    signal = first;
    rest = 0;
    const length = sound.frames / sound.sampleRate;
    position.max = length;
    position.step = length < 2 ? 0.01 : 0.1;
    showPosition(true);
  }

  function choose(next) {
    signal = next;
    if (run && run.voice.signal !== signal) change();
  }

  /** Ends the playback and lets go of the signals. */
  function unload() {
    pause();
    say("");
    held = false;
    sound = undefined;
    signal = undefined;
  }

  button.addEventListener("click", () => (run ? pause() : play()));
  position.addEventListener("input", () => {
    const to = Math.min(
      Math.round(position.valueAsNumber * sound.sampleRate),
      sound.frames,
    );
    if (run) change(to);
    else rest = to;
    showPosition(true);
  });
  position.addEventListener("focus", () => showPosition(true));
  position.addEventListener("pointerdown", () => (held = true));
  for (const type of ["pointerup", "pointercancel"]) {
    window.addEventListener(type, () => (held = false));
  }

  return self;
}
