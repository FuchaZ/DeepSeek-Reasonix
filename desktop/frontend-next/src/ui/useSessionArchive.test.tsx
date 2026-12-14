// @vitest-environment jsdom
import "./testkit";
import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { useSessionArchive } from "./useSessionArchive";

it("archives a batch in one request, one pane close and one tree read", async () => {
  const hub = {
    archiveSession: vi.fn().mockResolvedValue(undefined),
    archiveSessions: vi.fn().mockResolvedValue({ archived: ["/a.jsonl"], failed: [{ path: "/b.jsonl", code: "session.running" }] }),
  };
  const closePanes = vi.fn().mockResolvedValue(undefined);
  const reloadTree = vi.fn().mockResolvedValue(undefined);
  const unpin = vi.fn();
  const { result } = renderHook(() => useSessionArchive(hub, closePanes, reloadTree, unpin));

  await act(async () => {
    const failed = await result.current.archiveSessions(["/a.jsonl", "/b.jsonl"], true, ["pane-1"]);
    expect(failed).toEqual(["/b.jsonl"]);
  });
  expect(hub.archiveSessions).toHaveBeenCalledWith(["/a.jsonl", "/b.jsonl"], true);
  expect(closePanes).toHaveBeenCalledTimes(1);
  expect(closePanes).toHaveBeenCalledWith(["pane-1"]);
  expect(reloadTree).toHaveBeenCalledTimes(1);
  expect(unpin).toHaveBeenCalledTimes(1);
  expect(unpin).toHaveBeenCalledWith("/a.jsonl");
});

it("restores without touching pins or drafts", async () => {
  const hub = {
    archiveSession: vi.fn().mockResolvedValue(undefined),
    archiveSessions: vi.fn().mockResolvedValue({ archived: ["/a.jsonl"] }),
  };
  const unpin = vi.fn();
  const { result } = renderHook(() => useSessionArchive(hub, vi.fn(), vi.fn().mockResolvedValue(undefined), unpin));
  await act(async () => {
    await result.current.archiveSessions(["/a.jsonl"], false, []);
  });
  expect(unpin).not.toHaveBeenCalled();
});
