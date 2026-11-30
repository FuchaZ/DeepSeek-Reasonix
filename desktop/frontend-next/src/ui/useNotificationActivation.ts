import { useEffect, useRef } from "react";
import { host, type ActivationTarget } from "../port/host";
import type { HubPort, RuntimeView } from "../port/hub";

interface Deps {
  hub: HubPort;
  /** The panes this page lists, as of the latest render. */
  runtimes: RuntimeView[];
  /** Show one of those panes. */
  focus: (runtime: string) => void;
  /** Open a transcript whose pane is gone. */
  open: (req: { sessionPath: string }) => Promise<unknown>;
  /** Re-read the open panes after the kernel lists one the page has not seen. */
  reread: () => Promise<void>;
  fail: (err: unknown) => void;
  /** Put away whatever covers the conversation: settings, feedback, palette. */
  closeOverlays: () => void;
}

// useNotificationActivation answers a clicked system notification. The shell
// has already brought the window forward; what is left is to show the
// conversation the notification was about rather than the pane last on screen,
// which is whatever the window was left on when it was hidden.
export function useNotificationActivation(deps: Deps) {
  const latest = useRef(deps);
  latest.current = deps;
  useEffect(
    () =>
      host().onActivation((target) => {
        void reveal(target, latest.current);
      }),
    [],
  );
}

function match(panes: RuntimeView[], target: ActivationTarget): RuntimeView | undefined {
  return (
    panes.find((rt) => rt.id === target.runtime) ??
    (target.session ? panes.find((rt) => !rt.host && rt.sessionPath === target.session) : undefined)
  );
}

async function reveal(target: ActivationTarget, deps: Deps) {
  deps.closeOverlays();
  const listed = match(deps.runtimes, target);
  if (listed) {
    deps.focus(listed.id);
    return;
  }
  // The kernel is the authority on what is open: a pane opened after the page
  // last read the list still exists, and the toast named its runtime.
  const open = await deps.hub.runtimes().catch((): RuntimeView[] => []);
  const named = match(open, target);
  if (named) {
    await deps.reread().catch(() => {});
    deps.focus(named.id);
    return;
  }
  if (target.session) void deps.open({ sessionPath: target.session }).catch(deps.fail);
}
