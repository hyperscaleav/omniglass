import { describe, it, expect, vi } from "vitest";
import { uuidFor } from "../lib/testids";
import { createSignal } from "solid-js";
import { render, fireEvent, flush } from "../testing/render";
import GrantBuilder, { type SentGrant } from "./GrantBuilder";
import type { TreeNode } from "../lib/treeselect";
import type { ExistingGrant, GrantRef } from "../lib/grantdraft";
import { NoAnswerError } from "../api/client";

// A component test of the staged grant builder: it drives the real role -> kind ->
// entity keyboard pipeline and the mark-for-removal chips, and asserts the diff
// handed to onSave. The staging semantics are unit-tested in lib/grantdraft; this
// proves the wiring, including that nothing is applied until Save (stage -> preview
// -> save).
const roles = ["admin", "viewer", "operator"].map((id) => ({ id, name: id, label: id, title: `${id} permissions` }));
const locNodes: TreeNode[] = [
  { id: "loc-boi", value: "loc-boi", label: "boi", parentId: null, rank: 0 },
  { id: "loc-sjc", value: "loc-sjc", label: "sjc", parentId: null, rank: 0 },
];
const entities = (kind: "location" | "system" | "component"): TreeNode[] => (kind === "location" ? locNodes : []);
const scopeName = (id: string): string | undefined => ({ "loc-boi": "boi", "loc-sjc": "sjc" })[id];

function mount(current: ExistingGrant[] = []) {
  const onSave = vi.fn().mockResolvedValue(undefined);
  const utils = render(() => (
    <GrantBuilder emptyText="none" userId="p1" current={current} roles={roles} entities={entities} scopeName={scopeName} canGrant canRevoke onSave={onSave} read={async () => []} />
  ));
  return { onSave, ...utils };
}

const typeEnter = (input: HTMLElement, value: string) => {
  fireEvent.input(input, { target: { value } });
  fireEvent.keyDown(input, { key: "Enter" });
};
// enter accepts the pre-selected suggestion (the op stage pre-selects subtree, so a
// bare Enter takes the default operator).
const enter = (input: HTMLElement) => fireEvent.keyDown(input, { key: "Enter" });

