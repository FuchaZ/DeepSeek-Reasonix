import { useCallback } from "react";
import type { HubPort } from "../port/hub";

/** Closes panes in order and then re-reads the runtime list. Awaitable because
 *  a delete must wait for the runtime's lease to drop; batched because the
 *  re-read behind it walks every session on disk. */
export function useClosePanes(hub: Pick<HubPort, "close">, reload: () => Promise<void>, onClosed?: (ids: string[]) => void) {
  return useCallback(
    async (ids: string[]) => {
      const closed: string[] = [];
      try {
        for (const id of ids) {
          await hub.close(id);
          closed.push(id);
        }
      } finally {
        if (closed.length > 0) onClosed?.(closed);
      }
      await reload();
    },
    [hub, reload, onClosed],
  );
}
