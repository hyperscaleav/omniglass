import { describe, it, expect, vi, afterEach } from "vitest";
import {
  type CalcRule,
  calcOwnerHref,
  aliasError,
  boundInputs,
  calcStarters,
  createCalcBody,
  createCalcRule,
  deleteCalcRule,
  getCalcState,
  listCalcRules,
  updateCalcRule,
  draftFromCalcRule,
  emptyCalcDraft,
  hasErrors,
  inputKeyLabel,
  liveWords,
  previewCalcBody,
  suggestAlias,
  updateCalcBody,
  validateCalcDraft,
  valueTypeOf,
  withInputKey,
  findCalcRow,
  calcDrawerKind,
} from "./calc_rules";
import { uuidFor } from "./testids";
import { marked } from "../testing/server";

const rule: CalcRule = {
  id: "11111111-1111-7111-8111-111111111111", name: "room-mean", owner_kind: "system",
  inputs: [{ alias: "t", key: "room-temperature", key_id: "22222222-2222-7222-8222-222222222222", lane: "metric" }],
  reduce: { expr: "avg(t)" },
  output_key: "avg-temp", output_lane: "metric", enabled: true, namespace: "local", official: false, version: 2, variables: [],
  created_at: "2026-10-21T00:00:00Z", updated_at: "2026-10-21T00:00:00Z",
  owners_computed: 3, owners_pending: 1, owners_unsupported: 0, owners_failed: 0,
};

