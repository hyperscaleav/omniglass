import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, waitFor, within } from "../testing/render";
import CatalogOverview from "./CatalogOverview";
import { allEventRulesQuery, CATALOG_GROUPS } from "../lib/catalog";
import { type Me } from "../lib/auth";
import { metricTypesQuery } from "../lib/metric_types";
import { propertiesQuery } from "../lib/properties";
import { eventTypesQuery } from "../lib/event_types";
import { productsQuery } from "../lib/products";
import { vendorsQuery } from "../lib/vendors";
import { driversQuery } from "../lib/drivers";
import { standardsQuery } from "../lib/standards";
import { locationTypesQuery } from "../lib/location_types";
import { commandTypesQuery } from "../lib/command_types";
import { notificationTypesQuery } from "../lib/notification_types";
import { notificationTargetsQuery } from "../lib/notification_targets";
import { correlationRulesQuery } from "../lib/correlation_rules";
import { actionRulesQuery } from "../lib/action_rules";
import { severityLevelsQuery } from "../lib/severity";
import { schedulesQuery } from "../lib/schedule";
import { tagsQuery } from "../lib/tags";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The Catalog overview (/catalog): the landing the shell's Overview entry
// opens. One card per catalog group, DERIVED from the SAME CATALOG_GROUPS table
// the CatalogShell subrail renders (one source of truth), so membership, order,
// copy, and gating can never drift between the two surfaces: a group whose
// entries are all gated away renders no card. Counts ride the list pages' own
// queries (learning-tool doctrine: real rows, not decoration); each catalog
// is its own query, so one failing fetch marks its own row and nothing else
// (#598). No slot is soon any more: Notifications went live (#618), and the
// Templates slot links to the Templates page, counting the catalog (#1329).

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "view" }, permissions: ["*:read"], grants: [] };
const meWith = (permissions: string[]): Me => ({ user: { id: "u-x", kind: "person" }, permissions, grants: [] });

// Rows only need a length: the page renders counts, never row fields.
const rows = (n: number) => Array.from({ length: n }, (_, i) => ({ name: `row-${i}` }));

// Every catalog's read, answering a distinct count so a card's numbers are
// tellable apart. Each is the list pages' own query, so a test can leave
// one unanswered by query.
const PRIMED: [{ key: string }, number, (n: number) => Table][] = [
  [productsQuery, 2, (n) => ({ "/products": { products: rows(n) } })],
  [vendorsQuery, 1, (n) => ({ "/vendors": { vendors: rows(n) } })],
  [driversQuery, 8, (n) => ({ "/drivers": { drivers: rows(n) } })],
  [standardsQuery, 4, (n) => ({ "/standards": { standards: rows(n) } })],
  [locationTypesQuery, 5, (n) => ({ "/location-types": { location_types: rows(n) } })],
  [metricTypesQuery, 12, (n) => ({ "/metric-types": { metric_types: rows(n) } })],
  [propertiesQuery, 7, (n) => ({ "/property-types": { properties: rows(n) } })],
  [eventTypesQuery, 15, (n) => ({ "/event-types": { event_types: rows(n) } })],
  [commandTypesQuery, 6, (n) => ({ "/command-types": { command_types: rows(n) } })],
  [notificationTypesQuery, 2, (n) => ({ "/notification-types": { notification_types: rows(n) } })],
  [correlationRulesQuery, 2, (n) => ({ "/correlation-rules": { correlation_rules: rows(n) } })],
  [actionRulesQuery, 4, (n) => ({ "/action-rules": { action_rules: rows(n) } })],
  [notificationTargetsQuery, 3, (n) => ({ "/notification-targets": { notification_targets: rows(n) } })],
  [allEventRulesQuery, 3, (n) => ({ "/event-rules": { event_rules: rows(n) }, "/system-event-rules": { system_event_rules: [] } })],
  [schedulesQuery, 3, (n) => ({ "/schedules": { schedules: rows(n) } })],
  [severityLevelsQuery, 5, (n) => ({ "/severity-levels": { severity_levels: rows(n) } })],
  [tagsQuery, 9, (n) => ({ "/tags": { tags: rows(n) } })],
];

async function mount(me: Me = owner, opts: { skip?: { key: string }[]; routes?: Table; settle?: boolean } = {}) {
  const table: Table = {
    "/auth/me": me,
    "/templates": { templates: [
      { name: "st-0", kind: "standard_template" },
      { name: "st-1", kind: "standard_template" },
      { name: "st-2", kind: "standard_template" },
    ] },
    "/calc-rules": { calc_rules: [] },
    "/system-calc-rules": { calc_rules: [] },
    "/component-types": { component_types: [] },
    "/system-types": { system_types: [] },
  };
  for (const [key, n, routes] of PRIMED) {
    if (opts.skip?.some((s) => s.key === key.key)) continue;
    Object.assign(table, routes(n));
  }
  const server = serve({ ...table, ...opts.routes });
  const result = render(() => (
    <SignedIn><CatalogOverview /></SignedIn>
  ));
  if (opts.settle ?? true) await server.settle();
  return { ...result, server };
}

const card = (label: string) => document.querySelector(`[data-card="${label}"]`) as HTMLElement | null;
const entry = (cardEl: HTMLElement, label: string) => within(cardEl).getByText(label).closest("[data-entry]") as HTMLElement;

