// The opened locations in Explore's address (#3893): ?expanded=<code>,<code>. A
// code is the last 12 characters of a location's uuid (the random part of a
// uuidv7), so the address stays short.

export const EXPANDED_PARAM = "expanded";

// A reload sends the address to the server, and a proxy in front of it may
// refuse a long one. Past this many locations the address leaves them out, and
// this browser's own memory still restores them.
export const EXPANDED_LIMIT = 200;

const code = (id: string) => id.slice(-12);

export function expandedParam(open: Set<string>): string | undefined {
  if (open.size === 0 || open.size > EXPANDED_LIMIT) return undefined;
  return [...open].map(code).join(",");
}

export function expandedFromParam(param: string, ids: Iterable<string>): Set<string> {
  const codes = new Set(param.split(","));
  return new Set([...ids].filter((id) => codes.has(code(id))));
}
