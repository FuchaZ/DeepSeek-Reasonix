// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it } from "vitest";
import { cleanup, render } from "@testing-library/react";
import "./testkit";
import { Chrome } from "./Chrome";
import { boot, STORAGE } from "../i18n";
import type { SessionStatus } from "../port/session";

beforeEach(() => {
  localStorage.setItem(STORAGE, "zh");
  boot();
});
afterEach(cleanup);

function projectName(given?: string) {
  const status = { workspaceRoot: "D:/work/外设驱动", running: false } as SessionStatus;
  render(<Chrome port={null} status={status} workspace={null} title="新会话" steer={0} projectName={given}
    theme="light" onTheme={() => {}} onFind={() => {}} view={"flow" as never} rows={0} onView={() => {}} />);
  return document.querySelector(".crumb-proj")?.textContent;
}

it("reads the project by the name the user gave it", () => {
  expect(projectName("发布会")).toBe("发布会");
});

it("falls back to the folder's own name", () => {
  expect(projectName()).toBe("外设驱动");
});
