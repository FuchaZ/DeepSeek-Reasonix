import { t } from "../i18n";
import { Picker, type MenuItem } from "./Menu";
import type { SessionScope } from "./sessionScope";
import { StudioIcon } from "./StudioIcon";

export interface ScopeCounts { all: number; live: number; waiting: number; unread: number; pinned: number }

// 待处理 here is the filter's own word; the cards keep 等你处理 for a step that
// is waiting on an answer.
const NAME: Record<string, string> = { all: "common.all", live: "plan.step.now", waiting: "session.scope_waiting", unread: "common.unread", pinned: "session.pinned_2", archived: "common.archived" };

type ScopeProps = { scope: SessionScope; counts: ScopeCounts; onScope: (next: SessionScope) => void };

/** The two controls as one block, for a header that draws them side by side. */
export function SessionFilter({ scope, counts, onScope }: ScopeProps) {
  return (
    <div className="session-filter">
      <ScopePicker scope={scope} counts={counts} onScope={onScope} />
      {/* One press back to 全部, so a narrow filter never traps the list; the
          dropdown itself never carries the way out. */}
      {scope !== "all" && (
        <button type="button" className="session-filter-clear" data-action="session.filter" data-value="all"
          aria-label={t("session.clear_the_filter")} title={t("session.clear_the_filter")}
          onClick={() => onScope("all")}>
          <StudioIcon name="close" />
        </button>
      )}
    </div>
  );
}

/** 全部's menu alone: which conversations are listed. */
export function ScopePicker({ scope, counts, onScope }: ScopeProps) {
  const scopes = ["all", "live", "waiting", "unread", "pinned", "archived"] as const;
  // The menu's right edge is numbers only — every row counts something.
  const items: MenuItem[] = scopes.map((value) => ({
    value,
    label: t(NAME[value]!),
    right: value === "archived" ? undefined : String(counts[value]),
    divide: value === "archived",
  }));
  return (
    <Picker
      className="session-filter-trigger"
      data-action="session.filter"
      place="top"
      align="start"
      current={scope}
      items={items}
      menuClassName="session-filter-menu"
      ariaLabel={t("session.session_scope")}
      label={<><span>{t(NAME[scope]!)}</span><StudioIcon name="down" /></>}
      onPick={(value) => onScope(value as SessionScope)}
    />
  );
}