describe("CatalogOverview page", () => {
  it("renders one card per group, derived from the shared table, in its order, with live counts", async () => {
    await mount();
    expect([...document.querySelectorAll("[data-card]")].map((el) => el.getAttribute("data-card"))).toEqual(
      CATALOG_GROUPS.map((g) => g.header),
    );
    const comp = card("Components")!;
    expect(entry(comp, "Vendors").textContent).toContain("1");
    expect(entry(comp, "Products").textContent).toContain("2");
    expect(entry(comp, "Drivers").textContent).toContain("8");
    expect(entry(card("Telemetry")!, "Metrics").textContent).toContain("12");
    expect(entry(card("Systems")!, "Standards").textContent).toContain("4");
    expect(entry(card("Locations")!, "Types").textContent).toContain("5");
    expect(entry(card("Metadata")!, "Tags").textContent).toContain("9");
  });

  // #2431 item 1: cards in a row do not stretch to the tallest, and the copy never
  // takes the card's surplus (daisyUI grows a card-body paragraph), so counts
  // follow the copy and no card carries a dead gap. jsdom has no layout, so the
  // pin is on the two classes that carry the rule.
  it("sizes each card to its content: counts follow the copy", async () => {
    await mount();
    expect(card("Telemetry")!.parentElement!.className).toContain("items-start");
    for (const g of CATALOG_GROUPS) {
      expect(card(g.header)!.querySelector("p")!.className).toContain("grow-0");
    }
  });

  it("teaches each group with the table's own sentence", async () => {
    await mount();
    for (const g of CATALOG_GROUPS) {
      expect(within(card(g.header)!).getByText(g.copy)).toBeTruthy();
    }
  });

  it("links each live entry to its canonical route", async () => {
    await mount();
    expect(entry(card("Components")!, "Products").getAttribute("href")).toBe("/products");
    expect(entry(card("Telemetry")!, "Metrics").getAttribute("href")).toBe("/metrics");
    expect(entry(card("Locations")!, "Types").getAttribute("href")).toBe("/location-types");
    expect(entry(card("Metadata")!, "Tags").getAttribute("href")).toBe("/tags");
  });

  it("offers no secret-types row anywhere, per the standing ruling", async () => {
    await mount();
    expect(document.querySelector('[data-entry] [href="/secret-types"]')).toBeNull();
    expect(document.querySelector('a[href="/secret-types"]')).toBeNull();
  });

  it("renders every entry live with its count: nothing is soon any more", async () => {
    await mount();
    const act = card("Actions")!;
    expect(entry(act, "Commands").textContent).toContain("6");
    // Rules went live (#921): its count, no soon.
    const rules = entry(act, "Event rules");
    expect(rules.textContent).toContain("3");
    expect(rules.textContent).not.toContain("soon");
    expect(rules.getAttribute("href")).toBe("/event-rules");
    // The severity levels sit beside the rules that raise at them (#921).
    const severity = entry(act, "Severity levels");
    expect(severity.textContent).toContain("5");
    expect(severity.getAttribute("href")).toBe("/severity-levels");
    // Notifications went live (#618): its count, no soon.
    const notifications = entry(act, "Notifications");
    expect(notifications.textContent).toContain("2");
    expect(notifications.textContent).not.toContain("soon");
    expect(notifications.getAttribute("href")).toBe("/notifications");
    // When a message is sent and where it goes, beside what it says (#1346).
    expect(entry(act, "Action rules").getAttribute("href")).toBe("/action-rules");
    expect(entry(act, "Action rules").textContent).toContain("4");
    expect(entry(act, "Notification targets").getAttribute("href")).toBe("/notification-targets");
    expect(entry(act, "Notification targets").textContent).toContain("3");
    // The Templates slot (#1329): a plain link with the standards, counting the catalog.
    const templates = entry(card("Systems")!, "Templates");
    expect(templates.tagName).toBe("A");
    expect(templates.getAttribute("href")).toBe("/templates");
    expect(templates.textContent).toContain("3");
    expect(templates.textContent).not.toContain("soon");
  });

  it("keeps every card for a *:read floor viewer", async () => {
    await mount(viewer);
    expect(document.querySelectorAll("[data-card]")).toHaveLength(CATALOG_GROUPS.length);
  });

  it("hides a fully gated group's card and never creates the gated query", async () => {
    const { server } = await mount(meWith(["tag:read"]), { skip: [metricTypesQuery, propertiesQuery, eventTypesQuery] });
    // Telemetry's entries are all gated away: no card, and no read was ever
    // sent for its catalogs (the structural #598 fact).
    expect(card("Telemetry")).toBeNull();
    expect(card("Metadata")).toBeTruthy();
    expect(entry(card("Metadata")!, "Tags").textContent).toContain("9");
    expect(server.callsTo("GET", "/metric-types")).toHaveLength(0);
  });

  it("shows a loading skeleton for a count still in flight without blocking the others", async () => {
    await mount(owner, { skip: [driversQuery], routes: { "/drivers": () => new Promise(() => {}) }, settle: false });
    await waitFor(() => expect(card("Components")).not.toBeNull());
    const comp = card("Components")!;
    await waitFor(() => expect(entry(comp, "Products").textContent).toContain("2"));
    expect(entry(comp, "Drivers").querySelector(".skeleton")).toBeTruthy();
    expect(entry(comp, "Products").textContent).toContain("2");
  });

  // One query per catalog: a failing fetch marks its own row and leaves every
  // other count standing (the #598 lesson; no all-or-nothing Promise.all).
  it("marks a failing catalog unavailable while other cards keep their counts", async () => {
    await mount(owner, { skip: [vendorsQuery], routes: { "/vendors": () => reply({ title: "boom" }, 500) } });
    const comp = card("Components")!;
    await waitFor(() => expect(entry(comp, "Vendors").textContent).toContain("unavailable"));
    expect(entry(comp, "Products").textContent).toContain("2");
    expect(entry(card("Metadata")!, "Tags").textContent).toContain("9");
  });
});
