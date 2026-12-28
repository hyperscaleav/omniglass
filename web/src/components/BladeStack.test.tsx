import { saveWait } from "../lib/leave_guard";
import OccurrenceFilters from "./OccurrenceFilters";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { createSignal, Show } from "solid-js";
import { render, screen, fireEvent, waitFor, within, flush } from "../testing/render";
import { resetConfirm } from "../lib/confirm";
import { clearToasts, toasts } from "../lib/toast";
import { createBladeController, useBladeEdit, type BladeDef } from "../lib/blades";
import { OFFICIAL_LOCK } from "../lib/catalog";
import BladeStack from "./BladeStack";

// A fake two-kind registry: enough to prove the stack renders, drills, offsets,
// and dismisses. The bodies are inert; the controller drives everything.
const registry: Record<string, BladeDef> = {
  user: { Title: (p) => <>{`U:${p.id}`}</>, Body: (p) => <div>user body {p.id}</div> },
  group: { Title: (p) => <>{`G:${p.id}`}</>, Body: (p) => <div>group body {p.id}</div> },
};

// Blades portal to document.body (a page-tree `fixed` would resolve against
// any transformed ancestor, like the shell's filled fade-in), so queries go to
// the document, not the render container. The container arg is kept so call
// sites read unchanged where they pass one.
const asides = (_c?: HTMLElement) => document.querySelectorAll("aside[data-blade]");

