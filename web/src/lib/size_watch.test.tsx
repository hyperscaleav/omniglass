import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "../testing/render";
import { FakeResizeObserver, installFakeResizeObserver } from "../testing/resize_observer";
import { createSizeWatch } from "./size_watch";

let undo = () => {};
beforeEach(() => {
  undo = installFakeResizeObserver();
});
afterEach(() => undo());

describe("createSizeWatch", () => {
  it("observes the element and reports each size", () => {
    const seen: number[] = [];
    render(() => {
      const watch = createSizeWatch((entry) => seen.push(entry.contentRect.width));
      return <div ref={watch} />;
    });
    const [ro] = FakeResizeObserver.all;
    expect(ro.observed).toHaveLength(1);
    ro.send(120);
    ro.send(80);
    expect(seen).toEqual([120, 80]);
  });

  it("hands the callback the element it watches", () => {
    const els: Element[] = [];
    render(() => {
      const watch = createSizeWatch((_entry, el) => els.push(el));
      return <div data-testid="box" ref={watch} />;
    });
    FakeResizeObserver.all[0].send(10);
    expect(els[0]?.getAttribute("data-testid")).toBe("box");
  });

  it("stops watching when the component goes away", () => {
    const { unmount } = render(() => <div ref={createSizeWatch(() => {})} />);
    const [ro] = FakeResizeObserver.all;
    expect(ro.disconnected).toBe(false);
    unmount();
    expect(ro.disconnected).toBe(true);
  });

  it("drops the old watch when the ref gets another element", () => {
    let watch!: (el: Element) => void;
    render(() => {
      watch = createSizeWatch(() => {});
      return <div />;
    });
    watch(document.createElement("div"));
    watch(document.createElement("div"));
    const [first, second] = FakeResizeObserver.all;
    expect(first.disconnected).toBe(true);
    expect(second.disconnected).toBe(false);
  });

  it("does nothing where there is no ResizeObserver", () => {
    undo();
    const cb = vi.fn();
    const { unmount } = render(() => <div ref={createSizeWatch(cb)} />);
    expect(FakeResizeObserver.all).toHaveLength(0);
    expect(() => unmount()).not.toThrow();
    expect(cb).not.toHaveBeenCalled();
  });
});
