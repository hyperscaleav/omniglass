import { describe, expect, it } from "vitest";
import { bucketLayout, chartLayout, nearestByTime, tickLabels, timeAtX, xAtTime } from "./chart";

// The timeseries chart's pure core (#794): samples to plot geometry, no DOM.
// X is time against the window's right-edge-now axis; Y is a padded nice
// domain so a flat series never draws on the frame's edge.
const now = Date.parse("2026-08-20T17:00:00Z");
const at = (hoursAgo: number, value: number) => ({ ts: new Date(now - hoursAgo * 3600_000).toISOString(), value });

describe("chartLayout", () => {
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * 3600_000 };

  it("maps time onto x (newest at the right edge) and value onto y (larger is higher)", () => {
    const l = chartLayout([at(24, 5), at(12, 6), at(0, 7)], opts);
    expect(l.points).toHaveLength(3);
    expect(l.points[0].x).toBeCloseTo(40, 3);
    expect(l.points[2].x).toBeCloseTo(628, 3);
    expect(l.points[2].y).toBeLessThan(l.points[0].y);
    expect(l.points.map((p) => p.x)).toEqual([...l.points.map((p) => p.x)].sort((a, b) => a - b));
  });

  it("pads a flat series so the line never sits on the frame", () => {
    const l = chartLayout([at(2, 6.1), at(1, 6.1)], opts);
    expect(l.yMin).toBeLessThan(6.1);
    expect(l.yMax).toBeGreaterThan(6.1);
    expect(l.points[0].y).toBeGreaterThan(opts.padY);
    expect(l.points[0].y).toBeLessThan(opts.height - opts.padY);
  });

  it("orders unordered samples by time and emits ticks inside the domain", () => {
    const l = chartLayout([at(0, 7), at(24, 5)], opts);
    expect(l.points[0].value).toBe(5);
    for (const t of l.yTicks) {
      expect(t).toBeGreaterThanOrEqual(l.yMin);
      expect(t).toBeLessThanOrEqual(l.yMax);
    }
    expect(chartLayout([], opts).points).toHaveLength(0);
  });
});

describe("the endpoint label", () => {
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * 3600_000 };

  it("floats centered above the newest sample's dot, intersecting the line's territory", () => {
    const l = chartLayout([at(4, 5), at(0, 6.1)], opts);
    const end = l.points[l.points.length - 1];
    expect(l.endLabel.x).toBeCloseTo(end.x, 5);
    expect(l.endLabel.y).toBeLessThan(end.y);
    expect(end.y - l.endLabel.y).toBeLessThanOrEqual(14);
  });

  it("clamps into the frame when the newest sample sits at an edge", () => {
    const l = chartLayout([at(0.1, 100)], opts);
    expect(l.endLabel.x).toBeLessThanOrEqual(opts.width - opts.padRight);
    expect(l.endLabel.y).toBeGreaterThanOrEqual(9);
  });
});

describe("the x axis and the crosshair (#795 review)", () => {
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * 3600_000 };

  it("emits four x ticks spanning the window, oldest at the left edge and now at the right", () => {
    const l = chartLayout([at(20, 5), at(0, 6)], opts);
    expect(l.xTicks).toHaveLength(4);
    expect(l.xTicks[0].x).toBeCloseTo(40, 3);
    expect(l.xTicks[3].x).toBeCloseTo(628, 3);
    expect(Date.parse(l.xTicks[3].ts) - Date.parse(l.xTicks[0].ts)).toBe(24 * 3600_000);
  });
});

