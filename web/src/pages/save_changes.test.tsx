import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { revalidate } from "@solidjs/router";
import type { JSX } from "@solidjs/web";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import type { Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import CommandTypes from "./CommandTypes";
import ComponentTypes from "./ComponentTypes";
import Drivers from "./Drivers";
import EventTypes from "./EventTypes";
import LocationTypes from "./LocationTypes";
import Metrics from "./Metrics";
import Notifications from "./Notifications";
import Products from "./Products";
import Properties from "./Properties";
import Secrets from "./Secrets";
import Standards from "./Standards";
import SystemTypes from "./SystemTypes";
import Tags from "./Tags";
import Variables from "./Variables";
import Vendors from "./Vendors";

// A save sends exactly what the person changed (#4182), and a cleared field is a
// change (#4183). Each catalog blade is driven the same way: open the row, edit,
// and read the PATCH. "Someone else" is a second editor: the row changes on the
// server, and is read again, after this editor opened it.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

// Every read a catalog blade may make beside its own list.
const beside: Table = {
  "/products": { products: [] },
  "/drivers": { drivers: [] },
  "/vendors": { vendors: [] },
  "/components": { components: [] },
  "/systems": { systems: [] },
  "/locations": { locations: [] },
  "/location-types": { location_types: [] },
  "/component-types": { component_types: [] },
  "/system-types": { system_types: [] },
  "/standards": { standards: [] },
  "/property-types": { properties: [] },
  "/metric-types": { metric_types: [] },
  "/event-types": { event_types: [] },
  "/event-rules": { event_rules: [] },
  "/calc-rules": { calc_rules: [] },
  "/system-calc-rules": { calc_rules: [] },
  "/correlation-rules": { correlation_rules: [] },
  "/action-rules": { action_rules: [] },
  "/system-event-rules": { system_event_rules: [] },
  "/severity-levels": { severity_levels: [] },
  "/secret-types": { secret_types: [{ name: "login", fields: [{ name: "username", secret: false }, { name: "password", secret: true }] }] },
  "/products/{namespace}/{id}/properties": { properties: [] },
  "/products/{namespace}/{id}/metrics": { metrics: [] },
  "/location-types/{namespace}/{id}/properties": { properties: [] },
  "/location-types/{namespace}/{id}/metrics": { metrics: [] },
  "/standards/{namespace}/{id}/properties": { properties: [] },
  "/standards/{namespace}/{id}/metrics": { metrics: [] },
  "/standards/{namespace}/{id}/slots": { slots: [] },
  "/standards/{namespace}/{id}/connections": { connections: [] },
  "/views/products/{namespace}/{id}/event-rules": { actions: [], event_rules: [] },
  "/views/products/{namespace}/{id}/calc-rules": { actions: [], calc_rules: [] },
  "/views/standards/{namespace}/{id}/system-event-rules": { actions: [], system_event_rules: [] },
  "/views/standards/{namespace}/{id}/system-calc-rules": { actions: [], calc_rules: [] },
};

type Edit = { field: string | RegExp; to: string };
type Case = {
  name: string;
  Page: () => JSX.Element;
  list: string;
  key: string;
  row: Record<string, unknown>;
  // Rows the list needs beside the one edited (a tree draws a child under its parent).
  others?: Record<string, unknown>[];
  patch: string;
  // What someone else saves while this editor has the blade open.
  theirs: Record<string, unknown>;
  // One field this editor changes, and the whole body that must be sent.
  mine: Edit;
  sent: unknown;
  // Fields this editor empties, and the whole body that must be sent.
  clear: Edit[];
  cleared: unknown;
};

const base = { id: uuidFor("row"), namespace: "local", official: false };

const cases: Case[] = [
  {
    name: "vendor", Page: Vendors, list: "/vendors", key: "vendors", patch: "PATCH /vendors/{namespace}/{id}",
    row: { ...base, name: "acme", label: "Acme AV", kind: "integrator", icon: "a", support_phone: "1", website: "https://acme.example" },
    theirs: { website: "https://theirs.example" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Icon", to: "" }, { field: "Support phone", to: "" }, { field: "Website", to: "" }],
    cleared: { icon: "", support_phone: "", website: "" },
  },
  {
    name: "metric", Page: Metrics, list: "/metric-types", key: "metric_types", patch: "PATCH /metric-types/{namespace}/{name}",
    row: { ...base, name: "boot-count", data_type: "float", label: "Boots", description: "d", unit: "ms", precision: 1 },
    theirs: { description: "theirs" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Unit", to: "" }, { field: "Precision", to: "" }],
    cleared: { unit: "", update_mask: ["unit", "precision"] },
  },
  {
    name: "property", Page: Properties, list: "/property-types", key: "properties", patch: "PATCH /property-types/{namespace}/{name}",
    row: { ...base, name: "rack-unit", data_type: "string", label: "Rack unit", description: "d" },
    theirs: { description: "theirs" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Description", to: "" }], cleared: { description: "" },
  },
  {
    name: "event type", Page: EventTypes, list: "/event-types", key: "event_types", patch: "PATCH /event-types/{namespace}/{name}",
    row: { ...base, name: "unplugged", label: "Unplugged", description: "d" },
    theirs: { description: "theirs" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Description", to: "" }], cleared: { description: "" },
  },
  {
    name: "notification type", Page: Notifications, list: "/notification-types", key: "notification_types", patch: "PATCH /notification-types/{namespace}/{name}",
    row: { ...base, name: "page", label: "Page", description: "d", subject: "s", text: "t", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" },
    theirs: { text: "theirs" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Description", to: "" }], cleared: { description: "" },
  },
  {
    name: "standard", Page: Standards, list: "/standards", key: "standards", patch: "PATCH /standards/{namespace}/{id}",
    row: { ...base, name: "huddle", label: "Huddle", parent_standard: "meeting", parent_standard_id: uuidFor("p") },
    theirs: { parent_standard: undefined, parent_standard_id: undefined },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Variant of", to: "" }], cleared: { parent_standard_id: "" },
  },
  {
    name: "location type", Page: LocationTypes, list: "/location-types", key: "location_types", patch: "PATCH /location-types/{namespace}/{id}",
    row: { ...base, name: "wing", label: "Wing", icon: "map-pin", forked: false, allowed_parent_types: [], name_rule: { stem: "w", bare_first: false } },
    theirs: { icon: "theirs" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Icon", to: "" }], cleared: { icon: "" },
  },
  {
    name: "product", Page: Products, list: "/products", key: "products", patch: "PATCH /products/{namespace}/{id}",
    row: { ...base, name: "panel", label: "Panel", kind: "device", component_type: "display", icon: "monitor" },
    theirs: { label: "Theirs" },
    mine: { field: "Icon", to: "mine" }, sent: { icon: "mine" },
    clear: [{ field: "Icon", to: "" }], cleared: { icon: "" },
  },
  {
    name: "component type", Page: ComponentTypes, list: "/component-types", key: "component_types", patch: "PATCH /component-types/{namespace}/{id}",
    row: { ...base, name: "lectern", label: "Lectern", forked: false, stem: "lec", abbrev: "lc", icon: "mic", default_tags: [], parent: "display", parent_id: uuidFor("p") },
    others: [{ ...base, id: uuidFor("p"), name: "display", label: "Display", forked: false, default_tags: [] }],
    theirs: { abbrev: "th" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Stem", to: "" }, { field: "Icon", to: "" }], cleared: { stem: "", icon: "" },
  },
  {
    name: "system type", Page: SystemTypes, list: "/system-types", key: "system_types", patch: "PATCH /system-types/{namespace}/{id}",
    row: { ...base, name: "lecture", label: "Lecture", stem: "lec", abbrev: "lc", icon: "mic", parent: "av", parent_id: uuidFor("p") },
    theirs: { abbrev: "th" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Stem", to: "" }, { field: "Icon", to: "" }], cleared: { stem: "", icon: "" },
  },
  {
    name: "driver", Page: Drivers, list: "/drivers", key: "drivers", patch: "PATCH /drivers/{namespace}/{id}",
    row: { ...base, name: "acme", label: "Acme Driver", version: "1.0.0" },
    theirs: { label: "Theirs" },
    mine: { field: "Version", to: "2.0.0" }, sent: { version: "2.0.0" },
    clear: [{ field: "Version", to: "" }], cleared: { version: "" },
  },
  {
    name: "tag", Page: Tags, list: "/tags", key: "tags", patch: "PATCH /tags/{name}",
    row: { id: uuidFor("t"), name: "environment", label: "Environment", applies_to: ["system"], propagates: false, allowed_values: ["prod"] },
    theirs: { propagates: true, applies_to: ["location"] },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Label", to: "" }], cleared: { label: "" },
  },
  {
    name: "variable", Page: Variables, list: "/variables", key: "variables", patch: "PATCH /variables/{variable}",
    row: { id: uuidFor("v"), name: "greeting", label: "Greeting", value_type: "string", owner_kind: "platform", value: "one" },
    theirs: { value: "two" },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Value", to: "" }], cleared: { value: "" },
  },
  {
    name: "secret", Page: Secrets, list: "/secrets", key: "secrets", patch: "PATCH /secrets/{secret}",
    row: { id: uuidFor("s"), name: "panel-login", label: "Panel", secret_type: "login", owner_kind: "platform", fields: [{ name: "username", value: "admin", secret: false }, { name: "password", value: "••••••", secret: true }] },
    theirs: { fields: [{ name: "username", value: "theirs", secret: false }, { name: "password", value: "••••••", secret: true }] },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: /username/i, to: "" }], cleared: { fields: { username: "" } },
  },
  {
    name: "command type", Page: CommandTypes, list: "/command-types", key: "command_types", patch: "PATCH /command-types/{namespace}/{name}",
    row: { ...base, name: "set-volume", label: "Set volume", description: "d", settle_window_seconds: 5 },
    theirs: { settle_window_seconds: 30 },
    mine: { field: "Label", to: "Mine" }, sent: { label: "Mine" },
    clear: [{ field: "Description", to: "" }], cleared: { description: "" },
  },
];

async function openEditing(c: Case) {
  const server = serve({ ...beside, "/auth/me": owner, [c.list]: { [c.key]: [c.row, ...(c.others ?? [])] }, [c.patch]: {} });
  render(() => <SignedIn><c.Page /></SignedIn>);
  await server.settle();
  fireEvent.click(screen.getAllByText(String(c.row.label))[0]);
  const blade = await waitFor(() => {
    const el = document.querySelector<HTMLElement>("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el;
  });
  await server.settle();
  fireEvent.click(await within(blade).findByLabelText("Edit"));
  await server.settle();
  const sent = () => server.calls.filter((x) => x.method === "PATCH").map((x) => x.body);
  const type = (e: Edit) => {
    const el = within(blade).getByLabelText(e.field);
    if (el instanceof HTMLSelectElement) fireEvent.change(el, { target: { value: e.to } });
    else fireEvent.input(el, { target: { value: e.to } });
  };
  const save = async () => {
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await server.settle();
  };
  return { server, blade, sent, type, save };
}

describe.each(cases)("saving a $name", (c) => {
  it("sends nothing when nothing changed", async () => {
    const f = await openEditing(c);
    await f.save();
    expect(f.sent()).toEqual([]);
  });

  it("sends only what this editor changed, not what someone else did", async () => {
    const f = await openEditing(c);
    f.server.set(c.list, { [c.key]: [{ ...c.row, ...c.theirs }, ...(c.others ?? [])] });
    revalidate();
    await f.server.settle();
    f.type(c.mine);
    await f.save();
    expect(f.sent()).toEqual([c.sent]);
  });

  it("sends an emptied field as emptied", async () => {
    const f = await openEditing(c);
    for (const e of c.clear) f.type(e);
    await f.save();
    expect(f.sent()).toEqual([c.cleared]);
  });
});
