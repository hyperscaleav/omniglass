import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen, cleanup, fireEvent, waitFor, within } from "../testing/render";
import { useSearchParams } from "@solidjs/router";
import TabRail from "./TabRail";
import { createTabState } from "../lib/tabstate";

// The workspace tab rail (#790): a facet of one page is a URL fact (`?tab=`),
// so every view is an address (#763's rule). One tab is no workspace: the
// rail renders only once a second facet exists.
afterEach(cleanup);

function mount(tabs: { key: string; label: string }[], path = "/x") {
  window.history.pushState({}, "", path);
  return render(() => {
    const [params] = useSearchParams();
    const state = createTabState("page", () => tabs);
    return (
      <div>
        <TabRail tabs={tabs} state={state} />
        <div data-testid="active">{(Array.isArray(params.tab) ? params.tab[0] : params.tab) ?? "(none)"}</div>
        <div data-testid="edit">{(Array.isArray(params.edit) ? params.edit[0] : params.edit) ?? "(none)"}</div>
      </div>
    );
  });
}

const TABS = [
  { key: "overview", label: "Overview" },
  { key: "history", label: "History" },
];

describe("TabRail", () => {
  it("renders one tab per facet, the first active by default, and never a rail for a single facet", () => {
    mount(TABS);
    const rail = screen.getByTestId("tab-rail");
    expect(within(rail).getByRole("tab", { name: "Overview" }).getAttribute("aria-selected")).toBe("true");
    cleanup();
    mount([{ key: "overview", label: "Overview" }]);
    expect(screen.queryByTestId("tab-rail")).toBeNull();
  });

  it("selecting a tab writes the param; the default tab strips it back off", async () => {
    mount(TABS);
    fireEvent.click(screen.getByRole("tab", { name: "History" }));
    await waitFor(() => expect(screen.getByTestId("active").textContent).toBe("history"));
    fireEvent.click(screen.getByRole("tab", { name: "Overview" }));
    await waitFor(() => expect(screen.getByTestId("active").textContent).toBe("(none)"));
  });

  it("carries a page control at its end, outside the tablist (#2304)", () => {
    window.history.pushState({}, "", "/x");
    render(() => <TabRail tabs={TABS} state={createTabState("page", () => TABS)} end={<button data-testid="end-control">Range</button>} />);
    const rail = screen.getByTestId("tab-rail");
    const end = within(rail).getByTestId("end-control");
    expect(screen.getByRole("tablist").contains(end)).toBe(false);
  });

  it("a deep link lands on its tab", () => {
    mount(TABS, "/x?tab=history");
    expect(screen.getByRole("tab", { name: "History" }).getAttribute("aria-selected")).toBe("true");
  });
});

// One line on every width (#4036): the tabs scroll sideways, with the active
// one in view and a fade on the side that holds more.
describe("a rail with more tabs than room", () => {
  const MANY = ["overview", "telemetry", "timeline", "relationships", "configure"].map((key) => ({ key, label: key }));
  // jsdom has no layout: a list 200 wide over tabs of 100 each.
  const layout = () => {
    vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(200);
    vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(500);
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(100);
    vi.spyOn(HTMLElement.prototype, "offsetLeft", "get").mockImplementation(function (this: HTMLElement) {
      return Math.max(0, MANY.findIndex((t) => t.key === this.textContent)) * 100;
    });
  };
  afterEach(() => { vi.restoreAllMocks(); });

  it("brings the active tab into view, on a deep link and on a pick, and says where there are more", async () => {
    layout();
    mount(MANY, "/x?tab=relationships");
    const list = screen.getByRole("tablist");
    await waitFor(() => expect(list.scrollLeft).toBeGreaterThanOrEqual(200));
    expect(list.scrollLeft).toBeLessThanOrEqual(300);
    fireEvent.scroll(list);
    expect(list.dataset.more).toBe("both");
    fireEvent.click(screen.getByRole("tab", { name: "overview" }));
    await waitFor(() => expect(list.scrollLeft).toBe(0));
    fireEvent.scroll(list);
    expect(list.dataset.more).toBe("right");
  });

  it("fades nothing when every tab fits", () => {
    mount(MANY);
    expect(screen.getByRole("tablist").dataset.more).toBeUndefined();
  });
});

describe("choosing a tab ends the edit landing", () => {
  // ?edit=1 is a landing instruction (the create handoff and the row pencil
  // both send it): open Configure, already editing. Left in the address after
  // the operator chose another tab, it pinned the page to Configure (Overview,
  // the bare address, resolved straight back to it) and re-entered edit on
  // every return.
  it("drops ?edit= when a tab is chosen", async () => {
    mount(TABS, "/x?tab=history&edit=1");
    fireEvent.click(screen.getByRole("tab", { name: "Overview" }));
    await waitFor(() => expect(screen.getByTestId("edit").textContent).toBe("(none)"));
    expect(screen.getByTestId("active").textContent).toBe("(none)");
  });
});
