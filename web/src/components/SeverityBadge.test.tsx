import { describe, it, expect, vi, afterEach } from "vitest";
import { render } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import SeverityBadge from "./SeverityBadge";
import { MAJOR_LEVEL, SEEDED_LEVELS } from "../lib/testseverity";
import { serve } from "../testing/server";
import { tipOf } from "../test-tip";

// The severity chip renders the catalog's label in the catalog's color (#917),
// and a level name it cannot resolve as itself in the neutral chip.
// The catalog answers from the fake server; with loaded=false its read never
// answers, so the badge stays in its loading face.
async function mount(name: string, levels = SEEDED_LEVELS, loaded = true) {
  const server = serve({ "/severity-levels": loaded ? { severity_levels: levels } : () => new Promise(() => {}) });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <SeverityBadge name={name} />
    </QueryClientProvider>
  ));
  if (loaded) await server.settle();
  return r;
}

describe("SeverityBadge", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each([
    ["info", "Info", "badge-ghost"],
    ["warning", "Warning", "badge-warning"],
    ["average", "Average", "badge-average"],
    ["high", "High", "badge-error"],
    ["disaster", "Disaster", "badge-disaster"],
  ])("renders %s with its label and class", async (name, label, cls) => {
    const { getByText } = await mount(name);
    const el = getByText(label);
    expect(el.classList.contains(cls)).toBe(true);
    expect(el.dataset.severity).toBe(name);
  });

  it("says in its hint what the level does to its component", async () => {
    expect(await tipOf((await mount("high")).getByText("High"))).toMatch(/puts its component in outage/);
    expect(await tipOf((await mount("average")).getByText("Average"))).toMatch(/degrades its component/);
    expect(await tipOf((await mount("info")).getByText("Info"))).toMatch(/does not affect its component's health/);
  });

  it("renders an operator-defined level from the catalog alone", async () => {
    const el = (await mount("major", [...SEEDED_LEVELS, MAJOR_LEVEL])).getByText("Major");
    expect(el.classList.contains("badge-average")).toBe(true);
  });

  it("falls back to the raw name in the neutral chip while the levels load", async () => {
    const el = (await mount("high", SEEDED_LEVELS, false)).getByText("high");
    expect(el.classList.contains("badge-ghost")).toBe(true);
  });
});
