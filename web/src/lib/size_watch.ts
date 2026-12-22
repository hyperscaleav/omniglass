import { onCleanup } from "solid-js";

// createSizeWatch returns a ref function that reports an element's size.
//
// Call it in the component body, not inside a ref. Solid's development build
// refuses onCleanup inside a ref callback and halts the page (#3720), so the
// cleanup is registered here, once, and it disconnects whatever the ref
// watched. Where there is no ResizeObserver (jsdom) the ref does nothing.
// A ref called again with another element stops watching the first.
export function createSizeWatch<E extends Element = HTMLElement>(onSize: (entry: ResizeObserverEntry, el: E) => void): (el: E) => void {
  let current: ResizeObserver | undefined;
  const stop = () => {
    current?.disconnect();
    current = undefined;
  };
  onCleanup(stop);
  return (el) => {
    stop();
    if (typeof ResizeObserver === "undefined") return;
    current = new ResizeObserver((entries) => {
      if (entries[0]) onSize(entries[0], el);
    });
    current.observe(el);
  };
}
