import { expect, it } from "vitest";
import type { TreeSession } from "../port/hub";
import { nestedSessions, type NestedSession } from "./sessionTree";

const row = (path: string, dispatchedFrom?: string): TreeSession => ({ path, name: path, title: path, dispatchedFrom });

const flat = (nodes: NestedSession[], depth = 0): [string, number][] =>
  nodes.flatMap((node) => [[node.session.path, depth] as [string, number], ...flat(node.kids, depth + 1)]);

it("places a dispatched conversation under its opener", () => {
  const got = nestedSessions([row("/child", "/parent"), row("/parent")]);
  expect(flat(got)).toEqual([["/parent", 0], ["/child", 1]]);
});

it("leaves a child at the top level when its opener is not shown", () => {
  const got = nestedSessions([row("/child", "/parent")]);
  expect(flat(got)).toEqual([["/child", 0]]);
});

it("follows a chain of dispatches in order", () => {
  const got = nestedSessions([row("/c", "/b"), row("/b", "/a"), row("/a")]);
  expect(flat(got)).toEqual([["/a", 0], ["/b", 1], ["/c", 2]]);
});

it("breaks a cycle without dropping either row", () => {
  const got = nestedSessions([row("/a", "/b"), row("/b", "/a")]);
  expect(flat(got).map(([path]) => path).sort()).toEqual(["/a", "/b"]);
  expect(flat(got).some(([, depth]) => depth === 0)).toBe(true);
});

it("keeps a pinned child at the top level", () => {
  const child = { ...row("/child", "/parent"), pinned: true };
  const got = nestedSessions([child, row("/parent")]);
  expect(flat(got)).toEqual([["/child", 0], ["/parent", 0]]);
});
