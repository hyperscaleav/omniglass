import { describe, it, expect } from "vitest";
import { createRoot } from "solid-js";
import { createBladeController, createEditSlot } from "./blades";

describe("blade controller", () => {
  it("pushes, pops, and clears", () =>
    createRoot((dispose) => {
      const c = createBladeController();
      c.push({ kind: "user", id: "a" });
      c.push({ kind: "group", id: "x" });
      expect(c.stack().map((r) => r.id)).toEqual(["a", "x"]);
      c.pop();
      expect(c.stack().map((r) => r.id)).toEqual(["a"]);
      c.close();
      expect(c.stack()).toEqual([]);
      dispose();
    }));

  it("truncates to an existing ref instead of stacking a duplicate (cycle-safe)", () =>
    createRoot((dispose) => {
      const c = createBladeController();
      c.push({ kind: "user", id: "a" });
      c.push({ kind: "group", id: "x" });
      c.push({ kind: "user", id: "a" }); // revisit root -> fold back to it
      expect(c.stack()).toEqual([{ kind: "user", id: "a" }]);
      dispose();
    }));

  it("filters the stack in place (refetch prune), no-op when nothing drops", () =>
    createRoot((dispose) => {
      const c = createBladeController();
      c.push({ kind: "user", id: "a" });
      c.push({ kind: "group", id: "x" });
      c.filter((r) => r.id !== "x"); // x deleted upstream
      expect(c.stack().map((r) => r.id)).toEqual(["a"]);
      c.filter(() => true); // nothing to drop
      expect(c.stack().map((r) => r.id)).toEqual(["a"]);
      // isTop reflects the current top
      expect(c.isTop(0)).toBe(true);
      dispose();
    }));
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
    expect(slot.editable()).toBe(true); // bound with no predicate -> editable
    expect(slot.editing()).toBe(false);
    slot.begin();
    expect(slot.editing()).toBe(true);
    await slot.save();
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
      expect(seenEditing).toHaveLength(0); // binding alone seeds nothing
      slot.begin();
      // Seeded once, and while still out of edit, so the controls mount holding
      // the row's values rather than being filled a tick after they appear.
      expect(seenEditing).toEqual([false]);
      dispose();
    }));

  it("re-seeds on demand, for a row replaced underneath an open editor", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      let seeded = 0;
      slot.bind({ save: async () => {}, seed: () => { seeded++; } });
      slot.begin();
      expect(seeded).toBe(1);
      slot.reseed();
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
      slot.begin();
      expect(slot.editing()).toBe(true);
      slot.reseed();
      expect(slot.editing()).toBe(true);
      dispose();
    }));

  it("respects the bound editable predicate (permission gate)", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      slot.bind({ editable: () => false, save: async () => {} });
      expect(slot.editable()).toBe(false);
      dispose();
    }));

  it("cancel runs the bound cancel and exits edit without saving", () =>
    createRoot((dispose) => {
      const slot = createEditSlot();
      let cancelled = 0;
      let saved = 0;
      slot.bind({ save: async () => { saved++; }, cancel: () => { cancelled++; } });
      slot.begin();
      expect(slot.editing()).toBe(true);
      slot.cancel();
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
    const off = slot.onSave(async () => { order.push("contrib"); });
    slot.begin();
    await slot.save();
    expect(order).toEqual(["contrib", "primary"]); // contributors flush first
    expect(slot.editing()).toBe(false);
    // Unregister: the contributor no longer runs.
    order.length = 0;
    off();
    slot.begin();
    await slot.save();
    expect(order).toEqual(["primary"]);
    disposeFn();
  });

  it("a throwing onSave contributor aborts the save and stays in edit", async () => {
    let primary = 0;
    let disposeFn = () => {};
    const slot = createRoot((dispose) => { disposeFn = dispose; return createEditSlot(); });
    slot.bind({ save: async () => { primary++; } });
    slot.onSave(async () => { throw new Error("field flush failed"); });
    slot.begin();
    await expect(slot.save()).rejects.toThrow("field flush failed");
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
    expect(slot.saveError()).toBeNull();
    slot.begin();
    await expect(slot.save()).rejects.toBeTruthy();
    expect(slot.saveError()).toBe("component name already exists");
    expect(slot.editing()).toBe(true);
    fail = false;
    await slot.save();
    expect(slot.saveError()).toBeNull();
    fail = true;
    slot.begin();
    await expect(slot.save()).rejects.toBeTruthy();
    slot.cancel();
    expect(slot.saveError()).toBeNull();
  });

  it("reports a contributor's failure the same way", async () => {
    const slot = createRoot(() => createEditSlot());
    slot.bind({ save: async () => {} });
    slot.onSave(async () => { throw new Error("field flush failed"); });
    slot.begin();
    await expect(slot.save()).rejects.toThrow();
    expect(slot.saveError()).toBe("The operation failed.");
  });

  it("is dirty only while editing with drafts that differ from the row", () => {
    let changed = false;
    const slot = createRoot(() => createEditSlot());
    expect(slot.dirty()).toBe(false); // unbound
    slot.bind({ save: async () => {}, dirty: () => changed });
    expect(slot.dirty()).toBe(false); // not editing
    slot.begin();
    expect(slot.dirty()).toBe(false);
    changed = true;
    expect(slot.dirty()).toBe(true);
    slot.cancel();
    expect(slot.dirty()).toBe(false);
  });

  it("a body that binds no dirty predicate is never dirty", () => {
    const slot = createRoot(() => createEditSlot());
    slot.bind({ save: async () => {} });
    slot.begin();
    expect(slot.dirty()).toBe(false);
  });
});
