import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { useSearchParams } from "@solidjs/router";
import { fireEvent, render, screen } from "./testing/render";
import { reply, serve, type Table } from "./testing/server";
import { SignedIn } from "./testing/signed_in";
import { revalidated } from "./lib/read";
import { uuidFor } from "./lib/testids";
import type { Me } from "./lib/auth";
import Vendors from "./pages/Vendors";
import Alarms from "./pages/Alarms";
import Files from "./pages/Files";
import Explore from "./pages/Explore";
import { RoleDetail } from "./pages/RoleDetail";
import SessionsList from "./components/SessionsList";
import IdentityLinksList from "./components/IdentityLinksList";
import { RelatedList } from "./components/DetailShell";
import TagAdder from "./components/TagAdder";
import ReachabilityPanel from "./components/ReachabilityPanel";
import ResolutionPanel from "./components/ResolutionPanel";
import AlarmsPanel from "./components/AlarmsPanel";
import TelemetryTab from "./components/TelemetryTab";
import { DEFAULT_RANGE } from "./lib/time_range";
import DetailGate from "./components/DetailGate";
import TimelineOverlay from "./components/TimelineOverlay";
import { createCursor, CursorProvider } from "./lib/cursor";

// #4398: a list that could not load shows why and says nothing about what is in
// it: no "none" line and no count. One that loaded before keeps its rows.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const down = () => reply({ status: 500, title: "Internal Server Error", detail: "the database is down" }, 500);

async function page(ui: () => ReturnType<typeof Vendors>, table: Table) {
  const server = serve({ "/auth/me": me, "/severity-levels": { severity_levels: [] }, ...table });
  const view = render(() => <SignedIn>{ui()}</SignedIn>);
  await server.settle();
  return Object.assign(view, { server });
}

const says = () => document.body.textContent ?? "";

describe("a flat list that could not load", () => {
  it("Vendors shows the error and no empty line", async () => {
    await page(() => <Vendors />, { "/vendors": down, "/products": { products: [] } });
    expect(await screen.findByText(/Could not load vendors: the database is down/)).toBeInTheDocument();
    expect(says()).not.toContain("No vendors");
  });

  it("does not say an addressed row is not there", async () => {
    window.history.pushState({}, "", "/web/vendors?open=local/boreal");
    await page(() => <Vendors />, { "/vendors": down, "/products": { products: [] } });
    expect(screen.queryByTestId("drawer-miss")).toBeNull();
  });

  it("keeps its rows when it loaded before and could not load again", async () => {
    const v = { id: uuidFor("v"), name: "boreal", label: "Boreal", kind: "manufacturer", namespace: "local", official: false };
    const { server } = await page(() => <Vendors />, { "/vendors": { vendors: [v] }, "/products": { products: [] } });
    server.set("/vendors", down);
    await revalidated();
    await server.settle();
    expect(says()).toContain("Could not load vendors");
    expect(says()).toContain("Boreal");
  });

  it("Alarms shows the error, no empty line and no count", async () => {
    window.history.pushState({}, "", "/web/alarms");
    await page(() => <Alarms />, { "/alarms": down });
    expect(says()).toContain("Could not load alarms");
    expect(says()).not.toContain("No active alarms");
    expect(screen.queryByTestId("alarm-count")).toBeNull();
  });

  it("Alarms does not show one filter's rows and count as another's", async () => {
    window.history.pushState({}, "", "/web/alarms");
    const alarm = { id: uuidFor("a"), owner_kind: "component", component: "cam-1", component_id: uuidFor("cam-1"), severity: "critical", message: "no signal", raised_at: new Date().toISOString(), active: true, acknowledged: false, above: [], systems: [] };
    let to!: ReturnType<typeof useSearchParams>[1];
    const Probe = () => {
      to = useSearchParams()[1];
      return <Alarms />;
    };
    const { server } = await page(() => <Probe />, { "/alarms": { alarms: [alarm] } });
    expect(says()).toContain("no signal");
    server.set("/alarms", down);
    to({ state: "cleared" });
    await server.settle();
    expect(says()).toContain("Could not load alarms");
    expect(says()).not.toContain("no signal");
    expect(screen.queryByTestId("alarm-count")).toBeNull();
  });
});