describe("calc rules", () => {
  it("reads a key's value type and the live counts in words", () => {
    expect(valueTypeOf("metric")).toBe("number");
    expect(valueTypeOf("property", "bool")).toBe("bool");
    expect(valueTypeOf("property", "string")).toBe("text");
    expect(liveWords(rule)).toBe("3 computed, 1 pending");
    expect(liveWords({ ...rule, owners_computed: 0, owners_pending: 0 })).toBe("nothing computed yet");
  });

  // The alias rules the server holds (#1018), mirrored so the form refuses
  // what a save would: an identifier of at most 64, not a reserved name (a
  // keyword, a builtin or list function, the site's own bindings), unique.
  it("judges an alias the way the server does", () => {
    for (const ok of ["tcp", "tcp_connect_time", "_x", "Temp2", "a".repeat(64)]) expect(aliasError(ok, [])).toBeUndefined();
    expect(aliasError("", [])).toMatch(/alias/);
    expect(aliasError("2x", [])).toMatch(/letter or underscore/);
    expect(aliasError("in-call", [])).toMatch(/letter or underscore/);
    expect(aliasError("a".repeat(65), [])).toMatch(/64/);
    for (const reserved of ["true", "let", "len", "max", "avg", "majority", "count", "members", "component", "system", "value", "has"]) {
      expect(aliasError(reserved, [])).toMatch(/reserved/);
    }
    expect(aliasError("t", ["t"])).toMatch(/two inputs/);
  });

  // The alias a key suggests is its name in snake_case, made valid: a
  // leading digit prefixed with _, a reserved or taken name suffixed.
  it("suggests an alias from a key's name", () => {
    expect(suggestAlias("tcp-connect-time", [])).toBe("tcp_connect_time");
    expect(suggestAlias("room.temperature", [])).toBe("room_temperature");
    expect(suggestAlias("inCall", [])).toBe("in_call");
    expect(suggestAlias("HDMI-Input", [])).toBe("hdmi_input");
    expect(suggestAlias("2nd-display", [])).toBe("_2nd_display");
    expect(suggestAlias("--", [])).toBe("input");
    expect(suggestAlias("count", [])).toBe("count_2");
    expect(suggestAlias("temp", ["temp"])).toBe("temp_2");
    expect(suggestAlias("temp", ["temp", "temp_2"])).toBe("temp_3");
    const long = suggestAlias("x".repeat(80), []);
    expect(long.length).toBeLessThanOrEqual(64);
    expect(aliasError(long, [])).toBeUndefined();
  });

  // Choosing a key fills an input's alias from it until the author edits
  // the alias; an edited alias stays put when the key changes.
  it("pre-fills an input's alias from its key until the alias is edited", () => {
    const inputs = [{ alias: "t", key: "room-temperature", aliasEdited: true }, { alias: "", key: "", aliasEdited: false }];
    const next = withInputKey(inputs, 1, "tcp-connect-time");
    expect(next[1]).toEqual({ alias: "tcp_connect_time", key: "tcp-connect-time", aliasEdited: false });
    expect(withInputKey(next, 1, "occupancy-count")[1].alias).toBe("occupancy_count");
    expect(withInputKey(next, 0, "uptime")[0]).toEqual({ alias: "t", key: "uptime", aliasEdited: true });
    // A suggestion never repeats another input's alias.
    const clash = withInputKey([{ alias: "temp", key: "temp-a", aliasEdited: true }, { alias: "", key: "", aliasEdited: false }], 1, "temp");
    expect(clash[1].alias).toBe("temp_2");
  });

  it("judges a draft the way the server will", () => {
    const d = emptyCalcDraft();
    const e = validateCalcDraft(d);
    expect(e.name).toBeTruthy();
    expect(e.input?.[0]).toBeTruthy();
    expect(e.reduce).toBeTruthy();
    expect(e.outputKey).toBeTruthy();
    const ok = { ...d, name: "room-mean", inputs: [{ alias: "t", key: "room-temperature", aliasEdited: false }], expr: "avg(t)", outputKey: "avg-temp" };
    expect(hasErrors(validateCalcDraft(ok))).toBe(false);
    expect(validateCalcDraft({ ...ok, inputs: [{ alias: "in-call", key: "in-call", aliasEdited: true }] }).input?.[0]).toMatch(/letter or underscore/);
    expect(validateCalcDraft({ ...ok, inputs: [{ alias: "members", key: "in-call", aliasEdited: true }] }).input?.[0]).toMatch(/reserved/);
    expect(validateCalcDraft({
      ...ok, inputs: [{ alias: "a", key: "in-call", aliasEdited: true }, { alias: "a", key: "video-input", aliasEdited: true }],
    }).input?.[1]).toMatch(/two inputs/);
    expect(validateCalcDraft({
      ...ok, inputs: [{ alias: "a", key: "in-call", aliasEdited: true }, { alias: "b", key: "in-call", aliasEdited: true }],
    }).input?.[1]).toMatch(/read twice/);
    expect(validateCalcDraft({ ...ok, inputs: [{ alias: "t", key: "", aliasEdited: true }] }).input?.[0]).toMatch(/key/);
    expect(validateCalcDraft({ ...ok, expr: " " }).reduce).toBeTruthy();
    // An edit keeps a stored name it would not accept anew.
    expect(validateCalcDraft({ ...ok, name: "Old_Name" }, "Old_Name").name).toBeUndefined();
  });

  it("says an empty required field is required", () => {
    const e = validateCalcDraft(emptyCalcDraft());
    for (const k of ["name", "reduce", "outputKey"] as const) expect(e[k], k).toMatch(/ is required/);
    expect(e.input?.[0]).toMatch(/ is required/);
    const bare = { ...emptyCalcDraft(), inputs: [] };
    expect(validateCalcDraft(bare).inputs).toMatch(/ is required/);
    const noAlias = { ...emptyCalcDraft(), inputs: [{ alias: "", key: "in-call", aliasEdited: true }] };
    expect(validateCalcDraft(noAlias).input?.[0]).toMatch(/ is required/);
  });

  it("sends a create body, an edit's changes only, and a preview candidate", () => {
    const d = draftFromCalcRule(rule);
    expect(d.inputs).toEqual([{ alias: "t", key: "room-temperature", aliasEdited: true }]);
    expect(createCalcBody({ ...d, name: "copy" })).toEqual({
      name: "copy",
      inputs: [{ alias: "t", key: "room-temperature" }], reduce: { expr: "avg(t)" }, output_key: "avg-temp", enabled: true,
    });
    expect(updateCalcBody(d, rule)).toEqual({});
    expect(updateCalcBody({ ...d, expr: "len(members) * 1.0" }, rule)).toEqual({ reduce: { expr: "len(members) * 1.0" } });
    expect(updateCalcBody({ ...d, inputs: [{ alias: "temp", key: "room-temperature", aliasEdited: true }], expr: "avg(temp)" }, rule)).toEqual({
      inputs: [{ alias: "temp", key: "room-temperature" }], reduce: { expr: "avg(temp)" },
    });
    expect(updateCalcBody({ ...d, enabled: false }, rule)).toEqual({ enabled: false });
    expect(previewCalcBody(d)).toMatchObject({ output_key: "avg-temp", reduce: { expr: "avg(t)" } });
    expect(previewCalcBody(d).name).toBeUndefined();
    expect(previewCalcBody(d, rule)).not.toHaveProperty("owner_kind");
    expect(previewCalcBody(d, rule)).not.toHaveProperty("selector");
    // An edit sends only what it changed (#3333): an untouched form leaves
    // each owner computing by the reduce its bindings put in force.
    expect(previewCalcBody(d, rule)).toEqual({ name: rule.name });
    expect(previewCalcBody({ ...d, expr: "max(t)" }, rule)).toEqual({ name: rule.name, reduce: { expr: "max(t)" } });
    expect(createCalcBody(d)).not.toHaveProperty("owner_kind");
  });

  // An input held to an instance (#2905): the draft keeps the instance, so
  // an edit that changes nothing else never drops it; one key at two
  // instances is two inputs, and the same instance twice is a key read twice.
  it("keeps an input's instance through the draft", () => {
    const held: CalcRule = {
      ...rule, owner_kind: "component",
      inputs: [
        { alias: "video", key: "outlet-state", key_id: "33333333-3333-7333-8333-333333333333", lane: "property", instance: "1" },
        { alias: "amp", key: "outlet-state", key_id: "33333333-3333-7333-8333-333333333333", lane: "property", instance: "3" },
      ],
      reduce: { expr: `video[0] + "/" + amp[0]` }, output_key: "pair-state", output_lane: "property",
    };
    const d = draftFromCalcRule(held);
    expect(d.inputs).toEqual([
      { alias: "video", key: "outlet-state", instance: "1", aliasEdited: true },
      { alias: "amp", key: "outlet-state", instance: "3", aliasEdited: true },
    ]);
    expect(inputKeyLabel(held.inputs[1])).toBe("outlet-state[3]");
    expect(inputKeyLabel(rule.inputs[0])).toBe("room-temperature");
    expect(hasErrors(validateCalcDraft(d, "room-mean"))).toBe(false);
    expect(validateCalcDraft({ ...d, inputs: [d.inputs[0], { ...d.inputs[1], instance: "1" }] }, "room-mean").input?.[1]).toMatch(/outlet-state\[1\] is read twice/);
    expect(updateCalcBody({ ...d, label: "Pair" }, held)).toEqual({ label: "Pair" });
    expect(updateCalcBody({ ...d, inputs: [d.inputs[0], { ...d.inputs[1], alias: "amplifier" }], expr: `video[0] + "/" + amplifier[0]` }, held)).toEqual({
      inputs: [{ alias: "video", key: "outlet-state", instance: "1" }, { alias: "amplifier", key: "outlet-state", instance: "3" }],
      reduce: { expr: `video[0] + "/" + amplifier[0]` },
    });
    expect(createCalcBody({ ...d, name: "copy", inputs: [{ ...d.inputs[0], instance: " 2 " }] }).inputs).toEqual([{ alias: "video", key: "outlet-state", instance: "2" }]);
    expect(boundInputs(d.inputs)).toEqual([{ alias: "video", key: "outlet-state", instance: "1" }, { alias: "amp", key: "outlet-state", instance: "3" }]);
  });

  // A windowed input (written from the CLI or the API; the form has no
  // window field) keeps its window through an edit of its inputs, so giving
  // it an instance or renaming its alias never turns it into a current-value
  // read.
  it("keeps an input's window through an edit of its inputs", () => {
    const windowed: CalcRule = {
      ...rule, owner_kind: "component",
      inputs: [{ alias: "t", key: "room-temperature", key_id: "22222222-2222-7222-8222-222222222222", lane: "metric", window_seconds: 300 }],
    };
    const d = draftFromCalcRule(windowed);
    expect(updateCalcBody({ ...d, label: "Mean" }, windowed)).toEqual({ label: "Mean" });
    expect(updateCalcBody({ ...d, inputs: [{ ...d.inputs[0], instance: "north" }] }, windowed)).toEqual({
      inputs: [{ alias: "t", key: "room-temperature", window_seconds: 300, instance: "north" }],
    });
  });

  // The starters: each list function with its slot, the cursor
  // placed in the slot, and on a system the count over members.
  it("offers starters with the cursor in the slot", () => {
    const comp = calcStarters("component");
    expect(comp.map((t: { text: string }) => t.text)).toEqual(["max()", "min()", "avg()", "sum()", "len()", "any()", "all()", "majority()"]);
    expect(comp[0].cursor).toBe(4);
    const sys = calcStarters("system");
    const count = sys.find((t: { text: string }) => t.text.startsWith("count"))!;
    expect(count.text).toBe("count(members, )");
    expect(count.text.slice(0, count.cursor)).toBe("count(members, ");
    for (const t of [...comp, ...sys]) expect(t.label).toBe(t.text.slice(0, t.cursor) + "▮" + t.text.slice(t.cursor));
  });
});

