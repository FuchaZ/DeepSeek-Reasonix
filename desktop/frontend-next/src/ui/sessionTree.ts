import type { TreeSession } from "../port/hub";

/** Orders one project's rows so a dispatched conversation follows the session
 *  that opened it. A parent outside this view leaves the child at the top
 *  level, which is where a row whose owner is gone belongs. A cycle is broken
 *  by the second pass: nothing that follows a parent may disappear. */
export function nestedSessions(rows: TreeSession[]): { session: TreeSession; child: boolean }[] {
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
  const out: { session: TreeSession; child: boolean }[] = [];
  const seen = new Set<string>();
  const add = (row: TreeSession, child: boolean) => {
    if (seen.has(row.path)) return;
    seen.add(row.path);
    out.push({ session: row, child });
    for (const kid of kids.get(row.path) ?? []) add(kid, true);
  };
  for (const row of tops) add(row, false);
  for (const row of rows) if (!seen.has(row.path)) add(row, false);
  return out;
}
