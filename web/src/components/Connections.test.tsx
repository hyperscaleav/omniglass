import { describe, it, expect } from "vitest";
import { render, fireEvent, waitFor } from "../testing/render";
import StandardConnections from "./StandardConnections";
import SystemConnections from "./SystemConnections";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { type DeclaredSlot } from "../lib/system_slots";
import { type DeclaredConnection, type SystemConnection } from "../lib/standard_connections";
import { type Me } from "../lib/auth";
import { answerConfirms } from "../lib/confirm.testkit";
import { serve, type Req, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { idleWatch } from "../testing/idle_watch";

// The connections a standard declares, and the ones a system has (#3809).

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["*:read"], grants: [] };

const slot = (name: string, label: string): DeclaredSlot => ({
  name, label, quorum: 1, capacity: 1, holds: "components", accepted_types: [], accepted_standards: [], pinned_products: [], position_labels: [],
});

const cord: DeclaredConnection = {
  id: "line-1", kind: "power-cord",
  from: { slot: "pdu", slot_label: "Rack PDU", position: 1, port: "1" },
  to: { slot: "codec", slot_label: "Codec", position: 1 },
};

async function mountStandard(opts: { me?: Me; editing?: boolean; rows?: DeclaredConnection[]; routes?: Table } = {}) {
  const server = serve({
    "/standards/{namespace}/{id}/connections": { connections: opts.rows ?? [cord] },
    "/standards/{namespace}/{id}/slots": { slots: [slot("pdu", "Rack PDU"), slot("codec", "Codec")] },
    "/auth/me": opts.me ?? owner,
    ...opts.routes,
  });
  const edit = createEditSlot();
  if (opts.editing ?? true) edit.begin();
  const result = render(() => (
    <BladeEditContext value={edit}>
      <SignedIn>
        <StandardConnections namespace="local" id="huddle" official={false} />
      </SignedIn>
    </BladeEditContext>
  ));
  await server.settle();
  return { ...result, server };
}

describe("a standard's connections", () => {
  it("reads each as its two ends, with no controls outside edit mode", async () => {
    const { container, queryByLabelText } = await mountStandard({ editing: false });
    expect(container.textContent).toContain("Rack PDU, outlet 1→Codec");
    expect(queryByLabelText("Connection kind")).toBeNull();
    expect(queryByLabelText("Withdraw connection into codec")).toBeNull();
  });

  it("declares one from the picked kind, slots and ports", async () => {
    let posted: Req | undefined;
    const { getByLabelText } = await mountStandard({
      rows: [],
      routes: { "POST /standards/{namespace}/{id}/connections": (req: Req) => { posted = req; return cord; } },
    });
    fireEvent.change(getByLabelText("Connection kind"), { target: { value: "power-cord" } });
    fireEvent.change(getByLabelText("From slot"), { target: { value: "pdu" } });
    fireEvent.input(getByLabelText("From port"), { target: { value: " 1 " } });
    fireEvent.change(getByLabelText("To slot"), { target: { value: "codec" } });
    fireEvent.click(getByLabelText("Declare connection"));
    await waitFor(() => expect(posted).toBeTruthy());
    expect(posted!.body).toEqual({ kind: "power-cord", from_slot: "pdu", from_position: 1, from_port: "1", to_slot: "codec", to_position: 1 });
  });

  it("changes only the port that was edited, and withdraws after a confirm", async () => {
    let patched: Req | undefined;
    let deleted: Req | undefined;
    const { getByLabelText } = await mountStandard({
      routes: {
        "PATCH /standards/{namespace}/{id}/connections/{connection}": (req: Req) => { patched = req; return cord; },
        "DELETE /standards/{namespace}/{id}/connections/{connection}": (req: Req) => { deleted = req; return {}; },
      },
    });
    fireEvent.click(getByLabelText("Change ports into codec"));
    fireEvent.input(getByLabelText("From port"), { target: { value: "2" } });
    fireEvent.click(getByLabelText("Save ports"));
    await waitFor(() => expect(patched).toBeTruthy());
    expect(patched!.body).toEqual({ from_port: "2" });

    answerConfirms(true);
    fireEvent.click(getByLabelText("Withdraw connection into codec"));
    await waitFor(() => expect(deleted).toBeTruthy());
  });
});

const end = (name: string, extra: Partial<SystemConnection["from"]> = {}): SystemConnection["from"] => ({ component: { name, id: `id-${name}` }, ...extra });

const made: SystemConnection = { relationship_id: "r1", kind: "power-cord", source: "from_standard", state: "connected", from: end("pdu-1", { port: "1" }), to: end("codec-1") };
const waiting: SystemConnection = { kind: "power-cord", source: "from_standard", state: "to_apply", from: end("pdu-1", { port: "2" }), to: end("display-1") };

// Long enough for a write a click started to reach the fake server.
const sent = () => new Promise((r) => setTimeout(r, 20));

async function mountSystem(rows: SystemConnection[], opts: { me?: Me; canUpdate?: boolean; routes?: Table } = {}) {
  const server = serve({
    "/systems/{name}/connections": { connections: rows },
    "/views:watch": idleWatch,
    "/auth/me": opts.me ?? owner,
    ...opts.routes,
  });
  const result = render(() => (
    <SignedIn>
      <SystemConnections name="huddle-a" canUpdate={opts.canUpdate ?? true} />
    </SignedIn>
  ));
  await server.settle();
  return { ...result, server };
}

