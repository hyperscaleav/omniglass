// useRead is how a component follows one read (#3446, ADR-3446). The read
// itself is the router's: a query() (lib/*'s getX, cached for a moment and
// shared by key, revalidate(key) to read it again) or a liveRead() (lib/live.ts,
// fresh over the tab's one stream). useRead keeps no cache of its own. It
// hands the component the read's answer as plain fields: the data, the error,
// whether the first answer is still on its way, and whether a read is in
// flight, so a surface draws its own loading, error and denied states where it
// always has.
//
// It applies each answer from an effect, not an async memo, on purpose: in
// Solid 2 a memo that waits on a fetch holds every other update made in the
// same moment (a tab click, a filter, the page's title) until the fetch lands.
// An effect waits on its own and holds nothing (read.test.tsx, "holds
// nothing").
//
// A failed read is tried again a few times before its error shows (retry), and
// a read whose page is not live yet may re-read on a timer (refetchInterval,
// counted by polling-allowlist.json at the page that asks for it). This file,
// lib/live.ts and lib/clock.ts are the only places in web/src a timer may drive
// a read (polling-guard.test.ts).
import { createEffect, createMemo, createSignal, createStore, flush, mapArray, onCleanup, untrack } from "solid-js";
import { query, revalidate } from "@solidjs/router";
import { queryRetry } from "./queryDefaults";
import { pageHeld } from "./session_gate";

// A read's source: a router query() or liveRead(), called with its arguments.
export type ReadSource = ((...args: never) => Promise<unknown> | AsyncIterable<unknown>) & {
  keyFor: (...args: never) => string;
};

// ArgsOf is what a source is called with.
export type ArgsOf<S> = S extends (...args: infer A) => unknown ? A : never;

export type Retry = boolean | number | ((failures: number, error: unknown) => boolean);

export type ReadOptions<T> = {
  // refetchInterval re-reads on a timer while the tab is visible. Only for a
  // read whose page is not live yet (epic #2742); a live page uses liveRead.
  refetchInterval?: number | false | ((data: T | undefined) => number | false | undefined);
  // retry says whether a failure is tried again before its error shows.
  // The default (readDefaults.retry) tries three more times, never a refusal.
  retry?: Retry;
  // keepPrevious keeps the last arguments' answer on screen while new
  // arguments load, instead of showing nothing until they answer.
  keepPrevious?: boolean;
  // refetchOnFocus reads again when the tab comes back into view (on unless
  // turned off here). staleTime (ms, default 0) skips that for an answer
  // younger than it.
  refetchOnFocus?: boolean;
  staleTime?: number;
};

export type Read<T> = {
  readonly data: T | undefined;
  readonly error: unknown;
  // isPending: no answer yet (the first one is on its way, or the read is off).
  readonly isPending: boolean;
  // isLoading: the first answer is on its way.
  readonly isLoading: boolean;
  readonly isError: boolean;
  readonly isSuccess: boolean;
  // isFetching: a read is in flight, first or again.
  readonly isFetching: boolean;
  // sentAt orders the read the data came from against readMark; 0 for data the
  // page already held.
  readonly sentAt: number;
  // refetch reads it again, as every reader of the same key does.
  refetch: () => void;
};

// readDefaults are the app's defaults; the test setup turns retry off so a
// failure shows at once.
export const readDefaults: { retry: Retry } = { retry: queryRetry };

// The reads on screen that read again when the tab comes back into view: each
// gives its key now, or undefined when it should not.
const onFocus = new Set<() => string | undefined>();
if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible" || pageHeld()) return;
    const keys = new Set<string>();
    for (const due of onFocus) {
      const k = due();
      if (k !== undefined) keys.add(k);
    }
    if (keys.size) revalidate([...keys]);
  });
}

// A live read that failed has ended its stream, so revalidating its key asks
// nothing: its readers start a new one (#4398).
const onRestart = new Set<(wanted: (key: string) => boolean) => void>();
const restart = (wanted: (key: string) => boolean) => {
  for (const again of onRestart) again(wanted);
};

// The reads on screen, each taking the answer setRead gives its key.
const onSet = new Set<(key: string, value: unknown) => void>();

const RETRY_MAX_MS = 30_000;

// retryDelay is the wait before the next try: one second, doubling, capped.
export function retryDelay(failures: number): number {
  return Math.min(1000 * 2 ** failures, RETRY_MAX_MS);
}

function retries(r: Retry, failures: number, error: unknown): boolean {
  if (typeof r === "function") return r(failures, error);
  if (typeof r === "number") return failures < r;
  return r ? queryRetry(failures, error) : false;
}

