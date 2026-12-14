import { useCallback, useRef, useState } from "react";
import type { RuntimeView } from "../port/hub";
import type { SubagentRun } from "../port/subagent";
import type { AgentRunRequest, PaneReport } from "./panetypes";

/** Opens a conversation's sub-agent run in that conversation's pane. The run
 *  is a read-only workbench tab, so a closed parent opens first and the request
 *  waits on its runtime id; an open one is focused and takes it immediately. */
export function useOpenSubagent({ runtimes, reports, openPane, focus, fail }: {
  runtimes: RuntimeView[];
  reports: { current: Record<string, PaneReport> };
  openPane: (req: { root?: string; sessionPath?: string }) => Promise<{ id: string } | undefined>;
  focus: (id: string) => void;
  fail: (e: unknown) => void;
}) {
  const [runRequests, setRunRequests] = useState<Record<string, AgentRunRequest>>({});
  const seq = useRef(0);
  const openSubagent = useCallback(
    (parent: string, run: SubagentRun) => {
      void (async () => {
        const held = runtimes.find((rt) => rt.sessionPath === parent || reports.current[rt.id]?.status?.sessionPath === parent);
        const placed = held ? { id: held.id } : await openPane({ sessionPath: parent });
        if (!placed) return;
        focus(placed.id);
        const n = ++seq.current;
        setRunRequests((prev) => ({ ...prev, [placed.id]: { ref: run.ref, name: run.name, n } }));
      })().catch(fail);
    },
    [runtimes, reports, openPane, focus, fail],
  );
  return { openSubagent, runRequests };
}
