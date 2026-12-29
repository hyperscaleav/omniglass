import type { ViewBinding } from "../lib/binding";

// A fake stream the hub opens: the test writes the server's events into it.
export class FakeStream {
  path: string;
  signal: AbortSignal;
  private ctl!: ReadableStreamDefaultController<Uint8Array>;
  readonly response: Response;
  constructor(path: string, signal: AbortSignal, status = 200) {
    this.path = path;
    this.signal = signal;
    const body = new ReadableStream<Uint8Array>({ start: (c) => (this.ctl = c) });
    signal.addEventListener("abort", () => {
      try {
        this.ctl.close();
      } catch {
        // already closed
      }
    });
    this.response = new Response(body, { status, headers: { "content-type": "text/event-stream" } });
  }
  bindings(): (ViewBinding & { cursor: string })[] {
    return JSON.parse(new URLSearchParams(this.path.split("?")[1]).get("bindings")!);
  }
  send(event: string, data: unknown, id = "") {
    this.ctl.enqueue(new TextEncoder().encode(`${id ? `id: ${id}\n` : ""}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  }
  end() {
    this.ctl.close();
  }
}
