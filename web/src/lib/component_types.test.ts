import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  listComponentTypes,
  createComponentType,
  updateComponentType,
  restoreComponentType,
  componentTypeByName,
  resolveComponentTypeIcon,
  componentTypeTree,
  flattenComponentTypeTree,
  type ComponentType,
} from "./component_types";
import { uuidFor } from "./testids";
import { marked } from "../testing/server";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(status < 300 ? marked(body) : body), { status, headers: { "Content-Type": "application/json" } });
}

describe("component_types data layer", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("lists the catalog and normalizes a missing default_tags to empty", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        component_types: [{ id: uuidFor("ct-display"), name: "display", label: "Display", namespace: "builtin", official: true, stem: "display", icon: "monitor", abbrev: "fp" }],
      }),
    );
    const rows = await listComponentTypes();
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({ name: "display", stem: "display", icon: "monitor", abbrev: "fp", default_tags: [] });
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.url).toContain("/api/v1/component-types");
  });

  it("creates a custom type under a parent via the typed literal path", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ id: uuidFor("ct-ceiling-mic"), name: "ceiling-mic", label: "Ceiling Mic", namespace: "local", official: false, parent: "mic", parent_id: uuidFor("ct-mic") }, 201),
    );
    await createComponentType({ name: "ceiling-mic", label: "Ceiling Mic", parent_id: "mic" });
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain("/api/v1/component-types");
    const sent = await req.json();
    expect(sent).toMatchObject({ name: "ceiling-mic", label: "Ceiling Mic", parent_id: "mic" });
  });

  it("updates a type's facts by id, never its parent", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({}));
    await updateComponentType({ namespace: "local", id: uuidFor("ct-mic") }, { icon: "mic-2" });
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("PATCH");
    expect(req.url).toContain(`/api/v1/component-types/local/${uuidFor("ct-mic")}`);
    const sent = await req.json();
    expect(sent).toEqual({ icon: "mic-2" });
  });

  it("restores a type's shipped values with :restoreDefaults, not the deprecated :restore", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({}));
    await restoreComponentType({ namespace: "builtin", id: uuidFor("ct-mic") });
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain(`/api/v1/component-types/builtin/${uuidFor("ct-mic")}:restoreDefaults`);
  });
});

// The seeded litmus tree (internal/seed/component_types.yaml): mic is a root
// with its own stem/abbrev/icon, wireless-mic/ceiling-mic/boundary-mic are
// children that leave every fact blank (inherit). parent_id links by uuid
// (the canonical handle); parent carries the name for display and is what
// resolveComponentTypeIcon's ancestor walk actually follows.
// resolved_icon is what the SERVER sends per row (#695): the row's own icon
// where it has one, its nearest ancestor's where it does not. It is written out
// per row rather than computed, because computing it in the fixture would
// reintroduce the very walk this stopped being the console's job.
const mic: ComponentType = { id: uuidFor("ct-mic"), name: "mic", label: "Microphone", namespace: "builtin", official: true, forked: false, stem: "mic", abbrev: "mic", icon: "mic", resolved_icon: "mic", default_tags: [] };
const wirelessMic: ComponentType = { id: uuidFor("ct-wireless-mic"), name: "wireless-mic", label: "Wireless Microphone", namespace: "builtin", official: true, forked: false, parent: "mic", parent_id: uuidFor("ct-mic"), resolved_icon: "mic", default_tags: [] };
const ceilingMic: ComponentType = { id: uuidFor("ct-ceiling-mic"), name: "ceiling-mic", label: "Ceiling Microphone", namespace: "builtin", official: true, forked: false, parent: "mic", parent_id: uuidFor("ct-mic"), resolved_icon: "mic", default_tags: [] };
const display: ComponentType = { id: uuidFor("ct-display"), name: "display", label: "Display", namespace: "builtin", official: true, forked: false, stem: "display", abbrev: "fp", icon: "monitor", resolved_icon: "monitor", default_tags: [] };
const interactiveDisplay: ComponentType = { id: uuidFor("ct-interactive-display"), name: "interactive-display", label: "Interactive Display", namespace: "builtin", official: true, forked: false, parent: "display", parent_id: uuidFor("ct-display"), resolved_icon: "monitor", default_tags: [] };
const genericDevice: ComponentType = { id: uuidFor("ct-generic-device"), name: "generic-device", label: "Generic Device", namespace: "builtin", official: true, forked: false, stem: "device", abbrev: "dev", icon: "box", resolved_icon: "box", default_tags: [] };

