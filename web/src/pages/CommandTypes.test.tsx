import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import CommandTypes from "./CommandTypes";
import { type CommandTypeRow } from "../lib/command_types";
import { type PropertyRow } from "../lib/properties";
import { type MetricRow } from "../lib/metric_types";
import { type Me } from "../lib/auth";
import { reply, serve, type Req } from "../testing/server";
import { comeBack } from "../testing/tab";
import { SignedIn } from "../testing/signed_in";
import { revalidated } from "../lib/read";

// The Command Types page is a single FlatList over the /command-types catalog.
// Official types are read-only; a custom type is writable only when the caller holds
// command_type:create / command_type:update. The fake server answers its reads.
const seed: CommandTypeRow[] = [
  { name: "set-input", label: "Set input", target_property_type: "video-input", settle_window_seconds: 15, namespace: "builtin", official: true },
  { name: "reboot", label: "Reboot", settle_window_seconds: 0, namespace: "builtin", official: true },
  { name: "set-volume", label: "Set volume", target_property_type: "audio-level", settle_window_seconds: 5, namespace: "local", official: false },
  // The other arm of the exclusive arc (#596): a metric-targeted type.
  { name: "set-gain", label: "Set gain", target_metric_type: "mic-gain", settle_window_seconds: 5, namespace: "local", official: false },
];

