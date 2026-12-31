// Runs the functions of the WebAssembly module (see web/wasm/main.go), each call in
// a worker of its own (worker.js). Nothing here touches the document.
//
// Go code that runs cannot be interrupted from outside, so a call is cancelled by
// ending its worker. With one worker per call, nothing of a call outlives it: no
// late result, no state of an engine that has stopped, and none of the memory, which
// a WebAssembly module can only grow. The module is compiled once.

/** What a cancelled call rejects with. */
export class Cancelled extends Error {}

/** Loads and compiles the module. Rejects with a reason that can be shown. */
export async function compile(url) {
  if (typeof WebAssembly !== "object" || typeof Worker !== "function") {
    throw new Error("This browser has no WebAssembly or no workers.");
  }

  const response = await fetch(url);
  if (!response.ok) {
    throw new Error(`${url} could not be loaded (HTTP ${response.status}).`);
  }

  // Streaming needs exactly the MIME type of WebAssembly, which not every server
  // sends.
  return response.headers.get("Content-Type") === "application/wasm"
    ? WebAssembly.compileStreaming(response)
    : WebAssembly.compile(await response.arrayBuffer());
}

/**
 * Starts a call and returns { result, cancel }. The promise result gives what the
 * function returns, and rejects with what it returns as { error }, with Cancelled
 * after cancel(), and with a reason that can be shown if the engine has stopped.
 * After that onStage is not called any more.
 */
function start(module, name, args, transfer, onStage) {
  const worker = new Worker(new URL("worker.js", import.meta.url), {
    type: "module",
  });
  let cancel;

  const result = new Promise((resolve, reject) => {
    // A message that is on its way already finds no receiver.
    const end = (settle, value) => {
      worker.onmessage = null;
      worker.onerror = null;
      worker.terminate();
      settle(value);
    };

    cancel = () => end(reject, new Cancelled("Cancelled."));
    worker.onerror = () =>
      end(reject, new Error("The engine could not be started."));
    worker.onmessage = ({ data }) => {
      if (data.stage !== undefined) {
        onStage(data.stage);
      } else if (data.stopped) {
        end(
          reject,
          new Error(
            `The engine has stopped, perhaps because the memory ran out. The next ${name} starts a new one.`,
          ),
        );
      } else if (data.out.error !== undefined) {
        end(reject, new Error(data.out.error));
      } else {
        end(resolve, data.out);
      }
    };
  });

  worker.postMessage({ module, name, args }, transfer);

  return { result, cancel };
}

/**
 * Returns the built-in recording, { sampleRate, channels, builtIn }. By builtIn the
 * engine knows that it has the true room to draw as well.
 */
export function example(module) {
  return start(module, "example", [], [], () => {}).result;
}

const copyOf = ({ sampleRate, channels, ...rest }) => ({
  sampleRate,
  channels: channels.map((x) => x.slice()),
  ...rest,
});
const buffersOf = ({ channels }) => channels.map((x) => x.buffer);

/**
 * Starts a split and returns { result, cancel }. onStage is called with "room",
 * "split", "files" and "plots" as these begin. The recording stays as it is: a copy goes to
 * the worker, so that it can be split again.
 */
export function split(
  module,
  { sampleRate, channels, builtIn = false },
  options,
  onStage,
) {
  const copy = copyOf({ sampleRate, channels, builtIn });

  return start(module, "split", [copy, options], buffersOf(copy), onStage);
}

/**
 * Starts an audition and returns { result, cancel }. It puts the first channel of file
 * into room, { sampleRate, channels } both, where the channels of room are the impulse
 * responses of a split. Both stay as they are.
 */
export function audition(module, { sampleRate, channels }, room) {
  const args = [{ sampleRate, channels: channels.slice(0, 1) }, room].map(
    copyOf,
  );

  return start(module, "audition", args, args.flatMap(buffersOf), () => {});
}