// One key's retry, shared by every reader of it, so a page with five readers
// of a failing list tries it again once, not five times. The count stays after
// a reader has given up (spentAt), so the others give up on the same failure
// instead of starting again; a read sent after that starts a new count. sends
// orders the two.
const retrying = new Map<string, { failures: number; spentAt?: number; timer?: ReturnType<typeof setTimeout> }>();
let sends = 0;

// How many readers each key has now. A key's count goes with its last reader,
// so a page left midway through its retries starts over when it is opened again.
const readers = new Map<string, number>();

// reading counts a reader of k in, and returns what counts it out.
function reading(k: string): () => void {
  readers.set(k, (readers.get(k) ?? 0) + 1);
  return () => {
    const left = (readers.get(k) ?? 1) - 1;
    if (left > 0) {
      readers.set(k, left);
      return;
    }
    readers.delete(k);
    clearTimeout(retrying.get(k)?.timer);
    retrying.delete(k);
  };
}

// sent is when the read went out, counted in sends.
type Answer<T> = { key: string; sent: number } & ({ ok: true; value: T } | { ok: false; error: unknown });

// answers turns a source's result into answers tagged with the key they are
// for: a promise answers once, a live read once per value. An error becomes an
// answer too, so the effect sees it like any other. The iterator is a plain
// one that hands return() straight to the source's, so leaving the page ends
// a live read at once (see liveRead in lib/live.ts).
function answers<T>(key: string, sent: number, r: Promise<T> | AsyncIterable<T>): Promise<Answer<T>> | AsyncIterable<Answer<T>> {
  if (r && typeof (r as Promise<T>).then === "function") {
    return (r as Promise<T>).then(
      (value) => ({ key, sent, ok: true as const, value }),
      (error: unknown) => ({ key, sent, ok: false as const, error }),
    );
  }
  const source = (r as AsyncIterable<T>)[Symbol.asyncIterator]();
  let ended = false;
  const it: AsyncIterator<Answer<T>> = {
    async next() {
      if (ended) return { done: true, value: undefined };
      try {
        const n = await source.next();
        if (n.done) {
          ended = true;
          return { done: true, value: undefined };
        }
        return { done: false, value: { key, sent, ok: true, value: n.value } };
      } catch (error) {
        ended = true;
        return { done: false, value: { key, sent, ok: false, error } };
      }
    },
    async return() {
      ended = true;
      await source.return?.();
      return { done: true, value: undefined };
    },
  };
  return { [Symbol.asyncIterator]: () => it };
}

// ValueOf is what a source answers: a query's resolved value, or each value
// a live read yields.
export type ValueOf<S> = S extends (...args: never) => infer R ? (R extends Promise<infer T> ? T : R extends AsyncIterable<infer T> ? T : never) : never;

type State<T> = { data: T | undefined; error: unknown; settled: boolean; sentAt: number };

// The reads on screen that are in flight, by key, so revalidated can wait on them.
const inflight = new Map<string, Set<Promise<unknown>>>();
// track holds p as in flight under k until it settles or the reader that sent
// it goes (the returned function), so a read left behind by a page that has
// gone never holds a refresh up.
function track(k: string, p: Promise<unknown>): () => void {
  const set = inflight.get(k) ?? new Set();
  const done = p.then(
    () => undefined,
    () => undefined,
  );
  const drop = () => {
    set.delete(done);
    if (!set.size && inflight.get(k) === set) inflight.delete(k);
  };
  set.add(done);
  inflight.set(k, set);
  void done.then(drop);
  return drop;
}

// readMark is a point in the order reads go out: an answer whose sentAt is past
// it was asked for after it (lib/unconfirmed).
export const readMark = () => ++sends;

// revalidated reads again every read whose key starts with one of keys (or every
// read, with none), and resolves once the ones on screen have answered: a
// write that goes on to show what it made (opens the new row, closes a form
// over the list) waits for it, as awaiting TanStack's invalidateQueries did.
// revalidate alone does not wait.
export async function revalidated(keys?: string | string[]): Promise<void> {
  revalidate(keys);
  const named = keys === undefined ? undefined : Array.isArray(keys) ? keys : [keys];
  restart((k) => !named || named.some((w) => w && k.startsWith(w)));
  flush();
  await Promise.resolve();
  const want = keys === undefined ? undefined : Array.isArray(keys) ? keys : [keys];
  const waits: Promise<unknown>[] = [];
  for (const [k, set] of inflight) if (!want || want.some((w) => w && k.startsWith(w))) waits.push(...set);
  await Promise.all(waits);
  flush();
}

