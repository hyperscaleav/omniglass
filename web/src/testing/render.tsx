// The one place component tests get their render helpers (#3443). Tests import
// from here, never from the library behind it, so the Solid 2 move (#2595) changes
// this file and not every test. src/testing-library-guard.test.ts enforces it.
import { configure } from "@solidjs/testing-library";
import { WAIT_LIMIT_MS } from "./limits";

// Every waitFor and findBy gets the one limit (#3482), not the library's 1 s.
// It is set here and not in src/test-setup.ts on purpose: the setup file must
// not import the library, or the library's own afterEach cleanup registers
// before the setup's and the two run in the other order (the URL reset must
// run after the unmount, see test-setup.ts).
configure({ asyncUtilTimeout: WAIT_LIMIT_MS });

export {
  render,
  renderHook,
  screen,
  fireEvent,
  waitFor,
  within,
  cleanup,
  getConfig,
} from "@solidjs/testing-library";
