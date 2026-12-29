import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRoot, createSignal } from "solid-js";
import { fireEvent, flush, render, screen, waitFor } from "../testing/render";

const h = vi.hoisted(() => ({ acting: null as { target: string; mode: string } | null }));
vi.mock("./impersonation", async (load) => ({ ...(await load<object>()), actingAs: () => h.acting }));

import Button from "../components/Button";
import ConfirmDialog from "../components/ui/ConfirmDialog";
import Menu from "../components/ui/Menu";
import Popover from "../components/ui/Popover";
import FormActionBar from "../components/FormActionBar";
import { createEditSlot } from "./blades";
import { createFormActions } from "./formactions";
import { changing, noteReadOnly, readOnlyReason } from "./read_only";

// One rule for every read-only session (#4252): the shared controls grey what
// would change something and say why, and leave what only reads alone. A guest and
// a View as session go through the same code, so each runs the same cases.

const SESSIONS = [
  { who: "a guest", acting: null, reason: "Read-only: a guest cannot change anything" },
  { who: "View as", acting: { target: "sam", mode: "view_as" }, reason: "Read-only while you view as sam" },
];

const readOnlyFor = (s: (typeof SESSIONS)[number]) => {
  h.acting = s.acting;
  noteReadOnly(true);
  flush();
};
beforeEach(() => { h.acting = null; noteReadOnly(false); });
afterEach(() => { h.acting = null; noteReadOnly(false); });

const grey = (el: Element, reason: string) => {
  expect(el.getAttribute("aria-disabled")).toBe("true");
  expect(el.getAttribute("aria-description")).toBe(reason);
};

describe.each(SESSIONS)("a read-only session: $who", (session) => {
  beforeEach(() => readOnlyFor(session));

  it("greys a Button, keeps it in the tab order, says why on focus, and does nothing", async () => {
    const pressed = vi.fn();
    const row = vi.fn();
    render(() => <div onClick={row}><Button title="Clear this alarm" onClick={pressed}>Clear</Button></div>);
    const b = screen.getByRole("button", { name: "Clear" }) as HTMLButtonElement;
    grey(b, session.reason);
    expect(b.disabled).toBe(false);
    b.focus();
    expect(document.activeElement).toBe(b);
    expect((await screen.findByRole("tooltip")).textContent).toBe(`Clear this alarm. ${session.reason}`);
    fireEvent.click(b);
    expect(pressed).not.toHaveBeenCalled();
    expect(row, "the row it sits in opens nothing either").not.toHaveBeenCalled();
  });

  it("leaves a Button that reads alone", () => {
    const pressed = vi.fn();
    render(() => <Button reads onClick={pressed}>Preview</Button>);
    const b = screen.getByRole("button", { name: "Preview" });
    expect(b.getAttribute("aria-disabled")).toBeNull();
    fireEvent.click(b);
    expect(pressed).toHaveBeenCalledTimes(1);
  });

  it("greys a menu's items, says why once, and leaves the ones that read", async () => {
    const picked: string[] = [];
    render(() => (
      <Menu label="Actions" groups={[{ label: "Act", items: [{ label: "Remove", onSelect: () => picked.push("remove") }, { label: "History", reads: true, onSelect: () => picked.push("history") }] }]}>m</Menu>
    ));
    fireEvent.keyDown(screen.getByRole("button", { name: "Actions" }), { key: "ArrowDown" });
    const [remove, history] = await screen.findAllByRole("menuitem");
    grey(remove, session.reason);
    expect(screen.getByRole("menu").querySelector("p")!.textContent).toBe(session.reason);
    await waitFor(() => expect(document.activeElement).toBe(remove));
    fireEvent.keyDown(remove, { key: "Enter" });
    expect(picked).toEqual([]);
    fireEvent.keyDown(remove, { key: "ArrowDown" });
    await waitFor(() => expect(document.activeElement).toBe(history));
    fireEvent.keyDown(history, { key: "Enter" });
    expect(picked).toEqual(["history"]);
  });

  it("greys the button of a panel that only changes things, and never opens it", () => {
    render(() => <Popover changes title="Snooze it" aria-label="Snooze" content={<p>panel</p>}>Snooze</Popover>);
    const b = screen.getByRole("button", { name: "Snooze" });
    grey(b, session.reason);
    fireEvent.click(b);
    expect(screen.queryByText("panel")).toBeNull();
  });

  it("greys a confirm that changes something, never its Cancel or a discard", () => {
    const view = render(() => <ConfirmDialog open title="Delete it?" confirmLabel="Delete" onClose={() => {}} onConfirm={() => {}}>gone</ConfirmDialog>);
    grey(screen.getByRole("button", { name: "Delete" }), session.reason);
    expect(screen.getByRole("button", { name: "Cancel" }).getAttribute("aria-disabled")).toBeNull();
    view.unmount();
    render(() => <ConfirmDialog open reads title="Discard?" confirmLabel="Discard" onClose={() => {}} onConfirm={() => {}}>gone</ConfirmDialog>);
    expect(screen.getByRole("button", { name: "Discard" }).getAttribute("aria-disabled")).toBeNull();
  });

  it("opens no editor, from a button or an address", () => {
    createRoot((dispose) => {
      const slot = createEditSlot();
      slot.bind({ save: async () => {} });
      slot.begin();
      flush();
      expect(slot.editing()).toBe(false);
      dispose();
    });
  });

  it("does nothing on Enter in a form, unless the form only reads", () => {
    const sent: string[] = [];
    render(() => (
      <>
        <form data-testid="save" onSubmit={(e) => { e.preventDefault(); sent.push("save"); }} />
        <form data-testid="range" data-reads onSubmit={(e) => { e.preventDefault(); sent.push("range"); }} />
      </>
    ));
    expect(fireEvent.submit(screen.getByTestId("save"))).toBe(false);
    fireEvent.submit(screen.getByTestId("range"));
    expect(sent).toEqual(["range"]);
  });

  it("does nothing on a wrapped key or drop", () => {
    const run = vi.fn();
    changing(run)("x");
    expect(run).not.toHaveBeenCalled();
  });
});

