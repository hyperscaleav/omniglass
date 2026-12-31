import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { fireEvent, render, screen, within, waitFor } from "./testing/render";
import { reply, serve, type Table } from "./testing/server";
import { SignedIn } from "./testing/signed_in";
import { uuidFor } from "./lib/testids";
import type { Me } from "./lib/auth";
import type { JSX } from "@solidjs/web";
import { createSignal } from "solid-js";
import { createFormActions, FormActionsContext } from "./lib/formactions";
import { BladeEditContext, BladesContext, createBladeController, createEditSlot } from "./lib/blades";
import AddRelationship from "./components/AddRelationship";
import AddSimSystemForm from "./components/AddSimSystemForm";
import CreateSecretForm from "./components/CreateSecretForm";
import MoveEntity from "./components/MoveEntity";
import LocationSelect from "./components/LocationSelect";
import { OutpostSelect } from "./components/endpointBlades";
import SystemFromStandardForm from "./components/SystemFromStandardForm";
import PlacementPanel from "./components/PlacementPanel";
import PlacementLine from "./components/PlacementLine";
import ServiceHoursPanel from "./components/ServiceHoursPanel";
import ServiceHoursLine from "./components/ServiceHoursLine";
import SecretPicker from "./components/SecretPicker";
import RulePreview from "./components/RulePreview";
import RuleBindings from "./components/RuleBindings";
import { EntityCreateForm } from "./components/EntityForm";
import PlatformCapacity from "./pages/PlatformCapacity";
import PlatformSimulation from "./pages/PlatformSimulation";
import PlatformServiceHours from "./components/PlatformServiceHours";
import StartFromTemplateForm from "./components/StartFromTemplateForm";
import SlotsPanel from "./components/SlotsPanel";
import UnmatchedRecordPanel from "./components/UnmatchedRecordPanel";
import EffectiveRules from "./components/EffectiveRules";

// #4490: a choice list that could not load is named, with a Retry. A list the
// person may not see says so, with no Retry. A truly empty list keeps its words.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const down = () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502);
const refused = () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403);
const says = () => document.body.textContent ?? "";

const inForm = (ui: () => JSX.Element) => () => <FormActionsContext value={createFormActions()}>{ui()}</FormActionsContext>;

async function page(ui: () => JSX.Element, table: Table, as: Me = me) {
  const server = serve({ "/auth/me": as, "/severity-levels": { severity_levels: [] }, ...table });
  const view = render(() => (
    <SignedIn>
      <BladesContext value={createBladeController()}>
        <BladeEditContext value={createEditSlot()}>{ui()}</BladeEditContext>
      </BladesContext>
    </SignedIn>
  ));
  await server.settle();
  return Object.assign(view, { server });
}

const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const id = uuidFor("c1");
const sid = uuidFor("s1");

type Place = {
  name: string;
  ui: () => JSX.Element;
  table: Table;
  path: string;
  what: string;
  // Today's words for a truly empty list.
  none?: string;
  // What the person does to reach the list.
  open?: () => void | Promise<void>;
  // The failure to serve, where a 502 is asked again before it shows.
  fail?: typeof down;
  // What Retry gets, where the table's empty answer is not a whole page.
  healed?: object;
};

const hours = { source: "default", assigned_here: false, schedule: { name: "always", label: "Always", weekly: [], time_zone: "UTC" }, candidates: [] };
const openPicker = () => {
  const input = screen.getAllByRole("combobox")[0];
  input.focus();
  fireEvent.keyDown(input, { key: "ArrowDown" });
};

const emptyLocations: Table = { "/locations": { locations: [] }, "/location-types": { location_types: [] } };

