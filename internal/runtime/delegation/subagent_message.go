package delegation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"reasonix/internal/contract/planmode"
	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/tools/jobs"
)

var (
	ErrSubagentNotRunning = errors.New("that sub-agent is not running, so it cannot read guidance")
	ErrSubagentSettling   = errors.New("that sub-agent cannot take guidance this moment (it is starting or finishing); send it again shortly, or wait for its result")
	ErrSteerEmpty         = errors.New("guidance for a sub-agent needs some text")
	ErrSteerTooLarge      = errors.New("that guidance is larger than the limit for one message to a sub-agent")
	ErrSteerRateLimited   = errors.New("too much guidance was sent to this sub-agent in the last minute")
)

const (
	maxSubagentSteerBytes      = 16 * 1024
	maxSubagentSteersPerMinute = 30
	// parentGuidancePrefix labels guidance as coming from the delegating session.
	parentGuidancePrefix = "From the parent session that delegated this task:"
)

// SubagentMessageTool sends the parent's guidance to a child run. A running
// child reads it at its next tool call; a finished child is resumed from its
// stored conversation under the same ref, in the background.
type SubagentMessageTool struct {
	runner        *Runner
	store         *SubagentStore
	workspaceRoot string
}

func NewSubagentMessageTool(runner *Runner, store *SubagentStore, workspaceRoot string) *SubagentMessageTool {
	return &SubagentMessageTool{runner: runner, store: store, workspaceRoot: workspaceRoot}
}

func (*SubagentMessageTool) Name() string { return "send_subagent_message" }

func (*SubagentMessageTool) Description() string {
	return "Send guidance to a sub-agent this session started, using the ref from spawn_agents. A running child reads it at its next tool call and keeps going. A finished child is resumed in the background from its stored conversation under the same ref; its new result arrives as a later turn. The message is framed as coming from the parent session, not the user."
}

