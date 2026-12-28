import { test as base, expect } from "@playwright/test";

// The test every spec that routes requests uses. A page can ask for a routed
// read again as its test ends, and a callback still waiting then fails the run
// with every test passed (#4121). So once the test is over, stop routing and
// wait for the callbacks already running. Waiting, not ignoring: a callback
// that fails for any other reason still fails the test. A test that holds a
// request unanswered on purpose answers or aborts it before it ends.
export const test = base.extend({
  page: async ({ page }, use) => {
    await use(page);
    await page.unrouteAll({ behavior: "wait" });
  },
});

export { expect };
