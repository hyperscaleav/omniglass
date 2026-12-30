import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flush } from "solid-js";
import { noteTyping, sayLostTyping, watchTyping, holdTyped } from "./lost_typing";
import { holdUnsaved } from "./leave_guard";
import { meet, resetGate } from "./session_gate";
import { clearToasts, toasts } from "../components/ui/Toast";

// What a tab says when another tab's View as or Act as took its typing (#4254).
const out = vi.hoisted(() => ({ writes: [] as unknown[] }));
vi.mock("../api/client", async (original) => ({ ...(await original<object>()), writesOut: () => out.writes }));

let stop = () => {};
beforeEach(() => {
  stop = watchTyping();
  meet("u-ann", true);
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
// What another tab has stored by the time this one hears of it: what it started,
// and whom the tabs are now. The token and the rest may come after.
function started(mode = "act_as", by = "u-ann") {
  localStorage.setItem("og-started-as", JSON.stringify({ by, as: "u-bob", mode }));
  localStorage.setItem("og-user", "u-bob");
}
// The reload: note, then what the next page says.
function reload(mode: string | null = "act_as", by?: string) {
  if (mode) started(mode, by);
  else localStorage.setItem("og-user", "u-bob");
  noteTyping();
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
    started();
    noteTyping();
    // The page that loads next has no writes of its own.
    out.writes = [];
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
    expect(reload("act_as", "u-cat")).toEqual([]);
  });

  // It was stopped, or somebody signed in, before this page had loaded.
  it("says nothing when the tabs are somebody else again by then", () => {
    type(field(), "Acme");
    started();
    noteTyping();
    localStorage.setItem("og-user", "u-ann");
    sayLostTyping();
    flush();
    expect(toasts()).toHaveLength(0);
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
