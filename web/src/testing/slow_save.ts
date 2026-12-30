import { afterEach, beforeEach } from "vitest";
import { saveWait } from "../lib/leave_guard";
import { clearToasts, toasts } from "../lib/toast";

// For the tests of a save that outlives its form (#4180): the wait is cut to
// size, a request is held until the test answers it, and the toasts are read.
export function shortSaveWait() {
  beforeEach(() => {
    saveWait.ms = 40;
    clearToasts();
  });
  afterEach(() => {
    saveWait.ms = 10_000;
    clearToasts();
  });
}

export function held() {
  let answer!: (r: Response) => void;
  const wait = new Promise<Response>((r) => (answer = r));
  return { answer, route: () => wait };
}

// The three ways a save that is out can end.
export const ENDS = ["accepted", "refused", "lost"] as const;
export type End = (typeof ENDS)[number];

// A request held until the test ends it: with the answer a success gives, with a
// refusal, or with no answer at all.
export function heldEnd(accepted: () => unknown) {
  let end!: (how: End) => void;
  let asked = false;
  const wait = new Promise<End>((r) => (end = r));
  return {
    end: (how: End) => end(how),
    asked: () => asked,
    route: async () => {
      asked = true;
      const how = await wait;
      if (how === "lost") throw new TypeError("Failed to fetch");
      if (how === "refused") return new Response(JSON.stringify({ title: "Unprocessable", status: 422, detail: "refused" }), { status: 422, headers: { "Content-Type": "application/json" } });
      return new Response(JSON.stringify(accepted()), { status: 200, headers: { "Content-Type": "application/json" } });
    },
  };
}

export const toastTitles = () => toasts().map((t) => t.title);
export const PARTLY = "Part of your change was saved.";
