import { For } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { Read } from "../lib/read";
import LoadFailed from "./LoadFailed";

// A list a form offers choices from, as the form already reads it: what to call
// it, the read, and false in `may` when the person may not read it at all, so
// the read never starts.
export type Listed = readonly [what: string, read: Pick<Read<unknown>, "data" | "error" | "isLoading" | "isFetching" | "refetch">, may?: boolean];

const refused = { status: 403 };
// What stopped a list, or undefined while it loads or once it has rows to show.
const stopped = ([, read, may]: Listed): unknown => (may === false ? refused : read.data === undefined ? read.error : undefined);

// noneWords is what an empty list says: its own words only once it is truly
// empty, never while it loads or after it failed (#4490).
export function noneWords(lists: readonly Listed[], none: string): string {
  const lost = lists.find((l) => stopped(l) !== undefined);
  if (lost) return (stopped(lost) as { status?: number }).status === 403 ? "Not permitted" : "Could not load";
  return lists.some(([, read]) => read.isLoading) ? "Loading…" : none;
}

// ListProblems names each list that could not load, with a Retry. FieldRow and
// Picker draw it for the reads they are given.
export default function ListProblems(props: { reads: readonly Listed[] }): JSX.Element {
  // One line for one name, however many reads share it.
  const lost = () => props.reads.filter((l, i) => stopped(l) !== undefined && props.reads.findIndex((x) => x[0] === l[0] && stopped(x) !== undefined) === i);
  const same = (what: string) => props.reads.filter((l) => l[0] === what && stopped(l) !== undefined);
  return (
    <For each={lost()} keyed={(l) => l[0]}>
      {(l) => (
        <LoadFailed
          what={l()[0]}
          error={stopped(l())}
          retrying={same(l()[0]).some(([, read]) => read.isFetching)}
          onRetry={() => same(l()[0]).forEach(([, read]) => read.refetch())}
        />
      )}
    </For>
  );
}
