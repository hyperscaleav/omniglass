import { defineConfig, configDefaults } from "vitest/config";
import solid from "@solidjs/vite-plugin";
import { TEST_LIMIT_MS } from "./src/testing/limits";

// jsdom so component tests can render; the data-layer tests need only the
// happy-dom-free environment for fetch mocking. The browser e2e (Playwright) lives
// under e2e/ and is excluded here; it runs via `make test-e2e`.
export default defineConfig({
  plugins: [solid()],
  test: {
    // jsdom is pinned at 31.0.1 in package.json (which cannot hold comments).
    // From jsdom 31.1, once an element is focused, later requestAnimationFrame
    // callbacks in the same test file never run. The focus trap waits two
    // frames, so the Select and ModalDialog focus tests fail. Real browsers are
    // fine. Unpin when jsdom fixes it.
    environment: "jsdom",
    globals: true,
    testTimeout: TEST_LIMIT_MS,
    setupFiles: ["./src/test-setup.ts"],
    exclude: [...configDefaults.exclude, "e2e/**"],
  },
  resolve: { conditions: ["development", "browser"] },
});