// #3093: a component owner's value is on its Telemetry tab, so its State row
// lands there; a system's page has no Telemetry yet.
describe("calcOwnerHref", () => {
  it("lands a component on Telemetry and a system on its page", () => {
    expect(calcOwnerHref("component", "c-1")).toBe("/components/c-1?tab=telemetry");
    expect(calcOwnerHref("system", "s-1")).toBe("/systems/s-1");
  });
});

// A rule is read and written through its own tier's catalog: a system rule at
// /system-calc-rules, a component rule at /calc-rules.
describe("calc rule tiers", () => {
  afterEach(() => vi.restoreAllMocks());
  const ref = { namespace: "local", name: "r" };
  function spy() {
    const urls: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      urls.push(`${req.method} ${new URL(req.url).pathname.replace("/api/v1", "")}`);
      return new Response(req.method === "DELETE" ? null : JSON.stringify(marked({ ...rule, owners: [], total: 0, pending_depth: 0 })), { status: req.method === "DELETE" ? 204 : 200, headers: { "Content-Type": "application/json" } });
    });
    return urls;
  }
  it("tags each listed rule with the tier its catalog computes on, which the API never names (#3329)", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const path = new URL((input as Request).url).pathname;
      const { owner_kind: _drop, ...wire } = rule;
      const rows = path.endsWith("/system-calc-rules") ? [{ ...wire, name: "sys-r" }] : [{ ...wire, name: "comp-r" }];
      return new Response(JSON.stringify(marked({ calc_rules: rows })), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    const got = await listCalcRules();
    expect(got.map((r) => `${r.name}:${r.owner_kind}`)).toEqual(["comp-r:component", "sys-r:system"]);
  });
  it("sends a system rule to /system-calc-rules and a component rule to /calc-rules", async () => {
    const urls = spy();
    await updateCalcRule({ ...ref, owner_kind: "system" }, { enabled: false });
    await deleteCalcRule({ ...ref, owner_kind: "system" });
    await getCalcState(ref, 5, "system");
    await createCalcRule({ name: "r", inputs: [], reduce: { expr: "1" }, output_key: "k" }, "system");
    await updateCalcRule({ ...ref, owner_kind: "component" }, { enabled: false });
    await deleteCalcRule({ ...ref, owner_kind: "component" });
    await getCalcState(ref, 5, "component");
    await createCalcRule({ name: "r", inputs: [], reduce: { expr: "1" }, output_key: "k" }, "component");
    expect(urls).toEqual([
      "PATCH /system-calc-rules/local/r", "DELETE /system-calc-rules/local/r", "GET /system-calc-rules/local/r/state", "POST /system-calc-rules",
      "PATCH /calc-rules/local/r", "DELETE /calc-rules/local/r", "GET /calc-rules/local/r/state", "POST /calc-rules",
    ]);
  });
});

// A system rule's address is tiered (system:<address>), but an untiered one
// (a legacy ?rule= or a local/room-mean bookmark) still finds it when no
// component rule answers, and a reader links to its own tier (#3333 review).
describe("finding a calc rule by its address", () => {
  const sys = { ...rule, id: uuidFor("sys-room-mean"), name: "room-mean", namespace: "local", owner_kind: "system" as const };
  const comp = { ...rule, id: uuidFor("comp-room-mean"), name: "room-mean", namespace: "local", owner_kind: "component" as const };
  it("finds a system rule by an untiered name or address when no component rule has it", () => {
    expect(findCalcRow([sys], "room-mean")).toBe(sys);
    expect(findCalcRow([sys], "local/room-mean")).toBe(sys);
    expect(findCalcRow([sys], "system:local/room-mean")).toBe(sys);
    expect(findCalcRow([comp, sys], "room-mean")).toBe(comp);
  });
  it("links a reader to its tier's drawer", () => {
    expect(calcDrawerKind(sys)).toBe("system_calc_rule");
    expect(calcDrawerKind(comp)).toBe("calc_rule");
  });
});
