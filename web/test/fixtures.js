import { test as base, expect } from "@playwright/test";

export { expect };

export const test = base.extend({
  /** The console errors of the page. A test that provokes one empties the array. */
  errors: [
    async ({ page }, use) => {
      const errors = [];
      page.on("console", (msg) => {
        if (msg.type() === "error") errors.push(msg.text());
      });
      page.on("pageerror", (error) => errors.push(String(error)));
      await use(errors);
      expect(errors).toEqual([]);
    },
    { auto: true },
  ],
});
