package delegation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/tools/jobs"
)

type fakeSteerer struct {
	open bool
	user []string
	host []string
}

func (f *fakeSteerer) Steer(text string) bool {
	if f.open {
		f.user = append(f.user, text)
	}
	return f.open
}

func (f *fakeSteerer) SteerHostNotice(text string) bool {
	if f.open {
		f.host = append(f.host, text)
	}
	return f.open
}

func TestGuidanceReachesARunningChildFramedAsTheParent(t *testing.T) {
	store, spec := viewFixture(t)
	run := startedRun(t, store, spec, said(provider.RoleUser, "task"))
	defer run.Release()
	st := &fakeSteerer{open: true}
	store.attachSteerer(run.Ref, st)

	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "  use the cache  "); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if len(st.host) != 1 {
		t.Fatalf("host guidance = %q, want exactly one", st.host)
	}
	if !strings.HasPrefix(st.host[0], "From the parent session") || !strings.Contains(st.host[0], "use the cache") {
		t.Fatalf("host guidance = %q, want it labelled as the parent's", st.host[0])
	}
	if len(st.user) != 0 {
		t.Fatalf("parent guidance was delivered as the user's: %q", st.user)
	}
}

func TestGuidanceRefusalsKeepTheirIdentity(t *testing.T) {
	store, spec := viewFixture(t)
	run := startedRun(t, store, spec, said(provider.RoleUser, "task"))
	defer run.Release()
	st := &fakeSteerer{open: false}
	store.attachSteerer(run.Ref, st)

	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "late"); !errors.Is(err, ErrSubagentNotRunning) {
		t.Fatalf("closed child = %v, want ErrSubagentNotRunning", err)
	}

	settling, err := store.PrepareFresh(spec)
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	if err := store.MarkRunning(settling); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	defer settling.Release()
	if err := store.Steer(settling.Ref, spec.ParentSession, spec.WorkspaceRoot, "hi"); !errors.Is(err, ErrSubagentSettling) {
		t.Fatalf("starting child = %v, want ErrSubagentSettling", err)
	}

	st.open = true
	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "   "); !errors.Is(err, ErrSteerEmpty) {
		t.Fatalf("blank guidance = %v, want ErrSteerEmpty", err)
	}
	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, strings.Repeat("x", maxSubagentSteerBytes+1)); !errors.Is(err, ErrSteerTooLarge) {
		t.Fatalf("oversize guidance = %v, want ErrSteerTooLarge", err)
	}
	if err := store.Steer(run.Ref, "someone-else", spec.WorkspaceRoot, "hi"); !errors.Is(err, ErrSubagentNotOwned) {
		t.Fatalf("another conversation = %v, want ErrSubagentNotOwned", err)
	}
	if err := store.Steer(run.Ref, spec.ParentSession, "elsewhere", "hi"); !errors.Is(err, ErrSubagentNotOwned) {
		t.Fatalf("another workspace = %v, want ErrSubagentNotOwned", err)
	}
	if err := store.Steer("sa_0000000000000000", spec.ParentSession, spec.WorkspaceRoot, "hi"); !errors.Is(err, ErrSubagentNotFound) {
		t.Fatalf("unknown ref = %v, want ErrSubagentNotFound", err)
	}
}

func TestGuidanceRateWindowIsOneMinutePerChild(t *testing.T) {
	store, spec := viewFixture(t)
	run := startedRun(t, store, spec, said(provider.RoleUser, "task"))
	defer run.Release()
	st := &fakeSteerer{open: true}
	store.attachSteerer(run.Ref, st)
	now := time.Unix(1_760_000_000, 0)
	store.steerNow = func() time.Time { return now }

	for i := range maxSubagentSteersPerMinute {
		if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "x"); err != nil {
			t.Fatalf("message %d: %v", i+1, err)
		}
	}
	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "x"); !errors.Is(err, ErrSteerRateLimited) {
		t.Fatalf("message over the limit = %v, want ErrSteerRateLimited", err)
	}
	now = now.Add(61 * time.Second)
	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "x"); err != nil {
		t.Fatalf("message after the minute: %v", err)
	}
}

func TestSubagentMessageToolDeliversAndReportsCodes(t *testing.T) {
	store, spec := viewFixture(t)
	run := startedRun(t, store, spec, said(provider.RoleUser, "task"))
	defer run.Release()
	st := &fakeSteerer{open: true}
	store.attachSteerer(run.Ref, st)
	tool := NewSubagentMessageTool(nil, store, spec.WorkspaceRoot)
	ctx := agent.WithParentSession(context.Background(), spec.ParentSession)

	out, err := tool.Execute(ctx, json.RawMessage(`{"ref":"`+run.Ref+`","text":"use the cache"}`))
	if err != nil {
		t.Fatalf("send_subagent_message: %v", err)
	}
	if !strings.Contains(out, "Guidance delivered") || len(st.host) != 1 {
		t.Fatalf("result = %q, host = %q", out, st.host)
	}
	_, err = tool.Execute(ctx, json.RawMessage(`{"ref":"sa_0000000000000000","text":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "subagent.not_found") {
		t.Fatalf("unknown ref = %v, want the not_found code", err)
	}
}

func TestSubagentMessageResumesAFinishedChildInTheBackground(t *testing.T) {
	store, spec := viewFixture(t)
	run := startedRun(t, store, spec, said(provider.RoleUser, "investigate"))
	if err := store.SaveCompleted(run); err != nil {
		t.Fatalf("SaveCompleted: %v", err)
	}
	run.Release()

	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	registry.Add(fakeTool{name: "write_file"})
	registry.Add(fakeTool{name: "bash"})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 1, WorkspaceRoot: spec.WorkspaceRoot,
		Provider: oneTextProvider{}, Store: store, SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	msgTool := NewSubagentMessageTool(runner, store, spec.WorkspaceRoot)
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), spec.ParentSession)
	ctx = jobs.WithSession(ctx, spec.ParentSession)
	out, err := msgTool.Execute(ctx, json.RawMessage(`{"ref":"`+run.Ref+`","text":"continue from the prior findings"}`))
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !strings.Contains(out, "Resumed sub-agent") || !strings.Contains(out, run.Ref) {
		t.Fatalf("resume result = %q", out)
	}

	deadline := time.Now().Add(10 * time.Second)
	var answer string
	for {
		got, status, err := store.ReadResult(run.Ref, spec.ParentSession, spec.WorkspaceRoot)
		if err == nil && status == sessionstore.SubagentCompleted {
			answer = got
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("resumed child never completed: answer=%q status=%q err=%v", got, status, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(answer, "done") {
		t.Fatalf("resumed answer = %q, want the new run's answer", answer)
	}
	sess, err := sessionstore.LoadSession(store.sessionPath(run.Ref))
	if err != nil {
		t.Fatalf("load resumed transcript: %v", err)
	}
	var transcript strings.Builder
	for _, m := range sess.Snapshot() {
		transcript.WriteString(m.Content)
		transcript.WriteString("\n")
	}
	if !strings.Contains(transcript.String(), "continue from the prior findings") {
		t.Fatalf("resumed transcript lost the guidance:\n%s", transcript.String())
	}
}
