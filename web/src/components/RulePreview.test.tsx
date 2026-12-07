import { describe, it, expect } from "vitest";
import { render, screen, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { PreviewAnswerView } from "./RulePreview";
import { fromEventPreview } from "../lib/rule_preview";
import type { PreviewEventOwnerBody } from "../api/api.gen";

// The one preview (#3329): a note many rows share is said once, as one line
// under the totals, and each row carries only what is particular to it.

const owner = (name: string, o: Partial<PreviewEventOwnerBody> = {}): PreviewEventOwnerBody => ({
  owner: name, owner_id: `id-${name}`, evaluated: true, edges: [], in_force: [], state_unknown: [{}], ...o,
});

describe("PreviewAnswerView", () => {
  it("keeps each reading of a line whole, wrapping between readings", () => {
    const answer = { summary: "s", cap: null, notes: [], shared: [], owners: [{ owner: "room-1", href: "/systems/r1", outcome: "would fire", tone: "fire" as const,
      lines: [{ text: "display: proj-1", stacked: true, parts: ["power-state = on", "video-input = hdmi1"] }] }] };
    render(() => <Router><Route path="*" component={() => <PreviewAnswerView answer={answer} />} /></Router>);
    const parts = screen.getAllByTestId("preview-part");
    expect(parts.map((e) => e.textContent)).toEqual(["power-state = on", "video-input = hdmi1"]);
    for (const e of parts) expect(e).toHaveClass("whitespace-nowrap");
  });

  it("says a note many rows share once under the totals, not on every row", () => {
    const owners = Array.from({ length: 12 }, (_, i) => owner(`display-${i + 1}`));
    owners.push(owner("display-13", { state_unknown: [], edges: [{ kind: "fire", at: "2026-12-06T10:00:00Z" }] }));
    const answer = fromEventPreview({ owners_judged: 13, owners_total: 13, owner_cap: 200, truncated: false, owners }, { reads: "endpoint-reachable snmp" });
    render(() => <Router><Route path="*" component={() => <PreviewAnswerView answer={answer} />} /></Router>);
    const shared = screen.getAllByTestId("preview-shared");
    expect(shared).toHaveLength(1);
    expect(shared[0]).toHaveTextContent("12 series had no sample before the window, so their first reading set their state.");
    const rows = screen.getAllByTestId("preview-owner");
    expect(rows).toHaveLength(13);
    expect(screen.queryByText(/started unknown/)).toBeNull();
    // The firing row keeps its own edge.
    expect(within(rows[0]).getByTestId("preview-line")).toHaveTextContent("endpoint-reachable snmp");
    for (const r of rows.slice(1)) expect(within(r).queryAllByTestId("preview-line")).toHaveLength(0);
  });
});
