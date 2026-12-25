// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import "./testkit";
import { App } from "./App";
import { MockHub } from "../port/mock_hub";
import type { RuntimeView, TreeWorkspace } from "../port/hub";

afterEach(cleanup);

describe("adding a project from the sidebar", () => {
  it("starts the first tree read beside the pane read and asks for the resting view once", async () => {
    const hub = new MockHub();
    let finishTree!: (rows: TreeWorkspace[]) => void;
    let finishPanes!: (rows: RuntimeView[]) => void;
    const tree = vi.spyOn(hub, "tree").mockImplementationOnce(() => new Promise((resolve) => { finishTree = resolve; }));
    const runtimes = vi.spyOn(hub, "runtimes").mockImplementationOnce(() => new Promise((resolve) => { finishPanes = resolve; }));
    render(<App hub={hub} />);

    await waitFor(() => expect(tree).toHaveBeenCalledTimes(1));
    expect(runtimes).toHaveBeenCalledTimes(1);
    expect(tree).toHaveBeenCalledWith(expect.objectContaining({ scope: "active" }));
    await act(async () => {});
    expect(tree).toHaveBeenCalledTimes(1);
    await act(async () => {
      finishPanes([]);
      finishTree([]);
    });
  });

  it("selects it and opens a new session in it, without sending anything", async () => {
    const user = userEvent.setup();
    const hub = new MockHub();
    const build = hub.portFor.bind(hub);
    hub.portFor = (rt) => {
      const port = build(rt);
      port.providerSetup = async () => null;
      port.welcomeSeen = async () => true;
      return port;
    };
    hub.pickFolder = async () => "/work/fresh-project";
    const open = vi.spyOn(hub, "open");
    render(<App hub={hub} />);

    await user.click((await screen.findAllByRole("button", { name: "打开项目" }))[0]);
    await user.click(await screen.findByRole("button", { name: "选择本机文件夹" }));

    await waitFor(() => expect(open).toHaveBeenCalledWith({ root: "/work/fresh-project" }));
  });
});
