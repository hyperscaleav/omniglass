import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, waitFor } from "../testing/render";
import { createSignal } from "solid-js";
import { PREVIEW_PAUSE_MS, useLivePreview } from "./CorrelationPreview";
import { previewCorrelationRule } from "../lib/correlation_rules";
import type { PreviewCorrelationRuleInputBody } from "../api/api.gen";

vi.mock("../lib/correlation_rules", async (actual) => ({ ...(await actual<object>()), previewCorrelationRule: vi.fn() }));

// Each request is held until the test answers it.
const held: { body: PreviewCorrelationRuleInputBody; answer: (mark: string) => void }[] = [];
const pause = () => new Promise((r) => setTimeout(r, PREVIEW_PAUSE_MS + 100));
const body = (name: string, when?: string) => ({ name, when }) as unknown as PreviewCorrelationRuleInputBody;

describe("the preview that follows the form", () => {
  beforeEach(() => {
    held.length = 0;
    vi.mocked(previewCorrelationRule).mockImplementation((b) => new Promise((resolve) => held.push({ body: b as PreviewCorrelationRuleInputBody, answer: (mark) => resolve({ preview: mark } as never) })));
  });

  const mount = () => {
    const [q, setQ] = createSignal(body("a"));
    let live!: ReturnType<typeof useLivePreview>["live"];
    render(() => {
      live = useLivePreview(q).live;
      return null;
    });
    return { setQ, live: () => live() };
  };

  it("has one request out at a time, and an older answer never stands for a newer question", async () => {
    const { setQ, live } = mount();
    await pause();
    expect(held.map((h) => h.body.name)).toEqual(["a"]);
    setQ(body("b"));
    await pause();
    setQ(body("c"));
    await pause();
    // Neither goes out while the first is still unanswered.
    expect(held.length).toBe(1);
    held[0]!.answer("old");
    await waitFor(() => expect(held.length).toBe(2));
    expect(live().state).toBe("asking");
    expect(live().answer).toBeUndefined();
    // Only the newest is asked; the one in between is skipped.
    expect(held[1]!.body.name).toBe("c");
    held[1]!.answer("new");
    await waitFor(() => expect(live().answer?.preview).toBe("new"));
    expect(held.length).toBe(2);
  }, 10_000);

  it("asks without the expression only once the first answer is in", async () => {
    const { setQ, live } = mount();
    setQ(body("a", "x"));
    await pause();
    expect(held.length).toBe(1);
    held[0]!.answer("with");
    await waitFor(() => expect(held.length).toBe(2));
    expect(held[1]!.body.when).toBeUndefined();
    held[1]!.answer("without");
    await waitFor(() => expect(live().without?.preview).toBe("without"));
  }, 10_000);
});