describe("a tree list that could not load", () => {
  it("Files shows the error and no empty line", async () => {
    window.history.pushState({}, "", "/web/files");
    await page(() => <Files />, { "/files": down });
    expect(says()).toContain("Could not load files");
    expect(says()).not.toContain("No files");
  });
});

describe("Explore", () => {
  const view = { locations: [{ id: uuidFor("hq"), name: "hq", label: "HQ", location_type: "site" }], systems: [] };
  const table: Table = {
    "/views/fleet": view,
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
    "/component-types": { component_types: [] },
    "/products": { products: [] },
    "/standards": { standards: [] },
    "/alarms": { alarms: [] },
    "/tags": { tags: [] },
  };

  it("does not call a location empty when the components could not be read", async () => {
    window.history.pushState({}, "", "/web/explore");
    await page(() => <Explore />, { ...table, "/components": down });
    expect(says()).toContain("Could not load components: the database is down");
    expect(says()).not.toContain("Empty");
    expect(says()).not.toContain("no components yet");
  });

  it("keeps the outline when the fleet could not be read again", async () => {
    window.history.pushState({}, "", "/web/explore");
    const { server } = await page(() => <Explore />, table);
    server.set("/views/fleet", down);
    await revalidated();
    await server.settle();
    expect(says()).toContain("the database is down");
    expect(says()).toContain("HQ");
  });
});

