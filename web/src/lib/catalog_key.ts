// A catalog row's address (ADR-0318, #1434): every catalog route reads a key
// in one namespace, /<collection>/{namespace}/{key}, so the console carries
// the row's namespace beside its name or id wherever it addresses one.
export type CatalogNameRef = { namespace: string; name: string };
export type CatalogIdRef = { namespace: string; id: string };

// The two namespaces a bare name walks, in order: the operator's rows shadow
// the platform's shipped ones of the same name (the search path, #1432).
export const SEARCH_PATH = ["local", "builtin"] as const;

// catalogAddress renders a row's key as an operator reads and types it:
// namespace/key, builtin for the platform's shipped rows, local for the operator's.
// The CLI takes the same form, so a copied address is a working argument.
export const catalogAddress = (row: CatalogNameRef): string => `${row.namespace}/${row.name}`;

type Addressable = { namespace: string; name: string; id?: string };

// findCatalogRow reads a console address the way the API reads a route's key
// pair: "ns/key" names exactly the row of that namespace whose name (or uuid)
// is key; a bare key is a uuid, else a name read along the search path, the
// operator's local row before the platform's builtin one. A blade opened from a
// list carries the row's full address, so a shipped row an operator's row
// shadows opens as itself; a link that names only the bare key (a cross-link
// from another page) reaches the row that name means.
export function findCatalogRow<T extends Addressable>(rows: readonly T[] | undefined, address: string): T | undefined {
  if (!rows || !address) return undefined;
  const slash = address.indexOf("/");
  if (slash >= 0) {
    const ns = address.slice(0, slash);
    const key = address.slice(slash + 1);
    return rows.find((r) => r.namespace === ns && (r.name === key || r.id === key));
  }
  const byId = rows.find((r) => r.id === address);
  if (byId) return byId;
  for (const ns of SEARCH_PATH) {
    const hit = rows.find((r) => r.namespace === ns && r.name === address);
    if (hit) return hit;
  }
  return undefined;
}
