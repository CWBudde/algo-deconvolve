import { defineConfig, devices } from "@playwright/test";

// A port of its own: the demos of the sibling repositories use 8787 and 8788.
const PORT = 8791;

export default defineConfig({
  testDir: ".",
  outputDir: "output",
  fullyParallel: true,
  // The longest test takes 9 s on a desktop.
  timeout: 90_000,
  forbidOnly: !!process.env.CI,
  reporter: "list",
  use: {
    baseURL: `http://127.0.0.1:${PORT}`,
    trace: "retain-on-failure",
    // No sound on the machine that runs the tests, and no need for a sound device.
    launchOptions: { args: ["--mute-audio", "--disable-audio-output"] },
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
  webServer: {
    command: `python3 -m http.server ${PORT} --bind 127.0.0.1 -d web`,
    url: `http://127.0.0.1:${PORT}/algo_deconvolve.wasm`,
    cwd: "../..",
    // Whatever answers on this port already is not this page.
    reuseExistingServer: false,
  },
});
