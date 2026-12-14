import { expect, it } from "vitest";
import type { TreeSession } from "../port/hub";
import { nestedSessions } from "./sessionTree";

const row = (path: string, dispatchedFrom?: string): TreeSession => ({ path, name: path, title: path, dispatchedFrom });

it("places a dispatched conversation under its opener", () => {
  const got = nestedSessions([row("/child", "/parent"), row("/parent")]);
  expect(got.map((x) => [x.session.path, x.child])).toEqual([["/parent", false], ["/child", true]]);
});

it("leaves a child at the top level when its opener is not shown", () => {
  const got = nestedSessions([row("/child", "/parent")]);
  expect(got.map((x) => [x.session.path, x.child])).toEqual([["/child", false]]);
});

it("follows a chain of dispatches in order", () => {
  const got = nestedSessions([row("/c", "/b"), row("/b", "/a"), row("/a")]);
  expect(got.map((x) => [x.session.path, x.child])).toEqual([["/a", false], ["/b", true], ["/c", true]]);
});

it("breaks a cycle without dropping either row", () => {
  const got = nestedSessions([row("/a", "/b"), row("/b", "/a")]);
  expect(got.map((x) => x.session.path).sort()).toEqual(["/a", "/b"]);
  expect(got.some((x) => !x.child)).toBe(true);
});

it("keeps a pinned child at the top level", () => {
  const child = { ...row("/child", "/parent"), pinned: true };
  const got = nestedSessions([child, row("/parent")]);
  expect(got.map((x) => [x.session.path, x.child])).toEqual([["/child", false], ["/parent", false]]);
});
