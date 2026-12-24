import { describe, it, expect } from "vitest";
import { flush } from "solid-js";
import { render, screen } from "../testing/render";
import Page from "./Page";
import TopBar from "./TopBar";
import { pageHeader } from "../lib/handover";
import { navByPath } from "../lib/nav";

// The header every page wears: a title and a one-line hint. A page that names its
// route gets both from the nav metadata, so the sidebar, the top bar and the page
// say the same words (#2447).
function wrap(inner: () => any) {
  return render(inner);
}

function shell(page: () => any, section = "Admin") {
  return wrap(() => (
    <>
      <TopBar section={section} title={pageHeader()?.title} hint={pageHeader()?.hint} onOpenPalette={() => {}} />
      {page()}
    </>
  ));
}

describe("Page header from the nav metadata", () => {
  it("renders the one h1 in the top bar with the hint beside it, none in the page", () => {
    shell(() => <Page route="/roles"><p>body</p></Page>);
    const h1s = screen.getAllByRole("heading", { level: 1 });
    expect(h1s).toHaveLength(1);
    expect(h1s[0].textContent).toBe("Roles");
    expect(h1s[0].closest("header")).not.toBeNull();
    expect(screen.getByTestId("page-header").textContent).toContain(navByPath["/roles"].hint);
    expect(screen.getByTestId("page-header").closest("header")).not.toBeNull();
  });

  it("a page without a Page header gets its label as the bar's h1", () => {
    wrap(() => <TopBar section="Profile" title="Alarm subscriptions" onOpenPalette={() => {}} />);
    const h1s = screen.getAllByRole("heading", { level: 1 });
    expect(h1s).toHaveLength(1);
    expect(h1s[0].textContent).toBe("Alarm subscriptions");
  });

  it("lets an explicit title or subtitle win over the nav entry", () => {
    shell(() => <Page route="/roles" title="Custom" subtitle="Own words."><p>body</p></Page>);
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Custom");
    expect(screen.getByTestId("page-header").textContent).toContain("Own words.");
  });

  // A redirect mounts the next page before the last one is torn down (a
  // location that holds one system becomes that system's page): the old page
  // leaving must not wipe the header the new one already set.
  it("keeps the next page's header when the page before it leaves after", () => {
    const before = render(() => <Page title="Floor 7" name="hq-tower-7-01" trail={[{ key: "explore", label: "Explore", href: "/explore" }]}><p>a</p></Page>);
    render(() => <Page title="Wilkins" name="hq-mr65-1" trail={[{ key: "hq", label: "Headquarters", href: "/locations/hq" }]}><p>b</p></Page>);
    flush();
    before.unmount();
    flush();
    expect(pageHeader()?.title).toBe("Wilkins");
    expect(pageHeader()?.trail?.[0]?.label).toBe("Headquarters");
  });

  it("clears the header when the last page leaves", () => {
    const only = render(() => <Page title="Wilkins"><p>b</p></Page>);
    flush();
    expect(pageHeader()?.title).toBe("Wilkins");
    only.unmount();
    flush();
    expect(pageHeader()).toBeUndefined();
  });

  // #3933: the catalog lists local roles too, so the hint must not call them built in.
  it("the Roles hint says where roles come from without calling them all built in", () => {
    expect(navByPath["/roles"].hint).not.toMatch(/built.in/i);
    expect(navByPath["/roles"].hint).toMatch(/come from the seed/);
  });

  for (const path of ["/alarms", "/outposts", "/variables", "/secrets", "/users", "/roles", "/user-groups", "/audit", "/files"]) {
    it(`${path} has a nav label and a one-line hint`, () => {
      expect(navByPath[path]?.label).toBeTruthy();
      expect(navByPath[path]?.hint).toBeTruthy();
    });
  }
});