describe("BladeStack", () => {
  it("renders nothing when the stack is empty, one blade per push, and offsets them", () => {
    const ctl = createBladeController();
    const { container } = render(() => <BladeStack controller={ctl} registry={registry} />);
    expect(asides(container).length).toBe(0);

    ctl.push({ kind: "user", id: "a" });

    flush();
    expect(asides(container).length).toBe(1);
    expect(screen.getByText("U:a")).toBeTruthy();

    ctl.push({ kind: "group", id: "x" });

    flush();
    expect(asides(container).length).toBe(2);
    expect(screen.getByText("G:x")).toBeTruthy();
    // The top blade (group) sits flush right; the covered one (user) is offset 40px.
    const [first, second] = [...asides(container)] as HTMLElement[];
    expect(second.style.right).toBe("0px");
    expect(first.style.right).toBe("40px");
  });

  it("Escape pops the top blade; the back button pops; close clears the stack", () => {
    const ctl = createBladeController();
    const { container } = render(() => <BladeStack controller={ctl} registry={registry} />);
    ctl.push({ kind: "user", id: "a" });
    flush();
    ctl.push({ kind: "group", id: "x" });
    flush();
    expect(asides(container).length).toBe(2);

    fireEvent.keyDown(window, { key: "Escape" });
    expect(asides(container).length).toBe(1);

    // Push again, then use the back button on the top blade.
    ctl.push({ kind: "group", id: "x" });
    flush();
    expect(asides(container).length).toBe(2);
    fireEvent.click(screen.getAllByLabelText("Back")[0]);
    expect(asides(container).length).toBe(1);

    // Close clears everything.
    fireEvent.click(screen.getAllByLabelText("Close")[0]);
    expect(asides(container).length).toBe(0);
  });

  // A covered blade is out of reach until it is returned to (#2423): its body
  // leaves the accessibility tree, so two stacked detail bodies never offer
  // two "Configure" tabs, and only the covered blade's click-to-return stays.
  it("takes a covered blade's body out of the accessibility tree, and gives it back on return", () => {
    const ctl = createBladeController();
    const reg: Record<string, BladeDef> = {
      a: { Title: () => <>A</>, Body: () => <button type="button">Go</button> },
      b: { Title: () => <>B</>, Body: () => <button type="button">Go</button> },
    };
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "a", id: "1" });
    flush();
    ctl.push({ kind: "b", id: "2" });
    flush();
    expect(screen.getAllByRole("button", { name: "Go" }).length).toBe(1);
    ctl.pop();
    flush();
    expect(screen.getAllByRole("button", { name: "Go" }).length).toBe(1);
  });

  it("ignores a ref whose kind is not in the registry", () => {
    const ctl = createBladeController();
    const { container } = render(() => <BladeStack controller={ctl} registry={registry} />);
    ctl.push({ kind: "nope", id: "z" });
    flush();
    expect(asides(container).length).toBe(0);
  });

  it("offers Edit on an editable blade: pencil -> Save/Cancel, and Save runs the bound saver", async () => {
    const save = vi.fn(async () => {});
    const editRegistry: Record<string, BladeDef> = {
      thing: {
        Title: (p) => <>{`T:${p.id}`}</>,
        Body: (p) => {
          const e = useBladeEdit();
          e.bind({ save }); // binding makes the blade editable (a body with permission)
          return <div>{e.editing() ? `edit ${p.id}` : `read ${p.id}`}</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={editRegistry} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();
    // Read mode: pencil present, body read-only, no Save yet.
    expect(screen.getByLabelText("Edit")).toBeTruthy();
    expect(screen.getByText("read a")).toBeTruthy();
    expect(screen.queryByText("Save")).toBeNull();
    // Enter edit: Save + Cancel appear, body flips to edit.
    fireEvent.click(screen.getByLabelText("Edit"));
    expect(screen.getByText("Save")).toBeTruthy();
    expect(screen.getByText("Cancel")).toBeTruthy();
    expect(screen.getByText("edit a")).toBeTruthy();
    // Save runs the bound saver and returns to read mode.
    fireEvent.click(screen.getByText("Save"));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.getByText("read a")).toBeTruthy());
  });

  it("does not offer Edit when the blade is not editable", () => {
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={registry} />);
    ctl.push({ kind: "user", id: "a" });
    flush();
    expect(screen.queryByLabelText("Edit")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
    expect(document.querySelector("aside[data-blade] footer")).toBeNull();
  });

  // The locked state, string form: a body that binds `locked` with one reason
  // string (the official row) gets ONE note in the footer's place of the pair of
  // greyed buttons (#2431): "Official, read-only", the full sentence riding the
  // tooltip and the accessible name on a focusable wrapper. The live slots it may
  // also have bound are overridden, so nothing in the footer can act.
  it("renders a single Official, read-only note in place of greyed buttons", () => {
    const save = vi.fn(async () => {});
    const del = vi.fn();
    const lockedRegistry: Record<string, BladeDef> = {
      thing: {
        Title: (p) => <>{`T:${p.id}`}</>,
        Body: () => {
          useBladeEdit().bind({
            save,
            destructive: () => ({ label: "Delete", tone: "danger", onClick: del }),
            locked: () => OFFICIAL_LOCK,
          });
          return <div>body</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={lockedRegistry} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();

    const note = screen.getByTestId("footer-note");
    expect(note.textContent).toBe("Official, read-only");
    expect(note.getAttribute("data-tip")).toBe(OFFICIAL_LOCK);
    expect(note.getAttribute("aria-label")).toBe(OFFICIAL_LOCK);
    expect(note.getAttribute("tabindex")).toBe("0");
    expect(screen.queryByLabelText("Edit")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
    expect(document.querySelectorAll("aside[data-blade] footer button")).toHaveLength(0);
  });

  // The footer's one shape (#2431 item 5), pinned for every catalog blade: the
  // PanelFooter rail, the destructive action first at the left, the primary
  // (Edit) last in the right-aligned cluster, nothing between them but that
  // cluster. A catalog page that binds a live row cannot reorder it.
  it("draws destructive at the left and the primary at the right, through PanelFooter", () => {
    const reg: Record<string, BladeDef> = {
      thing: {
        Title: () => <>T</>,
        Body: () => {
          useBladeEdit().bind({ save: async () => {}, destructive: () => ({ label: "Delete", tone: "danger", onClick: () => {} }) });
          return <div>body</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();
    const footer = document.querySelector("aside[data-blade] footer")!;
    expect(footer.className).toContain("border-t");
    const row = footer.querySelector(":scope > div")!;
    const kids = [...row.children];
    expect(kids[0].textContent).toContain("Delete");
    expect(kids[kids.length - 1].className).toContain("ml-auto");
    expect(kids[kids.length - 1].lastElementChild!.textContent).toContain("Edit");
  });

  // A read-only kind (no write route at all) names its own reason, in the same
  // note, and draws no button of any kind.
  it("a custom lock reason reads as the note itself", () => {
    const reg: Record<string, BladeDef> = {
      thing: { Title: () => <>T</>, Body: () => { useBladeEdit().bind({ locked: () => "Read-only: shipped with Omniglass." }); return <div>body</div>; } },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();
    expect(screen.getByTestId("footer-note").textContent).toBe("Read-only: shipped with Omniglass.");
    expect(document.querySelectorAll("aside[data-blade] footer button")).toHaveLength(0);
  });

  // A forkable official row keeps its live Edit (it forks) and swaps the greyed
  // Delete for the note.
  it("an official delete lock beside a live Edit shows the note, not a dead Delete", () => {
    const reg: Record<string, BladeDef> = {
      thing: { Title: () => <>T</>, Body: () => { useBladeEdit().bind({ save: async () => {}, locked: () => ({ edit: null, delete: OFFICIAL_LOCK }) }); return <div>body</div>; } },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();
    expect(screen.getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(screen.queryByText("Delete")).toBeNull();
    expect((screen.getByLabelText("Edit") as HTMLButtonElement).disabled).toBe(false);
  });

  // The locked state, object form: each side locks independently. An edit-only
  // lock greys the pencil side with its own reason while the bound destructive
  // stays live beside it (the delete-only caller's footer).
  it("an object lock greys only the side it names: live Delete beside a greyed Edit", () => {
    const del = vi.fn();
    const reg: Record<string, BladeDef> = {
      thing: {
        Title: () => <>T</>,
        Body: () => {
          useBladeEdit().bind({
            destructive: () => ({ label: "Delete", tone: "danger", onClick: del }),
            locked: () => ({ edit: "Requires vendor:update", delete: null }),
          });
          return <div>body</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();

    const editBtn = screen.getByLabelText("Edit") as HTMLButtonElement;
    expect(editBtn.disabled).toBe(true);
    expect(editBtn.closest(".tooltip")?.getAttribute("data-tip")).toBe("Requires vendor:update");
    expect(editBtn.closest(".tooltip")?.getAttribute("aria-label")).toBe("Requires vendor:update");
    const deleteBtn = screen.getByText("Delete").closest("button") as HTMLButtonElement;
    expect(deleteBtn.disabled).toBe(false);
    fireEvent.click(deleteBtn);
    expect(del).toHaveBeenCalledOnce();
  });

  // The mirror: a delete-only lock greys Delete with the delete reason (never
  // the update one) while the live pencil still enters edit mode.
  it("an object lock on delete greys Delete with its own reason while the pencil stays live", () => {
    const save = vi.fn(async () => {});
    const reg: Record<string, BladeDef> = {
      thing: {
        Title: () => <>T</>,
        Body: () => {
          const e = useBladeEdit();
          e.bind({ save, locked: () => ({ edit: null, delete: "Requires vendor:delete" }) });
          return <div>{e.editing() ? "editing" : "reading"}</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();

    const deleteBtn = screen.getByText("Delete").closest("button") as HTMLButtonElement;
    expect(deleteBtn.disabled).toBe(true);
    expect(deleteBtn.closest(".tooltip")?.getAttribute("data-tip")).toBe("Requires vendor:delete");
    expect(deleteBtn.closest(".tooltip")?.getAttribute("aria-label")).toBe("Requires vendor:delete");
    // The edit side is live: the pencil flips the body into edit mode.
    fireEvent.click(screen.getByLabelText("Edit"));
    expect(screen.getByText("Save")).toBeTruthy();
    expect(screen.getByText("editing")).toBeTruthy();
  });

  // The composition guard: `locked` belongs to detail blades and never beside
  // `primary` (a locked create blade renders a dead form). Dev builds warn once
  // with the blade context so the composition cannot land silently.
  it("warns once in dev when a body binds primary beside a non-null lock", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const reg: Record<string, BladeDef> = {
      create: {
        Title: () => <>New thing</>,
        Body: () => {
          useBladeEdit().bind({
            primary: () => ({ label: "Create thing", onClick: () => {} }),
            locked: () => "Official: ships with Omniglass and updates with it.",
          });
          return <div>fields</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "create", id: "c1" });
    flush();

    expect(warn).toHaveBeenCalledTimes(1);
    expect(String(warn.mock.calls[0][0])).toContain("create:c1");
    warn.mockRestore();
  });

  // A null lock is no lock: a body that binds only `locked` returning null has
  // registered nothing actionable, so the footer stays away entirely.
  it("treats a null lock as unlocked and renders no footer for it alone", () => {
    const nullLocked: Record<string, BladeDef> = {
      thing: {
        Title: () => <>T</>,
        Body: () => {
          useBladeEdit().bind({ locked: () => null });
          return <div>body</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={nullLocked} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();
    expect(screen.queryByLabelText("Edit")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
    expect(document.querySelector("aside[data-blade] footer")).toBeNull();
  });

  // A create form hosted ON the blade stack (the new-interface blade) binds `primary`
  // and renders no buttons of its own, so the primary slot has to carry the gating a
  // submit button needs: disabled while the form is incomplete, spinning while in
  // flight. Without this the body would have to draw its own bar again.
  it("gates and spins a bound primary action", () => {
    const ctl = createBladeController();
    const [ready, setReady] = createSignal(false);
    const [busy, setBusy] = createSignal(false);
    const onClick = vi.fn();
    const creating: Record<string, BladeDef> = {
      create: {
        Title: () => <>New interface</>,
        Body: () => {
          useBladeEdit().bind({
            primary: () => ({ label: "Create interface", onClick, disabled: () => !ready(), busy }),
          });
          return <div>fields</div>;
        },
      },
    };
    render(() => <BladeStack controller={ctl} registry={creating} />);
    ctl.push({ kind: "create", id: "c1" });
    flush();

    const btn = screen.getByText("Create interface").closest("button") as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
    fireEvent.click(btn);
    expect(onClick).not.toHaveBeenCalled();

    setReady(true);

    flush();
    expect(btn.disabled).toBe(false);
    fireEvent.click(btn);
    expect(onClick).toHaveBeenCalledOnce();

    setBusy(true);

    flush();
    expect(btn.disabled).toBe(true);
    expect(btn.querySelector(".loading-spinner")).toBeTruthy();
  });

  describe("shell inertness", () => {
    // The shell root App.tsx marks with data-app-shell; a stand-in with a row
    // button behind the stack and a toast-like control portaled outside it.
    const mountShell = () => {
      const shell = document.createElement("div");
      shell.setAttribute("data-app-shell", "");
      const row = document.createElement("button");
      row.textContent = "row";
      shell.appendChild(row);
      document.body.appendChild(shell);
      return { shell, row };
    };

    it("sets inert on the shell while a blade is open and clears it when the last closes", () => {
      const { shell } = mountShell();
      const ctl = createBladeController();
      render(() => <BladeStack controller={ctl} registry={registry} />);
      expect(shell.hasAttribute("inert")).toBe(false);

      ctl.push({ kind: "user", id: "a" });

      flush();
      expect(shell.hasAttribute("inert")).toBe(true);
      ctl.push({ kind: "group", id: "x" });
      flush();
      expect(shell.hasAttribute("inert")).toBe(true);

      ctl.pop();

      flush();
      expect(shell.hasAttribute("inert")).toBe(true);
      ctl.close();
      flush();
      expect(shell.hasAttribute("inert")).toBe(false);
      shell.remove();
    });

    it("leaves the portaled blade outside the inert root, and clears inert when the stack unmounts", () => {
      const { shell } = mountShell();
      const ctl = createBladeController();
      const { unmount } = render(() => <BladeStack controller={ctl} registry={registry} />);
      ctl.push({ kind: "user", id: "a" });
      flush();
      const aside = document.querySelector("aside[data-blade]")!;
      expect(shell.contains(aside)).toBe(false);
      expect(aside.closest("[inert]")).toBeNull();

      unmount();
      expect(shell.hasAttribute("inert")).toBe(false);
      shell.remove();
    });

    it("returns focus to the opener after the last blade closes, with inert cleared", async () => {
      const { shell, row } = mountShell();
      const ctl = createBladeController();
      render(() => <BladeStack controller={ctl} registry={registry} />);
      row.focus();
      ctl.push({ kind: "user", id: "a" });
      flush();
      await Promise.resolve();
      expect(document.activeElement).not.toBe(row);
      ctl.close();
      flush();
      await waitFor(() => expect(document.activeElement).toBe(row));
      shell.remove();
    });
  });

  // A save that fails keeps the blade editing; its reason must sit beside Save,
  // not only at the top of a form the operator has scrolled past.
  it("shows a rejected save's reason in the footer, beside Save, and clears it on the next attempt", async () => {
    let fail = true;
    const reg: Record<string, BladeDef> = {
      thing: {
        Title: () => <>T</>,
        Body: () => {
          const e = useBladeEdit();
          e.bind({ save: async () => { if (fail) throw { detail: "name already exists in this room" }; } });
          return <div>body</div>;
        },
      },
    };
    const ctl = createBladeController();
    render(() => <BladeStack controller={ctl} registry={reg} />);
    ctl.push({ kind: "thing", id: "a" });
    flush();
    fireEvent.click(screen.getByLabelText("Edit"));
    fireEvent.click(screen.getByText("Save"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("name already exists in this room");
    // Inside the footer that holds Save, not up in the body.
    const footer = screen.getByText("Save").closest("footer")!;
    expect(footer.contains(alert)).toBe(true);
    expect(screen.getByText("body").closest("footer")).toBeNull();
    // The slot is still editing, so the operator can fix it and retry.
    expect(screen.getByText("Save")).toBeTruthy();
    fail = false;
    fireEvent.click(screen.getByText("Save"));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });
});

// An edit blade asks before typed text is dropped, whichever way it is closed
// (#4181), and does nothing while its save is out (#4180).
describe("BladeStack and unsaved text", () => {
  const ASK = "Discard your unsaved changes?";
  const asked = () => screen.queryByRole("alertdialog", { name: ASK });

  function open(save: () => Promise<void> = async () => {}) {
    const ctl = createBladeController();
    const Body = () => {
      const edit = useBladeEdit();
      edit.bind({ save });
      return (
        <Show when={edit.editing()} fallback={<p>read</p>}>
          <input aria-label="Label" />
        </Show>
      );
    };
    render(() => <BladeStack controller={ctl} registry={{ thing: { Title: () => <>T</>, Body } }} />);
    ctl.push({ kind: "thing", id: "1" });
    flush();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    flush();
    return ctl;
  }
  const type = () => {
    const el = screen.getByLabelText("Label");
    fireEvent.focusIn(el);
    fireEvent.input(el, { target: { value: "Typed" } });
    flush();
  };
  const ways: [string, () => void][] = [
    ["Escape", () => fireEvent.keyDown(window, { key: "Escape" })],
    ["Close", () => fireEvent.click(screen.getByRole("button", { name: "Close" }))],
    ["a click outside", () => fireEvent.click(document.querySelector("aside[data-blade]")!.previousElementSibling!)],
  ];

  beforeEach(() => resetConfirm());
  afterEach(() => { resetConfirm(); clearToasts(); });

  it("closes at once after typing in a log filter, which is not a draft", () => {
    const ctl = createBladeController();
    const Body = () => <OccurrenceFilters kind="logs" filter={{}} onChange={() => {}} />;
    render(() => <BladeStack controller={ctl} registry={{ thing: { Title: () => <>T</>, Body } }} />);
    ctl.push({ kind: "thing", id: "1" });
    flush();
    const el = screen.getByLabelText("Message contains");
    fireEvent.focusIn(el);
    fireEvent.input(el, { target: { value: "boot" } });
    flush();
    fireEvent.keyDown(window, { key: "Escape" });
    flush();
    expect(asked()).toBeNull();
    expect(asides().length).toBe(0);
  });

  for (const [how, close] of ways) {
    it(`asks before ${how} drops typed text, and goes on Discard`, async () => {
      open();
      type();
      close();
      await waitFor(() => expect(asked()).toBeTruthy());
      expect(asides().length).toBe(1);
      fireEvent.click(within(asked()!).getByRole("button", { name: "Discard changes" }));
      await waitFor(() => expect(asides().length).toBe(0));
    });

    it(`closes at once on ${how} with nothing typed`, () => {
      open();
      close();
      flush();
      expect(asides().length).toBe(0);
      expect(asked()).toBeNull();
    });

    it(`does nothing on ${how} while the save is out`, () => {
      open(() => new Promise<void>(() => {}));
      type();
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      flush();
      close();
      flush();
      expect(asides().length).toBe(1);
      expect(asked()).toBeNull();
    });
  }

  it("says a refused save even when the blade was taken away", async () => {
    let refuse!: (e: Error) => void;
    const ctl = open(() => new Promise<void>((_, no) => (refuse = no)));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    flush();
    ctl.close();
    flush();
    refuse(new Error("boom"));
    await waitFor(() => expect(toasts().map((t) => t.title)).toContain("Your change was not saved."));
  });

  for (const [how, leave] of [...ways, ["Cancel", () => fireEvent.click(screen.getByRole("button", { name: "Cancel" }))] as const]) {
    it(`lets ${how} out once the save has gone unanswered`, async () => {
      saveWait.ms = 40;
      try {
        let answer!: () => void;
        open(() => new Promise<void>((r) => (answer = r)));
        type();
        fireEvent.click(screen.getByRole("button", { name: "Save" }));
        flush();
        await screen.findByText(/Still saving/);
        leave();
        flush();
        expect(asked()).toBeNull();
        if (how === "Cancel") await waitFor(() => expect(screen.getByText("read")).toBeTruthy());
        else await waitFor(() => expect(document.querySelector("aside[data-blade]")).toBeNull());
        answer();
        await waitFor(() => expect(toasts().map((t) => t.title)).toContain("Your save went through."));
      } finally {
        saveWait.ms = 10_000;
      }
    });
  }
});