describe("a system's connections", () => {
  it("says where each comes from and offers Apply for what is missing", async () => {
    let applied = false;
    const { container, getByText } = await mountSystem([made, waiting], {
      routes: { "POST /systems/{name}:applyConnections": () => { applied = true; return { connections: [made] }; } },
    });
    expect(container.textContent).toContain("outlet 1");
    expect(container.textContent).toContain("From the standard");
    expect(getByText("To apply")).toBeTruthy();
    fireEvent.click(getByText("Apply"));
    await waitFor(() => expect(applied).toBe(true));
  });

  it("says a row is a removal, and labels no row added on this system", async () => {
    const going: SystemConnection = { ...made, state: "to_apply", change: "remove" };
    const added: SystemConnection = { ...made, relationship_id: "r2", source: "added_here" };
    const { container, getByText } = await mountSystem([going, added]);
    expect(getByText("To apply: remove")).toBeTruthy();
    expect(container.textContent).not.toContain("Added here");
  });

  it("offers no Apply to someone who may not connect", async () => {
    const { queryByText } = await mountSystem([waiting], { me: reader, canUpdate: false });
    expect(queryByText("Apply")).toBeNull();
  });

  it("names a component the reader cannot open, without a link", async () => {
    const hidden: SystemConnection = { ...made, from: { component: { name: "pdu-1" }, port: "1" } };
    const { queryByRole, container } = await mountSystem([hidden]);
    expect(container.textContent).toContain("pdu-1");
    expect(queryByRole("link", { name: "pdu-1" })).toBeNull();
  });

  it("shows nothing for a system with none", async () => {
    const { queryByText } = await mountSystem([]);
    expect(queryByText("Connections")).toBeNull();
  });

  const line: SystemConnection = { ...made, standard_connection_id: "line-1" };

  it("changes only the edited port, and closing the form writes nothing", async () => {
    let patched: Req | undefined;
    const { getByLabelText, queryByLabelText } = await mountSystem([line], {
      routes: { "PATCH /systems/{name}/connection-choices/{line}": (req: Req) => { patched = req; return { connections: [line] }; } },
    });
    expect(queryByLabelText("Use the standard into codec-1")).toBeNull();
    fireEvent.click(getByLabelText("Change ports into codec-1"));
    fireEvent.input(getByLabelText("From port"), { target: { value: "9" } });
    fireEvent.click(getByLabelText("Cancel port edit"));
    await sent();
    expect(patched).toBeUndefined();
    fireEvent.click(getByLabelText("Change ports into codec-1"));
    fireEvent.input(getByLabelText("From port"), { target: { value: " 5 " } });
    fireEvent.click(getByLabelText("Save ports"));
    await waitFor(() => expect(patched).toBeTruthy());
    expect(patched!.body).toEqual({ from_port: "5" });
  });

  it("keeps the port shown when the standard names another", async () => {
    let patched: Req | undefined;
    const behind: SystemConnection = { ...line, state: "to_apply", change: "change", expected_from_port: "2" };
    const { getByLabelText } = await mountSystem([behind], {
      routes: { "PATCH /systems/{name}/connection-choices/{line}": (req: Req) => { patched = req; return { connections: [line] }; } },
    });
    fireEvent.click(getByLabelText("Change ports into codec-1"));
    fireEvent.click(getByLabelText("Save ports"));
    await waitFor(() => expect(patched).toBeTruthy());
    expect(patched!.body).toEqual({ from_port: "1" });
  });

  it("says not wired here only once confirmed", async () => {
    let patched: Req | undefined;
    const { getByLabelText } = await mountSystem([line], {
      routes: { "PATCH /systems/{name}/connection-choices/{line}": (req: Req) => { patched = req; return { connections: [] }; } },
    });
    const asked = answerConfirms(false);
    fireEvent.click(getByLabelText("Not wired here: into codec-1"));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    await sent();
    expect(patched).toBeUndefined();
    answerConfirms(true);
    fireEvent.click(getByLabelText("Not wired here: into codec-1"));
    await waitFor(() => expect(patched).toBeTruthy());
    expect(patched!.body).toEqual({ not_wired: true });
  });

  it("labels a line not wired here, and goes back to the standard", async () => {
    let dropped: Req | undefined;
    const unwired: SystemConnection = { ...line, relationship_id: undefined, source: "not_wired_here", state: "not_wired", chosen: true };
    const { container, getByLabelText, queryByLabelText } = await mountSystem([unwired], {
      routes: { "DELETE /systems/{name}/connection-choices/{line}": (req: Req) => { dropped = req; return { connections: [line] }; } },
    });
    expect(container.textContent).toContain("Not wired here");
    expect(queryByLabelText("Change ports into codec-1")).toBeNull();
    fireEvent.click(getByLabelText("Use the standard into codec-1"));
    await waitFor(() => expect(dropped).toBeTruthy());
  });

  it("offers only not wired here to someone who may not issue commands", async () => {
    const updater: Me = { user: { id: "u", kind: "person" }, permissions: ["*:read", "system:update", "component:update"], grants: [] };
    const chosen: SystemConnection = { ...line, source: "changed_here", chosen: true };
    const { getByLabelText, queryByLabelText } = await mountSystem([chosen], { me: updater });
    await waitFor(() => expect(getByLabelText("Not wired here: into codec-1")).toBeTruthy());
    expect(queryByLabelText("Change ports into codec-1")).toBeNull();
    expect(queryByLabelText("Use the standard into codec-1")).toBeNull();
  });

  it("offers no choice on a row of no line, or to someone who may not change it", async () => {
    const { queryByLabelText } = await mountSystem([{ ...made, source: "added_here" }]);
    expect(queryByLabelText("Change ports into codec-1")).toBeNull();
    const { queryByLabelText: second } = await mountSystem([line], { me: reader, canUpdate: false });
    expect(second("Change ports into codec-1")).toBeNull();
  });
});
