import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, flush, render, screen, within } from "../testing/render";
import DrawerPlot from "./DrawerPlot";
import { createCursor } from "../lib/cursor";

// The value drawer's plot (#3095): axes on every shape, a cursor that snaps
// and names what it lands on, swimlanes per instance, and an instance
// highlight.

afterEach(cleanup);

const T0 = new Date(2026, 11, 3, 17, 0, 0).getTime();
const MIN = 60_000;
const FROM = T0;
const TO = T0 + 60 * MIN;
const colorOf = (_k: string, v: string) => ["off", "on"].indexOf(v);

describe("lines", () => {
  const line = { id: "", label: "CPU Utilization", points: [{ t: T0 + 10 * MIN, v: 0.096 }, { t: T0 + 20 * MIN, v: 0.304 }, { t: T0 + 30 * MIN, v: 0.2 }] };

  it("draws a nice-step value axis in the value's unit and a time axis", () => {
    render(() => <DrawerPlot mode="lines" label="CPU Utilization" from={FROM} to={TO} cursor={createCursor()} unit="ratio" lines={[line]} />);
    expect(screen.getAllByTestId("plot-y-tick").map((t) => t.textContent)).toEqual(["0%", "10%", "20%", "30%", "40%"]);
    expect(screen.getAllByTestId("plot-x-tick").length).toBeGreaterThan(1);
  });

  it("steps sample by sample from the keyboard, and Home and End jump to the ends", () => {
    const cursor = createCursor();
    render(() => <DrawerPlot mode="lines" label="CPU Utilization" from={FROM} to={TO} cursor={cursor} unit="ratio" lines={[line]} />);
    const plot = screen.getByTestId("plot-lines");
    fireEvent.keyDown(plot, { key: "ArrowRight" });
    expect(cursor.at()).toBe(T0 + 10 * MIN);
    fireEvent.keyDown(plot, { key: "ArrowRight" });
    expect(cursor.at()).toBe(T0 + 20 * MIN);
    fireEvent.keyDown(plot, { key: "ArrowLeft" });
    expect(cursor.at()).toBe(T0 + 10 * MIN);
    expect(screen.getByTestId("plot-cursor-label").textContent).toMatch(/:10:00/);
    fireEvent.keyDown(plot, { key: "End" });
    expect(cursor.at()).toBe(TO);
    fireEvent.keyDown(plot, { key: "Home" });
    expect(cursor.at()).toBe(FROM);
  });

  it("clears the cursor on Escape without letting the key reach the drawer", () => {
    const cursor = createCursor();
    const outer = vi.fn();
    document.addEventListener("keydown", outer);
    render(() => <DrawerPlot mode="lines" label="x" from={FROM} to={TO} cursor={cursor} lines={[line]} />);
    const plot = screen.getByTestId("plot-lines");
    fireEvent.keyDown(plot, { key: "ArrowRight" });
    fireEvent.keyDown(plot, { key: "Escape" });
    expect(cursor.at()).toBeUndefined();
    expect(outer).not.toHaveBeenCalledWith(expect.objectContaining({ key: "Escape" }));
    document.removeEventListener("keydown", outer);
  });

  it("draws every instance's line and dims all but the highlighted one", () => {
    const onHighlight = vi.fn();
    render(() => (
      <DrawerPlot
        mode="lines"
        label="Port Errors"
        from={FROM}
        to={TO}
        cursor={createCursor()}
        lines={[{ ...line, id: "ge1" }, { ...line, id: "ge3" }]}
        highlight="ge3"
        onHighlight={onHighlight}
      />
    ));
    expect(screen.getByTestId("plot-line-ge1").dataset.dim).toBe("true");
    expect(screen.getByTestId("plot-line-ge3").dataset.dim).toBe("false");
    fireEvent.pointerEnter(screen.getByTestId("plot-line-ge1"));
    expect(onHighlight).toHaveBeenCalledWith("ge1");
  });

  it("draws a band and its median for a key read across its instances", () => {
    render(() => <DrawerPlot mode="lines" label="Port Errors" from={FROM} to={TO} cursor={createCursor()} envelope={[{ t: T0 + MIN, min: 1, med: 2, max: 5, n: 3 }, { t: T0 + 2 * MIN, min: 1, med: 3, max: 4, n: 3 }]} />);
    expect(screen.getByTestId("plot-band")).toBeInTheDocument();
    expect(screen.getByTestId("plot-median")).toBeInTheDocument();
  });
});

