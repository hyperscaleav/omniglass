// A write with no answer, yet or ever, leaves what the page holds about that
// row unconfirmed until a read sent after it answers (#4439). The form and the
// Move box say so, however often they are closed and opened in between.
import { createSignal } from "solid-js";
import { mayHaveLanded } from "../api/client";
import { readMark, type Read } from "./read";

// out: writes not yet answered. lost: the read mark of the last lost answer.
type Row = { out: number; lost: number };
const rows = new Map<string, Row>();
const [version, setVersion] = createSignal(0, { ownedWrite: true });
const changed = () => void setVersion((n) => n + 1);

// awaiting watches one write to the row.
export function awaiting<T>(id: string, write: Promise<T>): Promise<T> {
  const row = rows.get(id) ?? { out: 0, lost: 0 };
  rows.set(id, row);
  row.out++;
  changed();
  const over = () => {
    row.out--;
    changed();
  };
  return write.then(
    (done) => {
      over();
      return done;
    },
    (e) => {
      if (mayHaveLanded(e)) row.lost = readMark();
      over();
      throw e;
    },
  );
}

export function unconfirmed(id: string): boolean {
  version();
  const row = rows.get(id);
  return !!row && (row.out > 0 || row.lost > 0);
}

// readPast forgets a lost answer once every one of the reads was sent after it.
export function readPast(id: string, reads: Pick<Read<unknown>, "sentAt">[]): void {
  const sent = reads.map((r) => r.sentAt);
  const row = rows.get(id);
  if (!row?.lost || !sent.every((s) => s > row.lost)) return;
  row.lost = 0;
  changed();
}
