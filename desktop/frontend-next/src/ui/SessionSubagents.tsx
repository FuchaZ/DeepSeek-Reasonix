import { t } from "../i18n";
import type { TreeSession } from "../port/hub";
import type { SubagentRun } from "../port/subagent";
import { setSubagentFold, useSubagentFold } from "../state/subagentFolds";
import { delegateStateLabel } from "./delegation";
import { Fold } from "./Fold";
import { RMark } from "./RMark";
import { AgentAvatar } from "./cards/SubagentGroup";
import { StudioIcon } from "./StudioIcon";

/** The disclosure a conversation row carries when it spawned sub-agents. A
 *  click folds its runs; it never opens the conversation. */
export function SubagentToggle({ session }: { session: TreeSession }) {
  if (!session.subagents?.length) return null;
  return <ToggleButton session={session} />;
}

function ToggleButton({ session }: { session: TreeSession }) {
  const runs = session.subagents ?? [];
  const open = useSubagentFold(session.path);
  const running = runs.filter((run) => run.state === "running").length;
  return (
    <button
      type="button"
      className="sesssubs"
      data-action-click="session.subagents"
      data-action-keydown="session.subagents"
      data-target={session.path}
      aria-expanded={open}
      aria-label={t(open ? "session.hide_subagent_runs" : "session.show_n_subagent_runs", { n: runs.length })}
      title={t("subagent.deck.title")}
      onClick={(ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        setSubagentFold(session.path, !open);
      }}
      onKeyDown={(ev) => ev.stopPropagation()}
    >
      <StudioIcon name="branch" />
      <span>{runs.length}</span>
      {running > 0 && <em data-tone="run">{t("subagent.group.running", { n: running })}</em>}
    </button>
  );
}

/** The runs of one conversation, indented under its row. They are read-only:
 *  opening one is the only action, and it opens that run in the parent's pane. */
export function SessionSubagents({ session, onOpen, hidden = false, level = 3 }: {
  session: TreeSession;
  onOpen?: (parent: string, run: SubagentRun) => void;
  hidden?: boolean;
  level?: number;
}) {
  const out = useSubagentFold(session.path);
  const runs = session.subagents ?? [];
  if (hidden || runs.length === 0) return null;
  const open = (run: SubagentRun) => onOpen?.(session.path, run);
  return (
    <Fold open={out} className={level > 3 ? "kidruns kidruns-deep" : "kidruns"}>
      {runs.map((run) => (
        <div
          key={run.ref}
          className="sessrow sesssub ds-row"
          role="treeitem"
          aria-level={level}
          aria-label={`${run.name} · ${delegateStateLabel(run.state)}`}
          data-status={run.state}
          data-target={run.ref}
          data-action-click="agent.open"
          data-action-keydown="agent.open"
          tabIndex={0}
          title={t("subagent.open")}
          onClick={() => open(run)}
          onKeyDown={(ev) => {
            if (ev.key !== "Enter" && ev.key !== " ") return;
            ev.preventDefault();
            ev.stopPropagation();
            open(run);
          }}
        >
          <AgentAvatar name={run.name} />
          <span className="sesstitle ds-title">
            <span className="sessline">{run.name}</span>
            <span className="sessub">
              {delegateStateLabel(run.state)}
              {run.model && ` · ${run.model}`}
            </span>
          </span>
          {run.state === "running" && <RMark className="plan-spin" />}
          <StudioIcon name="chevron" className="sesssub-go" />
        </div>
      ))}
    </Fold>
  );
}
