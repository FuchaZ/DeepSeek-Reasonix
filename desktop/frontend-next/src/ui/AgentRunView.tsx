import { useEffect, useMemo, useRef, useState } from "react";
import { t } from "../i18n";
import { reason } from "../i18n/kernel";
import { fromHistory } from "../state/session";
import type { AgentPort, HistoryMessage } from "../port/port";
import type { SubagentRun } from "../port/subagent";
import { delegateStateLabel } from "./delegation";
import { StudioIcon } from "./StudioIcon";
import { Transcript } from "./Transcript";
import { AgentAvatar } from "./cards/SubagentGroup";

const POLL_MS = 1500;
const noop = async () => undefined as never;
const none = { entering: [] as string[], onEntered: () => {}, waiting: {}, onExtInvoke: () => {}, checkpoints: new Map(), onOpenProject: () => {}, onKeepHere: () => {}, takeovers: {}, needsProject: false };

/** A sub-agent run read from the kernel's own record, so what it shows does not
 *  depend on what the progress stream happened to carry. A running run is polled
 *  from where the last page ended; a finished one is read once. */
export function AgentRunView({ port, run, shown, onShowCall }: { port: AgentPort; run: Pick<SubagentRun, "ref" | "name">; shown: boolean; onShowCall?: (callId: string) => void }) {
  const [messages, setMessages] = useState<HistoryMessage[]>([]);
  const [info, setInfo] = useState<SubagentRun>();
  const [failed, setFailed] = useState("");
  // The task is one brief, not the run's transcript: a long one pushed the
  // child's actual work out of the pane. It opens on demand, and only when it
  // is longer than the few lines the closed form shows.
  const [taskOpen, setTaskOpen] = useState(false);
  const scroll = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let current = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    setMessages([]);
    setInfo(undefined);
    setFailed("");
    const read = async (after: number) => {
      try {
        const page = await port.subagentTranscript(run.ref, after);
        if (!current) return;
        setInfo(page.run);
        setFailed("");
        if (page.messages.length) setMessages((all) => (after === 0 ? page.messages : [...all, ...page.messages]));
        if (page.next < page.total) void read(page.next);
        else if (page.live) timer = setTimeout(() => void read(page.next), POLL_MS);
      } catch (e) {
        if (current) setFailed(reason(e));
      }
    };
    if (shown) void read(0);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [port, run.ref, shown]);

  // The run's first user message is the task the main session handed over; it
  // heads the tab instead of reading as a line of the run. The ref is the
  // snapshot key: each poll re-reads the whole run, and fresh ids every time
  // remounted every row and folded what the reader had opened.
  const all = useMemo(() => fromHistory(messages, { snapshot: run.ref }).items, [messages, run.ref]);
  const task = all[0]?.t === "user" ? all[0].text : "";
  const items = task ? all.slice(1) : all;
  const status = info ? delegateStateLabel(info.state) : "";
  const call = info?.parentCall;
  const job = info?.jobId;
  // A background child is stopped through the job carrying it; the spawning
  // call returned when that job started, so stopping the call reaches nothing.
  const stop =
    info?.state === "running"
      ? job && port.cancelJob
        ? () => void port.cancelJob(job).catch(() => {})
        : call && port.stopToolCall
          ? () => void port.stopToolCall(call).catch(() => {})
          : undefined
      : undefined;
  return (
    <div className="agentrun" data-state={info?.state}>
      <div className="agentrun-hd">
        <AgentAvatar name={run.name} />
        <span className="who">{run.name}</span>
        {info?.model && <span className="model">{info.model}</span>}
        {stop ? (
          <button type="button" className="agentrun-stop" data-action="agent.stop" onClick={stop}>{t("subagent.tab.stop")}</button>
        ) : status && <span className="rt">{status}</span>}
      </div>
      {task && <TaskBlock task={task} open={taskOpen} onToggle={() => setTaskOpen((was) => !was)} />}
      {failed && <div className="workbench-error" role="alert">{failed}</div>}
      {!failed && !info && <div className="workbench-empty">{t("common.loading")}</div>}
      {info && (
        <Transcript items={items} {...none} scroll={scroll} revision={messages.length} hidden={false} focus={null} onApprove={noop} onFullAccess={noop} onPlan={noop} onAnswer={noop} onForget={noop}
          onExtSubmit={noop} onPrepareRewind={noop} onCommitRewind={noop} onPrepareFileRevert={noop} onCommitFileRevert={noop} port={port} turnRunning={info.state === "running"} />
      )}
      {info && (
        <p className="agentrun-note">
          {t("subagent.tab.read_only")}
          {call && onShowCall && <button type="button" data-action="agent.show-call" onClick={() => onShowCall(call)}>{t("subagent.tab.back")}</button>}
        </p>
      )}
    </div>
  );
}

// A task that fits in the closed form is not made collapsible: a toggle that
// reveals the text already on screen is noise, and the work behind it is what
// the tab is for.
function TaskBlock({ task, open, onToggle }: { task: string; open: boolean; onToggle: () => void }) {
  const long = task.length > TASK_CLOSED_CHARS || task.split("\n").length > TASK_CLOSED_LINES;
  if (!long) {
    return (
      <div className="agentrun-task" data-open="">
        <b className="agentrun-task-hd">{t("subagent.tab.task")}</b>
        <p>{task}</p>
      </div>
    );
  }
  return (
    <div className="agentrun-task" data-open={open ? "" : undefined} data-clamped={open ? undefined : ""}>
      <button type="button" className="agentrun-task-hd" data-action="agent.task-toggle" aria-expanded={open} onClick={onToggle}>
        <StudioIcon name="chevron" />
        <span>{t("subagent.tab.task")}</span>
        <em>{t("subagent.tab.task_chars", { n: task.length })}</em>
      </button>
      <p>{task}</p>
    </div>
  );
}

const TASK_CLOSED_LINES = 4;
const TASK_CLOSED_CHARS = 220;
