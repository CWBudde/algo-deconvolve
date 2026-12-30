import js from "@eslint/js";
import globals from "globals";

// Rules about the code only. Formatting is done by treefmt (treefmt.toml).
export default [
  {
    // Copied from GOROOT by web/build-wasm.sh, and written by Playwright.
    ignores: ["web/wasm_exec.js", "web/test/output/**"],
  },
  js.configs.recommended,
  {
    files: ["web/*.js"],
    languageOptions: { globals: globals.browser },
  },
  {
    // The functions handed to page.evaluate run in the browser.
    files: ["web/test/**/*.js", "eslint.config.js"],
    languageOptions: { globals: { ...globals.node, ...globals.browser } },
  },
  {
    rules: {
      eqeqeq: "error",
      "no-var": "error",
      "prefer-const": "error",
    },
  },
];
