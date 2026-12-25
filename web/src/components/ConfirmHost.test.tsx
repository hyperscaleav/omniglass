import { describe, it, expect, vi, beforeEach } from "vitest";
import { flush } from "solid-js";
import { fireEvent, screen, waitFor, within } from "../testing/render";
import { confirmAction, confirmDelete } from "../lib/confirm";
import { historyWarning } from "../lib/delete_warning";
import type { Warning } from "../lib/confirm_store";
import { uuidFor } from "../lib/testids";

const EP = uuidFor("icmp");
const CARD = uuidFor("codec-card");

// The console's one destructive confirm (#2463): confirmDelete and
// confirmAction open the one ConfirmDialog, which names the thing, says what
// goes with it, and carries the verb; a request with run acts in the dialog,
// and a refused delete that names its blockers lists them with their own
// links and deletes, so the operator clears the way and retries in place.

const deleteEndpoint = vi.fn();
const deleteComponent = vi.fn();
const previewDeleteComponent = vi.fn();
vi.mock("../lib/endpoints", () => ({ deleteEndpoint: (id: string) => deleteEndpoint(id) }));
vi.mock("../lib/components", () => ({
  deleteComponent: (id: string) => deleteComponent(id),
  previewDeleteComponent: (id: string) => previewDeleteComponent(id),
}));

beforeEach(() => {
  deleteEndpoint.mockReset();
  deleteComponent.mockReset();
  previewDeleteComponent.mockReset().mockResolvedValue({ components_losing_history: 0, systems_losing_history: 0, systems_with_empty_slot: 0 });
});

const dialog = () => screen.getByRole("alertdialog");

describe("confirmDelete", () => {
  it("names the thing and the consequence, and the destructive button carries the verb", async () => {
    const answer = confirmDelete({ kind: "tag", name: "floor-3", consequence: "Its bindings across the fleet are removed too." });
    const d = await screen.findByRole("alertdialog", { name: 'Delete tag "floor-3"?' });
    expect(d.textContent).toContain("Its bindings across the fleet are removed too.");
    const go = within(d).getByRole("button", { name: "Delete tag" });
    expect(go.className).toContain("btn-danger");
    fireEvent.click(go);
    await expect(answer).resolves.toBe(true);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  it("says it cannot be undone when the site names no consequence, and takes a verb", async () => {
    void confirmDelete({ kind: "simulated component", name: "bar-1", verb: "Remove" });
    const d = await screen.findByRole("alertdialog", { name: 'Remove simulated component "bar-1"?' });
    expect(d.textContent).toContain("This cannot be undone.");
    expect(within(d).getByRole("button", { name: "Remove simulated component" })).toBeTruthy();
  });

  it("resolves false on Cancel and on Escape, and never runs the act", async () => {
    const run = vi.fn();
    const first = confirmDelete({ kind: "tag", name: "a", run });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }));
    await expect(first).resolves.toBe(false);
    const second = confirmAction({ title: "Revoke all your sessions?", confirmLabel: "Revoke sessions" });
    fireEvent.keyDown(await screen.findByRole("alertdialog"), { key: "Escape" });
    await expect(second).resolves.toBe(false);
    expect(run).not.toHaveBeenCalled();
  });

  it("holds while the act is in flight: Escape does not answer a delete that may still land", async () => {
    let finish!: () => void;
    const answer = confirmDelete({ kind: "tag", name: "a", run: () => new Promise<void>((r) => (finish = r)) });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete tag" }));
    fireEvent.keyDown(dialog(), { key: "Escape" });
    finish();
    await expect(answer).resolves.toBe(true);
  });

  it("keeps the dialog open on a failed act and says why", async () => {
    const answer = confirmDelete({ kind: "tag", name: "a", run: () => Promise.reject({ status: 500, detail: "the database is away" }) });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete tag" }));
    await waitFor(() => expect(within(dialog()).getByRole("alert").textContent).toContain("the database is away"));
    expect(within(dialog()).queryByTestId("delete-blockers")).toBeNull();
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    await expect(answer).resolves.toBe(false);
  });
});

