import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "../testing/render";
import { tipOf } from "../test-tip";
import SystemMap from "./SystemMap";
import { rectsOverlap, type MapMarker, type Rect, type StandardMapDecl } from "../lib/system_map";
import type { MemberContext } from "../lib/detail";

// The map's label fit (#1072): at any width no label runs past the map box
// and no two labels overprint. The Auditorium below is the degraded
// scenario's, in the positions the standard declares
// (internal/template/catalog/standards.yaml).

const decl: StandardMapDecl = { aspect: 1.8, positions: [] };

type Spec = [slot: string, slotLabel: string, position: number, x: number, y: number, name?: string];
const SPECS: Spec[] = [
  ["projection", "Projection", 1, 0.5, 0.06, "projector-1"],
  ["confidence-display", "Confidence Display", 1, 0.85, 0.12, "display-2"],
  ["podium-mic", "Podium Microphone", 1, 0.2, 0.22, "mic-1"],
  ["stage-mic", "Stage Microphone", 1, 0.4, 0.2, "mic-3"],
  ["stage-mic", "Stage Microphone", 2, 0.6, 0.2, "mic-4"],
  ["speakers", "Speakers", 1, 0.15, 0.4, "spk-1"],
  ["speakers", "Speakers", 2, 0.85, 0.4, "spk-2"],
  ["speakers", "Speakers", 3, 0.15, 0.75],
  ["speakers", "Speakers", 4, 0.85, 0.75, "spk-4"],
  ["camera", "Camera", 1, 0.35, 0.94, "cam-1"],
  ["camera", "Camera", 2, 0.65, 0.94, "cam-2"],
  ["touch-control", "Touch Control", 1, 0.08, 0.3, "panel-1"],
];
const markers: MapMarker[] = SPECS.map(([slot, slotLabel, position, x, y, name]) => ({
  x,
  y,
  slot,
  slotLabel,
  position,
  occupant: name ? { name, componentId: `c-${slot}-${position}`, down: false } : undefined,
}));

const member: MemberContext = {
  health: () => "healthy",
  alarm: () => undefined,
  product: () => "",
  label: (id, name) => `${SPECS.find(([r, , p]) => `c-${r}-${p}` === id)![1]} · ${name}`,
  icon: () => "",
};

// jsdom has no layout: give the map box a width the way a browser would, and
// the ResizeObserver a way to deliver it.
let boxWidth = 0;
beforeEach(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(private cb: ResizeObserverCallback) {}
      observe(el: Element) {
        this.cb([{ target: el, contentRect: { width: boxWidth } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver);
      }
      disconnect() {}
      unobserve() {}
    },
  );
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => boxWidth);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function mount(width: number) {
  boxWidth = width;
  render(() => (
    <SystemMap decl={decl} markers={markers} member={member} />
  ));
  return screen.getByTestId("system-map");
}

// The laid-out label box, in px from the map's top-left, as the marker renders it.
const labelBox = (el: HTMLElement): Rect | null => {
  const raw = el.querySelector("[data-maplabel]")?.getAttribute("data-label-box");
  if (!raw) return null;
  const [x, y, w, h] = raw.split(" ").map(Number);
  return { x, y, w, h };
};

describe("the system map's labels fit and do not collide (#1072)", () => {
  it.each([320, 1280])("at %i px: no label extends past the map box and no two labels intersect", (width) => {
    const map = mount(width);
    const height = width / decl.aspect;
    const els = within(map).getAllByTestId(/^mapmarker-/);
    expect(els).toHaveLength(markers.length);
    const boxes = els.map(labelBox).filter((b): b is Rect => b !== null);
    expect(boxes.length).toBeGreaterThan(0);
    for (const b of boxes) {
      expect(b.x).toBeGreaterThanOrEqual(0);
      expect(b.y).toBeGreaterThanOrEqual(0);
      expect(b.x + b.w).toBeLessThanOrEqual(width);
      expect(b.y + b.h).toBeLessThanOrEqual(height);
    }
    for (let i = 0; i < boxes.length; i++) for (let j = i + 1; j < boxes.length; j++) expect(rectsOverlap(boxes[i], boxes[j])).toBe(false);
  });

  it("does not say nobody staffs a position whose occupant may be hidden", async () => {
    boxWidth = 1280;
    const empty = markers.find((m) => !m.occupant)!;
    render(() => <SystemMap decl={decl} markers={[empty, { ...empty, slot: "codec", slotLabel: "Codec", position: 1, x: 0.9, y: 0.9, unknown: true }]} member={member} />);
    expect(await tipOf(screen.getByTestId(`mapmarker-${empty.slot}-${empty.position}`))).toContain("nobody staffs this position");
    expect(await tipOf(screen.getByTestId("mapmarker-codec-1"))).not.toContain("nobody staffs");
  });

  it.each([
    ["says a dashed ring is unstaffed when every slot is in view", false, true],
    ["does not say it when an occupant may be hidden", true, false],
  ])("its hint %s", async (_title, unknown, says) => {
    const empty = { ...markers[0], occupant: undefined, unknown };
    render(() => <SystemMap decl={decl} markers={[empty]} member={member} />);
    expect((await tipOf(screen.getByRole("button", { name: /Map/ }))).includes("nobody staffed")).toBe(says);
  });

  it("a wide map keeps every label; a phone-width one collapses the labels that cannot fit to their icons", () => {
    const wide = within(mount(1280)).getAllByTestId(/^mapmarker-/);
    expect(wide.every((el) => el.querySelector("[data-maplabel]"))).toBe(true);
    cleanup();
    const narrow = within(mount(320)).getAllByTestId(/^mapmarker-/);
    const collapsed = narrow.filter((el) => !el.querySelector("[data-maplabel]"));
    expect(collapsed.length).toBeGreaterThan(0);
    expect(collapsed.length).toBeLessThan(narrow.length);
    // A collapsed marker is still named (for assistive tech) and still carries its tooltip trigger.
    for (const el of collapsed) {
      expect(el.getAttribute("aria-label")).toBeTruthy();
      expect(el.querySelector("[data-glyph]")).toBeTruthy();
    }
  });

  it("anchors the same marker by the box: a 0.2 position hangs inward on a phone and centres on a desktop", () => {
    const anchorOf = (w: number) => {
      const el = within(mount(w)).getByTestId("mapmarker-podium-mic-1");
      const cls = el.getAttribute("class")!;
      cleanup();
      return cls;
    };
    expect(anchorOf(320)).toContain("items-start");
    expect(anchorOf(1280)).toContain("items-center");
  });

  it("sizes to a system's few members instead of drawing the whole empty room (#2465)", () => {
    boxWidth = 600;
    render(() => (
      <SystemMap decl={decl} markers={markers.slice(3, 5)} member={member} />
    ));
    const box = screen.getByTestId("system-map");
    // The two stage mics sit at 0.4 and 0.6: a window a third of the room wide.
    expect(parseFloat(box.style.maxWidth)).toBeLessThan(42);
    const ratio = Number(/aspect-ratio:\s*([0-9.]+)/.exec(box.getAttribute("style") ?? "")?.[1]);
    expect(ratio).toBeGreaterThan(0);
    expect(ratio).not.toBeCloseTo(decl.aspect, 1);
    const mic = screen.getByTestId("mapmarker-stage-mic-1");
    expect(parseFloat(mic.style.left)).toBeGreaterThan(0);
    expect(parseFloat(mic.style.left)).toBeLessThan(50);
  });
});

