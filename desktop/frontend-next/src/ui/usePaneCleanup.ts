import { useCallback, useEffect, useRef, type Dispatch, type RefObject, type SetStateAction } from "react";
import type { RuntimeView } from "../port/hub";
import type { PaneReport } from "./panetypes";

type Runs = Record<string, { run: string; live: boolean }>;

/** Keeps per-pane state alive only while its runtime is open: a closed pane's
 *  run and report are dropped at once so its sidebar dot cannot outlive it. */
export function usePaneCleanup({ runtimes, reportsRef, setRuns, setRuntimes, setActive }: {
  runtimes: RuntimeView[];
  reportsRef: RefObject<Record<string, PaneReport>>;
  setRuns: Dispatch<SetStateAction<Runs>>;
  setRuntimes: Dispatch<SetStateAction<RuntimeView[]>>;
  setActive: Dispatch<SetStateAction<string>>;
}) {
  const runtimesRef = useRef(runtimes);
  runtimesRef.current = runtimes;

  useEffect(() => {
    const open = new Set(runtimes.map((rt) => rt.id));
    setRuns((prev) => {
      const stale = Object.keys(prev).filter((id) => !open.has(id));
      if (stale.length === 0) return prev;
      const next = { ...prev };
      for (const id of stale) delete next[id];
      return next;
    });
    for (const id of Object.keys(reportsRef.current)) if (!open.has(id)) delete reportsRef.current[id];
  }, [runtimes, reportsRef, setRuns]);

  return useCallback((ids: string[]) => {
    const drop = new Set(ids);
    const rest = runtimesRef.current.filter((rt) => !drop.has(rt.id));
    setRuntimes((cur) => cur.filter((rt) => !drop.has(rt.id)));
    setActive((cur) => (drop.has(cur) ? (rest[0]?.id ?? "") : cur));
    setRuns((prev) => {
      const stale = Object.keys(prev).filter((id) => drop.has(id));
      if (stale.length === 0) return prev;
      const next = { ...prev };
      for (const id of stale) delete next[id];
      return next;
    });
    for (const id of ids) delete reportsRef.current[id];
  }, [reportsRef, setActive, setRuns, setRuntimes]);
}
