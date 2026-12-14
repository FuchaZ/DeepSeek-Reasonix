// @vitest-environment jsdom
import "./testkit";
import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { SubagentRun } from "../port/subagent";
import type { RuntimeView } from "../port/hub";
import { useOpenSubagent } from "./useOpenSubagent";
import type { PaneReport } from "./panetypes";

const run: SubagentRun = { ref: "sa_1", name: "review", kind: "task", model: "", state: "completed", startedAt: 1, updatedAt: 2 };

function harness(runtimes: RuntimeView[]) {
  const reports = { current: {} as Record<string, PaneReport> };
  const openPane = vi.fn().mockResolvedValue({ id: "fresh" });
  const focus = vi.fn();
  const fail = vi.fn();
  const view = renderHook(() => useOpenSubagent({ runtimes, reports, openPane, focus, fail }));
  return { ...view, openPane, focus, fail, reports };
}

it("opens an already-running parent pane and hands it the run", async () => {
  const pane = harness([{ id: "p1", base: "", root: "/w", name: "w", sessionPath: "/sessions/parent.jsonl" }]);
  act(() => pane.result.current.openSubagent("/sessions/parent.jsonl", run));
  await vi.waitFor(() => expect(pane.result.current.runRequests.p1).toEqual({ ref: "sa_1", name: "review", n: 1 }));
  expect(pane.openPane).not.toHaveBeenCalled();
  expect(pane.focus).toHaveBeenCalledWith("p1");
});

it("opens a closed parent first and waits for its runtime id", async () => {
  const pane = harness([]);
  act(() => pane.result.current.openSubagent("/sessions/parent.jsonl", run));
  await vi.waitFor(() => expect(pane.openPane).toHaveBeenCalledWith({ sessionPath: "/sessions/parent.jsonl" }));
  await vi.waitFor(() => expect(pane.result.current.runRequests.fresh).toEqual({ ref: "sa_1", name: "review", n: 1 }));
  expect(pane.focus).toHaveBeenCalledWith("fresh");
});

it("bumps the serial when the same run is asked for again", async () => {
  const pane = harness([{ id: "p1", base: "", root: "/w", name: "w", sessionPath: "/sessions/parent.jsonl" }]);
  act(() => pane.result.current.openSubagent("/sessions/parent.jsonl", run));
  await vi.waitFor(() => expect(pane.result.current.runRequests.p1?.n).toBe(1));
  act(() => pane.result.current.openSubagent("/sessions/parent.jsonl", run));
  await vi.waitFor(() => expect(pane.result.current.runRequests.p1?.n).toBe(2));
});
