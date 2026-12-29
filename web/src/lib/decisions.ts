import { mayHaveLanded } from "../api/client";
import { createMemo, createSignal } from "solid-js";
import { DECIDE_MOST, resultWords, type ApprovalResult } from "./approvals";
import { describeError } from "./format";

// Picking pending items and approving or rejecting them together (#3761, #4036),
// for the Approvals page and for a Relationships tab. The server holds each item to
// what it takes: this only keeps the page from offering what would be refused, and
// says what became of a batch.

export type Decision = { id: string; choice?: string };

export type Decisions<T> = {
  picked: (item: T) => boolean;
  selected: () => T[];
  // Those of the picked ones the reader may approve with the choice they have now.
  approvable: () => T[];
  allPicked: () => boolean;
  anyPickable: () => boolean;
  toggle: (item: T) => void;
  toggleAll: () => void;
  chosen: (item: T) => string;
  choose: (item: T, choice: string) => void;
  busy: () => "approve" | "reject" | null;
  said: () => { tone: "ok" | "warn" | "error"; text: string } | null;
  dismiss: () => void;
  // The picked ones, or those named.
  decide: (which: "approve" | "reject", only?: T[]) => Promise<void>;
};

export function createDecisions<T>(o: {
  // The items on show: one that leaves them is no longer picked, so nothing out of
  // sight is ever decided.
  items: () => T[];
  id: (item: T) => string;
  mayPick: (item: T) => boolean;
  mayApprove: (item: T, chosen: string) => boolean;
  choiceOf: (item: T, chosen: string) => string | undefined;
  send: (which: "approve" | "reject", batch: Decision[]) => Promise<ApprovalResult[]>;
  // Reads again what a decision changes.
  decided: () => Promise<unknown> | void;
}): Decisions<T> {
  const [ids, setIds] = createSignal<ReadonlySet<string>>(new Set());
  const [choices, setChoices] = createSignal<Record<string, string>>({});
  const [busy, setBusy] = createSignal<"approve" | "reject" | null>(null);
  const [said, setSaid] = createSignal<{ tone: "ok" | "warn" | "error"; text: string } | null>(null);
  const picked = (item: T) => ids().has(o.id(item));
  const chosen = (item: T) => choices()[o.id(item)] ?? "";
  const selected = createMemo(() => o.items().filter(picked));
  const approvable = createMemo(() => selected().filter((x) => o.mayApprove(x, chosen(x))));
  // Only what the reader may decide can be picked.
  const pickable = createMemo(() => o.items().filter(o.mayPick));
  const allPicked = () => pickable().length > 0 && pickable().every(picked);

  async function decide(which: "approve" | "reject", only?: T[]) {
    const approving = which === "approve";
    const batch = (only ?? (approving ? approvable() : selected())).map((x) => ({ id: o.id(x), choice: approving ? o.choiceOf(x, chosen(x)) : undefined }));
    setBusy(which);
    setSaid(null);
    const results: ApprovalResult[] = [];
    let failed = "";
    let lost = false;
    try {
      // A long list goes in calls of a few hundred, and the page says how far it
      // got: what went through before a failure stays through.
      for (let at = 0; at < batch.length; at += DECIDE_MOST) {
        if (batch.length > DECIDE_MOST) setSaid({ tone: "ok", text: `${approving ? "Approving" : "Rejecting"} ${batch.length}: ${at} done so far.` });
        results.push(...(await o.send(which, batch.slice(at, at + DECIDE_MOST))));
      }
    } catch (err) {
      failed = describeError(err);
      lost = mayHaveLanded(err);
    }
    const words = resultWords(results, approving ? "approved" : "rejected");
    const head = `${words.done} ${approving ? "approved" : "rejected"}`;
    if (failed) setSaid({ tone: "error", text: results.length > 0 ? `${head} of ${batch.length}, then it stopped: ${failed}` : lost ? failed : `Could not ${which}: ${failed}` });
    else setSaid(words.refused.length > 0 ? { tone: "warn", text: `${head}. Refused: ${words.refused.join("; ")}` } : { tone: "ok", text: `${head}.` });
    if (results.length > 0) {
      setIds(new Set<string>());
      await o.decided();
    }
    setBusy(null);
  }

  return {
    picked,
    selected,
    approvable,
    allPicked,
    anyPickable: () => pickable().length > 0,
    toggle: (item) =>
      setIds((cur) => {
        const next = new Set(cur);
        if (!next.delete(o.id(item))) next.add(o.id(item));
        return next;
      }),
    toggleAll: () => setIds(allPicked() ? new Set<string>() : new Set(pickable().map(o.id))),
    chosen,
    choose: (item, choice) => {
      setChoices((cur) => ({ ...cur, [o.id(item)]: choice }));
      if (choice) setIds((cur) => new Set(cur).add(o.id(item)));
    },
    busy,
    said,
    dismiss: () => setSaid(null),
    decide,
  };
}