describe("a child system on the map (#3645)", () => {
  const kid: MapMarker = { x: 0.5, y: 0.5, slot: "half", slotLabel: "Half", position: 1, occupant: { name: "half-a", componentId: "", systemId: "s-a", down: false } };

  it("reads its own label and health, and opens as a system", () => {
    const opened: string[][] = [];
    render(() => <SystemMap decl={decl} markers={[kid]} member={{ ...member, system: () => ({ label: "Half A", health: "outage" }) }} onOpen={(id, kind) => opened.push([kind, id])} />);
    const marker = screen.getByTestId("mapmarker-half-1");
    expect(marker.getAttribute("aria-label")).toBe("Half A, Half, outage");
    marker.click();
    expect(opened).toEqual([["system", "s-a"]]);
  });

  it("is drawn with the system mark, a component with its type icon (#4056)", () => {
    boxWidth = 600;
    const comp: MapMarker = { x: 0.2, y: 0.2, slot: "mic", slotLabel: "Mic", position: 1, occupant: { name: "mic-1", componentId: "c-mic-1", down: false } };
    render(() => <SystemMap decl={decl} markers={[kid, comp]} member={{ ...member, label: (_, n) => n, system: () => ({ label: "Half A", health: "outage" }) }} onOpen={() => {}} />);
    expect(screen.getByTestId("mapmarker-half-1").querySelector('[data-subject="system"]')).toBeTruthy();
    expect(screen.getByTestId("mapmarker-mic-1").querySelector("[data-subject]")).toBeNull();
    // The map says health by color, so the mark takes its parent's color: a system in outage is red, not blue.
    const glyph = screen.getByTestId("mapmarker-half-1").querySelector("[data-glyph]")!;
    expect(glyph.getAttribute("class")).toContain("text-error");
    expect((glyph.querySelector("[data-subject]") as HTMLElement).style.color).toBe("");
  });
});

// A service fills a slot and has no row in the system (#3756). One the reader may
// not open is its name on the map: no health, and nothing to press.
describe("a service on the map", () => {
  const at = (componentId: string, health?: "outage"): MapMarker => ({
    x: 0.5, y: 0.5, slot: "meetings", slotLabel: "Meeting service", position: 1,
    occupant: { name: "ucc", componentId, down: health === "outage", service: { label: "UCC Platform", health } },
  });
  const show = (m: MapMarker) => {
    const opened: string[] = [];
    boxWidth = 600;
    render(() => <SystemMap decl={decl} markers={[m]} member={{ ...member, health: () => null, label: (_, name) => name }} onOpen={(id) => opened.push(id)} />);
    const el = screen.getByTestId("mapmarker-meetings-1");
    fireEvent.click(el);
    return { el, opened };
  };

  it("is plain text for a reader who can't open it", async () => {
    const { el, opened } = show(at(""));
    expect(opened).toEqual([]);
    expect(el.tagName).toBe("SPAN");
    expect(el.getAttribute("aria-label")).toBe("UCC Platform, Meeting service");
    expect(el.querySelector("[data-maplabel]")!.textContent).toBe("UCC Platform");
    fireEvent.focus(el);
    expect((await screen.findByTestId("mapmarker-detail")).textContent).toBe("UCC PlatformMeeting service");
  });

  it("opens, and wears its own health, for one who can", () => {
    const { el, opened } = show(at("c-ucc", "outage"));
    expect(opened).toEqual(["c-ucc"]);
    expect(el.getAttribute("aria-label")).toBe("UCC Platform, Meeting service, outage");
  });
});
