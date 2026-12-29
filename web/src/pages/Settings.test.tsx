import { describe, it, expect, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import Settings from "./Settings";
import { type SettingsRead } from "../lib/settings";
import { type Me } from "../lib/auth";
import { settingKeys } from "../lib/settingsValidation";
import { clearToasts, toasts } from "../components/ui/Toast";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { SCHEDULE_ROUTES } from "../testing/schedule";
import { uuidFor } from "../lib/testids";

// The Settings page renders the settings-engine read through the shared KVRow
// primitive: one card per namespace, one KVRow per key. Read mode is a value scan
// with the origin weighted (no badge for the declared default, a neutral "Set in
// console" / "From settings file" badge otherwise) and a drill-in to the layer
// stack; an Edit toggle swaps in the controls with inline save and restore. The
// fake server answers the read and each patch; `>` grants settings:update
// so every write affordance is present.
const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

async function mount(read: SettingsRead, user: Me = me) {
  const server = serve({
    "/auth/me": user,
    "/settings": read,
    "PATCH /settings/{namespace}": read,
    "/platform/service-hours": { id: uuidFor("a-platform"), owner_kind: "platform", schedule: { id: uuidFor("st-always"), name: "always", label: "Always" } },
    "/schedules": SCHEDULE_ROUTES["/schedules"],
  });
  render(() => <SignedIn><Settings /></SignedIn>);
  await server.settle();
  return server;
}

const defaultRead: SettingsRead = {
  values: { ui: { theme: "omniglass-dark", default_landing: "/" } },
  sources: { "ui.theme": "default", "ui.default_landing": "default" },
  locks: {},
};

const enterEdit = () => fireEvent.click(screen.getByRole("button", { name: /edit/i }));

describe("Settings page", () => {
  afterEach(() => {
    clearToasts();
  });

  it("read mode shows the namespace, key labels, and values with no badge for a declared default", async () => {
    await mount(defaultRead);
    expect(await screen.findByText("ui")).toBeTruthy(); // namespace section title
    expect(screen.getByText("theme")).toBeTruthy(); // key label
    expect(screen.getByText("omniglass-dark")).toBeTruthy(); // value, inline in read mode
    // KVRow suppresses the origin badge for the declared default (weight, not a badge).
    expect(screen.queryByText("Default")).toBeNull();
    expect(screen.queryByText("Set in console")).toBeNull();
    // Read mode is a pure scan: no inputs and no Save until you enter Edit.
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  // On a phone the intro used to share its row with the buttons and shrink to a
  // thin strip (#3935). jsdom cannot measure it, so this holds the classes.
  it("stacks the intro above the buttons on a narrow screen", async () => {
    await mount(defaultRead);
    const row = screen.getByText(/Platform preferences resolved down/).parentElement!;
    expect(row.contains(screen.getByRole("button", { name: /restore all defaults/i }))).toBe(true);
    expect(row.classList.contains("flex-col")).toBe(true);
    expect(row.classList.contains("sm:flex-row")).toBe(true);
  });

  it("shows a neutral origin badge for an overridden value in read mode", async () => {
    await mount({ values: { ui: { theme: "omniglass-light" } }, sources: { "ui.theme": "platform" }, locks: {} });
    expect(await screen.findByText("Set in console")).toBeTruthy();
  });

  it("reveals the theme select in edit mode and patches the namespace on Save", async () => {
    const server = await mount(defaultRead);
    enterEdit();
    const select = (await screen.findByRole("combobox", { name: /theme/i })) as HTMLSelectElement;
    expect(select.value).toBe("omniglass-dark");
    expect(Array.from(select.options).map((o) => o.value)).toEqual(["omniglass-dark", "omniglass-light"]);
    fireEvent.change(select, { target: { value: "omniglass-light" } });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(server.callsTo("PATCH", "/settings/ui")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/settings/ui")[0].body).toEqual({ theme: "omniglass-light" });
    // The save lands as a success toast naming the setting (#2485).
    await waitFor(() => expect(toasts().map((t) => [t.tone, t.title])).toEqual([["success", "ui.theme saved"]]));
  });

  it("sources the theme select options from the generated schema", async () => {
    await mount(defaultRead);
    enterEdit();
    const select = (await screen.findByRole("combobox", { name: /theme/i })) as HTMLSelectElement;
    // The options come from settings.schema.gen.ts (the reflected enum), not a
    // hand-kept list, so a struct-tag change reflows the control.
    expect(Array.from(select.options).map((o) => o.value)).toEqual(["omniglass-dark", "omniglass-light"]);
  });

  it("shows an inline error and blocks Save for an out-of-enum value", async () => {
    await mount(defaultRead);
    enterEdit();
    const select = (await screen.findByRole("combobox", { name: /theme/i })) as HTMLSelectElement;
    // Drive the draft off the enum: an out-of-schema value must surface an inline
    // error and remove the Save affordance so the invalid write cannot be submitted.
    fireEvent.change(select, { target: { value: "purple" } });
    expect(await screen.findByText(/must be one of/i)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("marks a locked key and keeps it read-only even in edit mode", async () => {
    await mount({ values: { ui: { theme: "omniglass-dark" } }, sources: { "ui.theme": "platform" }, locks: { "ui.theme": "platform" } });
    expect(await screen.findByText("Locked")).toBeTruthy();
    enterEdit();
    // The locked row stays in read mode, so no editable control appears for it.
    expect(screen.queryByRole("combobox", { name: /theme/i })).toBeNull();
  });

  it("drills in to the layer stack from a read row", async () => {
    await mount({ values: { ui: { theme: "omniglass-light" } }, sources: { "ui.theme": "platform" }, locks: {} });
    // The card lists every declared key, sorted: default_landing, then theme.
    fireEvent.click((await screen.findAllByLabelText("Show resolution"))[1]);
    expect(await screen.findByText("Layer stack")).toBeTruthy();
    expect(screen.getByText("Console binding (platform)")).toBeTruthy();
  });

  // A list-valued setting (the acronym dictionary, #684) is the first setting
  // that is not a scalar. It is edited as text, because a comma-separated line is
  // what an operator wants to type into thirty short words, but it crosses the
  // wire as a JSON array: sending back the joined string is a 422 the server is
  // right to give, and the console must never offer a control whose Save cannot
  // succeed.
  const listRead: SettingsRead = {
    values: { label: { acronyms: ["AV", "DSP"] } },
    sources: { "label.acronyms": "default" },
    locks: {},
  };

  it("renders a list-valued setting as a readable line", async () => {
    await mount(listRead);
    expect(await screen.findByText("acronyms")).toBeTruthy();
    expect(screen.getByText("AV, DSP")).toBeTruthy();
  });

  it("patches a list-valued setting as an array, not the joined string", async () => {
    const server = await mount(listRead);
    enterEdit();
    const input = (await screen.findByRole("textbox")) as HTMLInputElement;
    expect(input.value).toBe("AV, DSP");
    fireEvent.input(input, { target: { value: "AV, DSP, QM55" } });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(server.callsTo("PATCH", "/settings/label")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/settings/label")[0].body).toEqual({ acronyms: ["AV", "DSP", "QM55"] });
  });

  it("patches an integer setting as a number, not the typed text", async () => {
    const retentionRead: SettingsRead = {
      values: { retention: { metric_days: 14 } },
      sources: { "retention.metric_days": "default" },
      locks: {},
    };
    const server = await mount(retentionRead);
    enterEdit();
    // The control is named by its key, so a screen reader and a walkthrough
    // both find it by role.
    const input = (await screen.findByRole("textbox", { name: "metric_days" })) as HTMLInputElement;
    expect(input.value).toBe("14");
    fireEvent.input(input, { target: { value: "7" } });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(server.callsTo("PATCH", "/settings/retention")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/settings/retention")[0].body).toEqual({ metric_days: 7 });
  });

  // A key the server's environment feeds (#2223) says so, and its layer stack
  // places the environment between the settings file and the console.
  it("badges a key the server's environment sets as From environment", async () => {
    await mount({ values: { retention: { metric_days: 30 } }, sources: { "retention.metric_days": "env" }, locks: {} });
    expect(await screen.findByText("From environment")).toBeTruthy();
  });

  it("blocks Save on a list whose entries are empty", async () => {
    await mount(listRead);
    enterEdit();
    const input = (await screen.findByRole("textbox")) as HTMLInputElement;
    fireEvent.input(input, { target: { value: "AV,,DSP" } });
    expect(await screen.findByText(/empty entry/i)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("hides every write affordance for a user without settings:update", async () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "vi" }, permissions: ["ui:read"], grants: [] };
    await mount({ values: { ui: { theme: "omniglass-light" } }, sources: { "ui.theme": "platform" }, locks: {} }, viewer);
    expect(await screen.findByText("theme")).toBeTruthy();
    expect(screen.queryByText("Restore all defaults")).toBeNull();
    expect(screen.queryByRole("button", { name: /edit/i })).toBeNull();
    // No settings:update, so there is no half-held state to explain.
    expect(screen.queryByText(/platform:update/)).toBeNull();
  });

  // A settings write lands at the platform tier, so the server gates it on
  // platform:update on top of settings:update. The console gates on both, and says
  // which half is missing rather than letting the operator earn a 403 on Save.
  it("hides the write affordances and names the missing capability without platform:update", async () => {
    const settingsOnly: Me = { user: { id: "u-s", kind: "person" }, person: { username: "sam" }, permissions: ["settings:read,update"], grants: [] };
    await mount({ values: { ui: { theme: "omniglass-light" } }, sources: { "ui.theme": "platform" }, locks: {} }, settingsOnly);
    expect(await screen.findByText("theme")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /edit/i })).toBeNull();
    expect(screen.queryByText("Restore all defaults")).toBeNull();
    expect(screen.getByText(/platform:update/)).toBeTruthy();
  });

  it("hides the write affordances from an admin of one location and says why", async () => {
    const siteAdmin: Me = { user: { id: "u-k", kind: "person" }, person: { username: "kit" }, permissions: ["settings:read,update", "platform:*"], fleet_permissions: [], grants: [] };
    await mount({ values: { ui: { theme: "omniglass-light" } }, sources: { "ui.theme": "platform" }, locks: {} }, siteAdmin);
    expect(await screen.findByText("theme")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /edit/i })).toBeNull();
    expect(screen.queryByText("Restore all defaults")).toBeNull();
    expect(screen.getByText(/from a grant over the whole install/)).toBeTruthy();
  });

  it("keeps the write affordances when settings:update is paired with platform:update", async () => {
    const both: Me = { user: { id: "u-a", kind: "person" }, person: { username: "ada" }, permissions: ["settings:read,update", "platform:update"], fleet_permissions: ["platform:update"], grants: [] };
    await mount(defaultRead, both);
    expect(await screen.findByRole("button", { name: /edit/i })).toBeTruthy();
    expect(screen.getByText("Restore all defaults")).toBeTruthy();
    // Both halves held, so the explanation stays out of the way.
    expect(screen.queryByText(/platform:update/)).toBeNull();
  });
  it("lists a declared key the cascade leaves unset, as not set, and saves it", async () => {
    // An outpost log window (#1350) has no declared default, so the effective
    // document leaves it out; the page still offers it from the generated
    // schema, or an admin could never set it from the console.
    const retentionRead: SettingsRead = {
      values: { retention: { log_debug_days: 3 } },
      sources: { "retention.log_debug_days": "default" },
      locks: {},
    };
    const server = await mount(retentionRead);
    expect(await screen.findByText("outpost_log_debug_days")).toBeTruthy();
    expect(screen.getAllByText("not set").length).toBeGreaterThan(0);
    enterEdit();
    const input = screen.getByRole("textbox", { name: "outpost_log_debug_days" }) as HTMLInputElement;
    expect(input.value).toBe("");
    // A blank optional row is not set, not invalid: no error until it is typed in.
    expect(screen.queryByText(/whole number/i)).toBeNull();
    fireEvent.input(input, { target: { value: "1" } });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(server.callsTo("PATCH", "/settings/retention")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/settings/retention")[0].body).toEqual({ outpost_log_debug_days: 1 });
  });

  it("teaches an unset key's resolution: no level holds it, and what it follows", async () => {
    await mount({ values: { retention: { log_debug_days: 3 } }, sources: { "retention.log_debug_days": "default" }, locks: {} });
    await screen.findByText("outpost_log_debug_days");
    const row = settingKeys("retention", { log_debug_days: 3 }).indexOf("outpost_log_debug_days");
    fireEvent.click(screen.getAllByLabelText("Show resolution")[row]);
    expect(await screen.findByText(/Not set at any level/)).toBeTruthy();
    expect(screen.getByText(/unset follows log_debug_days/)).toBeTruthy();
    expect(screen.queryByText("effective")).toBeNull();
  });
});