describe("a refused delete in the dialog", () => {
  const refusal = {
    status: 409,
    detail: "component still owns 1 endpoint: delete or reassign its endpoints first",
    blockers: [
      { kind: "endpoint", id: EP, name: "icmp", label: "icmp" },
      { kind: "component", id: CARD, name: "codec-card", label: "Codec card" },
    ],
    blockers_hidden: 1,
  };

  it("lists the blockers with links, counts what it cannot name, and retries once they are cleared", async () => {
    let calls = 0;
    const run = vi.fn(() => (++calls === 1 ? Promise.reject(refusal) : Promise.resolve()));
    deleteEndpoint.mockResolvedValue(undefined);
    deleteComponent.mockResolvedValue(undefined);
    const answer = confirmDelete({ kind: "component", name: "codec", run });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete component" }));

    const list = await within(dialog()).findByTestId("delete-blockers");
    // The server's sentence is the list's lede, not an alert beside it.
    expect(within(list).getByRole("status").textContent).toContain("still owns 1 endpoint");
    expect(within(dialog()).queryByRole("alert")).toBeNull();
    const card = within(list).getByRole("link", { name: "Codec card" });
    expect(card.getAttribute("href")).toBe(`/components/${CARD}`);
    // An endpoint has no page of its own: named, not linked.
    expect(within(list).queryByRole("link", { name: "icmp" })).toBeNull();
    expect(list.textContent).toContain("1 more you cannot see");

    // Two steps: Delete arms, the second click deletes by the blocker's own kind.
    fireEvent.click(within(list).getByRole("button", { name: "Delete endpoint icmp" }));
    expect(deleteEndpoint).not.toHaveBeenCalled();
    fireEvent.click(within(list).getByRole("button", { name: "Confirm delete endpoint icmp" }));
    await waitFor(() => expect(deleteEndpoint).toHaveBeenCalledWith(EP));
    await waitFor(() => expect(list.querySelector('[data-blocker="endpoint:icmp"]')).toBeNull());

    fireEvent.click(within(list).getByRole("button", { name: "Delete component Codec card" }));
    await waitFor(() => expect((within(list).getByRole("button", { name: "Confirm delete component Codec card" }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(within(list).getByRole("button", { name: "Confirm delete component Codec card" }));
    await waitFor(() => expect(deleteComponent).toHaveBeenCalledWith(CARD));
    // Cleared, the refusal's sentence goes with the last row.
    await waitFor(() => expect(list.textContent).toContain("1 more you cannot see"));

    // Retry in place: the same button runs the delete again.
    fireEvent.click(within(dialog()).getByRole("button", { name: "Delete component" }));
    await expect(answer).resolves.toBe(true);
    expect(run).toHaveBeenCalledTimes(2);
  });

  it("shows a blocker's own refusal on its row and keeps it listed", async () => {
    deleteComponent.mockRejectedValue({ status: 409, detail: "component has child components" });
    void confirmDelete({ kind: "component", name: "codec", run: () => Promise.reject(refusal) });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete component" }));
    const list = await within(dialog()).findByTestId("delete-blockers");
    fireEvent.click(within(list).getByRole("button", { name: "Delete component Codec card" }));
    await waitFor(() => expect((within(list).getByRole("button", { name: "Confirm delete component Codec card" }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(within(list).getByRole("button", { name: "Confirm delete component Codec card" }));
    await waitFor(() => expect(list.textContent).toContain("component has child components"));
    expect(within(list).getByRole("link", { name: "Codec card" })).toBeTruthy();
  });
});

// What a delete takes from other components (#3820): asked as the dialog
// opens, shown before the person can confirm.
describe("a delete that costs other components their history", () => {
  const button = () => within(dialog()).getByRole("button", { name: "Delete component" }) as HTMLButtonElement;

  it("holds the delete until the answer is in, then warns", async () => {
    let answerWith!: (t: Warning | null) => void;
    const warning = vi.fn(() => new Promise<Warning | null>((r) => (answerWith = r)));
    const answer = confirmDelete({ kind: "component", name: "ucc", warning });
    await screen.findByRole("alertdialog");
    expect(button().disabled).toBe(true);
    expect(dialog().textContent).toContain("Checking what goes with it");
    answerWith(historyWarning({ components_losing_history: 12, systems_losing_history: 0, systems_with_empty_slot: 0 }, "component"));
    const note = await within(dialog()).findByTestId("delete-warning");
    expect(note.textContent).toContain("12 other components lose history if you delete this.");
    expect(note.textContent).toContain("end the relationships and keep this component");
    expect(warning).toHaveBeenCalledTimes(1);
    expect(button().disabled).toBe(false);
    fireEvent.click(button());
    await expect(answer).resolves.toBe(true);
  });

  it("says nothing more when no component loses any", async () => {
    void confirmDelete({ kind: "component", name: "codec", warning: async () => historyWarning({ components_losing_history: 0, systems_losing_history: 0, systems_with_empty_slot: 0 }, "component") });
    await screen.findByRole("alertdialog");
    await waitFor(() => expect(button().disabled).toBe(false));
    expect(within(dialog()).queryByTestId("delete-warning")).toBeNull();
    expect(dialog().textContent).not.toContain("Checking");
  });

  // The server would refuse it: some of those components are outside what the
  // person may edit. The dialog says so, and has nothing to press but Close.
  it("offers no delete when the server would refuse it", async () => {
    const why = "3 components and 1 system outside your access would lose history. Ask someone who can edit them.";
    const answer = confirmDelete({ kind: "component", name: "ucc", warning: async () => historyWarning({ components_losing_history: 5, systems_losing_history: 1, systems_with_empty_slot: 0, refusal: why }, "component") });
    await screen.findByRole("alertdialog");
    expect((await within(dialog()).findByTestId("delete-warning")).textContent).toBe(why);
    expect(within(dialog()).queryByRole("button", { name: "Delete component" })).toBeNull();
    expect(dialog().textContent).not.toContain("This cannot be undone");
    fireEvent.click(within(dialog().querySelector("footer")!).getByRole("button", { name: "Close" }));
    await expect(answer).resolves.toBe(false);
  });

  it("says when it could not check, and still lets the person delete", async () => {
    void confirmDelete({ kind: "component", name: "ucc", warning: () => Promise.reject({ status: 500 }) });
    await screen.findByRole("alertdialog");
    expect((await within(dialog()).findByTestId("delete-warning")).textContent).toContain("Could not check");
    expect(button().disabled).toBe(false);
  });

  it("drops a late answer to a dialog that has closed", async () => {
    let late!: (t: Warning | null) => void;
    void confirmDelete({ kind: "component", name: "ucc", warning: () => new Promise<Warning | null>((r) => (late = r)) });
    await screen.findByRole("alertdialog");
    void confirmDelete({ kind: "tag", name: "floor-3" });
    await screen.findByRole("alertdialog", { name: 'Delete tag "floor-3"?' });
    late({ text: "12 other components lose history if you delete this." });
    await Promise.resolve();
    flush();
    expect(within(dialog()).queryByTestId("delete-warning")).toBeNull();
  });

  it("offers no delete of a component in the way that the server would refuse", async () => {
    previewDeleteComponent.mockResolvedValue({ components_losing_history: 1, systems_losing_history: 0, systems_with_empty_slot: 0, refusal: "1 component outside your access would lose history. Ask someone who can edit it." });
    const blocked = { status: 409, detail: "in the way", blockers: [{ kind: "component", id: CARD, name: "codec-card", label: "Codec card" }], blockers_hidden: 0 };
    void confirmDelete({ kind: "location", name: "room", run: () => Promise.reject(blocked) });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete location" }));
    const list = await within(dialog()).findByTestId("delete-blockers");
    fireEvent.click(within(list).getByRole("button", { name: "Delete component Codec card" }));
    expect((await within(list).findByTestId("delete-warning")).textContent).toContain("outside your access");
    expect(within(list).queryByRole("button", { name: "Confirm delete component Codec card" })).toBeNull();
  });

  it("warns for a component in the way too, before its own delete", async () => {
    previewDeleteComponent.mockResolvedValue({ components_losing_history: 1, systems_losing_history: 0, systems_with_empty_slot: 0 });
    const blocked = { status: 409, detail: "in the way", blockers: [{ kind: "component", id: CARD, name: "codec-card", label: "Codec card" }], blockers_hidden: 0 };
    void confirmDelete({ kind: "location", name: "room", run: () => Promise.reject(blocked) });
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete location" }));
    const list = await within(dialog()).findByTestId("delete-blockers");
    expect(previewDeleteComponent).not.toHaveBeenCalled();
    fireEvent.click(within(list).getByRole("button", { name: "Delete component Codec card" }));
    expect((await within(list).findByTestId("delete-warning")).textContent).toContain("1 other component loses history if you delete this.");
    expect(previewDeleteComponent).toHaveBeenCalledWith(CARD);
    expect(deleteComponent).not.toHaveBeenCalled();
  });
});