describe("GrantBuilder", () => {
  it("stages an all-scope grant through the keyboard pipeline and applies it only on save", () => {
    const { onSave, getByRole, queryByLabelText, getByText } = mount([]);
    const input = getByRole("combobox");
    typeEnter(input, "admin"); // pick the role
    typeEnter(input, "all"); // pick the scope kind -> commits the chip

    // The chip is staged (added), and nothing has been sent yet.
    expect(queryByLabelText("Remove staged admin @ all")).toBeTruthy();
    expect(onSave).not.toHaveBeenCalled();

    fireEvent.click(getByText("Save grants"));
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0]).toEqual({ adds: [{ role: "admin", scope_kind: "all", scope_id: undefined }], removes: [] });
  });

  it("stages a scoped grant (role -> kind -> entity -> op), resolving the entity name and default operator in the chip", () => {
    const { onSave, getByRole, queryByLabelText, getByText } = mount([]);
    const input = getByRole("combobox");
    typeEnter(input, "viewer"); // role
    typeEnter(input, "location"); // scope kind
    typeEnter(input, "boi"); // entity by name -> op stage
    enter(input); // accept the default operator (subtree)

    // The default operator renders its glyph in the chip.
    expect(queryByLabelText("Remove staged viewer @ ≥ location:boi")).toBeTruthy();
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0]).toEqual({
      adds: [{ role: "viewer", scope_kind: "location", scope_id: "loc-boi", scope_op: "subtree" }],
      removes: [],
    });
  });

  it("stages a self grant when the 'just this' operator is chosen, sending scope_op self", () => {
    const { onSave, getByRole, queryByLabelText, getByText } = mount([]);
    const input = getByRole("combobox");
    typeEnter(input, "viewer"); // role
    typeEnter(input, "location"); // scope kind
    typeEnter(input, "boi"); // entity -> op stage
    typeEnter(input, "just"); // filter to "just this" (self) and commit

    expect(queryByLabelText("Remove staged viewer @ = location:boi")).toBeTruthy();
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0]).toEqual({
      adds: [{ role: "viewer", scope_kind: "location", scope_id: "loc-boi", scope_op: "self" }],
      removes: [],
    });
  });

  it("marks an existing grant for removal and saves it as a revoke, not a live delete", () => {
    const current: ExistingGrant[] = [{ id: "g1", role: "viewer", scope_kind: "all" }];
    const { onSave, getByLabelText, getByText } = mount(current);

    // Removing marks the chip; nothing is sent.
    fireEvent.click(getByLabelText("Remove viewer @ all"));
    expect(onSave).not.toHaveBeenCalled();

    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0]).toEqual({ adds: [], removes: [{ id: "g1", role: "viewer", scope_kind: "all" }] });
  });

  it("says a role is already granted when the stored grant names it and the pick is its id", () => {
    const stored: ExistingGrant[] = [{ id: "g1", role: "viewer", scope_kind: "all" }];
    const onSave = vi.fn().mockResolvedValue(undefined);
    const { getByRole, queryByText } = render(() => (
      <GrantBuilder emptyText="none" userId="p1" current={stored} roles={[{ id: uuidFor("id-viewer"), name: "viewer", label: "Viewer", title: "" }]} entities={entities} scopeName={scopeName} canGrant canRevoke onSave={onSave} read={async () => []} />
    ));
    typeEnter(getByRole("combobox"), "viewer");
    typeEnter(getByRole("combobox"), "all");
    expect(queryByText(/already granted/i)).toBeTruthy();
  });

  it("undoes a marked removal, leaving nothing to save", () => {
    const current: ExistingGrant[] = [{ id: "g1", role: "viewer", scope_kind: "all" }];
    const { getByLabelText, queryByText } = mount(current);
    fireEvent.click(getByLabelText("Remove viewer @ all"));
    expect(queryByText("Save grants")).toBeTruthy(); // dirty
    fireEvent.click(getByLabelText("Restore viewer @ all"));
    expect(queryByText("Save grants")).toBeFalsy(); // clean again
  });

  it("rejects staging a grant that is already held", () => {
    const current: ExistingGrant[] = [{ id: "g1", role: "viewer", scope_kind: "all" }];
    const { getByRole, queryByText } = mount(current);
    const input = getByRole("combobox");
    typeEnter(input, "viewer");
    typeEnter(input, "all");
    expect(queryByText(/already granted/i)).toBeTruthy();
  });

  // The entity suggestions read the tree through props.entities(), which closes
  // over a query signal. Solid tracks that read transitively, so entity data that
  // arrives after mount (a refetch) is reflected in the dropdown without any
  // explicit version prop.
  it("re-tracks entity data that arrives after the entity stage is reached", () => {
    const [locs, setLocs] = createSignal<TreeNode[]>([]);
    const onSave = vi.fn().mockResolvedValue(undefined);
    const { getByRole, queryByLabelText } = render(() => (
      <GrantBuilder
        emptyText="none"
        userId="p1"
        current={[]}
        roles={roles}
        entities={(k) => (k === "location" ? locs() : [])}
        scopeName={scopeName}
        canGrant
        canRevoke
        onSave={onSave}
        read={async () => []}
      />
    ));
    const input = getByRole("combobox");
    typeEnter(input, "viewer"); // role
    typeEnter(input, "location"); // kind -> entity stage, tree still empty
    setLocs(locNodes); // the refetch lands
    typeEnter(input, "boi"); // only resolvable if the memo re-tracked the new data
    enter(input); // accept the default operator
    expect(queryByLabelText("Remove staged viewer @ ≥ location:boi")).toBeTruthy();
  });

  it("cancels all staged changes", () => {
    const { getByRole, queryByText } = mount([]);
    const input = getByRole("combobox");
    typeEnter(input, "admin");
    typeEnter(input, "all");
    expect(queryByText("Save grants")).toBeTruthy();
    fireEvent.click(getByText_("Cancel", queryByText));
    expect(queryByText("Save grants")).toBeFalsy();
  });

  // A real role's id is a uuid and its name is not (#3924).
  it("shows a role by name in the picker and the staged grant, never by id", () => {
    const id = "01a29e34-c97b-7977-97f5-0fb2b1a7f4a1";
    const onSave = vi.fn().mockResolvedValue(undefined);
    const { container, getByRole, getByText, queryByLabelText } = render(() => (
      <GrantBuilder emptyText="none" userId="p1" current={[]} roles={[{ id, name: "viewer", label: "Viewer", title: "reads" }]} entities={entities} scopeName={scopeName} canGrant canRevoke onSave={onSave} read={async () => []} />
    ));
    const input = getByRole("combobox");
    fireEvent.input(input, { target: { value: "view" } });
    expect(getByRole("option").textContent).toContain("Viewer");
    expect(container.textContent).not.toContain(id);

    fireEvent.keyDown(input, { key: "Enter" });
    expect(container.textContent).toContain("viewer @"); // the role held while the scope is picked
    expect(container.textContent).not.toContain(id);

    typeEnter(input, "all");
    expect(queryByLabelText("Remove staged viewer @ all")).toBeTruthy();
    expect(container.textContent).not.toContain(id);

    // The id is still what is sent: a bare name can be ambiguous (ADR-0318).
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0].adds[0].role).toBe(id);
  });
});

