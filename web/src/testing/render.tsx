// The one place component tests get their render helpers (#3443). Tests import
// from here, never from a library behind it; src/testing-library-guard.test.ts
// enforces it.
//
// On Solid 2 (#3446) this is Solid's own render from @solidjs/web, with
// @testing-library/dom's queries bound to the container. Every render sits
// under a router, as every page does in the app: a read (a router query())
// needs one. The router follows the window's URL, so a test that needs a path
// pushes it before rendering. Every render is disposed after each test, and
// the router's read cache is cleared with it, so no test sees another's data.
import { afterEach } from "vitest";
import { render as mount, type JSX } from "@solidjs/web";
import { createRoot, flush } from "solid-js";
import { browserHistory, createRouter, query, type RouteDefinition, type RouteSectionProps } from "@solidjs/router";
import { configure, fireEvent as domFireEvent, getQueriesForElement } from "@testing-library/dom";
import { resetGate } from "../lib/session_gate";
import { WAIT_LIMIT_MS } from "./limits";

// Every waitFor and findBy gets the one limit (#3482), not the library's 1 s.
configure({ asyncUtilTimeout: WAIT_LIMIT_MS });

const mounted = new Set<() => void>();

export type RenderOptions = {
  // routes renders a route table instead of the one catch-all route.
  routes?: RouteDefinition[];
  // root wraps every route, as the app's root layout does.
  root?: (props: RouteSectionProps) => JSX.Element;
  base?: string;
};

function routed(ui: (() => JSX.Element) | undefined, o: RenderOptions) {
  const Router = createRouter({
    routes: o.routes ?? [{ path: "*", component: () => ui?.() }],
    history: browserHistory(),
    base: o.base,
  });
  const root = o.root;
  return () => <Router>{(props) => (root ? root(props) : <>{props.children}</>)}</Router>;
}

function mountInto(view: () => JSX.Element) {
  const container = document.body.appendChild(document.createElement("div"));
  const dispose = mount(view, container);
  flush();
  const unmount = () => {
    if (!mounted.delete(unmount)) return;
    dispose();
    container.remove();
  };
  mounted.add(unmount);
  return { container, unmount, baseElement: document.body, ...getQueriesForElement(container) };
}

// render mounts ui under a router whose one route matches any path.
export function render(ui: () => JSX.Element, o: Omit<RenderOptions, "routes"> = {}) {
  return mountInto(routed(ui, o));
}

// renderRoutes mounts a route table, for a test that walks between pages.
export function renderRoutes(routes: RouteDefinition[], o: Omit<RenderOptions, "routes"> = {}) {
  return mountInto(routed(undefined, { ...o, routes }));
}

// renderHook runs a hook in a component under the router and hands back what
// it returned.
export function renderHook<T>(hook: () => T) {
  let result!: T;
  const r = render(() => {
    result = hook();
    return null;
  });
  return { result, unmount: r.unmount, cleanup: r.unmount };
}

// renderRoot runs fn in a reactive root with no DOM, for a test of a primitive.
export function renderRoot<T>(fn: () => T) {
  let dispose!: () => void;
  const result = createRoot((d) => {
    dispose = d;
    return fn();
  });
  const done = () => {
    if (mounted.delete(done)) dispose();
  };
  mounted.add(done);
  return { result, dispose: done };
}

export function cleanup() {
  for (const unmount of [...mounted]) unmount();
  query.clear();
  // Whose page it was goes too, as a page load would drop it.
  resetGate();
}

afterEach(cleanup);

// fireEvent dispatches the event, then flushes: Solid 2 applies a write on
// the next microtask, so without the flush a test reading the page right
// after a click would see it as it was before.
type FireEvent = typeof domFireEvent;
const flushed =
  <F extends (...a: never[]) => unknown>(f: F): F =>
  ((...a: Parameters<F>) => {
    const r = f(...a);
    flush();
    return r;
  }) as F;
export const fireEvent: FireEvent = Object.assign(
  flushed(domFireEvent as (...a: never[]) => boolean),
  Object.fromEntries(Object.entries(domFireEvent).map(([k, v]) => [k, typeof v === "function" ? flushed(v as (...a: never[]) => unknown) : v])),
) as FireEvent;

export { flush };
export { screen, waitFor, within, getConfig } from "@testing-library/dom";
