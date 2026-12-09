import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { Router, Route } from "@solidjs/router";
import type { Component } from "solid-js";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import ActionRules from "./ActionRules";
import CalcRules from "./CalcRules";
import CommandTypes from "./CommandTypes";
import ComponentTypes from "./ComponentTypes";
import Drivers from "./Drivers";
import EventTypes from "./EventTypes";
import LocationTypes from "./LocationTypes";
import Metrics from "./Metrics";
import NotificationTargets from "./NotificationTargets";
import Notifications from "./Notifications";
import Products from "./Products";
import Properties from "./Properties";
import SeverityLevels from "./SeverityLevels";
import Standards from "./Standards";
import SystemTypes from "./SystemTypes";
import Tags from "./Tags";
import Vendors from "./Vendors";

// The guard for #2431 item 4: every catalog page's create form opens on the same
// two fields, Label then Name, with kind-specific fields after them. A new catalog
// page that opens on anything else (Name first, a data type wedged between) fails
// here, so the order cannot drift back. The event rule form is the one exemption:
// it is a different shape (a rule authoring surface) with its own issue.
const PAGES: [string, Component][] = [
  ["action rules", ActionRules],
  ["calc rules", CalcRules],
  ["command types", CommandTypes],
  ["component types", ComponentTypes],
  ["drivers", Drivers],
  ["event types", EventTypes],
  ["location types", LocationTypes],
  ["metrics", Metrics],
  ["notification targets", NotificationTargets],
  ["notifications", Notifications],
  ["products", Products],
  ["properties", Properties],
  ["severity levels", SeverityLevels],
  ["standards", Standards],
  ["system types", SystemTypes],
  ["tags", Tags],
  ["vendors", Vendors],
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

// Every catalog is empty: the form opens the same on an empty list.
const catalogs = {
  "/action-rules": { action_rules: [] },
  "/calc-rules": { calc_rules: [] },
  "/system-calc-rules": { calc_rules: [] },
  "/command-types": { command_types: [] },
  "/components": { components: [] },
  "/component-types": { component_types: [] },
  "/drivers": { drivers: [] },
  "/event-types": { event_types: [] },
  "/location-types": { location_types: [] },
  "/metric-types": { metric_types: [] },
  "/notification-targets": { notification_targets: [] },
  "/notification-types": { notification_types: [] },
  "/products": { products: [] },
  "/property-types": { properties: [] },
  "/secrets": { secrets: [] },
  "/severity-levels": { severity_levels: [] },
  "/standards": { standards: [] },
  "/system-types": { system_types: [] },
  "/tags": { tags: [] },
  "/vendors": { vendors: [] },
};

describe("catalog create forms open on Label, then Name", () => {
  afterEach(() => {
    cleanup();
  });
  it.each(PAGES)("%s", async (_name, Page) => {
    const server = serve({ ...catalogs, "/auth/me": admin });
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <SignedIn><Page /></SignedIn>} /></Router>
      </QueryClientProvider>
    ));
    await server.settle();
    fireEvent.click(await screen.findByRole("button", { name: /^new /i }));
    const dialog = await screen.findByRole("dialog");
    // The form's fields, not a mode switch (Standards opens on a scratch/template choice).
    const labels = Array.from(dialog.querySelectorAll<HTMLLabelElement>("label[for]"))
      .filter((l) => document.getElementById(l.htmlFor)?.getAttribute("type") !== "radio")
      .map((l) => l.textContent?.trim() ?? "");
    expect(labels.slice(0, 2)).toEqual(["Label", "Name"]);
  });
});