// A property series holds its value until the next change (#1269): a step at
// the row's ts, never a ramp between two rows.
describe("step mode", () => {
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * 3600_000, mode: "step" as const };

  it("changes value at the row's own time: a vertical edge at x, no diagonal", () => {
    const l = chartLayout([at(20, 1), at(10, 3), at(2, 2)], opts);
    const [a, b, c] = l.points;
    // Every command after the first is a horizontal hold or a vertical step.
    const cmds = l.linePath.split(" ").map((s) => ({ op: s[0], xy: s.slice(1).split(",").map(Number) }));
    for (let i = 1; i < cmds.length; i++) {
      const [px, py] = cmds[i - 1].xy;
      const [x, y] = cmds[i].xy;
      expect(x === px || y === py).toBe(true);
    }
    // The step to the second value is at the second row's x, from the first value's y.
    expect(l.linePath).toContain(`L${b.x.toFixed(2)},${a.y.toFixed(2)} L${b.x.toFixed(2)},${b.y.toFixed(2)}`);
    expect(l.linePath).toContain(`L${c.x.toFixed(2)},${b.y.toFixed(2)} L${c.x.toFixed(2)},${c.y.toFixed(2)}`);
  });

  it("holds the last value to now, so a value that has not changed still reaches the right edge", () => {
    const l = chartLayout([at(20, 1), at(10, 3)], opts);
    const end = l.linePath.split(" ").pop()!;
    expect(end).toBe(`L${(opts.width - opts.padRight).toFixed(2)},${l.points[1].y.toFixed(2)}`);
  });

  it("leaves line mode as it was: a ramp between two rows", () => {
    const l = chartLayout([at(20, 1), at(10, 3)], { ...opts, mode: "line" });
    expect(l.linePath).toBe(`M${l.points[0].x.toFixed(2)},${l.points[0].y.toFixed(2)} L${l.points[1].x.toFixed(2)},${l.points[1].y.toFixed(2)}`);
  });
});

// The value in force when the window opens (#1488): a step series starts on it
// at the left edge and holds it to the first change, instead of starting blank.
describe("step mode with a carried-in value", () => {
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * 3600_000, mode: "step" as const };

  it("a change inside the window is preceded by the carried-in value, held from the left edge to it", () => {
    const l = chartLayout([at(10, 3)], { ...opts, carriedIn: 1 });
    const b = l.points[0];
    const yCarried = l.linePath.match(/^M([\d.]+),([\d.]+)/)!;
    expect(Number(yCarried[1])).toBeCloseTo(40, 2);
    // Held flat to the change's x, then the vertical edge to the new value.
    expect(l.linePath).toContain(`L${b.x.toFixed(2)},${yCarried[2]} L${b.x.toFixed(2)},${b.y.toFixed(2)}`);
    // The carried-in value is no sample: it is not a point the crosshair snaps to.
    expect(l.points).toHaveLength(1);
    // The domain holds the carried-in value too.
    expect(l.yMin).toBeLessThan(1);
  });

  it("a window with no change draws one flat step across the whole window", () => {
    const l = chartLayout([], { ...opts, carriedIn: 1 });
    const cmds = l.linePath.split(" ");
    expect(cmds).toHaveLength(2);
    const [m, e] = cmds.map((c) => c.slice(1).split(",").map(Number));
    expect(m[0]).toBeCloseTo(40, 2);
    expect(e[0]).toBeCloseTo(640 - 12, 2);
    expect(e[1]).toBe(m[1]);
    expect(l.endValue).toBe(1);
    expect(l.endDot.x).toBeCloseTo(640 - 12, 2);
    expect(l.endDot.y).toBeCloseTo(m[1], 1);
  });

  it("without a carried-in value the series starts at its first change, as before", () => {
    const l = chartLayout([at(10, 3)], opts);
    expect(l.linePath.startsWith(`M${l.points[0].x.toFixed(2)},`)).toBe(true);
  });

  it("line mode ignores a carried-in value: a metric ramps between samples", () => {
    expect(chartLayout([], { ...opts, mode: "line", carriedIn: 1 }).linePath).toBe("");
  });
});