func (*SubagentMessageTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"The sa_... reference from a spawn_agents result."},"text":{"type":"string","description":"What the sub-agent should do differently. Keep it short and specific."}},"required":["ref","text"],"additionalProperties":false}`)
}

func (*SubagentMessageTool) ReadOnly() bool { return false }

// PlanModeSafe reports true: the relay only steers a child, and a resume under
// planning builds a read-only child.
func (*SubagentMessageTool) PlanModeSafe() bool { return true }

func (t *SubagentMessageTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Ref  string `json:"ref"`
		Text string `json:"text"`
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return "", fmt.Errorf("invalid args: %w", err)
	}
	p.Ref = strings.TrimSpace(p.Ref)
	if p.Ref == "" {
		return "", fmt.Errorf("ref is required")
	}
	if t == nil || t.store == nil {
		return "", fmt.Errorf("sub-agent messaging is not available in this session")
	}
	parent := agent.ParentSession(ctx)
	if parent == "" {
		return "", fmt.Errorf("sub-agent messaging requires a persisted parent session")
	}
	if err := t.store.Steer(p.Ref, parent, t.workspaceRoot, p.Text); err != nil {
		if errors.Is(err, ErrSubagentNotRunning) && t.runner != nil {
			return t.resume(ctx, p.Ref, p.Text)
		}
		return "", fmt.Errorf("%s: %w", steerCode(err), err)
	}
	return fmt.Sprintf("Guidance delivered to sub-agent %s. It reads it at its next tool call; the run keeps going.", p.Ref), nil
}

// resume starts a finished child again from its stored conversation. It always
// runs under a job: the parent asked for a message, not to block on a new run.
func (t *SubagentMessageTool) resume(ctx context.Context, ref, text string) (string, error) {
	meta, err := t.store.LoadMeta(ref)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("subagent.not_found: %w", ErrSubagentNotFound)
		}
		return "", err
	}
	if !resumableStatus(meta.Status) {
		return "", fmt.Errorf("%s: %w", steerCode(ErrSubagentNotRunning), ErrSubagentNotRunning)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("%s: %w", steerCode(ErrSteerEmpty), ErrSteerEmpty)
	}
	if err := t.store.admitSteer(ref, text); err != nil {
		return "", fmt.Errorf("%s: %w", steerCode(err), err)
	}
	jm, ok := jobs.FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("subagent.resume_unavailable: resuming a sub-agent needs a background job manager")
	}
	readOnly := meta.ReadOnly != nil && *meta.ReadOnly
	if meta.ReadOnly == nil {
		readOnly = legacyReadOnly(t.store, ref)
	}
	handle, err := t.runner.Start(ctx, RunSpec{
		Title: meta.Name, Task: text, Kind: meta.Kind, Name: meta.Name,
		Model: meta.Model, Effort: meta.Effort, ResumeRef: ref,
		Tools: meta.ToolScope, ReadOnly: readOnly, HostGuidance: true,
		ParentMessages: meta.Kind == "task",
	})
	if err != nil {
		return "", fmt.Errorf("%s: %w", resumeCode(err), err)
	}
	job := startJobForHandle(jm, jobs.SessionFromContext(ctx), meta.Name, handle, true)
	return fmt.Sprintf("Resumed sub-agent %s in the background as job %s; it starts from its stored conversation, and its result arrives as a new turn. Wait for the job or read_subagent_result with the same ref when it finishes.", ref, job.ID), nil
}

func resumableStatus(status sessionstore.SubagentStatus) bool {
	switch status {
	case sessionstore.SubagentCompleted, sessionstore.SubagentCancelled, sessionstore.SubagentFailed:
		return true
	}
	return false
}

// legacyReadOnly recovers the posture of a record written before ReadOnly was
// stored. The plan-mode block the host prefixes to every planning turn is its
// own record that the run was read-only; an unreadable or unmarked transcript
// answers false and leaves the stored scope as the only ceiling.
func legacyReadOnly(store *SubagentStore, ref string) bool {
	sess, err := sessionstore.LoadSession(store.sessionPath(ref))
	if err != nil {
		return false
	}
	for _, m := range sess.Snapshot() {
		if m.Role != provider.RoleUser {
			continue
		}
		text := strings.TrimLeft(sessionstore.DropLeadingTransientBlocks(m.Content), " \t\r\n")
		return planmode.HasMarkerPrefix(text)
	}
	return false
}

// resumeCode keeps a resume failure's identity: a lost per-ref lock is a
// settling condition the caller can retry, not a failed resume.
func resumeCode(err error) string {
	switch {
	case errors.Is(err, ErrSubagentSettling):
		return "subagent.settling"
	case errors.Is(err, ErrSubagentNotFound):
		return "subagent.not_found"
	case errors.Is(err, ErrSubagentNotOwned):
		return "subagent.not_owned"
	}
	return "subagent.resume_failed"
}

// Steer sends guidance to a child this process is running. Ownership is the
// same check every reader goes through, and a run that cannot read the text
// refuses it rather than holding it.
func (s *SubagentStore) Steer(ref, parentSession, workspaceRoot, text string) error {
	if s == nil || !sessionstore.ValidSubagentRef(strings.TrimSpace(ref)) {
		return ErrSubagentNotFound
	}
	ref = strings.TrimSpace(ref)
	meta, err := s.LoadMeta(ref)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if s.starting(ref) {
				return ErrSubagentSettling
			}
			return ErrSubagentNotFound
		}
		return err
	}
	meta.Ref = ref
	if err := s.checkOwner(ref, meta, parentSession, workspaceRoot); err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ErrSteerEmpty
	}
	s.mu.Lock()
	live := s.live[ref]
	var st agent.Steerer
	if live != nil {
		st = live.steer
	}
	s.mu.Unlock()
	if live == nil {
		return ErrSubagentNotRunning
	}
	if st == nil {
		return ErrSubagentSettling
	}
	if err := s.admitSteer(ref, text); err != nil {
		return err
	}
	if !st.SteerHostNotice(parentGuidancePrefix + "\n" + text) {
		return ErrSubagentNotRunning
	}
	return nil
}

func (s *SubagentStore) admitSteer(ref, text string) error {
	if len(text) > maxSubagentSteerBytes {
		return fmt.Errorf("%w (%d bytes, limit %d)", ErrSteerTooLarge, len(text), maxSubagentSteerBytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.steerNow != nil {
		now = s.steerNow()
	}
	recent := s.steerSent[ref][:0:0]
	for _, at := range s.steerSent[ref] {
		if now.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	if len(recent) >= maxSubagentSteersPerMinute {
		s.steerSent[ref] = recent
		return fmt.Errorf("%w (limit %d)", ErrSteerRateLimited, maxSubagentSteersPerMinute)
	}
	if s.steerSent == nil {
		s.steerSent = map[string][]time.Time{}
	}
	s.steerSent[ref] = append(recent, now)
	return nil
}

func steerCode(err error) string {
	switch {
	case errors.Is(err, ErrSubagentNotFound):
		return "subagent.not_found"
	case errors.Is(err, ErrSubagentNotOwned):
		return "subagent.not_owned"
	case errors.Is(err, ErrSubagentNotRunning):
		return "subagent.not_running"
	case errors.Is(err, ErrSubagentSettling):
		return "subagent.settling"
	case errors.Is(err, ErrSteerEmpty):
		return "subagent.steer_empty"
	case errors.Is(err, ErrSteerTooLarge):
		return "subagent.steer_too_large"
	case errors.Is(err, ErrSteerRateLimited):
		return "subagent.steer_rate_limited"
	}
	return "subagent.steer_failed"
}
