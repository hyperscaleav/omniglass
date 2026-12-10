import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";

// CatalogKey renders a catalog row's key as its address, namespace/key
// (ADR-0318, #1434): builtin for the platform's shipped row, local for the
// operator's. The namespace is quieter than the key because the key is what an
// operator scans for, but it is always there, since a shipped row and the
// operator's row that shadows it share a name and differ only by it. The whole
// string is one selection, so a copied address is a working CLI argument.
// oneLine keeps a long address on one line, cut at the end with the whole of
// it a hover or focus away, where a narrow field would break it mid-token.
export default function CatalogKey(p: { namespace: string; name: string; class?: string; oneLine?: boolean }): JSX.Element {
  if (p.oneLine) {
    return (
      <Tooltip as="span" tabIndex={0} class="block min-w-0 truncate" content={`${p.namespace}/${p.name}`}>
        <CatalogKey namespace={p.namespace} name={p.name} class={p.class} />
      </Tooltip>
    );
  }
  return (
    <span class={`font-data ${p.class ?? ""}`} data-catalog-key={`${p.namespace}/${p.name}`}>
      <span class="text-faint">{p.namespace}/</span>
      {p.name}
    </span>
  );
}
