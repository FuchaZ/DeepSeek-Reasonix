import { useEffect, useRef } from "react";
import type { HubPort } from "../port/hub";
import { watchTreeWake } from "./treewake";

/** Re-reads the window after a tree write, once per burst. A batch closes and
 *  mutates several panes in a row; each write notifies, and a refresh per
 *  notice made a fifty-row action fifty sidebar reads. */
export function useTreeRefresh(hub: Pick<HubPort, "onTreeChanged">, refresh: () => void) {
  const held = useRef(refresh);
  held.current = refresh;
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const wake = () => {
      if (timer !== undefined) return;
      timer = setTimeout(() => {
        timer = undefined;
        held.current();
      }, 150);
    };
    const stop = hub.onTreeChanged?.(wake);
    const stopWake = watchTreeWake(wake);
    return () => {
      stop?.();
      stopWake();
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [hub]);
}
