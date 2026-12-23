import { describe, it, expect } from "vitest";
import { createRoot } from "solid-js";
import { flush } from "../testing/render";
import { createBladeController, createEditSlot } from "./blades";

describe("blade controller", () => {
  it("pushes, pops, and clears", () =>
    createRoot((dispose) => {
      const c = createBladeController();
      c.push({ kind: "user", id: "a" });
      flush();
      c.push({ kind: "group", id: "x" });
      flush();
      expect(c.stack().map((r) => r.id)).toEqual(["a", "x"]);
      c.pop();
      flush();
      expect(c.stack().map((r) => r.id)).toEqual(["a"]);
      c.close();
      flush();
      expect(c.stack()).toEqual([]);
      dispose();
    }));

  it("truncates to an existing ref instead of stacking a duplicate (cycle-safe)", () =>
    createRoot((dispose) => {
      const c = createBladeController();
      c.push({ kind: "user", id: "a" });
      flush();
      c.push({ kind: "group", id: "x" });
      flush();
      c.push({ kind: "user", id: "a" }); // revisit root -> fold back to it
      flush();
      expect(c.stack()).toEqual([{ kind: "user", id: "a" }]);
      dispose();
    }));

  it("filters the stack in place (refetch prune), no-op when nothing drops", () =>
    createRoot((dispose) => {
      const c = createBladeController();
      c.push({ kind: "user", id: "a" });
      flush();
      c.push({ kind: "group", id: "x" });
      flush();
      c.filter((r) => r.id !== "x"); // x deleted upstream
      flush();
      expect(c.stack().map((r) => r.id)).toEqual(["a"]);
      c.filter(() => true); // nothing to drop
      flush();
      expect(c.stack().map((r) => r.id)).toEqual(["a"]);
      // isTop reflects the current top
      expect(c.isTop(0)).toBe(true);
      dispose();
    }));

  // Solid 2 batches writes: a read right after a write sees the old value. The
  // controller's calls must see each other, so a caller can pop and push in
  // one step (#3957). None of these tests flushes between the calls.
  describe("calls made one after another in one step (#3957)", () => {
    const ids = (c: ReturnType<typeof createBladeController>) => c.stack().map((r) => `${r.kind}:${r.id}`);
    const base = () => {
      const c = createBladeController();
      c.push({ kind: "component", id: "c" });
      flush();
      c.push({ kind: "form", id: "c" });
      flush();
      return c;
    };

    it("a push right after a pop swaps the top blade", () =>
      createRoot((dispose) => {
        const c = base();
        c.pop();
        c.push({ kind: "endpoint", id: "e" });
        flush();
        expect(ids(c)).toEqual(["component:c", "endpoint:e"]);
        dispose();
      }));

    it("a push right after a close leaves only the pushed blade", () =>
      createRoot((dispose) => {
        const c = base();
        c.close();
        c.push({ kind: "endpoint", id: "e" });
        flush();
        expect(ids(c)).toEqual(["endpoint:e"]);
        dispose();
      }));

    it("a push right after a filter builds on the filtered stack", () =>
      createRoot((dispose) => {
        const c = base();
        c.filter((r) => r.kind !== "form");
        c.push({ kind: "endpoint", id: "e" });
        flush();
        expect(ids(c)).toEqual(["component:c", "endpoint:e"]);
        dispose();
      }));

    it("two pops in a row drop two blades", () =>
      createRoot((dispose) => {
        const c = base();
        c.pop();
        c.pop();
        flush();
        expect(ids(c)).toEqual([]);
        dispose();
      }));

    it("a revisit right after a push folds back to the revisited blade", () =>
      createRoot((dispose) => {
        const c = base();
        c.push({ kind: "endpoint", id: "e" });
        c.push({ kind: "component", id: "c" });
        flush();
        expect(ids(c)).toEqual(["component:c"]);
        dispose();
      }));
  });

  describe("the leave guard (#2463)", () => {
    const guarded = (answer: () => true | Promise<boolean>) => {
      const c = createBladeController();
      c.push({ kind: "component", id: "c" });
      flush();
      c.push({ kind: "form", id: "c" });
      c.guard({ kind: "form", id: "c" }, { confirmLeave: answer });
      flush();
      return c;
    };
    const ids = (c: ReturnType<typeof createBladeController>) => c.stack().map((r) => r.kind);

    it("a clean guard lets a pop and a push swap in one step", () =>
      createRoot((dispose) => {
        const c = guarded(() => true);
        c.pop();
        c.push({ kind: "endpoint", id: "e" });
        flush();
        expect(ids(c)).toEqual(["component", "endpoint"]);
        dispose();
      }));

    it("a dirty panel stays while the question is open, and goes when it is answered yes", async () => {
      let answer!: (ok: boolean) => void;
      const c = guarded(() => new Promise<boolean>((r) => (answer = r)));
      c.pop();
      flush();
      expect(ids(c)).toEqual(["component", "form"]);
      answer(true);
      await Promise.resolve();
      flush();
      expect(ids(c)).toEqual(["component"]);
    });

    it("a dirty panel stays when the answer is no", async () => {
      let answer!: (ok: boolean) => void;
      const c = guarded(() => new Promise<boolean>((r) => (answer = r)));
      c.pop();
      answer(false);
      await Promise.resolve();
      flush();
      expect(ids(c)).toEqual(["component", "form"]);
    });

    it("a push while the question is open wins: the old answer drops nothing", async () => {
      let answer!: (ok: boolean) => void;
      const c = guarded(() => new Promise<boolean>((r) => (answer = r)));
      c.pop();
      c.push({ kind: "endpoint", id: "e" });
      flush();
      expect(ids(c)).toEqual(["component", "form", "endpoint"]);
      answer(true); // yes to dropping a stack that is gone
      await Promise.resolve();
      flush();
      expect(ids(c)).toEqual(["component", "form", "endpoint"]);
    });

    it("a push that folds back past a dirty panel asks first, in one step with a push", async () => {
      let answer!: (ok: boolean) => void;
      const c = guarded(() => new Promise<boolean>((r) => (answer = r)));
      c.push({ kind: "component", id: "c" }); // revisit the root: would drop the form
      flush();
      expect(ids(c)).toEqual(["component", "form"]);
      answer(true);
      await Promise.resolve();
      flush();
      expect(ids(c)).toEqual(["component"]);
    });
  });
});

