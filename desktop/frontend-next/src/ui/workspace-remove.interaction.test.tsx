// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import "./testkit";
import { Workspaces } from "./Workspaces";
import type { TreeWorkspace } from "../port/hub";

afterEach(cleanup);

// Removing a project is a menu item behind a confirm, never a glyph beside
// "new session" that reads as "close".
function draw() {
  const workspaces: TreeWorkspace[] = [{ root: "/w", name: "w", sessions: [] }];
  const removeWorkspace = vi.fn().mockResolvedValue(undefined);
  const hideWorkspace = vi.fn();
  const rollback = vi.fn();
  const onError = vi.fn();
  function View() {
    const [hidden, setHidden] = useState<Set<string>>(new Set());
    return (
      <Workspaces
        hub={{ removeWorkspace } as never}
        tree={workspaces.filter((ws) => !hidden.has(ws.root))}
        treeRead
        runtimes={[]}
        active=""
        folded={new Set()}
        onFold={() => {}}
        reload={async () => {}}
        onOpen={async () => {}}
        onFocus={() => {}}
        onClose={async () => {}}
        liveIds={() => []}
        runs={{}}
        onRename={() => {}}
        onError={onError}
        hideWorkspace={(root) => {
          hideWorkspace(root);
          setHidden((current) => new Set(current).add(root));
          return () => {
            rollback(root);
            setHidden((current) => {
              const next = new Set(current);
              next.delete(root);
              return next;
            });
          };
        }}
        adder={{ add: () => {}, close: () => {}, at: null } as never}
      />
    );
  }
  render(<View />);
  return { removeWorkspace, hideWorkspace, rollback, onError };
}

it("puts nothing destructive on the project row itself", () => {
  draw();
  expect(screen.queryByRole("button", { name: "从列表移除" })).toBeNull();
});

it("removes a project from its menu after a confirm", async () => {
  const { removeWorkspace } = draw();
  await userEvent.click(screen.getByRole("button", { name: /项目操作：/ }));
  await userEvent.click(screen.getByRole("menuitem", { name: /从列表移除/ }));
  expect(removeWorkspace).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "移除" }));
  expect(removeWorkspace).toHaveBeenCalledWith("/w");
});

it("removes the project at once and restores it when the kernel refuses", async () => {
  let refuse!: (e: Error) => void;
  const { removeWorkspace, hideWorkspace, rollback, onError } = draw();
  removeWorkspace.mockImplementationOnce(() => new Promise<void>((_, reject) => { refuse = reject; }));

  await userEvent.click(screen.getByRole("button", { name: /项目操作：/ }));
  await userEvent.click(screen.getByRole("menuitem", { name: /从列表移除/ }));
  await userEvent.click(screen.getByRole("button", { name: "移除" }));
  expect(hideWorkspace).toHaveBeenCalledWith("/w");
  expect(screen.queryByRole("treeitem", { name: /项目操作：w/ })).toBeNull();

  refuse(new Error("still running"));
  await vi.waitFor(() => expect(onError).toHaveBeenCalled());
  expect(rollback).toHaveBeenCalledWith("/w");
  expect(screen.getByRole("button", { name: /项目操作：w/ })).toBeTruthy();
});
