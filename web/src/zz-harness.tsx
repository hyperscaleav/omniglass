import { render } from "@solidjs/web";
import { createRouter } from "@solidjs/router";
import "./app.css";
import { widgets } from "./components/widgets/widget_types";

const theme = new URLSearchParams(location.search).get("theme");
if (theme) document.documentElement.dataset.theme = theme;
const only = new URLSearchParams(location.search).get("only");

const room = "hq-divisible-conference-1";
const comp = [`${room}-video-bar-1`];
const boxes = [
  { type: "timeline", title: "timeline", h: "", o: { overlays: [{ primitive: "property", keys: ["call-state"] }, { primitive: "event" }] }, b: { primitive: "metric", kind: "component", refs: comp, keys: ["cpu-utilization", "temperature"], window_seconds: 900 } },
  { type: "health-timeline", title: "health systems", h: "", b: { primitive: "event", kind: "system", refs: [room, "hq-huddle-room-1"], window_seconds: 900 } },
  { type: "health-timeline", title: "health fleet", h: "", b: { primitive: "event", kind: "system", window_seconds: 900 } },
  { type: "health-timeline", title: "health component", h: "", b: { primitive: "event", kind: "component", refs: comp, window_seconds: 900 } },
  { type: "event-list", title: "event-list", h: "h-96", b: { primitive: "event", kind: "component", window_seconds: 86400, limit: 8 } },
  { type: "timeline", title: "no data", h: "", b: { primitive: "event", kind: "component", refs: comp, keys: ["nope"], window_seconds: 60 } },
  { type: "health-timeline", title: "cannot see", h: "", b: { primitive: "event", kind: "system", refs: ["ghost"], window_seconds: 60 } },
  { type: "timeline", title: "error", h: "", b: { primitive: "property", kind: "component", keys: ["session-state"], window_seconds: 0 } },
].filter((x) => !only || x.title === only);

const Page = () => (
  <main class="flex min-h-screen flex-col gap-4 bg-base-200 p-3 text-base-content">
    <div class="grid gap-4 lg:grid-cols-2">
      {boxes.map((x) => {
        const W = widgets[x.type as keyof typeof widgets].component as any;
        return (
          <section class={`flex min-w-0 flex-col gap-2 rounded-box border border-base-300 bg-base-100 p-3 ${x.h}`}>
            <h2 class="text-xs font-medium">{x.title}</h2>
            <div class="min-h-0 flex-1">
              <W binding={x.b} options={widgets[x.type as keyof typeof widgets].parseOptions((x as any).o)} />
            </div>
          </section>
        );
      })}
    </div>
  </main>
);
const Router = createRouter({ routes: [{ path: "*", component: Page }] });
render(() => <Router>{(p) => <>{p.children}</>}</Router>, document.getElementById("root")!);
