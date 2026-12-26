import { describe, it, expect, afterEach } from "vitest";
import { render, screen, cleanup, within, fireEvent } from "../testing/render";
import OmnibotStep, { STEP_RENDERERS } from "./OmnibotStep";
import type { Step } from "../lib/assistant";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";
import type { Me } from "../lib/auth";

// A step card is one tool call omnibot made (#1167): the tool, what it was
// asked, and what came back. A tool with a renderer shows its result the way
// the console shows that thing elsewhere; any other tool, or a result its
// renderer cannot read, falls back to the generic card, so a new tool is never
// a blank.

afterEach(cleanup);

function show(step: Step, waiting = false) {
  return render(() => (
    <OmnibotStep step={step} waiting={waiting} />
  ));
}

const step = (tool: string, args: Record<string, unknown>, result?: unknown): Step => ({
  kind: "step",
  id: "c1",
  tool,
  args,
  result: result === undefined ? undefined : typeof result === "string" ? result : JSON.stringify(result),
});

describe("the generic step card", () => {
  it("names the tool, lists its arguments, and keeps the raw result to hand", () => {
    show(step("list-alarms", { component: "amp-9", limit: 5 }, { alarms: [] }));
    const card = screen.getByTestId("omnibot-step");
    expect(within(card).getByText("list-alarms")).toBeTruthy();
    expect(within(card).getByText("component")).toBeTruthy();
    expect(within(card).getByText("amp-9")).toBeTruthy();
    expect(within(card).getByText("5")).toBeTruthy();
    expect(within(card).getByTestId("omnibot-step-raw").textContent).toContain('"alarms": []');
  });

  it("says it is running until a result arrives", () => {
    show(step("list-alarms", {}));
    expect(screen.getByText("Running")).toBeTruthy();
  });

  it("says a call the person is asked about waits for them, not that it runs", () => {
    show(step("set-component-tag", { key: "asset-id" }), true);
    expect(screen.getByText("Waiting for you")).toBeTruthy();
    expect(screen.queryByText("Running")).toBeNull();
  });

  it("marks a declined call and shows no result", () => {
    show({ ...step("delete-component", { name: "amp-9" }), decision: "declined" });
    expect(screen.getByText("Declined")).toBeTruthy();
    expect(screen.queryByText("Running")).toBeNull();
  });

  it("marks an approved call", () => {
    show({ ...step("create-component", { name: "amp-9" }, { name: "amp-9" }), decision: "approved" });
    expect(screen.getByText("Approved")).toBeTruthy();
  });
});

describe("the tool renderers", () => {
  it("registers the component reads and reachability", () => {
    expect(Object.keys(STEP_RENDERERS).sort()).toEqual(["get-component", "get-component-reachability", "list-components"]);
  });

  it("shows a component read as a link to its page", () => {
    show(step("get-component", { name: "amp-9" }, { id: uuidFor("amp-9"), name: "amp-9", label: "Lobby amp", product: "xpa-2" }));
    const link = screen.getByRole("link", { name: "Lobby amp" });
    expect(link.getAttribute("href")).toBe(`/components/${uuidFor("amp-9")}`);
    expect(link.parentElement?.textContent).toContain("amp-9");
  });

  it("lists components as links", () => {
    show(step("list-components", {}, { components: [{ id: uuidFor("amp-1"), name: "amp-1" }, { id: uuidFor("amp-2"), name: "amp-2", label: "Amp two" }] }));
    expect(screen.getByRole("link", { name: "amp-1" }).getAttribute("href")).toBe(`/components/${uuidFor("amp-1")}`);
    expect(screen.getByRole("link", { name: "Amp two" }).getAttribute("href")).toBe(`/components/${uuidFor("amp-2")}`);
  });

  it("caps a long list behind a Show all control", () => {
    const components = Array.from({ length: 200 }, (_, i) => ({ id: uuidFor(`tp-${i}`), name: `tp-${i}`, label: "Touch Panel 1" }));
    show(step("list-components", {}, { components }));
    expect(screen.getAllByRole("link").length).toBe(10);
    fireEvent.click(screen.getByRole("button", { name: "Show all 200" }));
    expect(screen.getAllByRole("link").length).toBe(200);
  });

  it("tells same-labelled components apart by where they are", () => {
    const mk = (n: string, location: string, system?: string) => ({ id: uuidFor(n), name: n, label: "Display 1", location, system });
    show(step("list-components", {}, { components: [mk("d-a", "Room A", "Sys A"), mk("d-b", "Room B")] }));
    const places = screen.getAllByTestId("component-place").map((e) => e.textContent);
    expect(places).toEqual(["Room A / Sys A", "Room B"]);
  });

  // The tool lists only what the person may read, so for one who may not read
  // every component an empty answer is only about their scope (#4101).
  it.each([
    ["may read them all", ["component:read"], "No components."],
    ["may not read them all", [], "No components in your scope."],
  ])("says when a list came back empty to a person who %s", async (_who, fleet, words) => {
    const me: Me = { user: { id: uuidFor("om-user"), kind: "person" }, permissions: ["component:read"], fleet_permissions: fleet, grants: [] };
    const server = serve({ "/auth/me": me });
    show(step("list-components", {}, { components: [] }));
    await server.settle();
    expect(screen.getByText(words)).toBeTruthy();
  });

  it("shows reachability as each endpoint's ladder", () => {
    show(
      step("get-component-reachability", { name: "amp-9" }, {
        component: "amp-9",
        endpoints: [
          { endpoint: "ctl", transport: "tcp", address: "10.0.0.9", reachability: { value: "up", ts: "2026-11-17T00:00:00Z" }, layers: [], history: [] },
        ],
      }),
    );
    expect(screen.getByText("ctl")).toBeTruthy();
    expect(screen.getAllByTestId("ladder-rung").length).toBeGreaterThan(0);
  });

  it("falls back to the generic card when the result is not what the renderer reads", () => {
    show(step("get-component", { name: "amp-9" }, "not found"));
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByTestId("omnibot-step-raw").textContent).toContain("not found");
  });
});