const places: Place[] = [
  {
    name: "add a relationship",
    ui: () => <AddRelationship component="c1" onClose={() => {}} />,
    table: { "/components": { components: [] } },
    path: "/components",
    what: "components",
    none: "No component matches",
  },
  ...(
    [
      ["/standards", "standards", { standards: [] }, "No standards yet"],
      ["/system-types", "system types", { system_types: [] }, "No system types yet"],
      ["/locations", "locations", { locations: [] }, undefined],
    ] as const
  ).map(([path, what, , none]): Place => ({
    name: `add a simulated system, ${what}`,
    ui: inForm(() => <AddSimSystemForm outposts={["edge-1"]} close={() => {}} onAdded={() => {}} />),
    table: { "/standards": { standards: [] }, "/system-types": { system_types: [] }, ...emptyLocations },
    path,
    what,
    none,
  })),
  {
    name: "create a secret, types",
    ui: inForm(() => <CreateSecretForm onCreated={() => {}} />),
    table: { "/secret-types": { secret_types: [] }, "/components": { components: [] }, ...emptyLocations },
    path: "/secret-types",
    what: "secret types",
  },
  {
    name: "choose a location",
    ui: () => <LocationSelect value="" onChange={() => {}} rootLabel="None" />,
    table: emptyLocations,
    path: "/locations",
    what: "locations",
  },
  {
    name: "choose an outpost",
    ui: () => <OutpostSelect value="" onChange={() => {}} />,
    table: { "/outposts": { outposts: [] } },
    path: "/outposts",
    what: "outposts",
  },
  {
    name: "system from a standard",
    ui: inForm(() => <SystemFromStandardForm onDone={() => {}} />),
    table: { "/standards": { standards: [] }, "/system-types": { system_types: [] }, "/products": { products: [] }, "/component-types": { component_types: [] }, "/outposts": { outposts: [] }, ...emptyLocations },
    path: "/standards",
    what: "standards",
  },
  {
    name: "placement",
    ui: () => <PlacementPanel kind="component" id={id} canEdit />,
    table: { "/outposts": { outposts: [] }, "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] } },
    path: "/outposts",
    what: "outposts",
  },
  {
    name: "the placement line",
    ui: () => <PlacementLine kind="component" id={id} />,
    table: { "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] } },
    path: "/components/{name}/effective-placement",
    what: "who collects",
  },
  {
    name: "service hours, the schedules",
    ui: () => <ServiceHoursPanel kind="system" id={sid} canEdit />,
    table: { "/schedules": { schedules: [] }, "/systems/{name}/effective-service-hours": hours },
    path: "/schedules",
    what: "schedules",
  },
  {
    name: "the service hours line",
    ui: () => <ServiceHoursLine kind="system" id={sid} />,
    table: { "/systems/{name}/effective-service-hours": hours },
    path: "/systems/{name}/effective-service-hours",
    what: "service hours",
  },
  {
    name: "the secret picker",
    ui: () => <SecretPicker id="s" value="" onChange={() => {}} />,
    table: { "/secrets": { secrets: [] } },
    path: "/secrets",
    what: "secrets",
    none: "No secret you can read",
    open: openPicker,
  },
  {
    name: "a rule preview",
    ui: () => <RulePreview tier="component" hint="h" placeholder="p" run={() => new Promise<never>(() => {})} />,
    table: { "/products": { products: [] }, "/components": { components: [] } },
    path: "/products",
    what: "products",
    none: "No matches",
    open: openPicker,
  },
  {
    name: "rule bindings",
    ui: () => <RuleBindings kind="component-event" rule={{ namespace: "local", name: "hot" }} />,
    table: { "/views/event-rules/{namespace}/{name}/bindings": { bindings: [], bind_points: [] } },
    path: "/views/event-rules/{namespace}/{name}/bindings",
    what: "its bindings",
    none: "Bound nowhere",
  },
  ...(
    [
      ["system", "/standards", "standards"],
      ["system", "/system-types", "system types"],
      ["system", "/systems", "systems"],
      ["system", "/locations", "locations"],
      ["component", "/products", "products"],
      ["component", "/components", "components"],
      ["location", "/location-types", "location types"],
    ] as const
  ).map(([kind, path, what]): Place => ({
    name: `the create form for a ${kind}, ${what}`,
    ui: () => <EntityCreateForm kind={kind} onCreated={() => {}} onCancel={() => {}} />,
    table: {
      "/standards": { standards: [] }, "/system-types": { system_types: [] }, "/systems": { systems: [] },
      "/products": { products: [] }, "/components": { components: [] }, ...emptyLocations,
    },
    path,
    what,
  })),
  {
    name: "platform capacity",
    ui: () => <PlatformCapacity />,
    table: { "/platform/capacity": {} },
    path: "/platform/capacity",
    what: "capacity",
    healed: { queues: [], ceiling: { bottleneck: "", withheld: true }, host_facts: { server_cores: 1, database_cores: 1, server_ram_bytes: 0, speed_ratio: 1 }, plan: null },
    fail: () => reply({ status: 409, title: "Conflict", detail: "the database is down" }, 409),
  },
];

// hidden: an open list hides the rest of the page from a screen reader.
const slot = {
  name: "mic", label: "Microphone", quorum: 1, quorum_default: 1, accepted_types: [], pinned_products: [], holds: "components",
  accepted_standards: [], accepted_standard_ids: [], accepted_type_ids: [], pinned_product_ids: [], position_labels: [],
  route_instances: [], from_standard: false, assigned_to: [], positions: [], assigned: 0, understaffed: 1,
};
const record = { relationship_type: "monitors", value: "room-4", values: [], keys: [], first_seen: "2026-12-01T00:00:00Z", last_seen: "2026-12-01T00:00:00Z" };
const slotsTable: Table = {
  "/systems/{name}/slots": { system: "boardroom", slots: [slot] },
  "/components": { components: [] }, "/systems": { systems: [] }, "/component-types": { component_types: [] }, "/products": { products: [] },
  "/standards": { standards: [] }, "/systems/{name}/relationships": { system: "boardroom", relationships: [] },
  "/systems/{name}/health": { owner_kind: "system", owner: "boardroom", health: "healthy", members: [], transitions: [], systems: [], slots: [] },
};

places.push(
  {
    name: "start from a template",
    ui: inForm(() => <StartFromTemplateForm template={{ kind: "standard", name: "huddle", label: "Huddle", standard: { parent: "room" } } as never} all={[]} onDone={() => {}} />),
    table: { "/standards": { standards: [] } },
    path: "/standards",
    what: "standards",
  },
  ...(
    [
      ["/components", "components", { components: [] }],
      ["/products", "products", { products: [] }],
      ["/component-types", "component types", { component_types: [] }],
    ] as const
  ).map(([path, what]): Place => ({
    name: `the slot component picker, ${what}`,
    ui: () => <SlotsPanel system="boardroom" canUpdate />,
    table: slotsTable,
    path,
    what,
  })),
  ...(["/systems", "/components"] as const).map((path): Place => ({
    name: `an unmatched record, ${path.slice(1)}`,
    ui: () => <UnmatchedRecordPanel component="c1" record={record as never} title="room-4" now={Date.now()} closing={false} onClose={() => {}} onLinked={async () => {}} />,
    table: { "/systems": { systems: [] }, "/components": { components: [] }, "/locations": { locations: [] } },
    path,
    what: path.slice(1),
    open: () => { click(/room-4/); },
  })),
  {
    name: "rules that apply here",
    ui: () => <EffectiveRules kinds={["component-event"]} entity={{ kind: "component", id, namespace: "local" }} />,
    table: { "/views/components/{name}/event-rules": { event_rules: [], actions: [] }, "/event-rules": { event_rules: [] }, "/products": { products: [] }, "/components": { components: [] } },
    path: "/views/components/{name}/event-rules",
    what: "the event rules here",
  },
  {
    name: "the rules to bind here",
    ui: () => <EffectiveRules kinds={["component-event"]} entity={{ kind: "component", id, namespace: "local" }} />,
    table: { "/views/components/{name}/event-rules": { event_rules: [], actions: ["bind"] }, "/event-rules": { event_rules: [] } },
    path: "/event-rules",
    what: "event rules",
    open: () => { fireEvent.click(screen.getAllByRole("button", { name: /Bind a rule/ })[0]); },
  },
  {
    name: "the platform's service hours",
    ui: () => <PlatformServiceHours editing />,
    table: { "/platform/service-hours": hours, "/schedules": { schedules: [] } },
    path: "/platform/service-hours",
    what: "service hours",
  },
);

places.push({
  name: "the platform's simulation",
  ui: () => <PlatformSimulation open onOpenChange={() => {}} />,
  table: {
    "/auth/status": { bootstrapped: true, lab: true, presentation: "lab", sso_providers: [] },
    "/simulation": { connected: true, outposts: [] },
    "/views/platform/simulation": { window_seconds: 300, outposts: [] },
    "POST /views:run": { results: [], cursor: "" },
    "/views:watch": () => new Promise<never>(() => {}),
  },
  path: "/views/platform/simulation",
  what: "the simulation",
  fail: () => reply({ status: 409, title: "Conflict", detail: "the database is down" }, 409),
});

const failure = (start: string) => screen.queryAllByRole("alert", { hidden: true }).find((a) => a.textContent?.startsWith(start));

describe.each(places)("$name", (p) => {
  it("names what did not load, offers Retry, and drops the message once it loads", async () => {
    const { server } = await page(p.ui, { ...p.table, [p.path]: p.fail ?? down });
    await p.open?.();
    const message = failure(`Could not load ${p.what}`);
    expect(message, says()).toBeDefined();
    if (p.none) expect(says()).not.toContain(p.none);
    server.set(p.path, p.healed ?? p.table[p.path]);
    fireEvent.click(within(message!).getByRole("button", { name: "Retry", hidden: true }));
    await server.settle();
    expect(failure("Could not load")).toBeUndefined();
  });

  // Capacity keeps its own refusal words, which name the permission.
  it.skipIf(p.what === "capacity")("says a refused list may not be seen, with no Retry", async () => {
    await page(p.ui, { ...p.table, [p.path]: refused });
    await p.open?.();
    expect(failure(`You may not see ${p.what}.`), says()).toBeDefined();
    expect(screen.queryByRole("button", { name: "Retry", hidden: true })).toBeNull();
    if (p.none) expect(says()).not.toContain(p.none);
  });

  it.skipIf(p.what === "capacity")("keeps today's words for an empty list", async () => {
    await page(p.ui, p.table);
    await p.open?.();
    expect(says()).not.toContain("Could not load");
    expect(says()).not.toContain("You may not see");
    if (p.none) await waitFor(() => expect(says()).toContain(p.none!));
  });
});

describe("Retry keeps what the person typed", () => {
  it("in the add a relationship form", async () => {
    const { server } = await page(() => <AddRelationship component="c1" onClose={() => {}} />, { "/components": down });
    const port = screen.getByRole("textbox") as HTMLInputElement;
    fireEvent.input(port, { target: { value: "7" } });
    server.set("/components", { components: [] });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(port.isConnected).toBe(true);
    expect(port.value).toBe("7");
  });
});

describe("move", () => {
  const read = (error: unknown) => {
    const [again, setAgain] = createSignal(0);
    return {
      again,
      read: { data: undefined, error, isPending: false, isLoading: false, isFetching: false, refetch: () => setAgain((n) => n + 1) },
    };
  };
  for (const [status, start] of [[502, "Could not load locations"], [403, "You may not see locations."]] as const) {
    it(`says ${start.toLowerCase()}`, async () => {
      const r = read({ status, detail: "x" });
      await page(() => <MoveEntity kind="component" id="c1" places={[]} parents={[]} reads={{ place: [["locations", r.read]] }} onMoved={() => {}} onPartial={() => {}} />, {});
      click("Move to...");
      expect(failure(start), says()).toBeDefined();
      expect(screen.queryByRole("button", { name: "Retry" }) !== null).toBe(status === 502);
    });
  }

  it("still offers another system when the systems did not load", async () => {
    const r = read({ status: 502, detail: "x" });
    await page(() => <MoveEntity kind="component" id="c1" places={[]} parents={[]} systems={[]} reads={{ system: [["systems", r.read]] }} onMoved={() => {}} onPartial={() => {}} />, {});
    click("Move to...");
    fireEvent.click(screen.getByText("Another system"));
    expect(failure("Could not load systems"), says()).toBeDefined();
  });
});

// A booking calendar is about a system, so its picker never waits on components.
describe("an unmatched systems-only record", () => {
  it.each([["a failed", down], ["a refused", refused]] as const)("keeps its placeholder over %s components read", async (_, lost) => {
    await page(
      () => <UnmatchedRecordPanel component="c1" record={{ ...record, relationship_type: "schedules" } as never} title="room-4" now={Date.now()} closing={false} onClose={() => {}} onLinked={async () => {}} />,
      { "/systems": { systems: [] }, "/components": lost, "/locations": { locations: [] } },
    );
    click(/room-4/);
    expect(screen.getByRole("option", { name: "Pick a system…", hidden: true })).toBeInTheDocument();
  });
});
