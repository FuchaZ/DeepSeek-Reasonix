package delegation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/tools/jobs"
)

// A cancelled run is the caller stopping the child, not the child failing.
// Recording it as failed is what told the user a research task had broken when
// they had cancelled it.
func TestSaveCancelledOrFailedKeepsCancellation(t *testing.T) {
	store := NewSubagentStore(testenv.TempDir(t))
	run, err := store.PrepareFresh(SubagentSpec{ExecutionID: "exec-cancel",
		Kind:          "task",
		Name:          "task",
		WorkspaceRoot: testenv.TempDir(t),
		ParentSession: "parent-session",
		SystemPrompt:  "sys",
		Registry:      tool.NewRegistry(),
	})
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	defer run.Release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.saveCancelledOrFailed(run, ctx); err != nil {
		t.Fatalf("saveCancelledOrFailed: %v", err)
	}
	meta, err := store.LoadMeta(run.Ref)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if meta.Status != sessionstore.SubagentCancelled {
		t.Fatalf("status = %q, want cancelled", meta.Status)
	}
}

func TestSaveCancelledOrFailedRecordsAFailureAsFailed(t *testing.T) {
	store := NewSubagentStore(testenv.TempDir(t))
	run, err := store.PrepareFresh(SubagentSpec{ExecutionID: "exec-fail",
		Kind:          "task",
		Name:          "task",
		WorkspaceRoot: testenv.TempDir(t),
		ParentSession: "parent-session",
		SystemPrompt:  "sys",
		Registry:      tool.NewRegistry(),
	})
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	defer run.Release()
	if err := store.saveCancelledOrFailed(run, context.Background()); err != nil {
		t.Fatalf("saveCancelledOrFailed: %v", err)
	}
	meta, err := store.LoadMeta(run.Ref)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if meta.Status != sessionstore.SubagentFailed {
		t.Fatalf("status = %q, want failed", meta.Status)
	}
}

// A reader that asks while a child still runs is owed what it has written, not
// "not found": the transcript file is only saved at the end, so the live copy is
// the only place the work exists.
func TestReadResultServesALiveRun(t *testing.T) {
	workspace := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	run, err := store.PrepareFresh(SubagentSpec{ExecutionID: "exec-live",
		Kind:          "task",
		Name:          "task",
		WorkspaceRoot: workspace,
		ParentSession: "parent-session",
		SystemPrompt:  "sys",
		Registry:      tool.NewRegistry(),
	})
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	defer run.Release()
	run.Session.Add(provider.Message{Role: provider.RoleUser, Content: "investigate"})
	run.Session.Add(provider.Message{Role: provider.RoleAssistant, Content: "found the caller"})
	// MarkRunning is what publishes the live copy; the per-ref lock stays held
	// until Release, which is the window a reader has to work in.
	if err := store.MarkRunning(run); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}

	answer, status, err := store.ReadResult(run.Ref, "parent-session", workspace)
	if err != nil {
		t.Fatalf("ReadResult on a live run: %v", err)
	}
	if status != sessionstore.SubagentRunning {
		t.Fatalf("status = %q, want running", status)
	}
	if !strings.Contains(answer, "found the caller") {
		t.Fatalf("live answer omitted what the child had written:\n%s", answer)
	}
}

// The progress tracker is the producer the desktop's reducers already expect:
// one terminal status per child, nothing after it, and the child card's id.
func TestProgressTrackerEmitsTerminalOnceAndKeepsIds(t *testing.T) {
	sink := &recordingSink{}
	tracker := newProgressTracker(sink, "call-1/0", "call-1", &event.Profile{Name: "explore"})
	tracker.track(event.Event{Kind: event.Reasoning, Text: "thinking"})
	tracker.track(event.Event{Kind: event.Text, Text: "answer"})
	tracker.finish(false, nil)
	tracker.finish(false, nil)

	statuses := sink.named(event.SubagentProgressStatusName)
	terminal := 0
	for _, e := range statuses {
		if e.Tool.ID != "call-1/0" || e.Tool.ParentID != "call-1" {
			t.Fatalf("status event carries id %q parent %q", e.Tool.ID, e.Tool.ParentID)
		}
		switch e.Tool.Output {
		case phaseCompleted, phaseFailed, phaseCancelled:
			terminal++
		}
	}
	if terminal != 1 {
		t.Fatalf("terminal statuses = %d, want exactly 1", terminal)
	}
	if last := statuses[len(statuses)-1]; last.Tool.Output != phaseCompleted {
		t.Fatalf("last status = %q, want the terminal", last.Tool.Output)
	}
	if got := sink.named(event.SubagentProgressTextName); len(got) != 1 {
		t.Fatalf("text previews = %d, want 1", len(got))
	}
}

func TestProgressTrackerReportsFailureAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cancelled bool
		err       error
		want      string
	}{
		{"failure", false, context.DeadlineExceeded, phaseFailed},
		{"cancellation", true, context.Canceled, phaseCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			tracker := newProgressTracker(sink, "c", "", nil)
			tracker.finish(tc.cancelled, tc.err)
			statuses := sink.named(event.SubagentProgressStatusName)
			if len(statuses) != 1 || statuses[0].Tool.Output != tc.want {
				t.Fatalf("statuses = %+v, want one %q", statuses, tc.want)
			}
		})
	}
}

// A background run must refuse when there is nowhere to persist the answer,
// rather than start work whose result nobody can read.
func TestStartRequiresAPersistedParentSession(t *testing.T) {
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 1,
		Store:      NewSubagentStore(testenv.TempDir(t)),
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	_, err := runner.Start(context.Background(), RunSpec{Title: "t", Task: "do it"})
	if err == nil || !strings.Contains(err.Error(), "persisted parent session") {
		t.Fatalf("Start without a parent session = %v, want a refusal naming the missing session", err)
	}
}

// The spawn schema must advertise the background switch, or a model can never
// ask for it no matter what the description says.
func TestSpawnerSchemaAdvertisesBackground(t *testing.T) {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal((&Spawner{}).Schema(), &schema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if _, ok := schema.Properties["run_in_background"]; !ok {
		t.Fatal("spawn_agents schema has no run_in_background property")
	}
}

// Background asked for where no job manager exists must refuse, not silently
// block for minutes — that would be the opposite of what was asked.
func TestBackgroundRefusesWithoutAJobManager(t *testing.T) {
	s := NewSpawner(&Runner{RunnerOptions{Registry: tool.NewRegistry(), MaxDepth: 1}})
	_, err := s.Execute(context.Background(), json.RawMessage(`{"tasks":[{"title":"t","task":"do it"}],"run_in_background":true}`))
	if err == nil || !strings.Contains(err.Error(), "run_in_background is not available") {
		t.Fatalf("background without a job manager = %v", err)
	}
}

// Asks for two background tasks and returns at once, naming a ref and a job per
// child. The children run on a provider that never answers, which is exactly the
// case a blocking call would hang on.
func TestBackgroundStartsJobsAndReturnsImmediately(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	// The children run on a provider that never answers, so only the manager's
	// own teardown ends them; a graceful close does that inside the grace.
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: blockingProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)

	started := time.Now()
	raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"first"},{"title":"b","task":"second"}],"run_in_background":true}`))
	if err != nil {
		t.Fatalf("background Execute: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("background call blocked for %s", elapsed)
	}
	var got struct {
		Background bool               `json:"background"`
		Agents     []backgroundResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw[:strings.Index(raw, "\n\n")]), &got); err != nil {
		t.Fatalf("answer is not the expected JSON: %v\n%s", err, raw)
	}
	if !got.Background || len(got.Agents) != 2 {
		t.Fatalf("answer = %+v, want two background agents", got)
	}
	for _, a := range got.Agents {
		if a.Ref == "" || a.Job == "" {
			t.Fatalf("agent %+v is missing its ref or job", a)
		}
	}
}

// Sink that keeps what a tracker emitted, so a test can assert on the wire
// contract rather than on internal counters.
type recordingSink struct {
	event.AuditForwarder
	events []event.Event
}

func (s *recordingSink) Emit(e event.Event) { s.events = append(s.events, e) }

func (s *recordingSink) named(name string) []event.Event {
	var out []event.Event
	for _, e := range s.events {
		if e.Kind == event.ToolProgress && e.Tool.Name == name {
			out = append(out, e)
		}
	}
	return out
}

// blockingProvider never produces a chunk, so a child run started on it stays
// running until its context ends.
type blockingProvider struct{}

func (blockingProvider) Name() string { return "blocking" }

func (blockingProvider) Stream(ctx context.Context, _ provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk)
	go func() {
		defer close(ch)
		<-ctx.Done()
	}()
	return ch, nil
}

// A stopped job must end its child. Running the child on context.Background()
// was how it did not: the job waited on a child that had nothing telling it to
// stop, so the window sat on "the process has not exited yet" forever.
func TestBackgroundJobCancellationEndsTheChild(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: blockingProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)

	raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"first"}],"run_in_background":true}`))
	if err != nil {
		t.Fatalf("background Execute: %v", err)
	}
	var got struct {
		Agents []backgroundResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw[:strings.Index(raw, "\n\n")]), &got); err != nil || len(got.Agents) != 1 {
		t.Fatalf("answer = %q", raw)
	}
	jobID := got.Agents[0].Job

	// Give the child a moment to start, then stop the job the way the UI does.
	time.Sleep(200 * time.Millisecond)
	if !jm.Kill(jobID) {
		t.Fatalf("job %q could not be stopped", jobID)
	}
	// Kill flips the status synchronously, so status is not the signal: the
	// question is whether the job's own goroutine let go of the child.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !jm.HasUnfinishedForSession("parent-session") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the job was still waiting on its child long after it was stopped")
}
