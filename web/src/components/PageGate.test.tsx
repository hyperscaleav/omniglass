import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen, waitFor } from "../testing/render";
import { query } from "@solidjs/router";
import PageGate from "./PageGate";
import { deniedError } from "../api/client";
import { queryRetry } from "../lib/queryDefaults";
import { useRead, type Retry } from "../lib/read";

afterEach(cleanup);

// The retry policy is the one the app installs (lib/queryDefaults): a 403 must
// settle at once, an ordinary failure after its retries. A read tries again
// after a second at the soonest, so a test of an ordinary failure turns the
// retries off to settle inside the test.
function mount(fn: () => Promise<unknown>, retry: Retry = queryRetry) {
  const pageQuery = query(fn, "page");
  function Page() {
    const q = useRead(pageQuery, undefined, { retry });
    return (
      <PageGate query={q} section="Settings" needs={["settings:read"]}>
        <p>page body</p>
      </PageGate>
    );
  }
  return render(() => <Page />);
}

describe("PageGate", () => {
  it("shows the denied face on a 403 and never leaves a spinner (#2442)", async () => {
    let calls = 0;
    mount(async () => {
      calls++;
      throw deniedError({ title: "Forbidden", status: 403, detail: "forbidden" });
    }); // the app's real backoff (1s, 2s, 4s): a retried 403 would hold the spinner for seconds
    expect(await screen.findByText("You do not have access to Settings", {}, { timeout: 500 })).toBeTruthy();
    expect(document.querySelector(".loading")).toBeNull();
    expect(screen.queryByText("page body")).toBeNull();
    expect(screen.queryByRole("button", { name: /retry/i })).toBeNull();
    expect(calls).toBe(1); // a refusal is not retried
  });

  it("holds a spinner while the first read is in flight", async () => {
    mount(() => new Promise(() => {}), false);
    expect(await screen.findByTestId("page-pending")).toBeTruthy();
  });

  it("renders the page once the read lands", async () => {
    mount(async () => ({ ok: true }), false);
    expect(await screen.findByText("page body")).toBeTruthy();
  });

  it("offers Retry on an ordinary failure, not the denied face", async () => {
    mount(async () => {
      throw new Error("boom");
    }, false);
    expect(await screen.findByRole("button", { name: /retry/i })).toBeTruthy();
    await waitFor(() => expect(screen.queryByText(/do not have access/i)).toBeNull());
  });
});

// The regression this bug started from: with the library default (retry 3) a 403
// is retried through its backoff and the page stays pending. Kept as a test of the
// test: the old policy must NOT satisfy the assertion above.
describe("PageGate under the old retry policy", () => {
  it("leaves the spinner up through the backoff, which is the bug", async () => {
    mount(async () => {
      throw deniedError({ status: 403 });
    }, 3);
    await new Promise((r) => setTimeout(r, 300));
    expect(screen.queryByText("You do not have access to Settings")).toBeNull();
    expect(screen.getByTestId("page-pending")).toBeTruthy();
  });
});
