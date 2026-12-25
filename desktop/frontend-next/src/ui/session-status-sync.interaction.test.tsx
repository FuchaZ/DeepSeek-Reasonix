// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import "./testkit";
import { App } from "./App";
import { MockHub } from "../port/mock_hub";
import { setShowsSessionTabs } from "../state/prefs";
import type { RuntimeView, TreeWorkspace } from "../port/hub";
import type { AgentPort } from "../port/port";

beforeEach(() => setShowsSessionTabs(true));
afterEach(() => {
  cleanup();
  setShowsSessionTabs(false);
});

class RunningHub extends MockHub {
  private readonly book: TreeWorkspace[];

  constructor() {
    super(2);
    this.remoteHosts = async () => [];
    this.book = [{
      root: "~/projects/DeepSeek-Reasonix",
      name: "DeepSeek-Reasonix",
      remembered: true,
      open: true,
      sessions: [
        { path: "/sessions/pane-1.jsonl", name: "pane-1", title: "并行会话 1", turns: 3, runtimeId: "r1" },
        { path: "/sessions/pane-2.jsonl", name: "pane-2", title: "并行会话 2", turns: 3, runtimeId: "r2" },
      ],
    }];
    this.tree = async () => structuredClone(this.book);
  }

  portFor(rt: RuntimeView): AgentPort {
    const port = super.portFor(rt);
    port.providerSetup = async () => null;
    port.welcomeSeen = async () => true;
    const read = port.status.bind(port);
    port.status = async () => ({ ...(await read()), running: true });
    return port;
  }
}

const row = (title: RegExp) => screen.getByRole("treeitem", { name: title });

it("clears a closed conversation's dot without waiting for the tree and restores it on reopen", async () => {
  const hub = new RunningHub();
  const readRuntimes = hub.runtimes.bind(hub);
  let gated = false;
  let release: (() => void) | undefined;
  let readBack: (() => void) | undefined;
  hub.runtimes = () => gated
    ? new Promise((resolve) => {
        release = () => {
          const answer = readRuntimes();
          answer.then(() => readBack?.());
          resolve(answer);
        };
      })
    : readRuntimes();

  render(<App hub={hub} />);
  await waitFor(() => expect(row(/并行会话 1/).getAttribute("data-run")).toBe("running"));
  expect(row(/并行会话 2/).getAttribute("data-run")).toBe("running");

  const tab = await waitFor(() => {
    const found = document.querySelector<HTMLElement>('[data-pane="r2"]');
    if (!found) throw new Error("second tab has not opened");
    return found;
  });
  await userEvent.click(within(tab).getByRole("button", { name: "关闭这个面板" }));
  gated = true;
  await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "关闭" }));

  await waitFor(() => expect(row(/并行会话 2/).getAttribute("data-run")).toBeNull());
  expect(row(/并行会话 2/).hasAttribute("data-live")).toBe(false);
  expect(document.querySelectorAll(".panes .pane")).toHaveLength(1);
  expect(row(/并行会话 1/).getAttribute("data-run")).toBe("running");

  const reloaded = new Promise<void>((resolve) => { readBack = resolve; });
  gated = false;
  release?.();
  await reloaded;
  await waitFor(() => expect(document.querySelectorAll(".panes .pane")).toHaveLength(1));

  await userEvent.click(row(/并行会话 2/));
  await waitFor(() => expect(row(/并行会话 2/).getAttribute("data-run")).toBe("running"));
  expect(row(/并行会话 2/).getAttribute("aria-selected")).toBe("true");
  expect(row(/并行会话 2/).hasAttribute("data-live")).toBe(true);
});
