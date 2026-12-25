// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useClosePanes } from "./useClosePanes";

afterEach(cleanup);

it("closes panes in order and can refresh the pane list without reading the tree", async () => {
  const order: string[] = [];
  const hub = { close: vi.fn(async (id: string) => { order.push(`close:${id}`); }) };
  const reload = vi.fn(async (refreshTree?: boolean) => { order.push(`reload:${refreshTree}`); });
  const closed = vi.fn((ids: string[]) => { order.push(`closed:${ids.join(",")}`); });
  const { result } = renderHook(() => useClosePanes(hub, reload, closed));

  await act(async () => { await result.current(["a", "b"], false); });
  expect(order).toEqual(["close:a", "close:b", "closed:a,b", "reload:false"]);

  await act(async () => { await result.current(["c"]); });
  expect(reload).toHaveBeenLastCalledWith(true);
});