// The bucketed read's chart (#1269): the min/max band and the avg line per
// bucket, so a one-sample spike survives any zoom.
describe("bucketLayout", () => {
  const res = 3600_000;
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * res, resolutionMs: res };
  const bucket = (hoursAgo: number, min: number | null, max: number | null, avg: number | null = null, count = 1, last: number | null = avg) => ({
    ts: new Date(now - hoursAgo * res).toISOString(),
    count: min === null ? 0 : count,
    min,
    max,
    avg: avg ?? (min === null || max === null ? null : (min + max) / 2),
    last,
  });

  it("a one-sample spike reaches the top of the domain: the band covers the bucket's max", () => {
    const l = bucketLayout([bucket(5, 5, 5), bucket(4, 5, 400, 5.2, 90, 5), bucket(3, 5, 5)], opts);
    expect(l.yMax).toBeGreaterThan(400);
    const spike = l.points[1];
    // The band rect for that bucket spans from y(400) to y(5): far taller than the avg dot's own height.
    const rects = l.bandPath.split("M").filter(Boolean);
    expect(rects).toHaveLength(3);
    const tops = rects.map((r) => Number(r.split(" ")[0].split(",")[1]));
    expect(Math.min(...tops)).toBeLessThan(spike.y - 40);
  });

  it("an empty bucket draws no band and no point, and the avg line runs across it (the gap rule is #1475)", () => {
    const l = bucketLayout([bucket(6, 4, 6), bucket(5, null, null), bucket(4, 4, 6)], opts);
    expect(l.bandPath.split("M").filter(Boolean)).toHaveLength(2);
    expect(l.linePath.split("M")).toHaveLength(2);
    // One unbroken line: the two avgs, then on to the end dot (#1789).
    expect(l.linePath.split("L")).toHaveLength(3);
    expect(l.points).toHaveLength(2);
  });

  it("the end label reads the newest bucket's last, not its average", () => {
    const l = bucketLayout([bucket(1, 1, 9, 5, 4, 9)], opts);
    expect(l.points[0].value).toBe(5);
    expect(l.endValue).toBe(9);
  });

  // The line's last vertex, and the right edge of every band rect.
  const lineEnd = (path: string) => path.split(/[ML]/).filter(Boolean).at(-1)!.trim().split(",").map(Number);
  const bandRights = (path: string) => [...path.matchAll(/H([\d.]+) V/g)].map((m) => Number(m[1]));

  it("the line ends on the end dot when the newest bucket's last is not its average (#1789)", () => {
    const l = bucketLayout([bucket(3, 1, 9, 5, 4, 5), bucket(1, 1, 9, 5, 4, 9)], opts);
    expect(l.endDot.y).not.toBeCloseTo(l.points[1].y, 1);
    const [ex, ey] = lineEnd(l.linePath);
    expect(ex).toBeCloseTo(l.endDot.x, 1);
    expect(ey).toBeCloseTo(l.endDot.y, 1);
  });

  it("no band runs past the end of the line (#1789)", () => {
    const l = bucketLayout([bucket(3, 1, 9, 5, 4, 5), bucket(1, 1, 9, 5, 4, 9)], opts);
    const [ex] = lineEnd(l.linePath);
    for (const r of bandRights(l.bandPath)) expect(r).toBeLessThanOrEqual(ex + 0.01);
  });

  it("the newest bucket still in progress ends its line at now, the right edge (#1789)", () => {
    const l = bucketLayout([bucket(2, 1, 9, 5, 4, 5), bucket(0.25, 1, 9, 5, 4, 8)], opts);
    expect(l.endDot.x).toBeCloseTo(opts.width - opts.padRight, 1);
    expect(lineEnd(l.linePath)[0]).toBeCloseTo(opts.width - opts.padRight, 1);
  });

  it("an all-empty window draws nothing", () => {
    const l = bucketLayout([bucket(2, null, null), bucket(1, null, null)], opts);
    expect(l.points).toHaveLength(0);
    expect(l.bandPath).toBe("");
    expect(l.linePath).toBe("");
  });

  it("a flat bucket still draws a visible sliver of band", () => {
    const l = bucketLayout([bucket(2, 7, 7), bucket(1, 7, 7)], opts);
    const h = Number(l.bandPath.split("M")[1].match(/V([\d.]+)/)![1]) - Number(l.bandPath.split("M")[1].split(" ")[0].split(",")[1]);
    expect(h).toBeGreaterThanOrEqual(1);
  });
});

