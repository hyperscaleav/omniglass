import { createMemo } from "solid-js";
import type { Approval } from "./approvals";
import { recordRowKey, type UnmatchedRecord } from "./service_records";

// A record shows in one place (#4036). One the reader can see pending in
// Approvals is not listed or counted under Unmatched too, though the API's list
// has it. Someone who cannot see the pending item still finds the record there.

const pendingKeys = (pending: Approval[]): Set<string> =>
  new Set(pending.filter((a) => a.subject.kind === "record" && a.subject.key).map((a) => recordRowKey(a.subject.key!, a.subject.name)));

const without = (records: UnmatchedRecord[], keys: Set<string>): UnmatchedRecord[] => records.filter((u) => !keys.has(recordRowKey(u.key, u.value)));

export const looseRecords = (records: UnmatchedRecord[], pending: Approval[]): UnmatchedRecord[] => without(records, pendingKeys(pending));

// createLooseRecords follows the two reads. It answers nothing until both have.
// The pending list is read again before the records are, after a decision, so a
// record that has just left it stays out until the records are read again:
// otherwise one just approved would show under Unmatched for a moment.
export function createLooseRecords(records: () => UnmatchedRecord[] | undefined, pending: () => Approval[] | undefined): () => UnmatchedRecord[] | undefined {
  const held = createMemo<{ of: UnmatchedRecord[] | undefined; keys: Set<string> | undefined }>((was) => {
    const of = records();
    const now = pending();
    const keys = now && pendingKeys(now);
    return { of, keys: keys && was?.of === of && was?.keys ? new Set([...was.keys, ...keys]) : keys };
  });
  return createMemo(() => {
    const { of, keys } = held();
    return of && keys ? without(of, keys) : undefined;
  });
}