// held is the answer the router already holds for a key, if it has one: a
// reader that mounts after the key answered starts from it, as every reader of a
// TanStack key did, and the read still goes out behind it.
function held<T>(k: string): T | undefined {
  try {
    return query.get(k) as T | undefined;
  } catch {
    return undefined;
  }
}

// useRead follows source(...args()). args returning false, null or undefined
// turns the read off (it waits, reads nothing, and answers nothing). With no
// args the source is called with none.
export function useRead<S extends ReadSource, const P extends Readonly<ArgsOf<S>> = Readonly<ArgsOf<S>>>(
  source: S,
  args?: () => P | false | null | undefined,
  o: ReadOptions<ValueOf<S>> = {},
): Read<ValueOf<S>> {
  type A = ArgsOf<S>;
  type T = ValueOf<S>;
  const call = source as unknown as ((...a: A) => Promise<T> | AsyncIterable<T>) & { keyFor: (...a: A) => string };
  const first = (() => {
    const a = args ? untrack(args) : ([] as unknown as A);
    return a ? held<T>(call.keyFor(...(a as A))) : undefined;
  })();
  const [s, set] = createStore<State<T>>({ data: first, error: undefined, settled: first !== undefined, sentAt: 0 });
  // fetching is set by the compute that sends a read out and cleared by the
  // effect that applies its answer, so it may be written from the compute.
  const [fetching, setFetching] = createSignal(false, { ownedWrite: true });
  const want = createMemo(
    () => {
      const a = args ? args() : ([] as unknown as A);
      if (!a) return null;
      return { args: a as A, key: call.keyFor(...(a as A)) };
    },
    { equals: (x, y) => x?.key === y?.key },
  );
  const key = () => want()?.key;
  // live: the source is a liveRead, fresh over the stream, so it never needs
  // to read again on focus or on a timer.
  let live = false;
  // untracked drops this reader's read in flight from what revalidated waits on.
  let untracked: (() => void) | undefined;

  // A new key starts from nothing, unless the caller keeps the last answer.
  createEffect(key, (k) => {
    const h = k === undefined ? undefined : held<T>(k);
    set((d) => {
      if (h !== undefined) {
        d.data = h;
        d.settled = true;
        d.sentAt = 0;
      } else if (!o.keepPrevious || k === undefined) {
        d.data = undefined;
        d.settled = false;
        d.sentAt = 0;
      }
      d.error = undefined;
    });
    if (k === undefined) {
      setFetching(false);
      return;
    }
    return reading(k);
  });

  // Bumped to start a failed live read again.
  const [again, setAgain] = createSignal(0);
  let dead = false;
  const restarted = (wanted: (key: string) => boolean) => {
    const k = untrack(key);
    if (dead && k !== undefined && wanted(k)) setAgain((n) => n + 1);
  };
  onRestart.add(restarted);
  onCleanup(() => onRestart.delete(restarted));

  createEffect(
    () => {
      again();
      const w = want();
      if (!w) return undefined;
      setFetching(true);
      dead = false;
      const r = call(...w.args);
      live = Symbol.asyncIterator in (r as object);
      untracked?.();
      untracked = live ? undefined : track(w.key, r as Promise<unknown>);
      return answers(w.key, ++sends, r);
    },
    (a) => {
      if (!a || a.key !== untrack(key)) return;
      const k = a.key;
      if (a.ok) {
        const r = retrying.get(k);
        if (r) {
          clearTimeout(r.timer);
          retrying.delete(k);
        }
        set((d) => {
          d.data = a.value;
          d.error = undefined;
          d.settled = true;
          d.sentAt = a.sent;
        });
        setFetching(false);
        return;
      }
      dead = live;
      const known = retrying.get(k);
      const r = known && (known.spentAt === undefined || a.sent < known.spentAt) ? known : { failures: 0 };
      if (retries(o.retry ?? readDefaults.retry, r.failures, a.error)) {
        if (r.timer === undefined) {
          r.timer = setTimeout(() => {
            r.timer = undefined;
            r.spentAt = undefined;
            r.failures++;
            revalidate(k);
            restart((x) => x === k);
          }, retryDelay(r.failures));
          retrying.set(k, r);
        }
        return;
      }
      r.spentAt = ++sends;
      retrying.set(k, r);
      set((d) => {
        d.error = a.error;
        d.settled = true;
      });
      setFetching(false);
    },
  );

  // refetchInterval: a timer re-reads while the tab is visible.
  createEffect(
    () => {
      const k = key();
      if (k === undefined || o.refetchInterval === undefined) return undefined;
      const ms = typeof o.refetchInterval === "function" ? o.refetchInterval(s.data) : o.refetchInterval;
      return ms ? { k, ms } : undefined;
    },
    (p) => {
      if (!p) return;
      const id = setInterval(() => {
        if (pageHeld() || (typeof document !== "undefined" && document.visibilityState === "hidden")) return;
        revalidate(p.k);
      }, p.ms);
      return () => clearInterval(id);
    },
  );

  // The tab coming back into view reads again, unless the answer is younger
  // than staleTime.
  let answeredAt = 0;
  createEffect(
    () => s.settled && s.data,
    () => {
      answeredAt = Date.now();
    },
  );
  if (o.refetchOnFocus !== false) {
    const due = () => {
      const k = key();
      if (k === undefined || live || fetching()) return undefined;
      return Date.now() - answeredAt >= (o.staleTime ?? 0) ? k : undefined;
    };
    onFocus.add(due);
    onCleanup(() => onFocus.delete(due));
  }

  // setRead hands this reader its answer at once (see setRead).
  const given = (k: string, value: unknown) => {
    if (untrack(key) !== k) return;
    set((d) => {
      d.data = value as T;
      d.error = undefined;
      d.settled = true;
    });
  };
  onSet.add(given);
  onCleanup(() => onSet.delete(given));

  onCleanup(() => untracked?.());

  return {
    get data() {
      return s.data;
    },
    get error() {
      return s.error;
    },
    get isPending() {
      return !s.settled;
    },
    get isLoading() {
      return !s.settled && fetching();
    },
    get isError() {
      return s.settled && s.error !== undefined;
    },
    get isSuccess() {
      return s.settled && s.error === undefined;
    },
    get isFetching() {
      return fetching();
    },
    get sentAt() {
      return s.sentAt;
    },
    refetch: () => {
      const k = key();
      if (k === undefined) return;
      revalidate(k);
      restart((x) => x === k);
    },
  };
}

