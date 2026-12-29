// The SVG marks a time lane is drawn with, shared by the overlay timeline
// (#2425) and the timeline widget (#1832): value bands, and markers that count
// a crowd. The geometry is lib/timeline_lanes.
import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import type { Cluster, ValueSpan } from "../lib/timeline_lanes";

export type MarkerProps<T> = {
  clusters: Cluster<T>[];
  height: number;
  fill: (c: Cluster<T>) => string;
  tip: (c: Cluster<T>) => string;
  onPick: (c: Cluster<T>) => void;
  shape: "dot" | "diamond" | "triangle";
};

export function LaneSpans(p: {
  spans: ValueSpan[];
  height: number;
  fill: (v: string) => string;
  labels?: boolean;
  x: (t: number) => number;
  tip: (s: ValueSpan) => string;
  onHover: (tip: string | undefined) => void;
}): JSX.Element {
  return (
    <For each={p.spans}>
      {(s) => {
        const w = () => Math.max(p.x(s.to) - p.x(s.from), 1);
        return (
          <g onMouseEnter={() => p.onHover(p.tip(s))} onMouseLeave={() => p.onHover(undefined)}>
            <rect x={p.x(s.from)} y={2} width={w()} height={p.height - 4} rx="2" style={{ fill: p.fill(s.value) }}>
              <title>{p.tip(s)}</title>
            </rect>
            <Show when={p.labels && w() > s.value.length * 6 + 8}>
              <text x={p.x(s.from) + 4} y={p.height / 2 + 3.5} font-size="10" class="fill-base-content" pointer-events="none">
                {s.value}
              </text>
            </Show>
          </g>
        );
      }}
    </For>
  );
}

export function LaneMarkers<T>(
  p: MarkerProps<T> & {
    onHover: (tip: string | undefined) => void;
    // A marker focused by keyboard puts the cursor on its instant.
    onFocusAt: (t: number) => void;
  },
): JSX.Element {
  return (
    <For each={p.clusters}>
      {(c) => {
        const cy = p.height / 2;
        const many = () => c.items.length > 1;
        const pick = () => p.onPick(c);
        return (
          <g
            role="button"
            tabindex="0"
            aria-label={p.tip(c)}
            class="cursor-pointer outline-none focus-visible:[&>*:first-child]:stroke-primary"
            onMouseEnter={() => p.onHover(p.tip(c))}
            onMouseLeave={() => p.onHover(undefined)}
            onFocus={() => {
              p.onHover(p.tip(c));
              p.onFocusAt((c.from + c.to) / 2);
            }}
            onClick={pick}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                pick();
              }
            }}
          >
            <title>{p.tip(c)}</title>
            <Show
              when={many()}
              fallback={
                p.shape === "dot" ? (
                  <circle cx={c.x} cy={cy} r="4" style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
                ) : p.shape === "diamond" ? (
                  <rect x={c.x - 3.5} y={cy - 3.5} width="7" height="7" transform={`rotate(45 ${c.x} ${cy})`} style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
                ) : (
                  <path d={`M${c.x - 5},${cy + 4} L${c.x + 5},${cy + 4} L${c.x},${cy - 5} Z`} style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
                )
              }
            >
              <circle cx={c.x} cy={cy} r="8" style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
              <text x={c.x} y={cy + 3.5} text-anchor="middle" font-size="9" class="fill-base-100 font-medium" pointer-events="none">
                {c.items.length > 99 ? "99+" : c.items.length}
              </text>
            </Show>
            {/* A hit target wider than the mark. */}
            <rect x={c.x - 9} y={0} width="18" height={p.height} fill="transparent" />
          </g>
        );
      }}
    </For>
  );
}
