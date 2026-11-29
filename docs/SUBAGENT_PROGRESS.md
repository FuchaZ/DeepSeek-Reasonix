---
owner: @esengine
backup: @SivanCola
status: active
reviewed: 2026-09-29
---

# Local Sub-Agent Progress

Status: **implemented** — per-child progress previews for `spawn_agents` runs
(and the subagent skills) in the desktop app, on top of the persisted transcripts
and `read_subagent_result` (see [`CHECKPOINTS.md`](CHECKPOINTS.md) for the
persistence model). The producer lives in `internal/runtime/delegation/progress.go`.

## Goal

While a sub-agent works, the user should see **what it is doing** without the sub-agent's reasoning/text bodies entering the parent conversation: a progress card shows the child's phase, running elapsed time, and recent activity.

The desktop card can be expanded for a bounded reasoning / response / notice preview, and the CLI shows the same previews in `/verbose` mode.

Everything is zero-configuration — there are no new settings.

## Wire contract

Progress previews reuse the existing `ToolProgress` event with four reserved
`Tool.Name` values. These names are an internal contract between the agent
progress tracker and local frontends; they must never be presented as
provider-visible tool names:

| Name | Payload |
|---|---|
| `reasonix.subagent.status` | exactly one of `running`, `reasoning`, `responding`, `tool`, `completed`, `failed`, `cancelled` |
| `reasonix.subagent.reasoning` | bounded UTF-8 text delta (the child's thinking) |
| `reasonix.subagent.text` | bounded UTF-8 text delta (the child's response preview) |
| `reasonix.subagent.notice` | bounded UTF-8 text delta (the child's notices) |

Field conventions:

- `Tool.ID` — the child task card ID (progress lookup is by ID, never by body).
- `Tool.Output` — the phase value (status) or a text delta (previews).
- `Tool.Truncated` — set when this round's preview was truncated or merged.
- `Tool.DurationMs` — the final duration, carried on terminal status events.
- `Tool.ParentID` — the spawning call's id, and empty for a child started with
  no call context.
- `Tool.Profile` — the model and effort the child started with, so a card can
  say what the run actually used.

## Behavior

State machine (emitted by `progressTracker` in `internal/runtime/delegation`):

- A run starts at `running`, moves to `reasoning` / `responding` / `tool` as the
  child's own events arrive, and ends with exactly one terminal.
- Each phase transition is emitted once; a repeat of the phase already sent
  costs nothing, so a long run does not spam the stream.
- The child's `Reasoning` / `Text` / `Notice` events become the corresponding
  preview channels, each carrying at most the last 2 KiB; the child's real tool
  activity flips the phase to `tool` while the nested tool cards render as
  before.
- A background (`run_in_background`) child emits the same previews through the
  parent stream and also writes its phases to the job's output buffer, so the
  job view shows what it is doing.
- Every run emits exactly **one** terminal status: `completed` on success,
  `cancelled` for a cancelled context or deadline, `failed` for provider, tool,
  storage, or panic errors. Events arriving after the terminal are ignored.

Bounds (per child):

- A phase transition is emitted only when the phase differs from the one last
  sent, so an idle child costs nothing and a busy one costs one event per real
  transition rather than one per chunk.
- Each preview chunk keeps only the last 2 KiB of what the child wrote, cut on
  a UTF-8 boundary, so one long body cannot grow an event without bound.
- Nothing is buffered between events, so a child that stops writing produces no
  further events and no memory.

What is **not** done:

- The child's `Message`, reasoning, and text bodies never enter the parent
  transcript or provider context.
- No new event kinds, no new wire fields, no provider tool list/schema/system
  prompt changes, no configuration.
- Previews are never persisted: after a restart the complete sub-agent
  transcript (and `read_subagent_result`) remains the source of truth.
- ACP consumers keep ignoring `ToolProgress` bodies entirely.

## Desktop

- A sub-agent tool card shows a phase chip (phase + running elapsed + "N s
  ago" recent activity) in its header; the chip ticks once a second while the
  child is live and settles to a phase + duration summary.
- Expanding the card shows isolated reasoning / response preview / notices —
  never mixed with ordinary tool output.
- A background call that already returned its job id stays in the running state while child progress is non-terminal.
- `completed` / `failed` / `cancelled` reuse the existing done / error /
  stopped visuals; after a terminal the card folds by default unless the user
  explicitly expanded it.

## CLI

- Each child keeps its own progress state and a fixed transcript slot keyed by
  its call ID — independent of the single live tool stream, so concurrent
  children never cross-stream.
- By default only the phase, elapsed, and recent activity are shown; the
  reasoning/text bodies appear in `/verbose` (Ctrl+O) mode, bounded to the
  recent 4 KiB tails.
- Terminal children fold to a one-line summary; verbose keeps the bounded
  preview.
- Terminals without in-place redraw (Termux native scrollback) print a status
  line on phase changes and terminal only; verbose previews print at most once
  every 2 seconds per child.

## Serve

- A call carrying `parentId` renders inside its parent's card, never as a
  top-level entry: a delegated command must not read as the session's own
  work. The parent opens while it runs and folds when it settles, unless the
  user took over the toggle.
- Narrow layouts hide the status badge, except on a call the host refused
  (`not_run` shell state) — there a red icon alone would read as "failed"
  rather than "never ran".

## Contract stability

Frontends match the reserved names by the `reasonix.subagent.` prefix, so a
future channel added by a newer agent is ignored (never appended to ordinary
tool output) by older frontends.
