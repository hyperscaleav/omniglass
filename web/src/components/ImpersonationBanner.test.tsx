import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { cleanup, fireEvent, render, screen, waitFor } from "../testing/render";

const h = vi.hoisted(() => ({ stop: vi.fn(), acting: null as unknown, ended: null as unknown, dismiss: () => {} }));
vi.mock("../lib/impersonation", () => ({
  actingAs: () => h.acting,
  endedAs: () => (h.ended as (() => unknown) | null)?.() ?? null,
  dismissEnded: () => h.dismiss(),
  stopImpersonating: h.stop,
}));

import ImpersonationBanner from "./ImpersonationBanner";
import { Toaster } from "./ui/Toast";
import { clearToasts } from "../lib/toast";

beforeEach(() => { h.acting = null; h.ended = null; h.stop.mockReset(); });
afterEach(() => { clearToasts(); cleanup(); });

describe("the impersonation strip", () => {
  it("says when Stop did not work, and stays", async () => {
    h.acting = { target: "alice", mode: "view_as" };
    h.stop.mockResolvedValue({ ok: false, message: "The session may still be open. Try again." });
    const { getByText, getByTestId } = render(() => <><ImpersonationBanner /><Toaster /></>);
    fireEvent.click(getByText("Stop"));
    expect(await screen.findByText("The session may still be open. Try again.")).toBeTruthy();
    expect(getByTestId("impersonation-banner")).toBeTruthy();
  });

  it.each([
    ["view_as", "Viewing as alice has ended. You are back in your own view."],
    ["act_as", "Acting as alice has ended. You are back in your own view. Anything you had not saved was not sent."],
  ])("says when a %s session ended, until dismissed", async (mode, words) => {
    const [ended, setEnded] = createSignal<unknown>({ target: "alice", mode });
    h.ended = ended;
    h.dismiss = () => setEnded(null);
    const { getByTestId, queryByTestId, getByText } = render(() => <ImpersonationBanner />);
    expect(getByTestId("impersonation-ended").querySelector("span")!.textContent!.trim()).toBe(words);
    fireEvent.click(getByText("Dismiss"));
    await waitFor(() => expect(queryByTestId("impersonation-ended")).toBeNull());
  });
});
