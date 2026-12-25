import { useCallback, useMemo, useRef, useState } from "react";
import type { HubPort, TreeWorkspace } from "../port/hub";
import { singleFlight } from "./singleflight";
import type { TreeView, useTreeWindow } from "./treewindow";

export interface TreeOverlay {
  showWorkspace(workspace: TreeWorkspace): void;
  hideWorkspace(root: string): () => void;
  hideSession(path: string): () => void;
}

interface Timed {
  since: number;
  token: number;
}

interface TreeClaims {
  added: (Timed & { workspace: TreeWorkspace })[];
  workspaces: Map<string, Timed>;
  sessions: Map<string, Timed>;
}

const NO_CLAIMS: TreeClaims = { added: [], workspaces: new Map(), sessions: new Map() };

const hasWorkspace = (rows: TreeWorkspace[], root: string) =>
  rows.some((workspace) => workspace.root === root || workspace.workspaceRoots?.includes(root));

const hasSession = (rows: TreeWorkspace[], path: string) =>
  rows.some((workspace) => workspace.sessions.some((session) =>
    session.path === path || session.copies?.some((copy) => copy.path === path)));

function settleClaims(current: TreeClaims, read: number, rows: TreeWorkspace[]): TreeClaims {
  const added = current.added.filter((entry) => entry.since >= read || !hasWorkspace(rows, entry.workspace.root));
  const workspaces = new Map([...current.workspaces].filter(([root, entry]) => entry.since >= read || hasWorkspace(rows, root)));
  const sessions = new Map([...current.sessions].filter(([path, entry]) => entry.since >= read || hasSession(rows, path)));
  if (added.length === current.added.length && workspaces.size === current.workspaces.size && sessions.size === current.sessions.size) return current;
  return { added, workspaces, sessions };
}

function projectTree(rows: TreeWorkspace[], claims: TreeClaims): TreeWorkspace[] {
  const shown = rows
    .filter((workspace) => !claims.workspaces.has(workspace.root))
    .map((workspace) => {
      if (!workspace.sessions.some((session) => claims.sessions.has(session.path))) return workspace;
      const sessions = workspace.sessions.filter((session) => !claims.sessions.has(session.path));
      const removed = workspace.sessions.length - sessions.length;
      const removedArchived = workspace.sessions.reduce((count, session) =>
        count + (claims.sessions.has(session.path) && session.archived ? 1 : 0), 0);
      return {
        ...workspace,
        sessions,
        ...(workspace.total === undefined ? {} : { total: Math.max(0, workspace.total - removed) }),
        ...(workspace.archived === undefined || removedArchived === 0 ? {} : { archived: Math.max(0, workspace.archived - removedArchived) }),
      };
    });
  const staged = claims.added
    .filter((entry) => !claims.workspaces.has(entry.workspace.root) && !hasWorkspace(rows, entry.workspace.root))
    .map((entry) => ({
      ...entry.workspace,
      sessions: entry.workspace.sessions.filter((session) => !claims.sessions.has(session.path)),
    }));
  return staged.length === 0 ? shown : [...staged, ...shown];
}

/** The machine's folders and sessions as the kernel last answered. Reloads
 *  overlap into one request in flight; a retry starts a fresh one that no
 *  earlier request can hold up, and an answer that arrives after a newer
 *  request began is dropped rather than written over the newer one. */
export function useTreeRead(hub: Pick<HubPort, "tree">, window: Pick<ReturnType<typeof useTreeWindow>, "current">) {
  const [tree, setTree] = useState<TreeWorkspace[]>([]);
  const [claims, setClaims] = useState<TreeClaims>(NO_CLAIMS);
  // An empty tree before the first read settles is an unread one, not a
  // machine with no folders; only the kernel's answer can say the latter.
  const [treeRead, setTreeRead] = useState(false);
  // The view the rows in hand answer. A different view being asked for leaves
  // them describing the last one until its own answer arrives.
  const [answered, setAnswered] = useState<TreeView | null>(null);
  const newest = useRef(0);
  const claimed = useRef(0);
  const make = useCallback((retryMetadata = false) => singleFlight(async () => {
    const mine = ++newest.current;
    try {
      const asked = { ...window.current(), ...(retryMetadata ? { retryMetadata: true } : {}) };
      retryMetadata = false;
      const rows = await hub.tree(asked);
      if (mine === newest.current) {
        setTree(rows);
        setClaims((current) => settleClaims(current, mine, rows));
        setAnswered({ scope: asked.scope ?? "", q: asked.q ?? "" });
      }
    } finally {
      if (mine === newest.current) setTreeRead(true);
    }
  }), [hub, window]);
  const lane = useMemo(() => ({ run: make() }), [make]);
  const readTree = useCallback(() => lane.run(), [lane]);
  const reloadTree = useCallback(() => readTree().catch(() => {}), [readTree]);
  const retryTree = useCallback(() => {
    lane.run = make(true);
    return reloadTree();
  }, [lane, make, reloadTree]);

  const showWorkspace = useCallback((workspace: TreeWorkspace) => {
    const entry = { workspace, since: newest.current, token: ++claimed.current };
    setClaims((current) => {
      const workspaces = new Map(current.workspaces);
      workspaces.delete(workspace.root);
      return {
        ...current,
        added: [entry, ...current.added.filter((row) => row.workspace.root !== workspace.root)],
        workspaces,
      };
    });
  }, []);

  const hideWorkspace = useCallback((root: string) => {
    const entry = { since: newest.current, token: ++claimed.current };
    setClaims((current) => {
      const workspaces = new Map(current.workspaces);
      workspaces.set(root, entry);
      return { ...current, added: current.added.filter((row) => row.workspace.root !== root), workspaces };
    });
    return () => setClaims((current) => {
      if (current.workspaces.get(root)?.token !== entry.token) return current;
      const workspaces = new Map(current.workspaces);
      workspaces.delete(root);
      return { ...current, workspaces };
    });
  }, []);

  const hideSession = useCallback((path: string) => {
    const entry = { since: newest.current, token: ++claimed.current };
    setClaims((current) => {
      const sessions = new Map(current.sessions);
      sessions.set(path, entry);
      return { ...current, sessions };
    });
    return () => setClaims((current) => {
      if (current.sessions.get(path)?.token !== entry.token) return current;
      const sessions = new Map(current.sessions);
      sessions.delete(path);
      return { ...current, sessions };
    });
  }, []);

  const shown = useMemo(() => projectTree(tree, claims), [tree, claims]);
  return { tree: shown, treeRead, answered, readTree, reloadTree, retryTree, showWorkspace, hideWorkspace, hideSession };
}
