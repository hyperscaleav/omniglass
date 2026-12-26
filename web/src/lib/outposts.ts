import { entityLabel } from "./entities";
import { api } from "../api/client";
import type { FleetAboveBody } from "../api/api.gen";
import type { HistoryLost } from "./delete_warning";
import type { FilterKey } from "./predicate";
import { query } from "@solidjs/router";

// The outposts data layer: thin typed wrappers over the generated client, so the
// Outposts page stays declarative and unit-testable against a mocked fetch. Shapes
// follow the OpenAPI (see api/outposts.go, OutpostBody / EnrollOutputBody). The list and
// detail carry no secret; the ONLY secret this layer touches is the enrollment
// token from :enroll, which is returned to the caller and never cached or logged.
export type Outpost = {
  name: string;
  label?: string;
  description?: string;
  location?: string;
  // Every location above it, the one it sits in last (lib/location_path).
  above?: FleetAboveBody[] | null;
  enrolled: boolean;
  enrolled_at?: string;
  last_heartbeat_at?: string;
  // The release its last heartbeat named, and why the server sends it no work
  // when that is not the server's own (#3403).
  release_version?: string;
  release_refusal?: string;
  // It works with the server but runs another patch of it: a warning only.
  release_mismatch?: boolean;
  // The release to upgrade it to, and the page to get it from (a tagged
  // release only), when it is out of date.
  server_release?: string;
  server_release_url?: string;
  // Batches the server dropped because no task owned them (#1200), and when the
  // last one arrived.
  orphaned_batches?: number;
  last_orphaned_at?: string;
  // The resolved effective tags (its direct bindings plus propagating globals),
  // mapped from the API `effective_tags` so the row satisfies the shared tag-facet
  // and TagPills contract, exactly as the component row does.
  tags: Record<string, string>;
};

// SERVER_PIN is the outpost select's value for "the server collects this"
// (#3513). It is a picker value only, never an outpost name: every consumer
// turns it into the request's own field with outpostPlacement at its commit.
export const SERVER_PIN = "@server";

// outpostPlacement is the request fields for an outpost select's value: the
// outpost's name, or the server pin, or nothing for a blank.
export function outpostPlacement(value: string): { outpost?: string; pinned_to_server?: true } {
  if (value === SERVER_PIN) return { pinned_to_server: true };
  return value ? { outpost: value } : {};
}

// outpostLabel is the outpost's human label: its label, falling back to the
// name (the key/fleet address) when unset. Used as the blade title and the list
// row label, mirroring how component/system/location present name vs label.
// outpostLabel is entityLabel, kept as a named export because the outpost columns and
// blade title read better with it. The rule itself lives in one place.
export function outpostLabel(n: Outpost): string {
  return entityLabel(n);
}

// releaseNotice is what an outpost that needs an upgrade shows (#3403): both versions, what
// the server does, and what the outpost does until they work together.
export function releaseNotice(n: Outpost): string {
  const runs = n.release_version ?? "an older version";
  const server = n.server_release ?? "version";
  return `This outpost runs ${runs}, which does not work with the server's ${server}. The server will not accept its data until they run compatible versions. Until then, the outpost keeps collecting and holds the data.`;
}

// mismatchNotice is what an outpost a patch apart from the server shows: it
// still works, so this is a nudge, not an alarm.
export function mismatchNotice(n: Outpost): string {
  return `This outpost runs ${n.release_version ?? "another version"} and the server runs ${n.server_release ?? "another"}. They still work together. Put both on the same version when you can.`;
}

// UPGRADE_DOC is the docs section on updating the server and its outposts.
export const UPGRADE_DOC = "https://docs.omniglass.hyperscaleav.com/deployment/production/#upgrades-and-rollback";

// The once-shown enrollment token exchange result. It is deliberately NOT stored
// in the query cache: enrollOutpost returns it to the caller, which reveals it once
// and drops it.
export type EnrollOutput = { name: string; token: string };

export const outpostsQuery = query(listOutposts, "outposts");

export async function listOutposts(): Promise<Outpost[]> {
  const { data, error } = await api.GET("/outposts");
  if (error) throw error;
  return (data?.outposts ?? []).map((n) => ({ ...n, tags: n.effective_tags ?? {} })) as Outpost[];
}