describe("edit slot", () => {
  it("is not editable until the body binds, then begins/saves/exits", async () => {
    let saved = 0;
    let disposeFn = () => {};
    const slot = createRoot((dispose) => {
      disposeFn = dispose;
      return createEditSlot();
    });
    // No bind yet: not editable, no pencil.
    expect(slot.editable()).toBe(false);
    slot.bind({ save: async () => { saved++; } });
    flush();
    expect(slot.editable()).toBe(true); // bound with no predicate -> editable
    expect(slot.editing()).toBe(false);
    slot.begin();
    flush();
    expect(slot.editing()).toBe(true);
    await slot.save();
    flush();
    expect(saved).toBe(1);
    expect(slot.editing()).toBe(false);
    disposeFn();
  });

  // A blade's drafts must never outlive the row they were seeded from (#741).
  // The slot is the only shared thing that knows an editor is open, so it owns
  // both triggers: entering edit, and a body that replaced the row underneath
  // one (`:restoreDefaults` discards an operator's fork).
  it("seeds the bound drafts on entering edit, before the controls render", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      const seenEditing: boolean[] = [];
      slot.bind({ save: async () => {}, seed: () => seenEditing.push(slot.editing()) });
      flush();
      expect(seenEditing).toHaveLength(0); // binding alone seeds nothing
      slot.begin();
      // Seeded once, and while still out of edit, so the controls mount holding
      flush();
      // the row's values rather than being filled a tick after they appear.
      expect(seenEditing).toEqual([false]);
      dispose();
    }));

  it("re-seeds on demand, for a row replaced underneath an open editor", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      let seeded = 0;
      slot.bind({ save: async () => {}, seed: () => { seeded++; } });
      flush();
      slot.begin();
      flush();
      expect(seeded).toBe(1);
      slot.reseed();
      flush();
      expect(seeded).toBe(2);
      expect(slot.editing()).toBe(true); // restore keeps the blade in edit
      dispose();
    }));

  // A blade that seeds with its own effect on `editing` binds no seeder, and
  // nothing about it changes: both calls are no-ops rather than a crash.
  it("leaves a blade that binds no seeder exactly as it was", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      slot.bind({ save: async () => {} });
      flush();
      slot.begin();
      flush();
      expect(slot.editing()).toBe(true);
      slot.reseed();
      flush();
      expect(slot.editing()).toBe(true);
      dispose();
    }));

  it("respects the bound editable predicate (permission gate)", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      slot.bind({ editable: () => false, save: async () => {} });
      flush();
      expect(slot.editable()).toBe(false);
      dispose();
    }));

  it("cancel runs the bound cancel and exits edit without saving", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      let cancelled = 0;
      let saved = 0;
      slot.bind({ save: async () => { saved++; }, cancel: () => { cancelled++; } });
      flush();
      slot.begin();
      flush();
      expect(slot.editing()).toBe(true);
      slot.cancel();
      flush();
      expect(cancelled).toBe(1);
      expect(saved).toBe(0);
      expect(slot.editing()).toBe(false);
      dispose();
    }));

  it("runs onSave contributors before the primary save; unregister removes them", async () => {
    const order: string[] = [];
    let disposeFn = () => {};
    const slot = createRoot((dispose) => { disposeFn = dispose; return createEditSlot(); });
    slot.bind({ save: async () => { order.push("primary"); } });
    flush();
    const off = slot.onSave(async () => { order.push("contrib"); });
    slot.begin();
    flush();
    await slot.save();
    flush();
    expect(order).toEqual(["contrib", "primary"]); // contributors flush first
    expect(slot.editing()).toBe(false);
    // Unregister: the contributor no longer runs.
    order.length = 0;
    off();
    slot.begin();
    flush();
    await slot.save();
    flush();
    expect(order).toEqual(["primary"]);
    disposeFn();
  });

  it("a throwing onSave contributor aborts the save and stays in edit", async () => {
    let primary = 0;
    let disposeFn = () => {};
    const slot = createRoot((dispose) => { disposeFn = dispose; return createEditSlot(); });
    slot.bind({ save: async () => { primary++; } });
    flush();
    slot.onSave(async () => { throw new Error("field flush failed"); });
    slot.begin();
    flush();
    await expect(slot.save()).rejects.toThrow("field flush failed");
    flush();
    expect(primary).toBe(0); // the primary save is not reached
    expect(slot.editing()).toBe(true); // stays in edit so the operator can retry
    expect(slot.saving()).toBe(false); // the saving flag is cleared in finally
    disposeFn();
  });
  // A failed save keeps the slot editing AND remembers why, so the host's footer
  // can say it beside Save instead of leaving the operator to scroll for it.
  it("keeps a failed save's message until the next attempt, begin or cancel", async () => {
    let fail = true;
    const slot = createRoot(() => createEditSlot());
    slot.bind({ save: async () => { if (fail) throw { detail: "component name already exists" }; } });
    flush();
    expect(slot.saveError()).toBeNull();
    slot.begin();
    flush();
    await expect(slot.save()).rejects.toBeTruthy();
    flush();
    expect(slot.saveError()).toBe("component name already exists");
    expect(slot.editing()).toBe(true);
    fail = false;
    flush();
    await slot.save();
    flush();
    expect(slot.saveError()).toBeNull();
    fail = true;
    slot.begin();
    flush();
    await expect(slot.save()).rejects.toBeTruthy();
    flush();
    slot.cancel();
    flush();
    expect(slot.saveError()).toBeNull();
  });

  it("reports a contributor's failure the same way", async () => {
    const slot = createRoot(() => createEditSlot());
    slot.bind({ save: async () => {} });
    flush();
    slot.onSave(async () => { throw new Error("field flush failed"); });
    slot.begin();
    flush();
    await expect(slot.save()).rejects.toThrow();
    flush();
    expect(slot.saveError()).toBe("The operation failed.");
  });

  it("is dirty only while editing with drafts that differ from the row", () => {
    let changed = false;
    const slot = createRoot(() => createEditSlot());
    expect(slot.dirty()).toBe(false); // unbound
    slot.bind({ save: async () => {}, dirty: () => changed });
    flush();
    expect(slot.dirty()).toBe(false); // not editing
    slot.begin();
    flush();
    expect(slot.dirty()).toBe(false);
    changed = true;
    expect(slot.dirty()).toBe(true);
    slot.cancel();
    flush();
    expect(slot.dirty()).toBe(false);
  });

  it("a body that binds no dirty predicate is never dirty", () => {
    const slot = createRoot(() => createEditSlot());
    slot.bind({ save: async () => {} });
    flush();
    slot.begin();
    flush();
    expect(slot.dirty()).toBe(false);
  });
});