// What is staged belongs to the person editing (#4192): the page reads again on
// every tab switch, each time with new objects, and none of that may clear it.
describe("GrantBuilder when the page reads again", () => {
  // Real roles: a staged grant holds the role's id, a stored one its name.
  const byId = [
    { id: uuidFor("id-viewer"), name: "viewer", label: "Viewer", title: "" },
    { id: uuidFor("id-operator"), name: "operator", label: "Operator", title: "" },
  ];
  const viewer = (id = "g1"): ExistingGrant => ({ id, role: "viewer", scope_kind: "all" });
  const operator = (id = "g2"): ExistingGrant => ({ id, role: "operator", scope_kind: "all" });

  function live(first: ExistingGrant[], rolePicks = byId) {
    const [user, setUser] = createSignal({ id: "p1", grants: first });
    const onSave = vi.fn().mockResolvedValue(undefined);
    const utils = render(() => (
      <GrantBuilder emptyText="none" userId={user().id} current={user().grants} roles={rolePicks} entities={entities} scopeName={scopeName} canGrant canRevoke onSave={onSave} read={async () => []} />
    ));
    const reread = (grants: ExistingGrant[], id = "p1") => { setUser({ id, grants: grants.map((g) => ({ ...g })) }); flush(); };
    return { onSave, reread, ...utils };
  }
  const stageOperator = (input: HTMLElement) => { typeEnter(input, "operator"); typeEnter(input, "all"); };

  it("keeps a staged grant when nothing changed", () => {
    const { reread, onSave, getByRole, getByText, queryByLabelText } = live([viewer()]);
    stageOperator(getByRole("combobox"));
    reread([viewer()]);
    expect(queryByLabelText("Remove staged operator @ all")).toBeTruthy();
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0].adds).toEqual([{ role: uuidFor("id-operator"), scope_kind: "all" }]);
  });

  it("keeps a staged grant and shows it beside one someone else added", () => {
    const { reread, onSave, getByRole, getByText, queryByLabelText } = live([]);
    stageOperator(getByRole("combobox"));
    reread([viewer()]);
    expect(queryByLabelText("Remove viewer @ all")).toBeTruthy();
    expect(queryByLabelText("Remove staged operator @ all")).toBeTruthy();
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0]).toEqual({ adds: [{ role: uuidFor("id-operator"), scope_kind: "all" }], removes: [] });
  });

  it("keeps a staged removal when someone else added a grant", () => {
    const { reread, onSave, getByLabelText, getByText, queryByLabelText } = live([operator()]);
    fireEvent.click(getByLabelText("Remove operator @ all"));
    reread([operator(), viewer()]);
    expect(queryByLabelText("Restore operator @ all")).toBeTruthy();
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0]).toEqual({ adds: [], removes: [operator()] });
  });

  it("has nothing left to do when the grant to remove is already gone", () => {
    const { reread, getByLabelText, queryByText, queryByLabelText } = live([operator(), viewer()]);
    fireEvent.click(getByLabelText("Remove operator @ all"));
    reread([viewer()]);
    expect(queryByLabelText("Restore operator @ all")).toBeNull();
    expect(queryByText("Save grants")).toBeNull();
  });

  it("removes a grant that was taken away and given back, by the id it has now", () => {
    const { reread, onSave, getByLabelText, getByText } = live([operator("old")]);
    fireEvent.click(getByLabelText("Remove operator @ all"));
    reread([operator("new")]);
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0].removes).toEqual([operator("new")]);
  });

  it("does not send a staged grant that is stored now", () => {
    const { reread, getByRole, queryByText, queryByLabelText } = live([]);
    stageOperator(getByRole("combobox"));
    reread([operator()]);
    expect(queryByLabelText("Remove staged operator @ all")).toBeNull();
    expect(queryByLabelText("Remove operator @ all")).toBeTruthy();
    expect(queryByText("Save grants")).toBeNull();
  });

  // The API names a stored grant's role without saying whose it is, so where two
  // roles share a name the page cannot tell that the grant is there. It sends it,
  // and the server says so if it is.
  it("still sends a grant when two roles share its name", () => {
    const twins = [...byId, { id: uuidFor("id-operator-local"), name: "operator", label: "Operator (ours)", title: "" }];
    const { reread, onSave, getByRole, getByText } = live([], twins);
    const input = getByRole("combobox");
    typeEnter(input, "ours");
    typeEnter(input, "all");
    fireEvent.keyDown(input, { key: "Escape" });
    reread([operator()]);
    fireEvent.click(getByText("Save grants"));
    expect(onSave.mock.calls[0][0].adds).toEqual([{ role: uuidFor("id-operator-local"), scope_kind: "all" }]);
  });

  // A stored grant names its role only, so after an unanswered revoke of one of
  // two roles with a name, the page cannot say which to give back (#4184).
  it("gives back a twin role by name, for the server to refuse, and lets it be taken out", async () => {
    const twins = [...byId, { id: uuidFor("id-operator-local"), name: "operator", label: "Operator (ours)", title: "" }];
    let grants = [operator()];
    const sent: unknown[] = [];
    const held = [operator()];
    let lost = true;
    const onSave = vi.fn(async (diff: { adds: GrantRef[]; removes: ExistingGrant[] }, _step: unknown, mark: SentGrant) => {
      sent.push(...diff.adds);
      if (!lost) return;
      lost = false;
      grants = [];
      await mark({ op: "remove", item: diff.removes[0] }, Promise.reject(new NoAnswerError("saved", "")));
    });
    // Bound to a parent's Save, as the user and group blades have it.
    let parent!: { commit: () => Promise<void> };
    const utils = render(() => (
      <GrantBuilder emptyText="none" userId="p1" current={held} roles={twins} entities={entities} scopeName={scopeName} canGrant canRevoke onSave={onSave} read={async () => grants} bind={(h) => { parent = h; }} />
    ));
    const save = async () => {
      await parent.commit().catch(() => {});
      flush();
    };
    fireEvent.click(utils.getByLabelText("Remove operator @ all"));
    await save();
    fireEvent.click(utils.getByLabelText("Restore operator @ all"));
    onSave.mockImplementationOnce(async (diff) => {
      sent.push(...diff.adds);
      throw new Error("two roles are named operator");
    });
    await save();
    expect(sent).toEqual([{ role: "operator", scope_kind: "all" }]);
    fireEvent.click(utils.getByLabelText("Remove staged operator @ all"));
    expect(utils.queryByLabelText("Remove staged operator @ all")).toBeNull();
  });

  it("keeps a grant that is half picked", () => {
    const { reread, container, getByRole } = live([]);
    typeEnter(getByRole("combobox"), "operator");
    reread([viewer()]);
    expect(container.textContent).toContain("operator @");
  });

  it("starts clean for another user", () => {
    const { reread, getByRole, queryByLabelText, queryByText } = live([]);
    stageOperator(getByRole("combobox"));
    reread([viewer()], "p2");
    expect(queryByLabelText("Remove staged operator @ all")).toBeNull();
    expect(queryByText("Save grants")).toBeNull();
  });

  it("clears what is staged once it is saved, and keeps it when the save is refused", async () => {
    const { onSave, getByRole, getByText, findByText, queryByLabelText } = live([]);
    stageOperator(getByRole("combobox"));
    onSave.mockRejectedValueOnce({ detail: "the server said no" });
    fireEvent.click(getByText("Save grants"));
    expect(await findByText(/the server said no/)).toBeTruthy();
    expect(queryByLabelText("Remove staged operator @ all")).toBeTruthy();
    fireEvent.click(getByText("Save grants"));
    await vi.waitFor(() => expect(queryByLabelText("Remove staged operator @ all")).toBeNull());
  });
});

