// One table per table read (#2889, the architect's rulings of 2026-11-29 on
// #2910): the keys one poll of the component reads are one table, a row per
// instance and a column per key, named by the noun the poll declares for its
// row ("outlet", "port"), else "instance". A static key groups by the poll
// that emits it. Pure: the page owns the read, this shapes it.
import type { ComponentInstance, ComponentKeyInstances } from "./component_instances";
import { entityLabel } from "./entities";

export type InstanceRow = {
  instance: string;
  presence: "live" | "missing";
  // Each key's value on this row, by key; a key the row has no value of is
  // absent.
  cells: Map<string, ComponentInstance>;
  // A missing row's lifecycle (since when, its end), from a key that holds
  // it missing.
  missing?: ComponentInstance;
};

export type InstanceGroup = {
  // The table read the keys share: its endpoint/poll pairs, or the key alone
  // when no poll emits it.
  id: string;
  noun: string;
  keys: ComponentKeyInstances[];
  rows: InstanceRow[];
  // The table reads the group's rows come from, each once, by endpoint then
  // poll: what the remove names (the ruling of 2026-11-30 on #2910).
  reads: { endpoint: string; poll: string }[];
};

// rowNoun is a key's row noun: the first noun its polls declare, "" when
// none does (read as "instance").
export function rowNoun(k: Pick<ComponentKeyInstances, "polls">): string {
  return (k.polls ?? []).find((p) => p.row)?.row ?? "";
}

// readsOf is a key's table reads, each `endpoint/poll`; a key no poll emits
// reads as itself.
const readsOf = (k: ComponentKeyInstances) => {
  const polls = (k.polls ?? []).map((p) => `${p.endpoint}/${p.poll}`);
  return polls.length > 0 ? polls : [`key:${k.key}`];
};

// instanceGroups groups a component's keys by the table read that emits
// them, in the order the read lists them (a poll's keys as it emits them).
// Keys whose reads overlap are one table (two endpoints reading the same
// rows): the groups are the connected sets of keys sharing any poll. Each
// group's rows are the union of its keys' instances: live while any key
// holds the row live, missing once none does; live rows first, each part in
// the order a reader counts (port 2 before port 10).
export function instanceGroups(keys: ComponentKeyInstances[] | undefined): InstanceGroup[] {
  const list = keys ?? [];
  // Union-find over the keys, joined by every read they share.
  const parent = list.map((_, i) => i);
  const find = (i: number): number => (parent[i] === i ? i : (parent[i] = find(parent[i])));
  const byRead = new Map<string, number>();
  list.forEach((k, i) => {
    for (const r of readsOf(k)) {
      const j = byRead.get(r);
      if (j === undefined) byRead.set(r, i);
      else parent[find(i)] = find(j);
    }
  });
  const groups: InstanceGroup[] = [];
  const byRoot = new Map<number, InstanceGroup>();
  list.forEach((k, i) => {
    const root = find(i);
    let g = byRoot.get(root);
    if (!g) {
      g = { id: "", noun: "", keys: [], rows: [], reads: [] };
      byRoot.set(root, g);
      groups.push(g);
    }
    g.keys.push(k);
    if (!g.noun) g.noun = rowNoun(k);
  });
  for (const g of groups) {
    g.id = [...new Set(g.keys.flatMap(readsOf))].sort().join(",");
    const reads = new Map<string, { endpoint: string; poll: string }>();
    for (const k of g.keys) for (const p of k.polls ?? []) reads.set(`${p.endpoint}/${p.poll}`, { endpoint: p.endpoint, poll: p.poll });
    g.reads = [...reads.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)).map(([, r]) => r);
    const rows = new Map<string, InstanceRow>();
    for (const k of g.keys) {
      for (const i of k.instances ?? []) {
        const r: InstanceRow = rows.get(i.instance) ?? { instance: i.instance, presence: "missing", cells: new Map() };
        r.cells.set(k.key, i);
        if (i.presence === "live") r.presence = "live";
        else if (!r.missing) r.missing = i;
        rows.set(i.instance, r);
      }
    }
    g.rows = [...rows.values()].map((r) => (r.presence === "live" ? { ...r, missing: undefined } : r));
    g.rows.sort((a, b) => (a.presence !== b.presence ? (a.presence === "live" ? -1 : 1) : naturalCompare(a.instance, b.instance)));
  }
  return groups;
}

// naturalCompare orders two instance names as a reader counts them: runs of
// digits by their number (ge2 before ge10), the rest as text.
export function naturalCompare(a: string, b: string): number {
  const runs = (s: string) => s.match(/\d+|\D+/g) ?? [];
  const ra = runs(a);
  const rb = runs(b);
  for (let i = 0; i < Math.min(ra.length, rb.length); i++) {
    const x = ra[i];
    const y = rb[i];
    if (/^\d/.test(x) && /^\d/.test(y)) {
      const d = Number(x) - Number(y);
      if (d !== 0) return d;
    }
    if (x !== y) return x < y ? -1 : 1;
  }
  return ra.length - rb.length;
}

export type NounWords = { one: string; many: string; title: string; titleMany: string };

// nounWords is a row noun as the console says it: singular, plural, and each
// capitalized for a header. No noun is "instance".
export function nounWords(noun: string): NounWords {
  const one = noun || "instance";
  const many = /(s|x|z|ch|sh)$/.test(one) ? `${one}es` : /[^aeiou]y$/.test(one) ? `${one.slice(0, -1)}ies` : `${one}s`;
  const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
  return { one, many, title: cap(one), titleMany: cap(many) };
}

// countWords is a table's summary: "3 outlets live, 1 missing".
export function countWords(live: number, missing: number, noun: string): string {
  const w = nounWords(noun);
  const head = `${live} ${live === 1 ? w.one : w.many} live`;
  return missing > 0 ? `${head}, ${missing} missing` : head;
}

// removeWords is the remove action's words: the button's label and its
// confirm. Removing takes the row out of this list (the API's soft DELETE,
// scoped to the list's table reads); its history stays, and a read that
// reports it brings it back.
export function removeWords(noun: string, instance: string, reporter: string) {
  const w = nounWords(noun);
  return {
    label: `Remove ${w.one} ${instance}`,
    title: `Remove ${w.one} ${instance} from the list?`,
    body: `Its history stays, and it returns if ${reporter} reports it again. Any alarm held on it clears.`,
    confirm: "Remove",
  };
}

// tableLabel is a table's label (its eyebrow): its one key's label, or its rows' plural
// noun ("Ports") when it has several columns.
export function tableLabel(g: Pick<InstanceGroup, "keys" | "noun">): string {
  if (g.keys.length === 1) return entityLabel({ name: g.keys[0].key, label: g.keys[0].label });
  return nounWords(g.noun).titleMany;
}
