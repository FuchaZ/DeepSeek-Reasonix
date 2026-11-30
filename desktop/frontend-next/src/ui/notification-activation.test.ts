// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ActivationTarget } from "../port/host";
import type { HubPort, RuntimeView } from "../port/hub";

// A notification click has to land on the conversation it was about. The shell
// raises the window before telling the page, so the only decision left here is
// which pane to show — and showing the wrong one is what this guards.

type Listener = (target: ActivationTarget) => void;
let listener: Listener | null = null;

const pane = (over: Partial<RuntimeView> & { id: string }): RuntimeView => ({
  base: `/rt/${over.id}`,
  root: "/w",
  name: "w",
  ...over,
});

async function mount(kernel: RuntimeView[] = [], page: RuntimeView[] = []) {
  vi.resetModules();
  vi.stubGlobal("window", {
    reasonixHost: {
      shell: "electron",
      platform: "darwin",
      titleBar: false,
      onActivation: (fn: Listener) => {
        listener = fn;
        return () => {
          listener = null;
        };
      },
    },
  });
  const { useNotificationActivation } = await import("./useNotificationActivation");
  const deps = {
    hub: { runtimes: vi.fn(async () => kernel) } as unknown as HubPort,
    runtimes: page,
    focus: vi.fn(),
    open: vi.fn(async () => {}),
    reread: vi.fn(async () => {}),
    fail: vi.fn(),
    closeOverlays: vi.fn(),
  };
  renderHook(() => useNotificationActivation(deps));
  return deps;
}

async function click(target: ActivationTarget) {
  await act(async () => {
    listener?.(target);
    await Promise.resolve();
  });
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  listener = null;
});

describe("a clicked system notification", () => {
  it("shows the pane it names when that pane is already open", async () => {
    const deps = await mount([], [pane({ id: "r2", sessionPath: "C:/b.jsonl" })]);

    await click({ runtime: "r2", session: "C:/b.jsonl" });

    expect(deps.closeOverlays).toHaveBeenCalled();
    expect(deps.focus).toHaveBeenCalledWith("r2");
    expect(deps.open).not.toHaveBeenCalled();
  });

  it("shows a pane the page has not listed yet once the kernel confirms it", async () => {
    const deps = await mount([pane({ id: "r2", sessionPath: "C:/b.jsonl" })]);

    await click({ runtime: "r2", session: "C:/b.jsonl" });

    expect(deps.reread).toHaveBeenCalled();
    expect(deps.focus).toHaveBeenCalledWith("r2");
    expect(deps.open).not.toHaveBeenCalled();
  });

  it("opens the transcript when the conversation's pane has closed", async () => {
    const deps = await mount();

    await click({ runtime: "r9", session: "C:/b.jsonl" });

    expect(deps.open).toHaveBeenCalledWith({ sessionPath: "C:/b.jsonl" });
  });

  it("only puts overlays away when the notification names nothing", async () => {
    const deps = await mount();

    await click({ runtime: "", session: "" });

    expect(deps.closeOverlays).toHaveBeenCalled();
    expect(deps.focus).not.toHaveBeenCalled();
    expect(deps.open).not.toHaveBeenCalled();
  });
});
