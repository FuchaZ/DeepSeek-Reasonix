// @vitest-environment jsdom
import "./testkit";
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useTreeRefresh } from "./useTreeRefresh";

afterEach(() => { cleanup(); vi.useRealTimers(); });

function harness() {
  let notify: (() => void) | undefined;
  const hub = { onTreeChanged: (fn: () => void) => { notify = fn; return () => {}; } };
  const refresh = vi.fn();
  renderHook(() => useTreeRefresh(hub, refresh));
  return { notify: () => notify?.(), refresh };
}

it("coalesces a burst of tree writes into one refresh", () => {
  vi.useFakeTimers();
  const h = harness();
  act(() => {
    h.notify();
    h.notify();
    h.notify();
  });
  act(() => { vi.advanceTimersByTime(149); });
  expect(h.refresh).not.toHaveBeenCalled();
  act(() => { vi.advanceTimersByTime(1); });
  expect(h.refresh).toHaveBeenCalledTimes(1);
  act(() => { vi.advanceTimersByTime(500); });
  expect(h.refresh).toHaveBeenCalledTimes(1);
});

it("runs a later burst as its own refresh", () => {
  vi.useFakeTimers();
  const h = harness();
  act(() => { h.notify(); });
  act(() => { vi.advanceTimersByTime(150); });
  expect(h.refresh).toHaveBeenCalledTimes(1);
  act(() => { h.notify(); });
  act(() => { vi.advanceTimersByTime(150); });
  expect(h.refresh).toHaveBeenCalledTimes(2);
});
