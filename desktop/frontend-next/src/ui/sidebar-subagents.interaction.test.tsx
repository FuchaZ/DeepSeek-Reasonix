// @vitest-environment jsdom
import "./testkit";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { Workspaces } from "./Workspaces";
import { RailSearch } from "./railsearch";
import type { TreeSession, TreeWorkspace } from "../port/hub";
import type { SubagentRun } from "../port/subagent";

afterEach(() => { cleanup(); localStorage.clear(); });

const run: SubagentRun = {
  ref: "sa_1", name: "review the patch", kind: "task", model: "deepseek-v4-pro", state: "completed",
  startedAt: 1, updatedAt: 2,
};

const parent: TreeSession = { path: "/sessions/parent.jsonl", name: "parent", title: "Parent", subagents: [run] };

function draw(onOpenSubagent = vi.fn()) {
  const props = {
    hub: {} as never,
    tree: [{ root: "/w", name: "Project", sessions: [parent] }] as TreeWorkspace[],
    treeRead: true, runtimes: [] as never, active: "", folded: new Set<string>(), onFold: vi.fn(),
    reload: vi.fn().mockResolvedValue(undefined), onOpen: vi.fn().mockResolvedValue(undefined),
    onOpenSubagent, onFocus: vi.fn(), onClose: vi.fn().mockResolvedValue(undefined),
    liveIds: () => [], runs: {}, onRename: vi.fn(), onError: vi.fn(),
    adder: { add: vi.fn(), close: vi.fn(), at: null } as never,
  };
  const view = render(<RailSearch><Workspaces {...props} /></RailSearch>);
  return { onOpenSubagent, view, props };
}

it("keeps a conversation's sub-agent runs folded until its disclosure is opened", async () => {
  draw();
  expect(screen.queryByRole("treeitem", { name: /review the patch/ })).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "展开 1 个子代理" }));
  const child = screen.getByRole("treeitem", { name: /review the patch/ });
  expect(child.getAttribute("aria-level")).toBe("3");
  expect(screen.getByRole("button", { name: "收起子代理" })).toBeTruthy();
  await userEvent.click(screen.getByRole("button", { name: "收起子代理" }));
  expect(screen.queryByRole("treeitem", { name: /review the patch/ })).toBeNull();
});

it("opens a run in its parent conversation from the child row", async () => {
  const pane = draw();
  await userEvent.click(screen.getByRole("button", { name: "展开 1 个子代理" }));
  await userEvent.click(screen.getByRole("treeitem", { name: /review the patch/ }));
  await waitFor(() => expect(pane.onOpenSubagent).toHaveBeenCalledWith(parent.path, run));
});

it("hides runs while the batch selection owns the row", async () => {
  draw();
  await userEvent.click(screen.getByRole("button", { name: "展开 1 个子代理" }));
  expect(screen.getByRole("treeitem", { name: /review the patch/ })).toBeTruthy();
  await userEvent.click(screen.getByRole("button", { name: "选择本机会话" }));
  expect(screen.queryByRole("treeitem", { name: /review the patch/ })).toBeNull();
});

it("indents a dispatched conversation under the row that opened it", () => {
  const child: TreeSession = { path: "/sessions/child.jsonl", name: "child", title: "Child", dispatchedFrom: parent.path };
  const sibling: TreeSession = { path: "/sessions/sibling.jsonl", name: "sibling", title: "Sibling" };
  const props = {
    hub: {} as never,
    tree: [{ root: "/w", name: "Project", sessions: [parent, child, sibling] }] as TreeWorkspace[],
    treeRead: true, runtimes: [] as never, active: "", folded: new Set<string>(), onFold: vi.fn(),
    reload: vi.fn().mockResolvedValue(undefined), onOpen: vi.fn().mockResolvedValue(undefined),
    onFocus: vi.fn(), onClose: vi.fn().mockResolvedValue(undefined), liveIds: () => [], runs: {},
    onRename: vi.fn(), onError: vi.fn(), adder: { add: vi.fn(), close: vi.fn(), at: null } as never,
  };
  render(<RailSearch><Workspaces {...props} /></RailSearch>);
  const parentRow = screen.getByRole("treeitem", { name: "Parent" });
  const childRow = screen.getByRole("treeitem", { name: "Child" });
  const siblingRow = screen.getByRole("treeitem", { name: "Sibling" });
  expect(parentRow.getAttribute("aria-level")).toBe("2");
  expect(childRow.getAttribute("aria-level")).toBe("3");
  expect(childRow.classList.contains("sesschild")).toBe(true);
  expect(childRow.closest(".sesskids")).toBeTruthy();
  expect(siblingRow.getAttribute("aria-level")).toBe("2");
  expect(siblingRow.closest(".sesskids")).toBeNull();
  expect(parentRow.compareDocumentPosition(childRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(childRow.closest(".sesskids")!.compareDocumentPosition(siblingRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
});
