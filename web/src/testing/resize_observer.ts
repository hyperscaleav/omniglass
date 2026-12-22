// A small ResizeObserver for tests: jsdom has none. It records what was
// observed and disconnected, and lets a test send a size by hand.
export class FakeResizeObserver {
  static all: FakeResizeObserver[] = [];
  observed: Element[] = [];
  disconnected = false;
  constructor(private cb: ResizeObserverCallback) {
    FakeResizeObserver.all.push(this);
  }
  observe(el: Element) {
    this.observed.push(el);
  }
  unobserve() {}
  disconnect() {
    this.disconnected = true;
  }
  send(width: number) {
    const entry = { target: this.observed[0], contentRect: { width } } as unknown as ResizeObserverEntry;
    this.cb([entry], this as unknown as ResizeObserver);
  }
}

// installFakeResizeObserver puts the fake on globalThis and returns the undo.
export function installFakeResizeObserver(): () => void {
  FakeResizeObserver.all = [];
  const had = Object.getOwnPropertyDescriptor(globalThis, "ResizeObserver");
  Object.defineProperty(globalThis, "ResizeObserver", { value: FakeResizeObserver, configurable: true, writable: true });
  return () => {
    if (had) Object.defineProperty(globalThis, "ResizeObserver", had);
    else delete (globalThis as { ResizeObserver?: unknown }).ResizeObserver;
  };
}
