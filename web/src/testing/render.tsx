// The console's test render (#2595 spike): Solid 2's own render from
// @solidjs/web, with @testing-library/dom's queries bound to the container.
// It replaces @solidjs/testing-library, whose Solid 2 line is still a release
// candidate. Every render is disposed after each test.
import { afterEach } from "vitest";
import { render as mount, type JSX } from "@solidjs/web";
import { flush } from "solid-js";
import { getQueriesForElement } from "@testing-library/dom";

const mounted = new Set<() => void>();

export function render(ui: () => JSX.Element) {
  const container = document.body.appendChild(document.createElement("div"));
  const dispose = mount(ui, container);
  flush();
  const unmount = () => {
    if (!mounted.delete(unmount)) return;
    dispose();
    container.remove();
  };
  mounted.add(unmount);
  return { container, unmount, ...getQueriesForElement(container) };
}

export function cleanup() {
  for (const unmount of [...mounted]) unmount();
}

afterEach(cleanup);

export * from "@testing-library/dom";
