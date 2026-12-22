import { describe, it, expect } from "vitest";
import { render, screen, fireEvent } from "../testing/render";
import ValueOrigin, { ValueOriginLine } from "./ValueOrigin";
import type { ValueOriginBody } from "../api/api.gen";

const fanned: ValueOriginBody = {
  kind: "polled",
  label: "ucc-rooms, poll rooms, managed by Meeting Platform",
  summary: "Read by ucc-rooms' rooms poll. Managed by Meeting Platform, which reports on this as one of its records.",
  driver: "ucc-rooms",
  polls: ["rooms"],
  endpoint: "https",
  managed_by: { name: "Meeting Platform" },
};

const inRouter = (ui: () => any) => render(() => ui());

describe("ValueOrigin", () => {
  it("shows the server's compact label and states the whole sentence as its accessible name", () => {
    inRouter(() => <ValueOrigin origin={fanned} />);
    const el = screen.getByTestId("value-origin");
    expect(el.textContent).toBe(fanned.label);
    expect(el.getAttribute("aria-label")).toBe(fanned.summary);
    expect(el.getAttribute("data-origin-kind")).toBe("polled");
  });

  it("links the managing component by its label, not its name, when it has one (#3739)", () => {
    const id = "00000000-0000-4000-8000-000000000002";
    inRouter(() => <ValueOrigin origin={{ ...fanned, managed_by: { name: "hq-meeting-1", label: "Meeting Platform", id } }} />);
    const a = screen.getByTestId("value-origin-upstream") as HTMLAnchorElement;
    expect(a.textContent).toBe("Meeting Platform");
    expect(a.getAttribute("href")).toMatch(new RegExp(`/components/${id}$`));
    expect(document.body.textContent).not.toContain("hq-meeting-1");
  });

  it("links the managing component's name when the reader may view it, and leaves plain text when not", () => {
    const id = "00000000-0000-4000-8000-000000000001";
    inRouter(() => <ValueOrigin origin={{ ...fanned, managed_by: { name: "Meeting Platform", id } }} />);
    const a = screen.getByTestId("value-origin-upstream") as HTMLAnchorElement;
    expect(a.textContent).toBe("Meeting Platform");
    expect(a.getAttribute("href")).toMatch(new RegExp(`/components/${id}$`));
    expect(screen.getByTestId("value-origin").textContent).toBe(fanned.label);
  });

  it("links a pushed value's managing component by its label when the label and the name differ (#3739)", () => {
    const id = "00000000-0000-4000-8000-000000000003";
    inRouter(() => (
      <ValueOrigin origin={{ kind: "pushed", label: "pushed by UCC Platform", summary: "Pushed to the API by UCC Platform.", sender: "meetings-cloud", managed_by: { name: "meetings-cloud", label: "UCC Platform", id } }} />
    ));
    const a = screen.getByTestId("value-origin-upstream") as HTMLAnchorElement;
    expect(a.textContent).toBe("UCC Platform");
    expect(a.getAttribute("href")).toMatch(new RegExp(`/components/${id}$`));
    expect(document.body.textContent).not.toContain("meetings-cloud");
  });

  it("has no link without an id", () => {
    inRouter(() => <ValueOrigin origin={fanned} />);
    expect(screen.queryByTestId("value-origin-upstream")).toBeNull();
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

  it("names a managing component the caller cannot read and nothing else of it", () => {
    inRouter(() => <ValueOrigin origin={{ kind: "polled", label: "managed by Meeting Platform", summary: "Managed by Meeting Platform, a component outside your scope.", managed_by: { name: "Meeting Platform" }, restricted: true }} />);
    const el = screen.getByTestId("value-origin");
    expect(el.textContent).toBe("managed by Meeting Platform");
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