// setRead writes a read's answer from a write that already knows it (a
// sign-in knows who signed in), and every reader of the key on screen shows it
// at once, as TanStack's setQueryData did. A write that then reads the key
// again (revalidate) keeps the set answer on screen until the server's lands.
//
// The router tells readers a key changed by moving a stamp it takes from the
// clock, and Solid applies the moves made in one moment together. A write
// that sets and then reads again moves it twice; when the clock reads the same
// both times, the second move puts the stamp back where it was and no reader
// is told to read again. The flush applies the first move on its own, so the
// second is always news.
export function setRead<S extends ReadSource>(source: S, args: ArgsOf<S>, value: ValueOf<S>): void {
  const k = (source.keyFor as (...a: ArgsOf<S>) => string)(...args);
  query.set(k, value as never);
  for (const give of onSet) give(k, value);
  revalidate(k, false);
  flush();
}

// updateRead is setRead for a write that knows one part of the answer: change
// gets what the page holds now and returns what it holds next. With nothing
// held there is nothing to change.
export function updateRead<S extends ReadSource>(source: S, args: ArgsOf<S>, change: (had: ValueOf<S>) => ValueOf<S>): void {
  const had = held<ValueOf<S>>((source.keyFor as (...a: ArgsOf<S>) => string)(...args));
  if (had !== undefined) setRead(source, args, change(had));
}

// keyPrefix is the key every read of a source shares when its first arguments
// are these, for revalidate: keyPrefix(telemetry, "projector-1") matches
// telemetry("projector-1", "power") and telemetry("projector-1", "input"),
// but not telemetry("projector-10", ...). With no arguments it is the source's
// name, which matches every read of it (the same as revalidate(source.key)).
export function keyPrefix<S extends ReadSource>(source: S, ...args: Partial<ArgsOf<S>>): string {
  const full = (source.keyFor as (...a: unknown[]) => string)(...args);
  return args.length ? full.slice(0, -1) : full.slice(0, -2);
}

// useReads follows one read per item of a list (each item is a source's
// arguments), as the list grows, shrinks or changes. Each item is a useRead
// of its own, matched by its place in the list, so keepPrevious keeps an
// item's last answer while its new arguments load.
export function useReads<S extends ReadSource, const P extends Readonly<ArgsOf<S>> = Readonly<ArgsOf<S>>>(
  source: S,
  list: () => readonly P[] | false | null | undefined,
  o: ReadOptions<ValueOf<S>> = {},
): () => Read<ValueOf<S>>[] {
  return mapArray(list, (item) => useRead(source, item, o), { keyed: false });
}
