// A module worker that makes one call of the WebAssembly module (see engine.js). It
// receives { module, name, args } and sends { stage } for each stage as it starts,
// then { out } with what the function returned, or { stopped: true } if the Go
// program has ended.
//
// wasm_exec.js is a classic script, but all it does is to set the global Go, so that
// it can be imported as a module.
import "./wasm_exec.js";

async function call({ module, name, args }) {
  const go = new globalThis.Go();

  // Runs the Go program up to the point where it waits for calls. The promise that
  // run returns settles only when the program ends.
  go.run(await WebAssembly.instantiate(module, go.importObject));

  const out = globalThis.algoDeconvolve[name](...args, (stage) =>
    postMessage({ stage }),
  );
  if (go.exited || out === undefined) {
    throw new Error("the Go program has ended");
  }

  return out;
}

/** The buffers of all typed arrays in value, each once. */
function buffersOf(value) {
  if (ArrayBuffer.isView(value)) return [value.buffer];
  if (typeof value !== "object" || value === null) return [];

  return Object.values(value).flatMap(buffersOf);
}

addEventListener("message", async ({ data }) => {
  try {
    const out = await call(data);
    postMessage({ out }, buffersOf(out));
  } catch (error) {
    console.warn(`The engine has stopped: ${error}`);
    postMessage({ stopped: true });
  }
});
