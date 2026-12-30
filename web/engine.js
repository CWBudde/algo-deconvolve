// Loads the WebAssembly module and calls it. See web/wasm/main.go for the
// functions. Nothing here touches the document.

const STOPPED = "The engine has stopped. Reload the page to start it again.";

let go;

/** Loads and starts the module. Rejects with a reason that can be shown. */
export async function load(url) {
  if (typeof WebAssembly !== "object" || typeof globalThis.Go !== "function") {
    throw new Error("WebAssembly or wasm_exec.js is missing.");
  }

  const response = await fetch(url);
  if (!response.ok) {
    throw new Error(`${url} could not be loaded (HTTP ${response.status}).`);
  }

  go = new globalThis.Go();
  const { instance } = await instantiate(response, go.importObject);

  // Runs the Go program up to the point where it waits for calls. The promise
  // settles only when the program ends.
  const ended = go.run(instance);
  if (!globalThis.algoDeconvolve) {
    await ended;
    throw new Error("The engine ended before it was ready.");
  }
}

/** Streaming needs the MIME type of WebAssembly, which not every server sends. */
async function instantiate(response, imports) {
  const type = response.headers.get("Content-Type") ?? "";
  if (type.startsWith("application/wasm")) {
    return WebAssembly.instantiateStreaming(response, imports);
  }

  return WebAssembly.instantiate(await response.arrayBuffer(), imports);
}

/**
 * Calls a function of the module and throws what it returns as { error }. After
 * an end of the Go program (see web/wasm/main.go) it says that it has stopped.
 */
export function call(name, ...args) {
  if (go.exited) {
    throw new Error(STOPPED);
  }

  const out = globalThis.algoDeconvolve[name](...args);
  if (go.exited || out === undefined) {
    throw new Error(STOPPED);
  }

  if (out.error !== undefined) {
    throw new Error(out.error);
  }

  return out;
}