// One outpost's read, for a surface that needs an outpost or two rather than the
// fleet's list (a component's Collection card, #934).
export async function getOutpost(name: string): Promise<Outpost> {
  const { data, error } = await api.GET("/outposts/{name}", { params: { path: { name } } });
  if (error) throw error;
  return { ...data, tags: data?.effective_tags ?? {} } as Outpost;
}

export const outpostQuery = query(getOutpost, "outpost");

export type CreateOutpost = { name: string; label?: string; description?: string; location?: string };

export async function createOutpost(body: CreateOutpost): Promise<Outpost> {
  const { data, error } = await api.POST("/outposts", { body });
  if (error) throw error;
  return data as Outpost;
}

// The outpost update patch: only the mutable fields (name is the immutable key). A
// field left undefined is unchanged; location set to "" clears the placement.
export type OutpostPatch = { label?: string; description?: string; location?: string };

export async function updateOutpost(name: string, body: OutpostPatch): Promise<Outpost> {
  const { data, error } = await api.PATCH("/outposts/{name}", { params: { path: { name } }, body });
  if (error) throw error;
  return data as Outpost;
}

// previewDeleteOutpost is previewDeleteComponent for an outpost, whose platform
// component goes with it.
export async function previewDeleteOutpost(name: string): Promise<HistoryLost> {
  const { data, error } = await api.GET("/outposts/{name}:previewDelete", { params: { path: { name } } });
  if (error) throw error;
  return data!;
}

export async function deleteOutpost(name: string): Promise<void> {
  const { error } = await api.DELETE("/outposts/{name}", { params: { path: { name } } });
  if (error) throw error;
}

// enrollOutpost mints (or re-mints) the outpost's enrollment token and returns it ONCE.
// The token is a secret: the server stores only its hash and never logs it, and
// this wrapper hands it straight back without caching it. The caller reveals it in
// the show-once modal and clears it on close.
export async function enrollOutpost(name: string): Promise<EnrollOutput> {
  const { data, error } = await api.POST("/outposts/{name}:enroll", { params: { path: { name } } });
  if (error) throw error;
  return data as EnrollOutput;
}

// The outpost liveness window mirrors the seeded outpost-silent rule (#1707): an outpost
// whose checkin-age passes 90s opens that alarm server-side, so the console pill
// reads down past the same threshold.
export const OUTPOST_DOWN_AFTER_MS = 90_000;

// upgrade-required is an outpost that checks in on a version the server does
// not work with: the server takes none of its data, and the outpost holds it
// until it is upgraded (#3403).
export type OutpostStatus = "up" | "upgrade-required" | "down" | "never";

// outpostStatus derives the liveness pill from last_heartbeat_at against the down
// window: `never` if it has not checked in, `up` within the window, `down` once
// stale. Pure (now is injectable) so it derives client-side from a real field, no
// fabricated status. The boundary (exactly the window) still reads up.
export function outpostStatus(n: Outpost, now: number = Date.now()): OutpostStatus {
  if (!n.last_heartbeat_at) return "never";
  const age = now - new Date(n.last_heartbeat_at).getTime();
  if (age > OUTPOST_DOWN_AFTER_MS) return "down";
  return n.release_refusal ? "upgrade-required" : "up";
}

// outpostStatusLabel is how a status reads on a pill: the words, not the key.
export function outpostStatusLabel(s: OutpostStatus): string {
  return s === "upgrade-required" ? "upgrade required" : s;
}

// outpostFilterKeys are the faceted-search fields the shared FilterBar/ListShell
// drives, exactly as the other lists do: name (substring, the default) and status
// (exact, over the derived pill). Matching is client-side over the loaded rows via
// lib/predicate.
export const outpostFilterKeys: FilterKey<Outpost>[] = [
  { key: "name", type: "string", hint: "substring", get: (n) => `${outpostLabel(n)} ${n.name}` },
  { key: "status", type: "string", hint: "exact", get: (n) => outpostStatus(n), values: () => ["down", "never", "up", "upgrade-required"] },
  { key: "location", type: "string", hint: "exact", get: (n) => n.location ?? "", values: (rows) => [...new Set(rows.map((r) => r.location).filter(Boolean) as string[])].sort() },
];
