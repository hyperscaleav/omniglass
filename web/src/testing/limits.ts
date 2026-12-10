// How long a test, and a wait inside it, may take (#3482). One place, so a busy
// machine does not fail a test that is right. A wait or a test that succeeds
// returns at once, so a big limit costs nothing when the machine is quiet. It
// only decides how long a test that is wrong takes to be called wrong.
//
// A wait in a test is the testing library's waitFor, findBy and waitForElementToBeRemoved.
// vitest.config.ts reads TEST_LIMIT_MS; src/testing/render.tsx reads WAIT_LIMIT_MS.
export const WAIT_LIMIT_MS = 5_000;
export const TEST_LIMIT_MS = 20_000;