describe("a form that is open when the session becomes read-only", () => {
  it("keeps what was typed and its Cancel, and greys the save", () => {
    const saved = vi.fn();
    const closed = vi.fn();
    render(() => {
      const actions = createFormActions();
      const [text, setText] = createSignal("half a name");
      actions.bind({ submitLabel: "Create", submit: saved, cancel: closed });
      return (
        <>
          <input aria-label="Name" value={text()} onInput={(e) => setText(e.currentTarget.value)} />
          <FormActionBar actions={actions} inline />
          <button onClick={() => actions.trigger()}>enter</button>
        </>
      );
    });
    readOnlyFor(SESSIONS[1]);
    expect((screen.getByLabelText("Name") as HTMLInputElement).value).toBe("half a name");
    grey(screen.getByRole("button", { name: "Create" }), SESSIONS[1].reason);
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    fireEvent.click(screen.getByText("enter"));
    expect(saved).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("goes on working when the session may change things again", () => {
    const pressed = vi.fn();
    render(() => <Button onClick={pressed}>Save</Button>);
    readOnlyFor(SESSIONS[1]);
    grey(screen.getByRole("button", { name: "Save" }), SESSIONS[1].reason);
    noteReadOnly(false);
    flush();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(pressed).toHaveBeenCalledTimes(1);
  });
});

describe("Act as", () => {
  it("is not read-only, so nothing is grey", () => {
    h.acting = { target: "sam", mode: "act_as" };
    noteReadOnly(false);
    expect(readOnlyReason()).toBeUndefined();
    const pressed = vi.fn();
    render(() => <Button onClick={pressed}>Save</Button>);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(pressed).toHaveBeenCalledTimes(1);
  });
});