describe("lanes", () => {
  const lanes = [
    { id: "1", label: "Outlet 1", spans: [{ value: "on", from: FROM, to: TO }] },
    { id: "4", label: "Outlet 4", spans: [{ value: "off", from: FROM, to: T0 + 57 * MIN }, { value: "on", from: T0 + 57 * MIN, to: TO }] },
  ];

  it("draws an All row and a lane per instance, the instances as its axis", () => {
    render(() => <DrawerPlot mode="lanes" label="Outlet State" from={FROM} to={TO} cursor={createCursor()} lanes={lanes} colorKey="outlet-state" colorOf={colorOf} />);
    expect(screen.getByTestId("plot-all").querySelectorAll("rect").length).toBeGreaterThan(0);
    expect(screen.getAllByTestId("plot-lane-label").map((l) => l.textContent)).toEqual(["Outlet 1", "Outlet 4"]);
    expect(within(screen.getByTestId("plot-lane-4")).getAllByText((_, el) => el?.tagName === "rect").length).toBe(3);
  });

  it("snaps the cursor to a transition and names it", () => {
    const cursor = createCursor();
    render(() => <DrawerPlot mode="lanes" label="Outlet State" from={FROM} to={TO} cursor={cursor} lanes={lanes} colorKey="outlet-state" colorOf={colorOf} />);
    fireEvent.keyDown(screen.getByTestId("plot-lanes"), { key: "ArrowRight" });
    expect(cursor.at()).toBe(T0 + 57 * MIN);
    expect(screen.getByTestId("plot-cursor-label").textContent).toMatch(/:57:00.* · Outlet 4: off → on$/);
    expect(screen.getByTestId("plot-lanes").getAttribute("aria-label")).toContain("Outlet 4: off → on");
  });

  it("follows a cursor another plot in the drawer set", () => {
    const cursor = createCursor();
    render(() => <DrawerPlot mode="lanes" label="Outlet State" from={FROM} to={TO} cursor={cursor} lanes={lanes} colorKey="outlet-state" colorOf={colorOf} />);
    cursor.set(T0 + 30 * MIN);
    flush();
    expect(screen.getByTestId("plot-cursor")).toBeInTheDocument();
  });

  it("dims every lane but the highlighted one", () => {
    render(() => <DrawerPlot mode="lanes" label="Outlet State" from={FROM} to={TO} cursor={createCursor()} lanes={lanes} colorKey="outlet-state" colorOf={colorOf} highlight="4" />);
    expect(screen.getByTestId("plot-lane-1").dataset.dim).toBe("true");
    expect(screen.getByTestId("plot-lane-4").dataset.dim).toBe("false");
  });
});

describe("strip", () => {
  it("draws a property's stretches in its values' stable colours", () => {
    render(() => (
      <DrawerPlot
        mode="strip"
        label="Power"
        from={FROM}
        to={TO}
        cursor={createCursor()}
        colorKey="power"
        colorOf={colorOf}
        lanes={[{ id: "", label: "Power", spans: [{ value: "off", from: FROM, to: T0 + 30 * MIN }, { value: "on", from: T0 + 30 * MIN, to: TO }] }]}
      />
    ));
    const spans = screen.getAllByTestId("plot-span");
    expect(spans.map((s) => s.dataset.value)).toEqual(["off", "on"]);
    expect((spans[0].querySelector("rect") as SVGRectElement).style.fill).not.toBe((spans[1].querySelector("rect") as SVGRectElement).style.fill);
  });
});
