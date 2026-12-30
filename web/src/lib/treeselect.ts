// The pure core behind TreeSelect: turn a flat parent_id list into the ordered,
// depth-tagged sequence a hierarchical <select> renders. Pre-order DFS so a node
// is immediately followed by its descendants; siblings sort by rank (a soft tier
// signal like a location_type rank) then label. Kept pure (no DOM, no I/O) so the
// ordering and nesting are unit-testable on their own.

export interface TreeNode {
  id: string;
  value: string;
  label: string;
  parentId?: string | null;
  // Optional sibling sort key; lower sorts first. Absent ranks sort as 0.
  rank?: number;
  // Shown in its place in the tree but not choosable: a node a caller may not
  // pick still carries the nesting of the nodes beneath it.
  disabled?: boolean;
  // For a list that can be searched: another word to match, what the node is
  // inside, and what sets it apart from others with the same label.
  alias?: string;
  under?: string;
  tell?: string;
}

export interface FlatOption {
  value: string;
  label: string;
  depth: number;
  // The labels of the nodes above this one, root first (empty at a root): the
  // placement a picker shows beside a closed selection, where the depth the
  // open list draws is not on screen.
  ancestors: string[];
  disabled?: boolean;
}

// pathTo returns the labels from the root down to and including the given node,
// which is the placement CONTEXT a create form shows beside a name field: names
// are unique within a placement now, so an operator has to see which placement
// they are naming inside of.
//
// It walks by id (parentId), not by label, and it is bounded: a cycle a bad
// payload could describe stops the walk instead of hanging the console. An id
// the set does not contain is an empty path, which every caller renders as "the
// chosen one" rather than as "no placement".
export function pathTo(nodes: TreeNode[], id: string): string[] {
  return pathsIn(nodes)(id);
}

// pathsIn is pathTo for a caller that asks about many nodes of one set: the set
// is indexed once, not once per question.
export function pathsIn(nodes: TreeNode[]): (id: string) => string[] {
  const byId = new Map(nodes.map((n) => [n.id, n] as const));
  return (id) => {
    const out: string[] = [];
    const seen = new Set<string>();
    let cur = byId.get(id);
    while (cur && !seen.has(cur.id)) {
      seen.add(cur.id);
      out.unshift(cur.label);
      cur = cur.parentId ? byId.get(cur.parentId) : undefined;
    }
    return out;
  };
}

const bySibling = (a: TreeNode, b: TreeNode): number =>
  (a.rank ?? 0) - (b.rank ?? 0) || a.label.localeCompare(b.label);

// flattenTree returns the nodes in pre-order with their depth. A node whose
// parentId is absent or points outside the set is a root. excludeSubtreeOf drops
// that node and everything beneath it (so an edited node cannot be reparented
// under itself or a descendant).
export function flattenTree(nodes: TreeNode[], excludeSubtreeOf?: string): FlatOption[] {
  const ids = new Set(nodes.map((n) => n.id));
  const children = new Map<string | null, TreeNode[]>();
  for (const n of nodes) {
    const key = n.parentId && ids.has(n.parentId) ? n.parentId : null;
    (children.get(key) ?? children.set(key, []).get(key)!).push(n);
  }
  for (const list of children.values()) list.sort(bySibling);

  const out: FlatOption[] = [];
  const walk = (key: string | null, depth: number, ancestors: string[]) => {
    for (const n of children.get(key) ?? []) {
      if (n.id === excludeSubtreeOf) continue;
      out.push({ value: n.value, label: n.label, depth, ancestors, ...(n.disabled ? { disabled: true } : {}) });
      walk(n.id, depth + 1, [...ancestors, n.label]);
    }
  };
  walk(null, 0, []);
  return out;
}
