// A save of one row of a list, so the page knows what the save wrote before its
// next read lands (#4208). A form compares with the row it opened on: an old
// copy of that row makes a value put back look unchanged, and it is not sent.
// So the answer goes into the page's read as soon as it lands, and while a save
// is out the row is marked, so no new form opens on the value being replaced.
import { createSignal } from "solid-js";

const [saving, setSaving] = createSignal<ReadonlySet<string>>(new Set<string>(), { ownedWrite: true });

const rowId = (read: string, row: string) => `${read}\n${row}`;

// rowSaving says whether a save of this row of this read has not answered yet.
export const rowSaving = (read: string, row: string): boolean => saving().has(rowId(read, row));

// writeRow sends one row's save and lands its answer. read is the read's key.
export async function writeRow<T>(read: string, row: string, send: () => Promise<T>, land: (written: T) => void): Promise<void> {
  const id = rowId(read, row);
  setSaving((s) => new Set(s).add(id));
  try {
    land(await send());
  } finally {
    setSaving((s) => new Set([...s].filter((x) => x !== id)));
  }
}
