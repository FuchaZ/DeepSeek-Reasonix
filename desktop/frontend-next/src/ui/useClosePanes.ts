import { useCallback } from "react";
import type { HubPort } from "../port/hub";

/** Closes panes in order and re-reads runtimes. A delete passes
 *  refreshTree=false because its following mutation owns the tree read, while
 *  the runtime lease still has to drop first. */
export function useClosePanes(hub: Pick<HubPort, "close">, reload: (refreshTree?: boolean) => Promise<void>, onClosed?: (ids: string[]) => void) {
  return useCallback(
    async (ids: string[], refreshTree = true) => {
      const closed: string[] = [];
      try {
        for (const id of ids) {
          await hub.close(id);
          closed.push(id);
        }
      } finally {
        if (closed.length > 0) onClosed?.(closed);
      }
      await reload(refreshTree);
    },
    [hub, reload, onClosed],
  );
}
