import { useSyncExternalStore } from "react";

const KEY = "rx-subagent-folds";
const listeners = new Set<() => void>();

let snapshot = new Set<string>();
let lastRaw: string | null = null;
let primed = false;

function readStore(): string | null {
  try {
    return localStorage.getItem(KEY);
  } catch {
    return null;
  }
}

function rebuild(raw: string | null) {
  const next = new Set<string>();
  try {
    const saved: unknown = JSON.parse(raw ?? "[]");
    if (Array.isArray(saved)) for (const path of saved) if (typeof path === "string") next.add(path);
  } catch {
    /* an unreadable store reads as folded */
  }
  snapshot = next;
  lastRaw = raw;
  primed = true;
}

/** The conversations whose sub-agent rows are open. A missing or unreadable
 *  store reads as folded, which is what a new parent row starts as. */
export function subagentFolds(): Set<string> {
  const raw = readStore();
  if (!primed || raw !== lastRaw) rebuild(raw);
  return snapshot;
}

export function onSubagentFoldsChange(fn: () => void): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function setSubagentFold(path: string, open: boolean): void {
  const next = new Set(subagentFolds());
  if (open) next.add(path);
  else next.delete(path);
  snapshot = next;
  let raw: string | null = null;
  try {
    raw = JSON.stringify([...next]);
    localStorage.setItem(KEY, raw);
  } catch {
    /* a private window keeps the shape for this session only */
  }
  lastRaw = raw;
  primed = true;
  listeners.forEach((fn) => fn());
}

export function useSubagentFold(path: string): boolean {
  const folds = useSyncExternalStore(onSubagentFoldsChange, subagentFolds, subagentFolds);
  return folds.has(path);
}
