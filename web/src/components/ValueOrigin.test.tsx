import { describe, it, expect } from "vitest";
import { render, screen, fireEvent } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import ValueOrigin, { ValueOriginLine } from "./ValueOrigin";
import type { ValueOriginBody } from "../api/api.gen";

const fanned: ValueOriginBody = {
  kind: "polled",
  label: "ucc-rooms, poll rooms, via Meeting Platform",
  summary: "Read by ucc-rooms' rooms poll, via Meeting Platform, which fans each record out to the owner bound to it.",
  driver: "ucc-rooms",
  polls: ["rooms"],
  endpoint: "https",
  conduit: "Meeting Platform",
};

const inRouter = (ui: () => any) => render(() => <Router><Route path="*" component={ui} /></Router>);

describe("ValueOrigin", () => {
  it("shows the server's compact label and states the whole sentence as its accessible name", () => {
    inRouter(() => <ValueOrigin origin={fanned} />);
    const el = screen.getByTestId("value-origin");
    expect(el.textContent).toBe(fanned.label);
    expect(el.getAttribute("aria-label")).toBe(fanned.summary);
    expect(el.getAttribute("data-origin-kind")).toBe("polled");
  });

  it("teaches on focus, in a tooltip portaled outside a clipping ancestor", async () => {
    const { container } = inRouter(() => (
      <div data-testid="clip" style={{ overflow: "hidden" }}>
        <ValueOrigin origin={fanned} />
      </div>
    ));
    fireEvent.keyDown(document.body, { key: "Tab" });
    screen.getByTestId("value-origin").focus();
    const tip = await screen.findByText(fanned.summary);
    expect((container.querySelector('[data-testid="clip"]') as HTMLElement).contains(tip)).toBe(false);
  });

  it("says declared and contract default plainly", () => {
    inRouter(() => (
      <>
        <ValueOrigin origin={{ kind: "declared", label: "declared", summary: "Declared by an operator, not observed." }} />
        <ValueOrigin origin={{ kind: "default", label: "contract default", summary: "The contract default: nothing has reported this value yet." }} />
      </>
    ));
    expect(screen.getByText("declared")).toBeTruthy();
    expect(screen.getByText("contract default")).toBeTruthy();
  });

  it("links a calculated value to its calc rule by id", () => {
    inRouter(() => <ValueOrigin origin={{ kind: "calculated", label: "calc rule room-occupancy", summary: "Calculated by calc rule room-occupancy.", rule: "room-occupancy", rule_id: "r-1" }} />);
    expect(screen.getByRole("link", { name: "room-occupancy" }).getAttribute("href")).toBe("/calc-rules?open=r-1");
    expect(screen.getByText(/calc rule/)).toBeTruthy();
  });

  it("names a conduit the caller cannot read and nothing else of it", () => {
    inRouter(() => <ValueOrigin origin={{ kind: "polled", label: "via Meeting Platform", summary: "Fanned out through Meeting Platform, a component outside your scope, to the owner bound to it.", conduit: "Meeting Platform", restricted: true }} />);
    const el = screen.getByTestId("value-origin");
    expect(el.textContent).toBe("via Meeting Platform");
    expect(el.textContent).not.toContain("ucc-rooms");
  });

  it("renders nothing for a value with no origin", () => {
    const { container } = inRouter(() => <ValueOrigin origin={undefined} />);
    expect(container.querySelector('[data-testid="value-origin"]')).toBeNull();
  });
});

describe("ValueOrigin quiet", () => {
  it("keeps a calculated value's rule link beside the quiet mark, so the rule stays one click away", () => {
    const calc: ValueOriginBody = {
      kind: "calculated",
      label: "by calc rule room-occupancy",
      summary: "Calculated by calc rule room-occupancy.",
      rule: "room-occupancy",
      rule_id: "11111111-1111-1111-1111-111111111111",
    };
    inRouter(() => <ValueOrigin quiet origin={calc} />);
    const link = screen.getByRole("link", { name: "room-occupancy" });
    expect(link.getAttribute("href")).toContain("11111111-1111-1111-1111-111111111111");
    expect(screen.getByTestId("value-origin").getAttribute("aria-label")).toBe(calc.summary);
  });

  it("draws no origin text: a small source mark whose accessible name is the whole sentence", () => {
    inRouter(() => <ValueOrigin quiet origin={fanned} />);
    const el = screen.getByTestId("value-origin");
    expect(el.textContent).toBe("");
    expect(el.getAttribute("aria-label")).toBe(fanned.summary);
    expect(el.getAttribute("data-origin-kind")).toBe("polled");
    expect(el.tagName).toBe("BUTTON");
  });

  it("reveals the sentence on keyboard focus, portaled outside a clipping ancestor", async () => {
    const { container } = inRouter(() => (
      <div data-testid="clip" style={{ overflow: "hidden" }}>
        <ValueOrigin quiet origin={fanned} />
      </div>
    ));
    expect(screen.queryByText(fanned.summary)).toBeNull();
    fireEvent.keyDown(document.body, { key: "Tab" });
    screen.getByTestId("value-origin").focus();
    const tip = await screen.findByText(fanned.summary);
    expect((container.querySelector('[data-testid="clip"]') as HTMLElement).contains(tip)).toBe(false);
  });

  it("renders nothing for a value with no origin", () => {
    const { container } = inRouter(() => <ValueOrigin quiet origin={undefined} />);
    expect(container.querySelector('[data-testid="value-origin"]')).toBeNull();
  });
});

describe("ValueOriginLine", () => {
  it("is the detail panel's line: the full sentence under an Origin label", () => {
    inRouter(() => <ValueOriginLine origin={fanned} />);
    const line = screen.getByTestId("value-origin-line");
    expect(line.textContent).toContain("Origin");
    expect(line.textContent).toContain(fanned.summary);
  });

  it("renders nothing without an origin", () => {
    const { container } = inRouter(() => <ValueOriginLine origin={undefined} />);
    expect(container.querySelector('[data-testid="value-origin-line"]')).toBeNull();
  });
});