// In the order ListComponentTypes serves: by label (#757). The tree builder
// groups without sorting, so each level below keeps this order.
const seededTree: ComponentType[] = [ceilingMic, display, genericDevice, interactiveDisplay, mic, wirelessMic];

describe("resolveComponentTypeIcon", () => {
  it("returns the icon the server resolved for a root that sets one", () => {
    const byName = componentTypeByName(seededTree);
    expect(resolveComponentTypeIcon("display", byName)).toBe("monitor");
    expect(resolveComponentTypeIcon("mic", byName)).toBe("mic");
  });

  it("shows the inherited icon the server sent for a child that leaves it blank", () => {
    const byName = componentTypeByName(seededTree);
    expect(resolveComponentTypeIcon("interactive-display", byName)).toBe("monitor");
    expect(resolveComponentTypeIcon("ceiling-mic", byName)).toBe("mic");
  });

  it("falls back to box for a name outside the catalog", () => {
    const byName = componentTypeByName(seededTree);
    expect(resolveComponentTypeIcon("no-such-type", byName)).toBe("box");
    expect(resolveComponentTypeIcon(undefined, byName)).toBe("box");
  });

  // The point of #695: the console reads the ANSWER, it does not recompute it.
  // This row's served icon disagrees with everything its chain says, and a
  // client-side walk fails here, which is the only way to tell the two
  // implementations apart from out here.
  it("shows what the server sent even where a chain walk would answer otherwise", () => {
    const odd: ComponentType = { ...ceilingMic, name: "odd", resolved_icon: "sparkles" };
    const byName = componentTypeByName([...seededTree, odd]);
    expect(resolveComponentTypeIcon("odd", byName)).toBe("sparkles");
  });

  it("falls back to box when the server resolved no icon at all", () => {
    const bare: ComponentType = { ...ceilingMic, name: "bare", resolved_icon: undefined };
    const byName = componentTypeByName([...seededTree, bare]);
    expect(resolveComponentTypeIcon("bare", byName)).toBe("box");
  });
});

describe("componentTypeTree / flattenComponentTypeTree", () => {
  it("groups by parent_id, keeping the received order at each level", () => {
    const roots = componentTypeTree(seededTree);
    // Alphabetical by label: Display, Generic Device, Microphone.
    expect(roots.map((r) => r.name)).toEqual(["display", "generic-device", "mic"]);
    const displayRoot = roots.find((r) => r.name === "display")!;
    expect(displayRoot.children.map((c) => c.name)).toEqual(["interactive-display"]);
    expect(displayRoot.depth).toBe(0);
    expect(displayRoot.children[0].depth).toBe(1);
    const micRoot = roots.find((r) => r.name === "mic")!;
    // Alphabetical: Ceiling Microphone, Wireless Microphone.
    expect(micRoot.children.map((c) => c.name)).toEqual(["ceiling-mic", "wireless-mic"]);
  });

  it("flattens depth-first, a parent immediately followed by its children", () => {
    const flat = flattenComponentTypeTree(componentTypeTree(seededTree));
    expect(flat.map((n) => n.name)).toEqual([
      "display", "interactive-display",
      "generic-device",
      "mic", "ceiling-mic", "wireless-mic",
    ]);
    expect(flat.map((n) => n.depth)).toEqual([0, 1, 0, 0, 1, 1]);
  });
});