// The shared cursor's pure lookups (#2424): an instant to the sample a chart
// shows there, and the chart's x axis both ways.
describe("nearestByTime", () => {
  const pt = (t: number) => ({ t, x: 0, y: 0, ts: new Date(t).toISOString(), value: t });

  it("finds nothing in an empty series", () => {
    expect(nearestByTime([], now)).toBeNull();
  });

  it("a single point is the nearest at any instant", () => {
    expect(nearestByTime([pt(now - 1000)], now - 9_000_000)?.t).toBe(now - 1000);
  });

  it("an instant before the first point snaps to it, after the last to the last", () => {
    const pts = [pt(1000), pt(2000), pt(3000)];
    expect(nearestByTime(pts, 0)?.t).toBe(1000);
    expect(nearestByTime(pts, 99_000)?.t).toBe(3000);
  });

  it("uneven sampling snaps to the nearer neighbor, the earlier on a tie", () => {
    const pts = [pt(1000), pt(1100), pt(5000), pt(9000)];
    expect(nearestByTime(pts, 3000)?.t).toBe(1100);
    expect(nearestByTime(pts, 3200)?.t).toBe(5000);
    expect(nearestByTime(pts, 7000)?.t).toBe(5000);
    expect(nearestByTime(pts, 1050)?.t).toBe(1000);
  });

  it("a point further than maxDistanceMs is no point: a gap reads as a gap", () => {
    const pts = [pt(1000), pt(9000)];
    expect(nearestByTime(pts, 5000, 1000)).toBeNull();
    expect(nearestByTime(pts, 8500, 1000)?.t).toBe(9000);
  });
});

describe("timeAtX and xAtTime", () => {
  const frame = { width: 640, padLeft: 40, padRight: 20, now, windowMs: 6 * 3600_000 };

  it("map the plot's left edge to the window's start and its right edge to now", () => {
    expect(timeAtX(40, frame)).toBe(now - 6 * 3600_000);
    expect(timeAtX(620, frame)).toBe(now);
    expect(xAtTime(now - 3 * 3600_000, frame)).toBeCloseTo(330, 6);
  });

  it("clamp outside the plot, and round-trip inside it", () => {
    expect(timeAtX(0, frame)).toBe(now - 6 * 3600_000);
    expect(timeAtX(9999, frame)).toBe(now);
    expect(xAtTime(timeAtX(123, frame), frame)).toBeCloseTo(123, 6);
  });
});

describe("a point's instant", () => {
  it("a raw point carries its sample time; a bucket point its bucket's middle, where it is drawn", () => {
    const l = chartLayout([at(2, 5)], { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 6 * 3600_000 });
    expect(l.points[0].t).toBe(now - 2 * 3600_000);
    const ts = new Date(now - 2 * 3600_000).toISOString();
    const b = bucketLayout([{ ts, count: 1, min: 1, max: 1, avg: 1, last: 1 }], {
      width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 6 * 3600_000, resolutionMs: 600_000,
    });
    expect(b.points[0].t).toBe(now - 2 * 3600_000 + 300_000);
  });
});

// The y axis labels (#2454): the precision follows the domain's span, so three
// ticks of a padded flat series never print the same number.
describe("tickLabels", () => {
  const opts = { width: 640, height: 160, padLeft: 40, padRight: 12, padY: 18, now, windowMs: 24 * 3600_000 };
  const flat = (v: number) => chartLayout([at(3, v), at(1, v)], opts).yTicks;

  it("keeps one decimal below 100 and none above when that already tells the ticks apart", () => {
    expect(tickLabels([10, 20, 30])).toEqual(["10.0", "20.0", "30.0"]);
    expect(tickLabels([100, 200, 300])).toEqual(["100", "200", "300"]);
  });

  it("adds decimals until a flat series' ticks differ", () => {
    const labels = tickLabels(flat(2));
    expect(new Set(labels).size).toBe(3);
    expect(labels).toEqual(["1.97", "2.00", "2.03"]);
  });

  it("does the same for a narrow span above 100", () => {
    expect(tickLabels([364.9, 365, 365.1])).toEqual(["364.9", "365.0", "365.1"]);
  });

  it("a wide span stays at the base precision", () => {
    expect(tickLabels([0, 500, 1000])).toEqual(["0", "500", "1000"]);
    expect(new Set(tickLabels(flat(0))).size).toBe(3);
  });

  it("stops at a cap rather than printing noise for identical ticks", () => {
    expect(tickLabels([5, 5, 5])).toEqual(["5.0", "5.0", "5.0"]);
  });
});
