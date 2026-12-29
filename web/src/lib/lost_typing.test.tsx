import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flush } from "solid-js";
import { noteTyping, sayLostTyping, watchTyping, holdTyped } from "./lost_typing";
import { holdUnsaved } from "./leave_guard";
import { meet, resetGate } from "./session_gate";
import { clearToasts, toasts } from "../components/ui/Toast";

// What a tab says when another tab's View as or Act as took its typing (#4254).
const actingAs = vi.hoisted(() => ({ as: null as null | { target: string; mode: string }, by: "u-ann" }));
const out = vi.hoisted(() => ({ writes: [] as unknown[] }));
vi.mock("../api/client", async (original) => ({ ...(await original<object>()), writesOut: () => out.writes }));
vi.mock("./impersonation", () => ({ actingAs: () => actingAs.as, startedBy: () => actingAs.by }));

let stop = () => {};
beforeEach(() => {
  stop = watchTyping();
  meet("u-ann", true);
  actingAs.as = null;
  actingAs.by = "u-ann";
  sessionStorage.clear();
});
afterEach(() => {
  stop();
  resetGate();
  clearToasts();
  localStorage.clear();
  document.body.innerHTML = "";
});

function field(html = "<input>") {
  document.body.innerHTML = html;
  return document.body.querySelector("input, textarea") as HTMLInputElement;
}
function type(el: HTMLInputElement, value: string) {
  el.focus();
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
}
// The reload: note, then what the next page says.
function reload(mode: string | null = "act_as") {
  noteTyping();
  actingAs.as = mode ? { target: "bob", mode } : null;
  sayLostTyping();
  flush();
  return toasts().map((t) => t.title);
}

const ACT = "Another tab started Act as, so what you typed here was not saved.";

describe("after another tab started Act as", () => {
  it("says so when a field held typing, once", () => {
    type(field(), "Acme");
    expect(reload()).toEqual([ACT]);
    clearToasts();
    flush();
    sayLostTyping();
    flush();
    expect(toasts()).toHaveLength(0);
  });

  it("names View as when that is what started", () => {
    type(field("<textarea></textarea>"), "a note");
    expect(reload("view_as")).toEqual(["Another tab started View as, so what you typed here was not saved."]);
  });

  it.each([
    ["nothing was typed", () => void field('<input value="Acme">').focus()],
    ["the typing was undone", () => {
      const el = field('<input value="Acme">');
      el.focus();
      type(el, "Acme Co");
      type(el, "Acme");
    }],
    ["the field has gone", () => {
      type(field(), "Acme");
      document.body.innerHTML = "";
    }],
    ["it was a search", () => type(field('<input type="search">'), "acm")],
    ["it was the sign-in box", () => type(field('<div data-sign-in-box><input type="password"></div>'), "hunter2")],
  ])("says nothing when %s", (_n, act) => {
    act();
    expect(reload()).toEqual([]);
  });

  it("does not say it was not saved while a save was still out", () => {
    type(field(), "Acme");
    out.writes = [{}];
    noteTyping();
    // The page that loads next has no writes of its own.
    out.writes = [];
    actingAs.as = { target: "bob", mode: "act_as" };
    sayLostTyping();
    flush();
    expect(toasts().map((t) => t.title)).toEqual(["Another tab started Act as, so what you typed here may not have been saved."]);
  });

  it("says nothing when the load was not for Act as", () => {
    type(field(), "Acme");
    expect(reload(null)).toEqual([]);
  });

  it("says nothing when somebody else started it", () => {
    type(field(), "Acme");
    actingAs.by = "u-bob";
    expect(reload()).toEqual([]);
  });

  it.each([
    ["a form's unsaved changes", () => holdUnsaved({ dirty: () => true })],
    ["typing a form keeps to itself", () => holdTyped(() => true)],
  ])("counts %s", (_n, hold) => {
    const off = hold();
    expect(reload()).toEqual([ACT]);
    off();
  });
});
