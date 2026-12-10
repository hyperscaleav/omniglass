---
name: solidjs
description: Use when writing or reviewing SolidJS code in the web/ SPA (any .tsx under web/src), or reasoning about its reactivity. Solid looks like React but its model is different in ways that cause real bugs and wrong code review if you carry React intuitions over. Reach for this whenever you touch a Solid component, debug a value that will not update or an effect that will not re-run, pass or ref or mutate a DOM element, build a list or a conditional, or review someone's Solid diff. Especially load it before claiming a piece of Solid code is wrong, since the most common mistake is reviewing Solid as if it were React.
---

# SolidJS

The console SPA under `web/src` is SolidJS 2, not React (and not Solid 1: generic Solid guides and most examples online are Solid 1; the differences are below and in `web/node_modules/solid-js/CHEATSHEET.md`). The JSX looks identical, so the trap is importing React mental models. Solid has no virtual DOM and no re-render: a component function runs **once**, and reactivity is fine-grained through signals and effects that update the exact DOM nodes that depend on them. Get this wrong and you write code that does not react, or you review correct code as broken.

**Stack note (so you ignore the wrong half of generic Solid guides).** This is a **plain Solid SPA**, `go:embed`-ed into the binary: **no SolidStart and no SSR**. Routing is `@solidjs/router` 2. Server state is the router's `query()` (declared in `lib/*` next to the typed wrapper over the orval-generated client, `api` in `web/src/api/client.ts`), followed in a component with `useRead` from `web/src/lib/read.ts`; a live read is `liveRead` from `web/src/lib/live.ts` (ADR-3446). Solid 1's `createResource` is gone. So when a public Solid skill or doc leans on SolidStart, server functions, SSR/SSG, or `createResource`, that does not apply here.

```tsx
// lib/tags.ts
export const tagsQuery = query(listTags, "tags");
// a component
const tags = useRead(tagsQuery);                                   // tags.data, .error, .isPending, .isFetching
const sys = useRead(systemQuery, () => props.id && [props.id]);    // a falsy args accessor turns the read off
// after a write
await createTag(body);
revalidate(tagsQuery.key);                                         // every tags read, any arguments
await revalidated(tagsQuery.key);                                  // the same, and wait until the reads on screen answered
```

`useRead` applies each answer from an effect, not an async memo: in Solid 2 a memo that waits on a fetch holds every other update in the same moment until it lands. So the console does not wrap reads in `<Loading>`; each surface draws its own loading, error and denied states from the read's fields.

Links are plain `<a href={withBase("/path")}>` and navigation is `useNavigate` from `web/src/lib/base.ts`: router 2 never adds the `/web` base to a path that starts with `/`. Active link styling comes from the router's `aria-current` on the anchor, or `useLinkState(href, { end })`.

## The one that bites hardest: JSX is eager real DOM

In Solid, a native JSX element **is a real DOM node, created at the point the expression is evaluated**. It is not a description or a function to be rendered later (that is React).

```tsx
const input = <input type="text" />;   // input is an HTMLInputElement, right now
input instanceof Element;              // true
input.id = "x";                        // legal: it is a live node you can mutate
```

Consequences you must internalize:

- A native element passed as a prop or argument arrives as a live DOM node. You can `ref` it, read it, and set attributes on it before it is inserted.
- A **component** (`<Foo/>`) runs immediately and returns its root DOM node(s). `field("Parent", <TreeSelect .../>)` hands `field` the `<select>` element the component returned.
- A **fragment** (`<>...</>`) evaluates to an **array** of nodes.
- So `control instanceof Element` is **true** for a single native control, and `Array.isArray(control)` is true for a fragment. Code that keys off this (for example, generating an id and assigning `control.id` so a sibling `<label for>` can target it) works. Do not "correct" it on the React theory that JSX is a lazy description: verify against the running DOM (the accessibility tree, `element.labels`) before calling it broken.

The corollary for review: if a diff treats a JSX element as a value (refs it, mutates it, branches on `instanceof`), that is idiomatic Solid, not a bug.

## Props are reactive: do not destructure them

A component runs once, so destructuring props snapshots them and severs reactivity.

```tsx
function Badge(props: { count: number }) {
  const { count } = props;          // WRONG: count is frozen at first run
  return <span>{count}</span>;       // never updates
}
function Badge(props: { count: number }) {
  return <span>{props.count}</span>; // RIGHT: read props.x where you use it
}
```

