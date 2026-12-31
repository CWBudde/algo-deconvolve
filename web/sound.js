// The two comparisons that can be heard: a recording with its split, and a dry file with
// the same file in the room. Each has a group of radio buttons for its signals and a
// player, and both follow the channel that is chosen for the plots.
import { makePlayer } from "./player.js";
import { formatLowering } from "./view.js";

const byId = (id) => document.getElementById(id);

const channelSelect = byId("channel");

/**
 * Makes a comparison of the elements whose ids begin with name. show takes
 * { sampleRate, gain, channels }, where channels holds an object per channel with
 * the signal, a Float32Array, for the value of each radio button. A button without a
 * signal cannot be chosen.
 */
function makeComparison(name) {
  const part = (id) => byId(`${name}-${id}`);
  const radios = [...part("signals").querySelectorAll("input")];
  const player = makePlayer({
    button: part("play"),
    position: part("position"),
    time: part("time"),
    message: part("message"),
  });
  let channels;

  /** Returns the signal that is chosen, the first one if that has none. */
  function chosen() {
    const signals = channels[channelSelect.selectedIndex];
    for (const radio of radios) radio.disabled = !signals[radio.value];

    let radio = radios.find(({ checked }) => checked);
    if (radio.disabled) {
      [radio] = radios;
      radio.checked = true;
    }

    return signals[radio.value];
  }

  const follow = () => {
    if (channels) player.choose(chosen());
  };
  part("signals").addEventListener("change", follow);
  channelSelect.addEventListener("change", follow);

  return {
    show({ sampleRate, gain, channels: next }) {
      channels = next;
      radios[0].checked = true;
      // Over all signals and channels, so that a position is the same in each.
      const frames = Math.max(
        ...channels.flatMap((signals) =>
          Object.values(signals).map((x) => x.length),
        ),
      );
      player.load({ sampleRate, frames, gain }, chosen());

      const several = Object.keys(channels[0]).length > 1;
      part("gain").hidden = gain === 1;
      part("gain").textContent =
        gain === 1 ? "" : formatLowering(gain, several);
    },
    hide() {
      channels = undefined;
      player.unload();
    },
  };
}

const playback = makeComparison("playback");
const audition = makeComparison("audition");

/** Whether the split has a second channel, for which nothing "was removed". */
let second = false;

const explainChannel = () => {
  const explained = second && channelSelect.selectedIndex === 1;
  byId("no-removed").hidden = !explained;
  // A description is read out even if it is hidden.
  byId("removed").setAttribute(
    "aria-describedby",
    explained ? "about-removed no-removed" : "about-removed",
  );
};
channelSelect.addEventListener("change", explainChannel);

/** Offers a recording and what algoDeconvolve.split returned for it. */
export function showPlayback(recording, { direct, sound }) {
  const { inRoom, removed, gain } = sound;
  playback.show({
    sampleRate: recording.sampleRate,
    gain,
    channels: recording.channels.map((x, c) => ({
      recording: x,
      ...(inRoom && { direct, room: inRoom[c] }),
      ...(inRoom && c === 0 && { removed }),
    })),
  });
  second = Boolean(inRoom) && recording.channels.length === 2;
  explainChannel();
}

export function hidePlayback() {
  playback.hide();
}

/** Offers what algoDeconvolve.audition returned. */
export function showAudition({ sampleRate, dry, inRoom, gain }) {
  audition.show({
    sampleRate,
    gain,
    channels: inRoom.map((room) => ({ dry, room })),
  });
}

export function hideAudition() {
  audition.hide();
}
