// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import "./testkit";
import { Workspaces } from "./Workspaces";
import { RailSearch } from "./railsearch";
import type { TreeSession, TreeWorkspace } from "../port/hub";

afterEach(() => { cleanup(); vi.useRealTimers(); });

function draw(session: TreeSession, run?: string, liveRuntimes?: { id: string; sessionPath?: string }[]) {
  vi.useFakeTimers({ toFake: ["Date"], now: NOON });
  const tree: TreeWorkspace[] = [{ root: "/a", name: "alpha", remembered: true, sessions: [session] }];
  const runtimeId = liveRuntimes ? liveRuntimes[0]?.id : session.runtimeId;
  render(<RailSearch><Workspaces
    hub={{} as never} tree={tree} treeRead runtimes={(liveRuntimes ?? (session.runtimeId ? [{ id: session.runtimeId, base: "", root: "/a", name: "alpha", sessionPath: session.path }] : [])) as never} active="" folded={new Set()} onFold={() => {}} reload={vi.fn().mockResolvedValue(undefined)}
    onOpen={vi.fn().mockResolvedValue(undefined)} onFocus={() => {}} onClose={vi.fn().mockResolvedValue(undefined)}
    liveIds={() => []} runs={run && runtimeId ? { [runtimeId]: { run } } as never : {}} scope="all" onArchive={vi.fn()} onRename={() => {}} onError={vi.fn()}
    adder={{ add: () => {}, close: () => {}, at: null } as never}
  /></RailSearch>);
  return within(screen.getByRole("treeitem", { name: /plan/ }));
}

const NOON = new Date(2026, 5, 15, 12, 0, 0).getTime();
const base = { path: "/a/s/one.jsonl", name: "one", title: "plan", lastActiveAt: NOON - 3600_000 } as TreeSession;

it("says 运行中 in place of the time while the conversation runs", () => {
  const row = draw({ ...base, runtimeId: "r1" }, "running");
  expect(row.getByText("运行中").getAttribute("data-run")).toBe("running");
  expect(row.queryByText(/小时|分钟|昨天/)).toBeNull();
});

it("says 等你确认 when the conversation is waiting on the person", () => {
  const row = draw({ ...base, runtimeId: "r1" }, "halt");
  expect(row.getByText("等你确认").getAttribute("data-run")).toBe("halt");
});

it("keeps the time for a conversation that is not running", () => {
  const row = draw(base);
  expect(row.queryByText("运行中")).toBeNull();
  expect(row.queryByText("等你确认")).toBeNull();
  expect(row.getByText(/前|小时|分钟/)).toBeTruthy();
});

it("reads the live pane holding the conversation even before the tree names its runtime", () => {
  draw({ ...base, runtimeId: undefined }, "running", [{ id: "r9", sessionPath: base.path }]);
  const item = screen.getByRole("treeitem", { name: /plan/ });
  expect(item.getAttribute("data-run")).toBe("running");
  expect(item.hasAttribute("data-live")).toBe(true);
});

it("drops the run state once the pane is gone, even while the tree still names it", () => {
  draw({ ...base, runtimeId: "r1" }, "done", []);
  const item = screen.getByRole("treeitem", { name: /plan/ });
  expect(item.getAttribute("data-run")).toBeNull();
  expect(item.hasAttribute("data-live")).toBe(false);
});

it("marks a completed conversation with its own state", () => {
  draw({ ...base, runtimeId: "r1" }, "done");
  expect(screen.getByRole("treeitem", { name: /plan/ }).getAttribute("data-run")).toBe("done");
});