Use `merge` for defaults and `omit` to forward the rest (Solid 1's `mergeProps` and `splitProps`), both of which preserve reactivity. The same rule applies inside effects and JSX: access `props.x` at the point of use, not once at the top.

## Signals, memos, effects

- `const [count, setCount] = createSignal(0)`: `count()` reads **and subscribes** the current tracking scope, `setCount(v)` writes. The getter is a function call, and forgetting the `()` is a common slip.
- `const total = createMemo(() => a() + b())`: a cached derived value, recomputes when its tracked deps change.
- `createEffect(() => a(), (a, prev) => { ... })`: two functions. The first reads (and tracks) and may not write; the second gets its value and does the side effect, and may return a cleanup. `{ defer: true }` skips the first run (Solid 1's `on(..., { defer: true })`; `on` is gone). `createTrackedEffect(() => { ... })` is the one-function form whose body may write.
- A write inside a memo or an effect's first function throws. Writes go in an effect's second function, an event handler, or `createTrackedEffect`; a signal a compute must write is `createSignal(v, { ownedWrite: true })`.
- Writes are batched: a read right after a write sees the old value until the next microtask, or until `flush()`. Tests read the page after `fireEvent` (which flushes, from `web/src/testing/render.tsx`) or after `flush()`.
- Reactivity tracks only what is **read during execution**. A signal read outside a tracking scope (an event handler, a non-reactive callback) does not subscribe. `untrack(() => ...)` reads without subscribing on purpose.

## Control flow: components, not JS operators

Solid does not re-run the component to re-render, so a bare `.map` or ternary captures values once and will not update reactively. Use the control-flow components:

- `<Show when={cond()} fallback={...}>` instead of `cond() ? a : b` for reactive branches.
- `<For each={items()}>{(item) => ...}</For>` for lists keyed by **reference** (rows move, not re-create). `<For keyed={false}>` (Solid 1's `<Index>`) keys by position: the item is an accessor and the index a number. A list over rows that are read again gets `keyed={(row) => row.id}`, since each answer is new objects.
- `<Switch>/<Match>` for multi-way.

## DOM access and escaping layout

- Refs: `let el!: HTMLDivElement; <div ref={el} />`, or a callback `ref={(e) => ...}`. The variable is assigned before `onSettled`.
- `<Portal>` (from `@solidjs/web`) renders children to `document.body`, escaping `overflow:hidden` and stacking contexts. This is how floating UI avoids being clipped by a card or drawer (see the [[kobalte]] skill, which portals its overlays).
- `createUniqueId()` gives a stable, SSR-safe id, the right tool for wiring `<label for>` to a control or `aria-describedby` to a tooltip.
- `onSettled(fn)` (Solid 1's `onMount`) runs once after first render; `onCleanup(fn)` runs on disposal (also inside effects, for teardown).

## Stores for nested state

`createSignal` holds one value; deeply nested reactive objects use `createStore`:

```tsx
const [state, setState] = createStore({ user: { name: "" }, items: [] });
setState("user", "name", "Ada");            // granular, only this leaf updates
setState((d) => { d.items.push(next); });  // a setter function gets a draft to change
```

`createStore` imports from `solid-js` (there is no `solid-js/store`). Contexts are their own provider (`<Ctx value={v}>`, no `.Provider`), and a context with no default throws when read outside one, so an optional context is `createContext<T | null>(null)`. `class` takes a string, an object (`class={{ active: on() }}`) or an array of both; `classList` is gone. `JSX` types import from `@solidjs/web`.

## Pitfall checklist (most are React habits)

| Symptom | Cause | Fix |
| --- | --- | --- |
| Value never updates | destructured props, or read a signal once outside JSX | read `props.x` / `sig()` at point of use |
| List does not react | used `.map` | use `<For>` |
| Branch does not react | used `? :` | use `<Show>` |
| "JSX element is not a DOM node" in review | React intuition | it IS a node in Solid; verify in the browser |
| Effect runs too much / loops | sets a signal it also reads | restructure, or `untrack` the read |
| Tooltip/menu clipped | rendered in-flow | `<Portal>` it (see [[kobalte]]) |
| Write throws "in an owned scope" | wrote a signal in a memo or an effect's first function | move the write to the effect's second function or a handler |
| Test sees the old value after a setter | writes apply on the next microtask | `flush()` before reading |
| Every row re-renders on each read | `<For>` keyed by reference over new objects | `keyed={(row) => row.id}` |

## When reviewing Solid

Trace behavior to the running app, not to React rules. The accessibility tree (`element.labels`, computed name), a live signal value, or a screenshot is the source of truth. Before filing a "this is broken" finding on Solid reactivity or JSX semantics, confirm it actually misbehaves in the built app.
