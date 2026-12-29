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

export const toastTitles = () => toasts().map((t) => t.title);
export const PARTLY = "Part of your change was saved.";
