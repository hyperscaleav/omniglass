import { beforeAll, describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { Console, refusedWrite } from "./testing/writes";

// A read-only session (a guest, or View as) greys every control that changes
// something, and the shared controls do it (#4252, lib/read_only). This reads the
// source and fails a control that would get past them:
//
// 1. a Button, a menu item or a form marked `reads` whose handler sends a request
//    the server would refuse;
// 2. any other control (a raw element, a Tooltip, a Switch, a Picker) or window
//    key whose handler sends one without going through `changing`;
// 3. a new raw <button>. Following a handler has limits, so the ones that stand
//    are counted: each only reads, or edits a draft that a Save button sends.

const SRC = __dirname;
const SPEC = JSON.parse(readFileSync(join(SRC, "../../api/openapi.json"), "utf8"));

// Raw <button>s that change nothing by themselves.
const RAW_BUTTONS: Record<string, number> = {
  "components/AddComponentFlow.tsx": 1,
  "components/AlarmRows.tsx": 1,
  "components/ColumnMenu.tsx": 2,
  "components/DetailShell.tsx": 1,
  "components/EntityForm.tsx": 1,
  "components/ExpressionField.tsx": 1,
  "components/FieldControl.tsx": 1,
  "components/FilterBar.tsx": 3,
  "components/FlatList.tsx": 1,
  "components/FlatTable.tsx": 1,
  "components/KVRow.tsx": 1,
  "components/MemberRows.tsx": 1,
  "components/MembershipsField.tsx": 1,
  "components/OccurrenceRow.tsx": 1,
  "components/OmnibotPanel.tsx": 1,
  "components/OutpostEndpoints.tsx": 3,
  "components/PipelineFlow.tsx": 2,
  "components/ReachabilityPanel.tsx": 1,
  "components/RelationshipCounts.tsx": 1,
  "components/RelationshipTree.tsx": 1,
  "components/ResolutionPanel.tsx": 1,
  "components/SignInForm.tsx": 2,
  "components/SimComponentDrawer.tsx": 1,
  "components/SlotEditor.tsx": 2,
  "components/SystemDetail.tsx": 1,
  "components/SystemSummary.tsx": 1,
  "components/TabRail.tsx": 1,
  "components/TagAdder.tsx": 2,
  "components/TelemetryTab.tsx": 2,
  "components/TimeRangePicker.tsx": 1,
  "components/TreeList.tsx": 1,
  "components/TreeRow.tsx": 1,
  "components/UsedBy.tsx": 1,
  "components/ValueDrawer.tsx": 1,
  "components/WebhookEndpointRow.tsx": 1,
  "components/endpointBlades.tsx": 2,
  "components/ui/Picker.tsx": 1,
  "pages/Alarms.tsx": 1,
  "pages/PlatformHealth.tsx": 1,
  "pages/Tags.tsx": 1,
};

// Buttons whose `reads` depends on state, so the source cannot say.
const READS_SOMETIMES = [
  "components/BladeStack.tsx", // what the page's action says of itself
  "components/FormActionBar.tsx", // the same, for a form's
  "components/GrantBuilder.tsx", // a chip staged here, not yet a grant
  "components/InlineActions.tsx", // hiding is a read; revealing a secret is not
  "components/ui/ConfirmDialog.tsx", // discarding what was typed
  "components/ui/Toast.tsx", // what the toast's action says of itself
  "pages/Settings.tsx", // Done, on the button that was Edit
];

function skipping(extra: Record<string, string>): string[] {
  const console_ = new Console(SRC, SPEC, extra);
  const out: string[] = [];
  const say = (at: { file: string; line: number }, what: string) => {
    out.push(`${at.file}:${at.line} ${what}`);
  };
  for (const h of console_.handlers()) {
    if (!h.writes.length || h.file === "components/Button.tsx") continue;
    const from = console_.importOf(h.element);
    const reads = console_.attr(h.element, "reads");
    if (h.tag === "Button" || /ui\/ConfirmDialog$/.test(from)) {
      if (reads && !(reads.value && READS_SOMETIMES.includes(h.file))) say(h, `<${h.tag} reads> sends ${h.writes[0]}: drop reads`);
    } else if (h.tag === "form") {
      if (console_.attr(h.element, "data-reads")) say(h, `<form data-reads> sends ${h.writes[0]}: drop data-reads`);
    } else if (/^[a-z]/.test(h.tag) || /(^|\/)ui\/|@kobalte/.test(from)) {
      say(h, `<${h.tag} ${h.attr}> sends ${h.writes[0]}: use Button, or wrap the handler in changing()`);
    }
  }
  for (const a of console_.readingActions()) if (a.writes.length) say(a, `an action marked reads sends ${a.writes[0]}: drop reads`);
  for (const l of console_.listeners()) if (l.writes.length) say(l, `a key or window listener sends ${l.writes[0]}: wrap it in changing()`);
  for (const b of console_.elements(/^Button$/)) {
    const reads = console_.attr(b.element, "reads");
    if (reads?.value && !READS_SOMETIMES.includes(b.file)) say(b, "reads depends on state: say it plainly, or add the file to READS_SOMETIMES with why");
  }
  const traced = new Set(out.map((l) => l.split(":")[0]));
  const raw: Record<string, number> = {};
  for (const b of console_.elements(/^button$/)) if (b.file !== "components/Button.tsx") raw[b.file] = (raw[b.file] ?? 0) + 1;
  for (const file of new Set([...Object.keys(raw), ...Object.keys(RAW_BUTTONS)]))
    if (!traced.has(file) && (raw[file] ?? 0) !== (RAW_BUTTONS[file] ?? 0))
      say({ file, line: 1 }, `has ${raw[file] ?? 0} raw <button>s, not ${RAW_BUTTONS[file] ?? 0}: use Button (intent "bare" for one with no look), or change the count if it changes nothing`);
  return out;
}

describe("a read-only session's controls", () => {
  // Controls planted in new pages, read together with the console.
  const page = (jsx: string, imports = "") => `import { api } from "../api/client";
import Button from "../components/Button";
${imports}
const save = () => api.POST("/tags", { body: {} });
const preview = () => api.POST("/event-rules:preview", { body: {} });
export default function Planted() { return <div>${jsx}</div>; }`;
  const SKIPS: Record<string, string> = {
    "a Button marked reads": page("<Button reads onClick={() => void save()}>Save</Button>"),
    "a raw button": page("<button onClick={save}>Save</button>"),
    "a raw button nothing can follow": page("<button onClick={() => window.go()}>Go</button>"),
    "a checkbox": page('<input type="checkbox" onChange={() => { void save(); }} />'),
    "a drop": page("<div onDrop={save} />"),
    "a key": page('<div onKeyDown={(e) => { if (e.key === "x") void save(); }} />'),
    "a window key": page("<div />", 'window.addEventListener("keydown", () => void save());'),
    "a form marked data-reads": page("<form data-reads onSubmit={save} />"),
    "a Switch": page('<Switch checked label="On" onChange={save} />', 'import Switch from "../components/ui/Switch";'),
    "a Tooltip": page('<Tooltip content="Save" onClick={save} />', 'import Tooltip from "../components/ui/Tooltip";'),
    "a menu item marked reads": page('<Menu label="m" groups={[{ label: "Act", items: [{ label: "Save", reads: true, onSelect: save }] }]}>m</Menu>', 'import Menu from "../components/ui/Menu";'),
    "a handler handed down as a prop": page("<Row onSave={save} />", "const Row = (props) => <span onClick={() => props.onSave()} />;"),
    "a library function": page('<span onClick={() => void deleteSystem("x")} />', 'import { deleteSystem } from "../lib/systems";'),
  };
  const FINE: Record<string, string> = {
    "a Button": page("<Button onClick={save}>Save</Button>"),
    "a Button that previews": page("<Button reads onClick={preview}>Preview</Button>"),
    "a wrapped drop": page("<div onDrop={changing(save)} />", 'import { changing } from "../lib/read_only";'),
    "a form": page("<form onSubmit={save} />"),
  };
  const cases = [...Object.entries(SKIPS), ...Object.entries(FINE)];
  const fileOf = (name: string) => `pages/Planted${cases.findIndex(([n]) => n === name)}.tsx`;
  // Apart from the console on its own: a planted Switch shows in ui/Switch too.
  let own: string[];
  let said: string[];
  beforeAll(() => { own = skipping({}); said = skipping(Object.fromEntries(cases.map(([n, src]) => [fileOf(n), src]))); }, 60_000);
  const saidOf = (name: string) => said.filter((l) => l.startsWith(`${fileOf(name)}:`));

  it("every control that changes something goes through the shared rule", () => {
    expect(own).toEqual([]);
  });

  it.each(Object.keys(SKIPS))("catches %s that skips it", (name) => expect(saidOf(name)).toHaveLength(1));
  it.each(Object.keys(FINE))("lets %s through", (name) => expect(saidOf(name)).toEqual([]));

  it("calls a request a write by the server's rule", () => {
    expect(refusedWrite(SPEC, "POST", "/views:run")).toBe(false);
    expect(refusedWrite(SPEC, "POST", "/expressions:validate")).toBe(false);
    expect(refusedWrite(SPEC, "POST", "/auth/me:stopImpersonation")).toBe(false);
    expect(refusedWrite(SPEC, "POST", "/auth/me/notifications:markAllRead")).toBe(true);
    expect(refusedWrite(SPEC, "POST", "/secrets/{secret}:reveal")).toBe(true);
    expect(refusedWrite(SPEC, "PATCH", "/tags/{name}")).toBe(true);
  });
});