describe("Retry on Explore", () => {
  const table: Table = {
    "/views/fleet": { locations: [{ id: uuidFor("hq"), name: "hq", label: "HQ", location_type: "site" }], systems: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
    "/component-types": { component_types: [] },
    "/products": { products: [] },
    "/standards": { standards: [] },
    "/alarms": { alarms: [] },
    "/tags": { tags: [] },
  };

  for (const [what, failed] of [["every read", ["/views/fleet", "/components"]], ["the components alone", ["/components"]]] as const) {
    it(`asks again for what failed, when ${what} failed`, async () => {
      window.history.pushState({}, "", "/web/explore");
      const { server } = await page(() => <Explore />, { ...table, ...Object.fromEntries(failed.map((p) => [p, down])) });
      for (const p of failed) server.set(p, table[p]);
      const retries = screen.getAllByRole("button", { name: "Retry" });
      expect(retries).toHaveLength(1);
      fireEvent.click(retries[0]);
      await server.settle();
      expect(says()).not.toContain("the database is down");
      expect(says()).toContain("HQ");
    });
  }
});

describe("a list still on its way", () => {
  const never = () => new Promise<never>(() => {});

  it("Files does not say nothing matches", async () => {
    window.history.pushState({}, "", "/web/files");
    serve({ "/auth/me": me, "/severity-levels": { severity_levels: [] }, "/files": never });
    render(() => <SignedIn><Files /></SignedIn>);
    expect(await screen.findByText("Loading…")).toBeInTheDocument();
    expect(says()).not.toContain("No files");
  });

  it("Alarms does not count zero", async () => {
    window.history.pushState({}, "", "/web/alarms");
    serve({ "/auth/me": me, "/severity-levels": { severity_levels: [] }, "/alarms": never });
    render(() => <SignedIn><Alarms /></SignedIn>);
    expect(await screen.findByTestId("alarm-queue")).toBeInTheDocument();
    await screen.findAllByTestId("list-loading-row");
    expect(screen.queryByTestId("alarm-count")).toBeNull();
  });
});

describe("a role's permissions", () => {
  const never = () => new Promise<never>(() => {});

  it("are not called unavailable while the roles are being read", async () => {
    serve({ "/auth/me": me, "/roles": never });
    render(() => <RoleDetail id="viewer" />);
    expect(await screen.findByText("Loading…")).toBeInTheDocument();
    expect(says()).not.toContain("no longer available");
  });

  it("say why they could not be read, with Retry", async () => {
    await page(() => <RoleDetail id="viewer" />, { "/roles": down });
    expect(says()).toContain("Could not load this role: the database is down");
    expect(says()).not.toContain("no longer available");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});

describe("lists inside detail pages", () => {
  const cannot = /the database is down/;
  const failed = { detail: "the database is down" };

  // Both sit under their page's own error banner.
  it.each([
    ["sessions", () => <SessionsList sessions={[]} failed={failed} emptyLabel="No active sessions." />, "No active sessions"],
    ["identity links", () => <IdentityLinksList links={[]} failed={failed} emptyLabel="Not linked." />, "Not linked"],
  ])("%s say no empty line", (_, ui, empty) => {
    render(ui);
    expect(says()).not.toContain(empty);
  });

  it("related entities show the error and no empty line", () => {
    render(() => <RelatedList label="Members" items={[]} failed={failed} empty="No members yet." />);
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("No members yet");
  });

  it("tags", async () => {
    await page(() => <TagAdder kind="component" name="c1" canUpdate={false} canCreateKey={false} />, { "/components/{name}:listTags": down, "/tags": { tags: [] } });
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("No tags set");
  });

  it("endpoints", async () => {
    await page(() => <ReachabilityPanel name="c1" />, { "/components/{name}/reachability": down });
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("No endpoints");
  });

  it("effective values", async () => {
    await page(() => <ResolutionPanel component="c1" />, {
      "/components/{name}/memberships": { memberships: [] },
      "/components/{name}/effective-tags": down,
      "/components/{name}/effective-variables": { variables: [] },
      "/components/{name}/effective-secrets": { secrets: [] },
      "/components/{name}/effective-placement": { candidates: [] },
    });
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("No values reach");
  });

  it("effective values, when only the secrets could not load", async () => {
    await page(() => <ResolutionPanel component="c1" />, {
      "/components/{name}/memberships": { memberships: [] },
      "/components/{name}/effective-tags": { tags: [] },
      "/components/{name}/effective-variables": { variables: [] },
      "/components/{name}/effective-secrets": down,
      "/components/{name}/effective-placement": { candidates: [] },
    });
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("No values reach");
  });

  it("effective values for someone who may not read secrets", async () => {
    await page(() => <ResolutionPanel component="c1" />, {
      "/components/{name}/memberships": { memberships: [] },
      "/components/{name}/effective-tags": { tags: [] },
      "/components/{name}/effective-variables": { variables: [] },
      "/components/{name}/effective-secrets": () => reply({ status: 403, title: "Forbidden" }, 403),
      "/components/{name}/effective-placement": { candidates: [] },
    });
    expect(says()).not.toMatch(cannot);
    expect(says()).toContain("No values reach");
  });

  it("one metric that could not load leaves the others their words", async () => {
    const metric = (name: string) => ({ metric_type_name: name, data_type: "float", from_contract: true, is_sampled: true });
    await page(
      () => (
        <CursorProvider cursor={createCursor()}>
          <TimelineOverlay starred={[{ key: "temp", lane: "metric" }, { key: "load", lane: "metric" }]} kind="components" id="c1" range={DEFAULT_RANGE} />
        </CursorProvider>
      ),
      {
        "/components/{name}/health": down,
        "/components/{name}/alarms": down,
        "/components/{name}/commands": down,
        "/components/{name}/properties": { properties: [] },
        "/components/{name}/metrics": { metrics: [metric("temp"), metric("load")] },
        "/property-types": { properties: [] },
        "/event-rules": { event_rules: [] },
        "POST /views:run": (req) => {
          const b = (req.body as { bindings: { primitive: string; keys?: string[] }[] }).bindings[0];
          return b.primitive === "metric" && b.keys?.[0] === "load" ? { results: [{ metric: [] }] } : down();
        },
      },
    );
    expect(says().split("No data in range").length - 1).toBe(1);
  });

  it("alarms on a component", async () => {
    await page(() => <AlarmsPanel component="c1" canUpdate={false} />, { "/components/{name}/alarms": down });
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("Nothing is wrong here");
  });

  it("telemetry", async () => {
    await page(() => <TelemetryTab id="c1" componentId="c1" host="page" drivers={[]} probes={[]} range={DEFAULT_RANGE} reporter="it" canRemove={false} onRemove={async () => {}} />, {
      "/components/{name}/properties": down,
      "/components/{name}/metrics": down,
      "/components/{name}/instances": { instances: [] },
      "/property-types": { property_types: [] },
      "POST /views:run": { results: [] },
      "/views:watch": () => new Promise(() => {}),
    });
    expect(says()).toMatch(cannot);
    expect(says()).not.toContain("Nothing collected yet");
    expect(says()).not.toContain("No value matches");
    expect(screen.queryByTestId("telemetry-count")).toBeNull();
  });

  it("the timeline's lanes", async () => {
    await page(
      () => (
        <CursorProvider cursor={createCursor()}>
          <TimelineOverlay starred={[]} kind="components" id="c1" range={DEFAULT_RANGE} />
        </CursorProvider>
      ),
      {
        "/components/{name}/health": down,
        "/components/{name}/alarms": down,
        "/components/{name}/commands": down,
        "/components/{name}/properties": down,
        "/components/{name}/metrics": down,
        "/property-types": { properties: [] },
        "/event-rules": { event_rules: [] },
        "POST /views:run": down,
      },
    );
    expect(says()).toContain("Some lanes could not be read.");
    for (const none of ["No health recorded", "No alarm raised", "No event recorded", "No log line", "No command issued", "No property picked", "No metric picked"]) {
      expect(says()).not.toContain(none);
    }
    // The axis's first time (01:34) may follow a header, so a zero count is a
    // 0 that does not start a time.
    expect(says()).not.toMatch(/(Alarms|Properties|Metrics|Events|Logs|Commands)0(?!\d?:)/);
  });

  it("a detail page that loaded keeps it when it could not load again", () => {
    let retried = 0;
    render(() => (
      <DetailGate noun="system" missing={false} pending={false} error="the database is down" loaded onRetry={() => retried++}>
        <p>its members</p>
      </DetailGate>
    ));
    expect(says()).toContain("its members");
    expect(says()).toContain("the database is down");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(retried).toBe(1);
  });
});

// #4398: a list that could not load can be read again from where it says so.
describe("Retry on a list that could not load", () => {
  it("is on a flat list, and reads it again", async () => {
    const { server } = await page(() => <Vendors />, { "/vendors": down, "/products": { products: [] } });
    server.set("/vendors", { vendors: [] });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(says()).not.toContain("Could not load");
  });

  it("is on a tree list, and reads it again", async () => {
    window.history.pushState({}, "", "/web/files");
    const { server } = await page(() => <Files />, { "/files": down });
    server.set("/files", { files: [] });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(says()).not.toContain("Could not load");
  });
});

describe("Telemetry's count", () => {
  const never = () => new Promise<never>(() => {});
  const tab = (over: Table, owner: "components" | "systems" = "components", probes: { probesPending?: boolean; probesError?: unknown } = {}) =>
    page(() => <TelemetryTab owner={owner} id="c1" componentId="c1" host="page" drivers={[]} probes={[]} {...probes} range={DEFAULT_RANGE} reporter="it" canRemove={false} onRemove={async () => {}} />, {
      "/components/{name}/properties": { properties: [] },
      "/components/{name}/metrics": { metrics: [] },
      "/components/{name}/instances": { keys: [] },
      "/systems/{name}/properties": { properties: [] },
      "/systems/{name}/metrics": { metrics: [] },
      "/property-types": { property_types: [] },
      "POST /views:run": { results: [] },
      "/views:watch": never,
      ...over,
    });

  for (const owner of ["components", "systems"] as const) {
    it(`is not said while the ${owner} values are being read`, async () => {
      await tab({ [`/${owner}/{name}/metrics`]: never }, owner);
      expect(screen.queryByTestId("telemetry-count")).toBeNull();
    });
  }

  it("is not said while the probes are being read", async () => {
    await tab({}, "components", { probesPending: true });
    expect(screen.queryByTestId("telemetry-count")).toBeNull();
    expect(says()).not.toContain("Nothing collected yet");
  });

  it("is not said when the probes could not be read, and why is", async () => {
    await tab({}, "components", { probesError: { status: 500, detail: "the database is down" } });
    expect(screen.queryByTestId("telemetry-count")).toBeNull();
    expect(says()).toContain("Could not load every value: the database is down");
    expect(says()).not.toContain("Nothing collected yet");
  });

  it("gives a system's failed values a Retry that reads them again", async () => {
    const { server } = await tab({ "/systems/{name}/metrics": down }, "systems");
    server.set("/systems/{name}/metrics", { metrics: [] });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(says()).not.toContain("Could not load");
    expect(screen.getByTestId("telemetry-count")).toBeInTheDocument();
  });
});
