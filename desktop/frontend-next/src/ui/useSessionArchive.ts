import { useCallback } from "react";
import type { HubPort } from "../port/hub";
import { clearDraftForSession } from "./drafts";

/** Archiving changes catalog visibility, not data. An idle pane on the session
 *  closes first; one batch closes its panes together and re-reads the tree once
 *  at the end, so selecting fifty rows is one request instead of fifty. */
export function useSessionArchive(
  hub: Pick<HubPort, "archiveSession" | "archiveSessions">,
  closePanes: (ids: string[]) => Promise<void>,
  reloadTree: () => Promise<void>,
  unpin: (path: string) => void,
) {
  const archiveSession = useCallback(
    async (path: string, archived: boolean, runtimeId?: string) => {
      if (runtimeId) await closePanes([runtimeId]);
      await hub.archiveSession(path, archived);
      if (archived) {
        clearDraftForSession("", path);
        unpin(path);
      }
      await reloadTree();
    },
    [closePanes, hub, reloadTree, unpin],
  );
  const archiveSessions = useCallback(
    async (paths: string[], archived: boolean, runtimeIds: string[]): Promise<string[]> => {
      if (runtimeIds.length > 0) await closePanes(runtimeIds);
      const result = await hub.archiveSessions(paths, archived);
      const failed = new Set((result.failed ?? []).map((row) => row.path));
      if (archived) {
        for (const path of paths) {
          if (failed.has(path)) continue;
          clearDraftForSession("", path);
          unpin(path);
        }
      }
      await reloadTree();
      return [...failed];
    },
    [closePanes, hub, reloadTree, unpin],
  );
  return { archiveSession, archiveSessions };
}
