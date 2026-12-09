// The one place component tests get their render helpers (#3443). Tests import
// from here, never from the library behind it, so the Solid 2 move (#2595) changes
// this file and not every test. src/testing-library-guard.test.ts enforces it.
export {
  render,
  renderHook,
  screen,
  fireEvent,
  waitFor,
  within,
  cleanup,
} from "@solidjs/testing-library";
