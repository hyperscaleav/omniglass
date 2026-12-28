import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, within } from "../testing/render";
import MemberRows from "./MemberRows";
import type { MemberRow } from "../lib/detail";
import { uuidFor } from "../lib/testids";

const C1 = uuidFor("service-1");

const row = (over: Partial<MemberRow>): MemberRow => ({
  kind: "component", id: C1, name: "service-1", label: "Fleet Recording Service", slot: "", product: "Shinra Recording Service",
  icon: "server", health: null, also: [], noSlot: true, ...over,
});

// A component shared by several systems carries a chip naming them. The chip
// once held its full width (flex-none) while the name truncated, so a long list
// squeezed the name to nothing: the row read as only "also in A, B, C". The
// chip now gives way first and the name keeps a floor, as the outline's does.
describe("MemberRows", () => {
  it("keeps a shared component's name readable beside a long also-in chip", async () => {
    const also = ["Auditorium", "Boardroom B", "Briefing Room"];
    render(() => <MemberRows rows={[row({ also })]} groups={[]} onOpen={() => {}} />);
    const name = screen.getByTestId(`member-${C1}`).querySelector("[data-label]") as HTMLElement;
    expect(name.textContent).toBe("Fleet Recording Service");
    expect(name.className).toContain("min-w-[4rem]");
    const chip = screen.getByTestId(`member-${C1}`).querySelector("[data-also-in]") as HTMLElement;
    expect(chip.className).toContain("shrink-[999]");
    expect(chip.className).toContain("truncate");
    expect(chip.className).not.toContain("flex-none");
    expect(chip.getAttribute("title")).toBeNull();
    // The full list is one focus away, in the house tooltip.
    fireEvent.keyDown(document.body, { key: "Tab" });
    chip.focus();
    expect((await screen.findByRole("tooltip")).textContent).toContain("Also in Auditorium, Boardroom B, Briefing Room");
    expect(chip.textContent).toContain("also in Auditorium, Boardroom B, Briefing Room");
  });

  it("draws a system as the system mark and a component as its type icon (#4056)", () => {
    render(() => <MemberRows rows={[row({}), row({ kind: "system", id: "s1", label: "Half A", noSlot: false })]} groups={[]} onOpen={() => {}} />);
    expect(screen.getByTestId("member-s1").querySelector('[data-subject="system"]')).toBeTruthy();
    expect(screen.getByTestId(`member-${C1}`).querySelector("[data-subject]")).toBeNull();
  });

  it("draws no chip for a component in one system", () => {
    render(() => <MemberRows rows={[row({})]} groups={[]} onOpen={() => {}} />);
    expect(screen.getByTestId(`member-${C1}`).querySelector("[data-also-in]")).toBeNull();
  });

  it("draws every cell of a row at one text size", () => {
    render(() => <MemberRows rows={[row({ slot: "Recorder", noSlot: false, alarm: "Disk full" })]} groups={[]} onOpen={() => {}} />);
    const size = (el: Element | null): string | undefined => (el ? [...el.classList].find((c) => /^text-(\[\d+px\]|xs|sm|base)$/.test(c)) ?? size(el.parentElement) : undefined);
    const sizes = ["Fleet Recording Service", "Recorder", "Shinra Recording Service", "Disk full"].map((t) => size(screen.getByText(t)));
    expect(sizes).toEqual(["text-[13px]", "text-[13px]", "text-[13px]", "text-[13px]"]);
  });

  it("draws a service the reader can't open as text, with nothing to press (#3756)", () => {
    const noId = ""; // the server gives none for one the reader can't open
    render(() => <MemberRows rows={[row({ id: noId, name: "ucc", label: "UCC Platform", slot: "Meeting service", noSlot: false, service: true, health: "outage" })]} groups={[]} onOpen={() => {}} />);
    expect(screen.getByText("UCC Platform")).toBeTruthy();
    expect(screen.getByText("Meeting service")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  // A service that works but dropped the system says so where an alarm would.
  it("says a service no longer lists the system, or has yet to", () => {
    render(() => <MemberRows rows={[row({ service: true, record: "missing" }), row({ id: uuidFor("b"), service: true, record: "never" }),
      row({ id: uuidFor("c"), service: true, record: "missing", alarm: "The platform is down" })]} groups={[]} onOpen={() => {}} />);
    const said = (id: string) => within(screen.getByTestId(`member-${id}`)).queryByTestId("freshness")?.textContent;
    expect([said(C1), said(uuidFor("b")), said(uuidFor("c"))]).toEqual(["missing", "not reported yet", undefined]);
  });

  it("opens each row as what it is, a component or a child system (#3645)", () => {
    const opened: string[][] = [];
    render(() => <MemberRows rows={[row({}), row({ kind: "system", id: "s1", label: "Half A", noSlot: false })]} groups={[]} onOpen={(id, kind) => opened.push([kind, id])} />);
    fireEvent.click(screen.getByTestId(`member-${C1}`));
    fireEvent.click(screen.getByTestId("member-s1"));
    expect(opened).toEqual([["component", C1], ["system", "s1"]]);
    expect(screen.getByText("Name")).toBeTruthy();
  });
});
