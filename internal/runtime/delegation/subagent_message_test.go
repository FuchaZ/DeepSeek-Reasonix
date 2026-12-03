package delegation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/safety/evidence"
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

// Between a ref's creation and its first stored record the child exists but
// cannot take guidance yet; that is retryable settling, not an unknown ref.
func TestSteerReportsAStartingChildAsSettling(t *testing.T) {
	store, spec := viewFixture(t)
	run, err := store.PrepareFresh(spec)
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	defer run.Release()
	if err := store.Steer(run.Ref, spec.ParentSession, spec.WorkspaceRoot, "hi"); !errors.Is(err, ErrSubagentSettling) {
		t.Fatalf("steer during start = %v, want ErrSubagentSettling", err)
	}
}

// A run belongs to the conversation that started it: a descendant may read a
// finished child, but resuming from it would move the run's owner, so that is
// refused and the record stays where it was.
func TestResumeRefusesANonOwnerConversation(t *testing.T) {
	store, spec := viewFixture(t)
	run := startedRun(t, store, spec, said(provider.RoleUser, "task"))
	if err := store.SaveCompleted(run); err != nil {
		t.Fatalf("SaveCompleted: %v", err)
	}
	run.Release()

	dir := filepath.Dir(store.dir)
	for _, branch := range []sessionstore.BranchMeta{
		{ID: spec.ParentSession},
		{ID: "branch-session", ParentID: spec.ParentSession},
	} {
		path := filepath.Join(dir, branch.ID+".jsonl")
		if err := sessionstore.SaveBranchMeta(path, branch); err != nil {
			t.Fatalf("SaveBranchMeta(%s): %v", branch.ID, err)
		}
	}
	resuming := spec
	resuming.ParentSession = "branch-session"
	if _, err := store.PrepareResume(run.Ref, resuming); !errors.Is(err, ErrSubagentNotOwned) {
		t.Fatalf("resume from a descendant = %v, want ErrSubagentNotOwned", err)
	}
	meta, err := store.LoadMeta(run.Ref)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if meta.ParentSession != spec.ParentSession || meta.Status != sessionstore.SubagentCompleted {
		t.Fatalf("record = %+v, want it left with its original owner and state", meta)
	}
	if _, err := store.Transcript(run.Ref, "branch-session", spec.WorkspaceRoot, 0, 0); err != nil {
		t.Fatalf("a descendant lost read access: %v", err)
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

// The relay is a control action: it must not count as a workspace mutation,
// and steering a child must stay available while planning.
func TestSubagentMessageToolIsMetaAndPlanSafe(t *testing.T) {
	m := &SubagentMessageTool{}
	classifier, ok := any(m).(tool.PlanModeClassifier)
	if !ok || !classifier.PlanModeSafe() {
		t.Fatal("send_subagent_message must be plan-mode safe")
	}
	if evidence.ToolCallMutates("send_subagent_message", json.RawMessage(`{}`), false) {
		t.Fatal("send_subagent_message must not count as a workspace mutation")
	}
}

func resumeRunner(t *testing.T, store *SubagentStore, root string, prov provider.Provider) *Runner {
	t.Helper()
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	registry.Add(fakeTool{name: "write_file"})
	registry.Add(fakeTool{name: "bash"})
	return &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: prov, Store: store,
		WorkspaceRoot: root, SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
}

func requestToolSet(req provider.Request) map[string]bool {
	out := map[string]bool{}
	for _, schema := range req.Tools {
		out[schema.Name] = true
	}
	return out
}

func resumeMessageContext(jm *jobs.Manager) context.Context {
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	return agent.WithCallContext(ctx, "call-2", event.Discard, nil, false)
}

// A narrowing the parent asked for is part of the child's grant: resuming its
// conversation must not hand it tools the parent excluded.
func TestResumeRestoresTheOriginalToolScope(t *testing.T) {
	root := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	prov := &captureProvider{}
	runner := resumeRunner(t, store, root, prov)
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	out, err := runner.Run(ctx, RunSpec{
		Title: "narrow", Task: "first", Kind: "task", Name: "narrow",
		Tools: []string{"read_file"}, ParentMessages: true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	meta, err := store.LoadMeta(out.Ref)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if !slices.Contains(meta.ToolScope, "read_file") || slices.Contains(meta.ToolScope, "write_file") {
		t.Fatalf("original scope = %v, want the read_file narrowing", meta.ToolScope)
	}

	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	msgTool := NewSubagentMessageTool(runner, store, root)
	if _, err := msgTool.Execute(resumeMessageContext(jm), json.RawMessage(`{"ref":"`+out.Ref+`","text":"continue"}`)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitForNoUnfinished(t, jm)
	reqs := prov.snapshot()
	if len(reqs) < 2 {
		t.Fatalf("provider requests = %d, want the original and the resumed run", len(reqs))
	}
	resumed := requestToolSet(reqs[len(reqs)-1])
	if !resumed["read_file"] || resumed["write_file"] || resumed["bash"] {
		t.Fatalf("resumed tools = %v, want the original read_file narrowing", resumed)
	}
	meta, err = store.LoadMeta(out.Ref)
	if err != nil {
		t.Fatalf("LoadMeta after resume: %v", err)
	}
	if slices.Contains(meta.ToolScope, "write_file") || slices.Contains(meta.ToolScope, "bash") {
		t.Fatalf("stored scope after resume = %v, want it not widened", meta.ToolScope)
	}
}

// A read-only child stays read-only when resumed: the posture is a durable part
// of the run, not a property of the turn that happened to start it.
func TestResumeRestoresReadOnlyPosture(t *testing.T) {
	root := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	prov := &captureProvider{}
	runner := resumeRunner(t, store, root, prov)
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	out, err := runner.Run(ctx, RunSpec{
		Title: "reader", Task: "first", Kind: "task", Name: "reader",
		ReadOnly: true, ParentMessages: true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	meta, err := store.LoadMeta(out.Ref)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if meta.ReadOnly == nil || !*meta.ReadOnly {
		t.Fatalf("stored run = %+v, want it marked read-only", meta)
	}

	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	msgTool := NewSubagentMessageTool(runner, store, root)
	if _, err := msgTool.Execute(resumeMessageContext(jm), json.RawMessage(`{"ref":"`+out.Ref+`","text":"continue"}`)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitForNoUnfinished(t, jm)
	reqs := prov.snapshot()
	if len(reqs) < 2 {
		t.Fatalf("provider requests = %d, want the original and the resumed run", len(reqs))
	}
	resumed := requestToolSet(reqs[len(reqs)-1])
	if !resumed["read_file"] || resumed["write_file"] {
		t.Fatalf("resumed tools = %v, want the read-only ceiling", resumed)
	}
	meta, err = store.LoadMeta(out.Ref)
	if err != nil {
		t.Fatalf("LoadMeta after resume: %v", err)
	}
	if meta.ReadOnly == nil || !*meta.ReadOnly || slices.Contains(meta.ToolScope, "write_file") {
		t.Fatalf("resumed record = %+v, want the read-only posture preserved", meta)
	}
}

// A record written before the posture was stored still resumes under the
// read-only ceiling when the host's plan-mode block opens its first turn.
func TestResumeRecoversALegacyRecordsReadOnlyPosture(t *testing.T) {
	root := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	prov := &captureProvider{}
	runner := resumeRunner(t, store, root, prov)
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, true)
	out, err := runner.Run(ctx, RunSpec{
		Title: "planner", Task: "first", Kind: "task", Name: "planner", ParentMessages: true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stripReadOnlyField(t, store, out.Ref)

	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	msgTool := NewSubagentMessageTool(runner, store, root)
	if _, err := msgTool.Execute(resumeMessageContext(jm), json.RawMessage(`{"ref":"`+out.Ref+`","text":"continue"}`)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitForNoUnfinished(t, jm)
	reqs := prov.snapshot()
	if len(reqs) < 2 {
		t.Fatalf("provider requests = %d, want the original and the resumed run", len(reqs))
	}
	resumed := requestToolSet(reqs[len(reqs)-1])
	if !resumed["read_file"] || resumed["write_file"] {
		t.Fatalf("resumed tools = %v, want the read-only ceiling", resumed)
	}
	if bash, ok := requestToolSchema(reqs[len(reqs)-1], "bash"); !ok || !strings.Contains(string(bash.Parameters), "Read-only shell command") {
		t.Fatalf("resumed bash = %+v ok=%v, want the read-only wrapper", bash, ok)
	}
	meta, err := store.LoadMeta(out.Ref)
	if err != nil {
		t.Fatalf("LoadMeta after resume: %v", err)
	}
	if meta.ReadOnly == nil || !*meta.ReadOnly {
		t.Fatalf("resumed record = %+v, want the recovered posture now stored", meta)
	}
}

// The recovery is limited to what the transcript records: a legacy writer
// record has no plan-mode block and stays writable.
func TestResumeKeepsALegacyWriterRecordWritable(t *testing.T) {
	root := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	prov := &captureProvider{}
	runner := resumeRunner(t, store, root, prov)
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	out, err := runner.Run(ctx, RunSpec{Title: "writer", Task: "first", Kind: "task", Name: "writer", ParentMessages: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stripReadOnlyField(t, store, out.Ref)

	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	msgTool := NewSubagentMessageTool(runner, store, root)
	if _, err := msgTool.Execute(resumeMessageContext(jm), json.RawMessage(`{"ref":"`+out.Ref+`","text":"continue"}`)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitForNoUnfinished(t, jm)
	reqs := prov.snapshot()
	if len(reqs) < 2 {
		t.Fatalf("provider requests = %d, want the original and the resumed run", len(reqs))
	}
	resumed := requestToolSet(reqs[len(reqs)-1])
	if !resumed["write_file"] || !resumed["bash"] {
		t.Fatalf("resumed tools = %v, want the writer record to stay writable", resumed)
	}
	if bash, ok := requestToolSchema(reqs[len(reqs)-1], "bash"); !ok || strings.Contains(string(bash.Parameters), "Read-only shell command") {
		t.Fatalf("resumed bash = %+v ok=%v, want the ordinary bash tool", bash, ok)
	}
	meta, err := store.LoadMeta(out.Ref)
	if err != nil {
		t.Fatalf("LoadMeta after resume: %v", err)
	}
	if meta.ReadOnly == nil || *meta.ReadOnly {
		t.Fatalf("resumed record = %+v, want the posture now stored as writable", meta)
	}
}

func stripReadOnlyField(t *testing.T, store *SubagentStore, ref string) {
	t.Helper()
	path := store.metaPath(ref)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	delete(raw, "readOnly")
	data, err = json.Marshal(raw)
	if err != nil {
		t.Fatalf("encode meta: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write meta: %v", err)
	}
}

func requestToolSchema(req provider.Request, name string) (provider.ToolSchema, bool) {
	for _, schema := range req.Tools {
		if schema.Name == name {
			return schema, true
		}
	}
	return provider.ToolSchema{}, false
}

// A resume that loses the per-ref lock is a retryable settling condition, not a
// failed resume: the model must see the code that says "try shortly".
func TestResumeSettlingKeepsItsCode(t *testing.T) {
	root := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	runner := resumeRunner(t, store, root, oneTextProvider{})
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	out, err := runner.Run(ctx, RunSpec{Title: "settle", Task: "first", Kind: "task", Name: "settle", ParentMessages: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	release, err := store.lock(out.Ref)
	if err != nil {
		t.Fatalf("hold the ref lock: %v", err)
	}
	defer release()

	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	msgTool := NewSubagentMessageTool(runner, store, root)
	_, execErr := msgTool.Execute(resumeMessageContext(jm), json.RawMessage(`{"ref":"`+out.Ref+`","text":"again"}`))
	if !errors.Is(execErr, ErrSubagentSettling) {
		t.Fatalf("settling resume = %v, want ErrSubagentSettling", execErr)
	}
	if !strings.Contains(execErr.Error(), "subagent.settling") {
		t.Fatalf("settling resume code = %v, want subagent.settling", execErr)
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
	var guidance provider.Message
	for _, m := range sess.Snapshot() {
		if m.Role == provider.RoleUser && strings.Contains(m.Content, "continue from the prior findings") {
			guidance = m
			break
		}
	}
	if !guidance.HostAuthored {
		t.Fatalf("resumed guidance was stored as the user's words: %+v", guidance)
	}
	if !strings.Contains(guidance.Content, sessionstore.HostNoticePrefix) ||
		!strings.Contains(guidance.Content, "From the parent session") {
		t.Fatalf("resumed guidance lost its parent framing:\n%s", guidance.Content)
	}
}
