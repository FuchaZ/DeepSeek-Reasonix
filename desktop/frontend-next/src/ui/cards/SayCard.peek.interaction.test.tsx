// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SayCard } from "./SayCard";
import { Folding } from "../Folding";
import { FOLD_DEFAULTS, setFoldModes, setShowsThinkingPreview } from "../../state/prefs";

afterEach(() => {
  cleanup();
  setFoldModes(FOLD_DEFAULTS);
  setShowsThinkingPreview(false);
});

const item = { t: "say" as const, id: "s", text: "answer", reasoning: "先检查配置文件。然后再看日志。", done: true };
const peek = (el: HTMLElement) => el.querySelector(".thinking-preview");
// The live preview's one-line window; the first entry is the line rolling out.
const shownLines = (el: HTMLElement) =>
  [...el.querySelectorAll(".thinking-preview .think-roll-line")].map((l) => l.textContent);

describe("collapsed thinking previews", () => {
  it("shows the opening text only when enabled and collapsed", async () => {
    const { container } = render(<SayCard item={item} />);
    expect(peek(container)).toBeNull();
    act(() => setShowsThinkingPreview(true));
    expect(peek(container)?.textContent).toBe(item.reasoning);
    await userEvent.click(container.querySelector("summary")!);
    expect(peek(container)).toBeNull();
    await userEvent.click(container.querySelector("summary")!);
    expect(peek(container)?.textContent).toBe(item.reasoning);
    act(() => setShowsThinkingPreview(false));
    expect(peek(container)).toBeNull();
  });

  it("follows the newest line while thinking streams, then returns to its opening", async () => {
    setShowsThinkingPreview(true);
    const { container, rerender } = render(<SayCard item={{ ...item, done: false, text: "", reasoning: "  First step." }} />);
    expect(peek(container)?.textContent).toBe("First step.");
    const reasoning = "  First step.\n  Second step.";
    rerender(<SayCard item={{ ...item, done: false, text: "", reasoning }} />);
    // The opening is on screen at once; the new line arrives at the stream's pace.
    expect(peek(container)?.textContent).toBe("First step.");
    await waitFor(() => expect(shownLines(container)).toEqual(["First step.", "Second step."]));
    expect(peek(container)?.hasAttribute("data-roll")).toBe(true);
    // The thought is over: the preview is its opening again, with no roll.
    rerender(<SayCard item={{ ...item, reasoning }} />);
    expect(peek(container)?.textContent).toBe(reasoning.trimStart());
    expect(peek(container)?.hasAttribute("data-roll")).toBe(false);
  });

  it("shows the newest line of a thought drawn mid-stream without rolling it in", () => {
    setShowsThinkingPreview(true);
    const { container } = render(<SayCard item={{ ...item, done: false, text: "", reasoning: "先看目录。\n再看配置。\n最后跑测试。" }} />);
    expect(shownLines(container)).toEqual(["最后跑测试。"]);
    expect(peek(container)?.hasAttribute("data-roll")).toBe(false);
  });

  it("does not roll while the newest line is still growing", async () => {
    setShowsThinkingPreview(true);
    const live = { ...item, done: false, text: "", reasoning: "检查" };
    const { container, rerender } = render(<SayCard item={live} />);
    rerender(<SayCard item={{ ...live, reasoning: "检查配置" }} />);
    await waitFor(() => expect(shownLines(container)).toEqual(["检查配置"]));
    expect(peek(container)?.hasAttribute("data-roll")).toBe(false);
  });

  it("rolls each new line over the one before it, announced as only the current line", async () => {
    setShowsThinkingPreview(true);
    const live = { ...item, done: false, text: "", reasoning: "先看目录。" };
    const { container, rerender } = render(<SayCard item={live} />);
    rerender(<SayCard item={{ ...live, reasoning: "先看目录。\n再看配置。" }} />);
    await waitFor(() => expect(shownLines(container)).toEqual(["先看目录。", "再看配置。"]));
    expect(container.querySelector(".think-roll-line")?.getAttribute("aria-hidden")).toBe("true");
    rerender(<SayCard item={{ ...live, reasoning: "先看目录。\n再看配置。\n最后跑测试。" }} />);
    await waitFor(() => expect(shownLines(container)).toEqual(["再看配置。", "最后跑测试。"]));
  });

  it("under live, opens while the thought streams and previews the opening once the answer starts", () => {
    setFoldModes({ thinking: "live" });
    setShowsThinkingPreview(true);
    const live = { ...item, id: "l", done: false, text: "", reasoning: "第一行\n第二行" };
    const { container, rerender } = render(<SayCard item={live} />);
    expect(container.querySelector("details")!.open).toBe(true);
    expect(peek(container)).toBeNull();
    rerender(<SayCard item={{ ...live, text: "答案", thoughtMs: 1200 }} />);
    expect(container.querySelector("details")!.open).toBe(false);
    expect(peek(container)?.textContent).toBe("第一行\n第二行");
    expect(peek(container)?.hasAttribute("data-roll")).toBe(false);
  });

  it("opens while thinking, then previews when the answer starts, unless manually overridden", async () => {
    setFoldModes({ thinking: "live" });
    setShowsThinkingPreview(true);
    const { container, rerender } = render(<SayCard item={{ ...item, done: false, text: "" }} />);
    const details = () => container.querySelector("details")!;
    expect(details().open).toBe(true);
    expect(peek(container)).toBeNull();
    rerender(<SayCard item={{ ...item, done: false }} />);
    expect(details().open).toBe(false);
    expect(peek(container)?.textContent).toBe(item.reasoning);
    await userEvent.click(container.querySelector("summary")!);
    rerender(<SayCard item={item} />);
    expect(details().open).toBe(true);
    expect(peek(container)).toBeNull();
    act(() => setFoldModes({ thinking: "folded" }));
    expect(details().open).toBe(true);
  });

  it("lets a manually collapsed block preview even when the default is expanded", async () => {
    setFoldModes({ thinking: "open" });
    setShowsThinkingPreview(true);
    const { container } = render(<SayCard item={item} />);
    expect(peek(container)).toBeNull();
    await userEvent.click(container.querySelector("summary")!);
    expect(peek(container)?.textContent).toBe(item.reasoning);
    act(() => setFoldModes({ thinking: "live" }));
    expect(peek(container)?.textContent).toBe(item.reasoning);
  });

  it("does not render a disclosure or preview for blank reasoning", () => {
    setShowsThinkingPreview(true);
    const { container } = render(<SayCard item={{ ...item, reasoning: " \n " }} />);
    expect(container.querySelector("details")).toBeNull();
    expect(peek(container)).toBeNull();
  });
});

describe("the independent preview setting", () => {
  it("changes the transcript and demonstration without presets changing the preview preference", async () => {
    const settings = render(<Folding />);
    const card = render(<SayCard item={item} />);
    const sw = screen.getByRole("switch");
    expect(sw.getAttribute("aria-checked")).toBe("false");
    await userEvent.click(sw);
    expect(peek(card.container)?.textContent).toBe(item.reasoning);
    expect(settings.container.querySelector('.fp-block[data-part="thinking"] .thinking-preview')).not.toBeNull();
    const choices = settings.container.querySelector('[role="radiogroup"][aria-label]')!;
    const presets = within(choices as HTMLElement).getAllByRole("radio");
    await userEvent.click(presets[3]);
    expect(sw.getAttribute("aria-checked")).toBe("true");
    expect(card.container.querySelector("details")!.open).toBe(true);
    expect(peek(card.container)).toBeNull();
    await userEvent.click(presets[1]);
    expect(sw.getAttribute("aria-checked")).toBe("true");
    expect(peek(card.container)?.textContent).toBe(item.reasoning);
    await userEvent.click(sw);
    expect(peek(card.container)).toBeNull();
    expect(settings.container.querySelector(".thinking-preview")).toBeNull();
  });
});
