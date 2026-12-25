import type { TreeSession } from "../port/hub";

/** One row of a project's sidebar list, with the conversations it opened
 *  nested under it. */
export interface NestedSession {
  session: TreeSession;
  kids: NestedSession[];
}

/** Orders one project's rows so a dispatched conversation follows the session
 *  that opened it, nested under it. A parent outside this view leaves the child
 *  at the top level, which is where a row whose owner is gone belongs. A cycle
 *  is broken by the second pass: nothing that follows a parent may disappear. */
export function nestedSessions(rows: TreeSession[]): NestedSession[] {
  const present = new Set(rows.map((row) => row.path));
  const kids = new Map<string, TreeSession[]>();
  const tops: TreeSession[] = [];
  for (const row of rows) {
    if (!row.pinned && row.dispatchedFrom && row.dispatchedFrom !== row.path && present.has(row.dispatchedFrom)) {
      const held = kids.get(row.dispatchedFrom) ?? [];
      held.push(row);
      kids.set(row.dispatchedFrom, held);
    } else {
      tops.push(row);
    }
  }
  const out: NestedSession[] = [];
  const seen = new Set<string>();
  const build = (row: TreeSession): NestedSession | null => {
    if (seen.has(row.path)) return null;
    seen.add(row.path);
    const node: NestedSession = { session: row, kids: [] };
    for (const kid of kids.get(row.path) ?? []) {
      const child = build(kid);
      if (child) node.kids.push(child);
    }
    return node;
  };
  for (const row of tops) {
    const node = build(row);
    if (node) out.push(node);
  }
  for (const row of rows) {
    if (seen.has(row.path)) continue;
    const node = build(row);
    if (node) out.push(node);
  }
  return out;
}