// The target picker draws its menu from both classifier catalogs.
const properties: PropertyRow[] = [
  { name: "video-input", data_type: "string", label: "Video input", namespace: "builtin", official: true },
  { name: "audio-level", data_type: "string", label: "Audio level", namespace: "local", official: false },
];
const metrics: MetricRow[] = [
  { name: "mic-gain", data_type: "float", label: "Mic gain", namespace: "local", official: false },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

const asides = () => document.querySelectorAll("aside[data-blade]");

// lateCatalogs starts BOTH classifier catalogs empty, so a test can deliver them
// one at a time and reproduce the order the target picker actually hits: the
// command type is in hand before either catalog answers.
// The server the last mount started; a test waits on it after a click opens a form.
let current!: ReturnType<typeof serve>;
const quiet = () => current.settle();

async function mount(me: Me = admin, lateCatalogs = false) {
  const server = serve({
    "/auth/me": me,
    "/command-types": { command_types: seed },
    "/drivers": { drivers: [] },
    "/property-types": { properties: lateCatalogs ? [] : properties },
    "/metric-types": { metric_types: lateCatalogs ? [] : metrics },
    "POST /command-types": (req: Req) => reply({ name: (req.body as { name: string }).name, settle_window_seconds: 0, official: false }, 201),
  });
  current = server;
  const view = render(() => <SignedIn><CommandTypes /></SignedIn>);
  await server.settle();
  return Object.assign(view, { server });
}

describe("Command Types page", () => {
  it("lists the seeded command types with their target and settle window", async () => {
    await mount();
    expect(screen.getByText("set-input")).toBeTruthy();
    expect(screen.getByText("reboot")).toBeTruthy();
    expect(screen.getByText("video-input")).toBeTruthy();
    // reboot is fire-and-forget (no target).
    expect(screen.getByText("fire-and-forget")).toBeTruthy();
  });

  // One identity column carries both operator-facing identities, so the separate
  // label column is gone. The header is the one word every list uses, even though
  // this catalog's names may be dotted (set-input, icmp-rtt-avg) rather than kebab.
  it("carries the label and the name in a single Name column", async () => {
    await mount();
    const headers = screen.getAllByRole("columnheader").map((h) => h.textContent?.trim());
    expect(headers).toContain("Name");
    expect(headers).not.toContain("Label");
    expect(screen.getByText("Set input")).toBeTruthy();
    expect(screen.getByText("set-input")).toBeTruthy();
  });

  it("shows New command type for a caller holding command_type:create", async () => {
    await mount(admin);
    expect(screen.getByText("New command type")).toBeTruthy();
  });

  it("hides New command type from a read-only viewer", async () => {
    await mount(viewer);
    expect(screen.queryByText("New command type")).toBeNull();
  });

  // The Target column shows whichever arm is set, with the lane named so a
  // property target and a metric target are distinguishable at a glance.
  // An official row keeps its footer: the Edit / Delete pair renders in the
  // usual spots, greyed, with the official reason on each button's tooltip
  // wrapper. The old in-body banner is gone; the reason lives on the buttons.
  it("an official row greys Edit and Delete with the official reason instead of a body banner", async () => {
    await mount(admin);
    fireEvent.click(screen.getByText("set-input"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el || /not found/.test(el.textContent ?? "")) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(within(blade).queryByRole("alert")).toBeNull();
    expect(within(blade).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();
  });

  it("shows a metric-armed target with its lane hint", async () => {
    await mount();
    expect(screen.getByText("mic-gain")).toBeTruthy();
    expect(screen.getAllByText("metric").length).toBeGreaterThan(0);
    expect(screen.getAllByText("property").length).toBeGreaterThan(0);
  });

  // The blade's edit mode authors the target on either arm: one picker over
  // both catalogs, one selection setting one arm.
  it("offers the target picker over both catalogs in the blade's edit mode", async () => {
    await mount(admin);
    fireEvent.click(screen.getByText("Set volume"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el || /not found/.test(el.textContent ?? "")) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await quiet();
    const picker = within(blade).getByRole("combobox");
    expect(within(picker).getByRole("group", { name: "Properties" })).toBeTruthy();
    expect(within(picker).getByRole("group", { name: "Metrics" })).toBeTruthy();
    // One selection sets one arm; the current target is the selected option.
    expect((picker as HTMLSelectElement).value).toBe("property:audio-level");
  });

  it("shows a metric-targeted type's own target when the metric catalog answers last", async () => {
    // The picker draws one menu from TWO catalogs, so it has to re-take its value
    // whichever one answers last: a <select> keeps no value it has no option for
    // (#772). set-gain targets a METRIC, so delivering the properties first must
    // not be enough, which is what makes this prove both sources are tracked
    // rather than just the first.
    const { server } = await mount(admin, true);
    fireEvent.click(screen.getByText("Set gain"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el || /not found/.test(el.textContent ?? "")) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await quiet();
    const picker = () => within(blade).getByRole("combobox") as HTMLSelectElement;
    expect(picker().value).toBe("");

    server.set("/property-types", { properties });
    await revalidated();
    await server.settle();
    await waitFor(() => expect(within(picker()).queryByRole("option", { name: "Video input" })).toBeTruthy());
    expect(picker().value).toBe(""); // still nothing to hold: its arm is the other catalog

    server.set("/metric-types", { metric_types: metrics });
    await revalidated();
    await server.settle();

    await waitFor(() => expect(picker().value).toBe("metric:mic-gain"));
  });

  it("offers the target picker over both catalogs on the create form", async () => {
    await mount(admin);
    fireEvent.click(screen.getByText("New command type"));
    await quiet();
    const picker = await waitFor(() => screen.getByRole("combobox"));
    expect(within(picker).getByRole("group", { name: "Properties" })).toBeTruthy();
    expect(within(picker).getByRole("group", { name: "Metrics" })).toBeTruthy();
  });
});

// #718: the settle window is a decision a settleable type asks for, so the console
// must stop answering it. The form used to seed the field with "0" and fold it with
// `Number(settle()) || 0`, so a type naming a target arm was created with a window
// judged at the instant of issue that nobody typed. Zero itself stays legal
// (ADR-0108 makes it a statement of intent, and reboot ships it); what changes is
// that the operator has to state it.
describe("Command Types settle window", () => {
  let server!: Awaited<ReturnType<typeof mount>>["server"];
  const openCreate = async () => {
    ({ server } = await mount(admin));
    fireEvent.click(screen.getByText("New command type"));
    await quiet();
    return await waitFor(() => screen.getByLabelText("Settle window (seconds)") as HTMLInputElement);
  };
  const submitBtn = () => screen.getByText("Create command type").closest("button") as HTMLButtonElement;
  const nameField = () => screen.getByLabelText("Name") as HTMLInputElement;
  const targetPicker = () => screen.getByLabelText("Target") as HTMLSelectElement;

  it("does not volunteer a window on the create form", async () => {
    const settle = await openCreate();
    expect(settle.value).toBe("");
  });

  it("refuses to create a settleable type until the window is stated", async () => {
    const settle = await openCreate();
    fireEvent.input(nameField(), { target: { value: "set-power" } });
    // No target arm yet: fire-and-forget, and nothing is owed.
    expect(submitBtn().disabled).toBe(false);
    fireEvent.change(targetPicker(), { target: { value: "property:audio-level" } });
    expect(submitBtn().disabled).toBe(true);
    expect(screen.getByText(/needs a settle window/i)).toBeTruthy();
    fireEvent.input(settle, { target: { value: "15" } });
    expect(submitBtn().disabled).toBe(false);
  });

  it("creates a fire-and-forget type with no window on the wire at all", async () => {
    await openCreate();
    fireEvent.input(nameField(), { target: { value: "restart" } });
    fireEvent.click(submitBtn());
    await waitFor(() => expect(server.callsTo("POST", "/command-types")).toHaveLength(1));
    expect(Object.keys(server.callsTo("POST", "/command-types")[0].body as object)).not.toContain("settle_window_seconds");
  });

  it("accepts a stated zero beside a target and says what zero does there", async () => {
    const settle = await openCreate();
    fireEvent.input(nameField(), { target: { value: "set-power" } });
    fireEvent.change(targetPicker(), { target: { value: "property:audio-level" } });
    fireEvent.input(settle, { target: { value: "0" } });
    expect(submitBtn().disabled).toBe(false);
    expect(screen.getByText(/judged at the moment it is issued/i)).toBeTruthy();
  });

  // The server refuses a negative with a 422 (#718's first half). The `min="0"`
  // that used to sit on this input never could: the drawer's action bar is
  // portaled outside the <form>, so native constraint validation never runs on the
  // path the operator uses. This test drives that path, and it is what the rule
  // rests on now that the attribute is gone (#724).
  it("refuses a negative window before the server does", async () => {
    const settle = await openCreate();
    const asked = server.calls.length;
    fireEvent.input(nameField(), { target: { value: "set-power" } });
    fireEvent.input(settle, { target: { value: "-5" } });
    expect(submitBtn().disabled).toBe(true);
    expect(screen.getByText(/cannot be negative/i)).toBeTruthy();
    fireEvent.click(submitBtn());
    expect(server.calls).toHaveLength(asked);
  });

  it("refuses to save a settleable type whose window has been cleared", async () => {
    await mount(admin);
    fireEvent.click(screen.getByText("Set volume"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el || /not found/.test(el.textContent ?? "")) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await quiet();
    const settle = within(blade).getByLabelText("Settle window (seconds)") as HTMLInputElement;
    expect(settle.value).toBe("5");
    const save = () => within(blade).getByText("Save").closest("button") as HTMLButtonElement;
    expect(save().disabled).toBe(false);
    fireEvent.input(settle, { target: { value: "" } });
    expect(save().disabled).toBe(true);
    expect(within(blade).getByText(/needs a settle window/i)).toBeTruthy();
  });

  it("refuses to save a type with no target whose window has been emptied (#4183)", async () => {
    const { server } = await mount(admin);
    server.set("/command-types", { command_types: [...seed, { name: "power-cycle", label: "Power cycle", settle_window_seconds: 7, namespace: "local", official: false }] });
    await comeBack(server);
    fireEvent.click(screen.getByText("Power cycle"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el || /not found/.test(el.textContent ?? "")) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await quiet();
    const settle = within(blade).getByLabelText("Settle window (seconds)") as HTMLInputElement;
    expect(settle.value).toBe("7");
    fireEvent.input(settle, { target: { value: "" } });
    expect((within(blade).getByText("Save").closest("button") as HTMLButtonElement).disabled).toBe(true);
    expect(within(blade).getByText(/0 or more/i)).toBeTruthy();
  });
});