// getByText_ is a tiny helper so the cancel test can click the Cancel button via
// the same queryByText the assertions use (avoids a second destructured getter).
function getByText_(label: string, queryByText: (t: string) => HTMLElement | null): HTMLElement {
  const el = queryByText(label);
  if (!el) throw new Error(`no element with text ${label}`);
  return el;
}

// Part of a save landed and the read that follows fails (#4184): what landed is
// still unstaged, and the save's own refusal is the one told.
describe("GrantBuilder when the read after a refused save fails", () => {
  it("unstages what landed and passes on the refusal", async () => {
    const refusal = new Error("refused");
    // A plain function: a spy keeps a second, unhandled copy of the rejection.
    const onSave = async (d: { adds: unknown[] }, _step: unknown, sent: SentGrant) => {
      await sent({ op: "add", item: d.adds[0] as never }, Promise.resolve());
      throw refusal;
    };
    let commit!: () => Promise<void>;
    const { getByRole, queryByLabelText } = render(() => (
      <GrantBuilder emptyText="none" userId="p1" current={[]} roles={roles} entities={entities} scopeName={scopeName} canGrant canRevoke
        onSave={onSave} read={async () => []} reread={() => Promise.reject(new Error("no network"))} bind={(api) => {
          commit = () => api.commit();
        }} />
    ));
    for (const role of ["admin", "viewer"]) {
      typeEnter(getByRole("combobox"), role);
      typeEnter(getByRole("combobox"), "all");
    }
    await expect(commit()).rejects.toBe(refusal);
    flush();
    expect(queryByLabelText("Remove staged admin @ all")).toBeNull();
    expect(queryByLabelText("Remove staged viewer @ all")).toBeTruthy();
  });
});
