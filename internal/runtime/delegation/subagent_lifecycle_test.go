package delegation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/runtime/writeclaim"
	"reasonix/internal/safety/evidence"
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
	if !strings.Contains(answer, "Still running") {
		t.Fatalf("live answer is not labelled as a running snapshot:\n%s", answer)
	}
	if strings.Contains(answer, "Cancelled") {
		t.Fatalf("a running child's record says it was cancelled:\n%s", answer)
	}
}

// The cancelled label still has to say cancelled: the live snapshot and the
// stopped one are different states, and one label for both misreports one.
func TestReadResultKeepsTheCancelledLabel(t *testing.T) {
	workspace := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	run, err := store.PrepareFresh(SubagentSpec{ExecutionID: "exec-cancelled",
		Kind: "task", Name: "task", WorkspaceRoot: workspace,
		ParentSession: "parent-session", SystemPrompt: "sys", Registry: tool.NewRegistry(),
	})
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	run.Session.Add(provider.Message{Role: provider.RoleUser, Content: "investigate"})
	if err := store.MarkRunning(run); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.saveCancelledOrFailed(run, ctx); err != nil {
		t.Fatalf("saveCancelledOrFailed: %v", err)
	}
	run.Release()

	answer, status, err := store.ReadResult(run.Ref, "parent-session", workspace)
	if err != nil {
		t.Fatalf("ReadResult on a cancelled run: %v", err)
	}
	if status != sessionstore.SubagentCancelled {
		t.Fatalf("status = %q, want cancelled", status)
	}
	if !strings.Contains(answer, "Cancelled before a final answer") {
		t.Fatalf("cancelled record lost its label:\n%s", answer)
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
	ctx = jobs.WithSession(ctx, "parent-session")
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

// Background is the default where the session can carry it: an omitted flag
// must not fall back to the blocking path.
func TestSpawnDefaultsToBackgroundWhenAJobManagerExists(t *testing.T) {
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
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)

	done := make(chan struct{})
	var raw string
	var err error
	go func() {
		raw, err = NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"first"}]}`))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a spawn with an omitted run_in_background blocked instead of using the default")
	}
	if err != nil {
		t.Fatalf("default background Execute: %v", err)
	}
	var got struct {
		Background bool               `json:"background"`
		Agents     []backgroundResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw[:strings.Index(raw, "\n\n")]), &got); err != nil {
		t.Fatalf("answer is not the expected JSON: %v\n%s", err, raw)
	}
	if !got.Background || len(got.Agents) != 1 || got.Agents[0].Ref == "" || got.Agents[0].Job == "" {
		t.Fatalf("answer = %+v, want one background agent with a ref and a job", got)
	}
}

// A session with no job manager cannot carry background work. An omitted flag
// then means the ordinary foreground wait, while an explicit request still
// refuses rather than silently blocking.
func TestSpawnFallsBackToForegroundWithoutAJobManager(t *testing.T) {
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	registry.Add(fakeTool{name: "write_file"})
	registry.Add(fakeTool{name: "bash"})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 1,
		Provider: oneTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"t","task":"do it"}]}`))
	if err != nil {
		t.Fatalf("foreground fallback: %v", err)
	}
	var got struct {
		Agents []spawnResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("answer is not the expected JSON: %v\n%s", err, raw)
	}
	if len(got.Agents) != 1 || got.Agents[0].Head != "done" {
		t.Fatalf("answer = %+v, want the child's foreground answer", got)
	}
}

func TestBackgroundAnswerCarriesTheTouchedFiles(t *testing.T) {
	h := &RunHandle{
		store:  NewSubagentStore(testenv.TempDir(t)),
		answer: "done",
		read:   []string{"a.go"},
		wrote:  []string{"b.go"},
	}
	got, err := h.Answer()
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if !strings.Contains(got, "Read files: a.go") || !strings.Contains(got, "Wrote files: b.go") {
		t.Fatalf("answer = %q, want the touched paths the foreground result carries", got)
	}
}

// A resumed child reports what its new run touched, not every path its stored
// conversation touched before the resume.
func TestResumeReportsOnlyItsOwnTouchedPaths(t *testing.T) {
	root := testenv.TempDir(t)
	store := NewSubagentStore(testenv.TempDir(t))
	runner := resumeRunner(t, store, root, &resumeTouchedProvider{})
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	first, err := runner.Run(ctx, RunSpec{Title: "reader", Task: "first", Kind: "task", Name: "reader", ParentMessages: true})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if len(first.Read) != 1 || first.Read[0] != "a.go" {
		t.Fatalf("first run read = %v, want a.go", first.Read)
	}
	second, err := runner.Run(ctx, RunSpec{
		Title: "reader", Task: "continue", Kind: "task", Name: "reader",
		ResumeRef: first.Ref, HostGuidance: true, ParentMessages: true,
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if len(second.Read) != 1 || second.Read[0] != "c.go" {
		t.Fatalf("resumed read = %v, want only this run's c.go", second.Read)
	}
}

// resumeTouchedProvider asks for one read_file call per run, with a different
// path each time, so the two runs' reported paths tell each other apart.
type resumeTouchedProvider struct{ turn int }

func (*resumeTouchedProvider) Name() string { return "resume-touched" }

func (p *resumeTouchedProvider) Stream(context.Context, provider.Request) (<-chan provider.Chunk, error) {
	p.turn++
	ch := make(chan provider.Chunk, 3)
	if p.turn%2 == 1 {
		path := "a.go"
		if p.turn > 2 {
			path = "c.go"
		}
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "read-" + path, Name: "read_file", Arguments: `{"path":"` + path + `"}`}}
	} else if p.turn == 2 {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "first"}
	} else {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "second"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

type holdProvider struct{ release chan struct{} }

func (holdProvider) Name() string { return "hold" }

func (p holdProvider) Stream(ctx context.Context, _ provider.Request) (<-chan provider.Chunk, error) {
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	ch := make(chan provider.Chunk, 2)
	ch <- provider.Chunk{Type: provider.ChunkText, Text: "done"}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

type recordingCompletionObserver struct{ events chan jobs.CompletionEvent }

func (o recordingCompletionObserver) OnJobCompletion(_ context.Context, ev jobs.CompletionEvent) error {
	o.events <- ev
	return nil
}

func TestSpawnForegroundPromotesToBackgroundOnSteer(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	observed := make(chan jobs.CompletionEvent, 2)
	jm.SetCompletionObserver(recordingCompletionObserver{events: observed})
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	release := make(chan struct{})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: holdProvider{release: release}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	signal := make(chan struct{})
	ctx = tool.WithSteerSignal(ctx, signal)
	ctx = tool.WithUserSteerSignal(ctx, signal)

	done := make(chan string, 1)
	go func() {
		raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"first"}],"run_in_background":false}`))
		if err != nil {
			done <- "ERR: " + err.Error()
			return
		}
		done <- raw
	}()
	close(signal)
	var raw string
	select {
	case raw = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a foreground spawn did not yield to the steer")
	}
	if strings.HasPrefix(raw, "ERR:") {
		t.Fatal(raw)
	}
	var got struct {
		Background bool               `json:"background"`
		Agents     []backgroundResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw[:strings.Index(raw, "\n\n")]), &got); err != nil {
		t.Fatalf("promoted answer is not the expected JSON: %v\n%s", err, raw)
	}
	if !got.Background || len(got.Agents) != 1 || got.Agents[0].Job == "" || got.Agents[0].Ref == "" {
		t.Fatalf("promoted answer = %+v, want one running job", got)
	}
	close(release)
	select {
	case ev := <-observed:
		if ev.JobID != got.Agents[0].Job {
			t.Fatalf("completion = %+v, want job %s", ev, got.Agents[0].Job)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the promoted job did not notify its completion")
	}
}

// Only the user's own guidance may leave a foreground batch in the background:
// a host notice — a child's message_parent is one — must not reshape the call.
func TestSpawnForegroundKeepsWaitingThroughHostGuidance(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: &holdStartedProvider{started: started, release: release},
		Store:    NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	hostSignal, userSignal := make(chan struct{}), make(chan struct{})
	ctx = tool.WithSteerSignal(ctx, hostSignal)
	ctx = tool.WithUserSteerSignal(ctx, userSignal)

	done := make(chan string, 1)
	go func() {
		raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"first"}],"run_in_background":false}`))
		if err != nil {
			done <- "ERR: " + err.Error()
			return
		}
		done <- raw
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the child never started")
	}
	close(hostSignal)
	select {
	case raw := <-done:
		t.Fatalf("host guidance ended a foreground batch: %s", raw)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case raw := <-done:
		var got struct {
			Agents []spawnResult `json:"agents"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("foreground answer = %q: %v", raw, err)
		}
		if len(got.Agents) != 1 || got.Agents[0].Head != "held-answer" {
			t.Fatalf("foreground answer = %+v, want the answer collected in-turn", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the foreground batch did not return after its child finished")
	}
}

type holdStartedProvider struct {
	started chan struct{}
	release chan struct{}
}

func (*holdStartedProvider) Name() string { return "hold-started" }

func (p *holdStartedProvider) Stream(ctx context.Context, _ provider.Request) (<-chan provider.Chunk, error) {
	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	ch := make(chan provider.Chunk, 2)
	ch <- provider.Chunk{Type: provider.ChunkText, Text: "held-answer"}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func TestSpawnForegroundCollectsItsOwnResultWithoutACompletionTurn(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	observed := make(chan jobs.CompletionEvent, 1)
	jm.SetCompletionObserver(recordingCompletionObserver{events: observed})
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 1,
		Provider: oneTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"first"}],"run_in_background":false}`))
	if err != nil {
		t.Fatalf("foreground Execute: %v", err)
	}
	var got struct {
		Agents []spawnResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("foreground answer is not the expected JSON: %v\n%s", err, raw)
	}
	if len(got.Agents) != 1 || got.Agents[0].Head != "done" || got.Agents[0].Job == "" {
		t.Fatalf("foreground answer = %+v, want the child answer and its job id", got)
	}
	select {
	case ev := <-observed:
		t.Fatalf("a collected foreground job notified a completion turn: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

// finishOrHoldProvider answers the fast child at once and holds the slow one
// until release, so a foreground batch can be steered with one child terminal.
type finishOrHoldProvider struct {
	fastDone chan struct{}
	release  chan struct{}
	once     sync.Once
}

func (*finishOrHoldProvider) Name() string { return "finish-or-hold" }

func (p *finishOrHoldProvider) Stream(ctx context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 2)
	if strings.Contains(lastUserContent(req.Messages), "hold") {
		select {
		case <-p.release:
		case <-ctx.Done():
		}
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "slow-answer"}
	} else {
		p.once.Do(func() { close(p.fastDone) })
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "fast-answer"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func lastUserContent(msgs []provider.Message) string {
	for i := range slices.Backward(msgs) {
		if msgs[i].Role == provider.RoleUser {
			return msgs[i].Content
		}
	}
	return ""
}

// A child that finished before the steer must keep its answer in the promoted
// result: its completion notification was suppressed, so no later turn can
// arrive to carry it.
func TestSpawnForegroundPromoteKeepsFinishedChildrensAnswers(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	observed := make(chan jobs.CompletionEvent, 2)
	jm.SetCompletionObserver(recordingCompletionObserver{events: observed})
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	prov := &finishOrHoldProvider{fastDone: make(chan struct{}), release: make(chan struct{})}
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: prov,
		Store: NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	signal := make(chan struct{})
	ctx = tool.WithSteerSignal(ctx, signal)
	ctx = tool.WithUserSteerSignal(ctx, signal)

	done := make(chan string, 1)
	go func() {
		raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"fast","task":"finish quickly"},{"title":"slow","task":"hold until released"}],"run_in_background":false}`))
		if err != nil {
			done <- "ERR: " + err.Error()
			return
		}
		done <- raw
	}()

	select {
	case <-prov.fastDone:
	case <-time.After(10 * time.Second):
		t.Fatal("the fast child never answered")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		views := jm.RunningForSession("parent-session")
		if len(views) == 1 && views[0].Label == "slow" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("running jobs = %+v, want only the slow child", views)
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(signal)

	var raw string
	select {
	case raw = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the foreground spawn did not yield to the steer")
	}
	if strings.HasPrefix(raw, "ERR:") {
		t.Fatal(raw)
	}
	var got struct {
		Background bool `json:"background"`
		Agents     []struct {
			Title  string `json:"title"`
			Ref    string `json:"ref"`
			Job    string `json:"job"`
			Status string `json:"status"`
			Head   string `json:"head"`
		} `json:"agents"`
	}
	body := raw
	if i := strings.Index(raw, "\n\n"); i >= 0 {
		body = raw[:i]
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("promoted answer is not the expected JSON: %v\n%s", err, raw)
	}
	var fastJob, slowJob string
	for _, a := range got.Agents {
		switch a.Title {
		case "fast":
			fastJob = a.Job
			if a.Status != string(jobs.Done) || !strings.Contains(a.Head, "fast-answer") {
				t.Fatalf("finished child = %+v, want done with its answer", a)
			}
		case "slow":
			slowJob = a.Job
			if a.Status != string(jobs.Running) || a.Head != "" {
				t.Fatalf("running child = %+v, want running without an answer", a)
			}
		}
	}
	if !got.Background || fastJob == "" || slowJob == "" {
		t.Fatalf("promoted answer = %+v, want both children with job ids", got)
	}

	close(prov.release)
	select {
	case ev := <-observed:
		if ev.JobID != slowJob {
			t.Fatalf("completion = %+v, want the slow job %s", ev, slowJob)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the promoted slow child did not notify its completion")
	}
	select {
	case ev := <-observed:
		t.Fatalf("a finished promoted child opened a completion turn: %+v", ev)
	case <-time.After(300 * time.Millisecond):
	}
}

// A background child outlives the turn that started it, but its progress still
// belongs to the session's stream: the desktop panel reads phases, and the job
// log alone leaves a live batch reading as finished.
func TestBackgroundProgressReachesTheCallSink(t *testing.T) {
	sink := &recordingSink{}
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: oneTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", sink, nil, false)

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
	waitForNoUnfinished(t, jm)

	statuses := sink.named(event.SubagentProgressStatusName)
	if len(statuses) == 0 {
		t.Fatal("a background child's progress never reached the call sink")
	}
	seenRunning, seenTerminal := false, false
	for _, e := range statuses {
		if e.Tool.ID != "call-1/0" || e.Tool.ParentID != "call-1" {
			t.Fatalf("status event carries id %q parent %q", e.Tool.ID, e.Tool.ParentID)
		}
		switch e.Tool.Output {
		case phaseRunning:
			seenRunning = true
		case phaseCompleted:
			seenTerminal = true
		}
	}
	if !seenRunning || !seenTerminal {
		t.Fatalf("background statuses = %v, want a running start and one terminal", statuses)
	}
}

// A sub-agent runs at the model's automatic depth: the parent turn's request
// level is the parent's own choice, and a child does not inherit it.
func TestASubagentRunsAtTheModelsAutomaticDepth(t *testing.T) {
	capture := &captureProvider{}
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: capture,
		Store: NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	base := agent.WithParentSession(context.Background(), "parent-session")
	base = agent.WithCallContext(base, "call-1", event.Discard, nil, false)

	if _, err := runner.Run(base, RunSpec{Title: "t", Task: "do it"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	reqs := capture.snapshot()
	if len(reqs) == 0 || reqs[0].EffortOverride != "" {
		t.Fatalf("child requests carried %+v, want the model's automatic depth", reqs)
	}
}

// Images the task text names are resolved before the child starts, so a
// background run must carry them too: otherwise it is routed to the vision
// role and handed nothing to look at.
func TestBackgroundRunCarriesTheTasksImageCandidates(t *testing.T) {
	capture := &captureProvider{}
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: capture, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithTaskImageBinder(ctx, func(ctx context.Context, _ string) context.Context {
		return agent.WithSubagentImageCandidates(ctx, []string{"img-1"})
	})
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)

	raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"a","task":"look at img-1"}],"run_in_background":true}`))
	if err != nil {
		t.Fatalf("background Execute: %v", err)
	}
	if !strings.Contains(raw, `"background":true`) {
		t.Fatalf("answer = %q, want a background result", raw)
	}
	waitForNoUnfinished(t, jm)

	found := false
	for _, req := range capture.snapshot() {
		for _, m := range req.Messages {
			for _, img := range m.Images {
				if img == "img-1" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("background child requests never carried the task's image: %+v", capture.snapshot())
	}
}

// A narrowing that names none of the base tools must refuse, not fall back to
// the whole parent registry: empty means "nothing matched", never "everything".
func TestSpawnRefusesANarrowingThatNamesNoBaseTool(t *testing.T) {
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	registry.Add(fakeTool{name: "grep", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: oneTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	_, err := runner.Run(context.Background(), RunSpec{Title: "t", Task: "x", Tools: []string{"grep"}})
	if err == nil || !strings.Contains(err.Error(), "read_file") {
		t.Fatalf("tools [grep] = %v, want a refusal naming the base tools", err)
	}
}

// A configured limit has to reach the spawn path: the slot is taken before the
// child starts and returned when the run ends.
func TestRunWaitsForASubagentSlot(t *testing.T) {
	scheduler := writeclaim.NewSubagentScheduler(1, 0)
	held, err := scheduler.Acquire(context.Background(), writeclaim.AcquireRequest{Label: "held"})
	if err != nil {
		t.Fatalf("hold a slot: %v", err)
	}
	defer held()
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Scheduler: scheduler,
		Provider: oneTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, RunSpec{Title: "t", Task: "x"})
		done <- err
	}()
	waitForQueued(t, scheduler)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued child = %v, want the context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued child did not return after cancellation")
	}
}

// A read-only child is not a writer, so a held writer slot must not queue it.
func TestReadOnlyChildrenDoNotTakeAWriterSlot(t *testing.T) {
	scheduler := writeclaim.NewSubagentScheduler(0, 1)
	held, err := scheduler.Acquire(context.Background(), writeclaim.AcquireRequest{Writer: true, Label: "held"})
	if err != nil {
		t.Fatalf("hold a writer slot: %v", err)
	}
	defer held()
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Scheduler: scheduler,
		Provider: oneTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	if _, err := runner.Run(context.Background(), RunSpec{Title: "r", Task: "x", ReadOnly: true}); err != nil {
		t.Fatalf("read-only child with a held writer slot = %v, want it to run", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, RunSpec{Title: "w", Task: "x"})
		done <- err
	}()
	waitForQueued(t, scheduler)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued writer = %v, want the context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued writer did not return after cancellation")
	}
}

func waitForQueued(t *testing.T, scheduler *writeclaim.SubagentScheduler) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for scheduler.Queued() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the run never waited for a slot")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The job heartbeat follows what the child actually did, never a clock: an
// unconditional beat keeps a stuck child looking alive forever.
func TestProgressHeartbeatBeatsOnlyOnNewActivity(t *testing.T) {
	tracker := newProgressTracker(event.Discard, "c", "call", nil)
	if _, ok := tracker.advance(); ok {
		t.Fatal("a fresh tracker has nothing to report")
	}
	tracker.track(event.Event{Kind: event.Text, Text: "hello"})
	if _, ok := tracker.advance(); !ok {
		t.Fatal("new child activity must beat")
	}
	if _, ok := tracker.advance(); ok {
		t.Fatal("a repeat with no new activity must not beat")
	}
	tracker.track(event.Event{Kind: event.ToolDispatch, Tool: event.Tool{ID: "t", Name: "read_file"}})
	steps, ok := tracker.advance()
	if !ok || steps != 1 {
		t.Fatalf("tool round = %d new steps, beat=%v; want exactly one", steps, ok)
	}
	if _, ok := tracker.advance(); ok {
		t.Fatal("the same tool round must not be reported twice")
	}
}

// A failed background run must tell the job why it failed: the stored record
// refuses to be read as an answer, so the handle carries the cause.
func TestBackgroundAnswerReportsWhyARunFailed(t *testing.T) {
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: failingProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(context.Background(), "parent-session")
	h, err := runner.Start(ctx, RunSpec{Title: "t", Task: "x"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.SetJobWriter(context.Background(), io.Discard)
	<-h.Done
	if _, err := h.Answer(); err == nil || !strings.Contains(err.Error(), "provider exploded") {
		t.Fatalf("Answer = %v, want the run's failure cause", err)
	}
}

type failingProvider struct{}

func (failingProvider) Name() string { return "failing" }

func (failingProvider) Stream(context.Context, provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 1)
	ch <- provider.Chunk{Type: provider.ChunkError, Err: errors.New("provider exploded")}
	close(ch)
	return ch, nil
}

// The run record names the job that carries it, so the panel can stop a
// background child after the spawning call has already returned.
func TestBackgroundRunRecordsItsJobForThePanel(t *testing.T) {
	store := NewSubagentStore(testenv.TempDir(t))
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: oneTextProvider{}, Store: store,
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")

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
	waitForNoUnfinished(t, jm)
	meta, err := store.LoadMeta(got.Agents[0].Ref)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if meta.JobID != got.Agents[0].Job || meta.JobID == "" {
		t.Fatalf("run job = %q, want %q", meta.JobID, got.Agents[0].Job)
	}
}

// A background child's receipts ride its job, so the turn that collects the
// job merges the child's writes into its own ledger.
func TestBackgroundChildEvidenceRidesItsJob(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	registry.Add(fakeTool{name: "write_file"})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2,
		Provider: &toolCallThenTextProvider{}, Store: NewSubagentStore(testenv.TempDir(t)),
		SystemPrompt: "sys",
		RunOptions:   func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")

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
	waitForNoUnfinished(t, jm)
	summary, ready := jm.TryLeaseEvidenceForSession("parent-session", got.Agents[0].Job)
	if !ready || len(summary.Receipts) == 0 {
		t.Fatalf("job evidence = %+v ready=%v, want the child's write receipt", summary, ready)
	}
}

// toolCallThenTextProvider asks for one write_file call, then answers, so the
// child's run records a receipt.
type toolCallThenTextProvider struct{ turn int }

func (p *toolCallThenTextProvider) Name() string { return "tool-then-text" }

func (p *toolCallThenTextProvider) Stream(context.Context, provider.Request) (<-chan provider.Chunk, error) {
	p.turn++
	ch := make(chan provider.Chunk, 3)
	if p.turn == 1 {
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "call-1", Name: "write_file", Arguments: `{"path":"a.go","content":"x"}`}}
	} else {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "done"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func waitForNoUnfinished(t *testing.T, jm *jobs.Manager) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for jm.HasUnfinishedForSession("parent-session") {
		if time.Now().After(deadline) {
			t.Fatal("a background job did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// oneTextProvider answers with a single final text, so a child ends without a
// tool round.
type oneTextProvider struct{}

func (oneTextProvider) Name() string { return "one-text" }

func (oneTextProvider) Stream(_ context.Context, _ provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 2)
	ch <- provider.Chunk{Type: provider.ChunkText, Text: "done"}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

// captureProvider records what the child asked its model for.
type captureProvider struct {
	mu   sync.Mutex
	reqs []provider.Request
}

func (*captureProvider) Name() string { return "capture" }

func (p *captureProvider) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	ch := make(chan provider.Chunk, 2)
	ch <- provider.Chunk{Type: provider.ChunkText, Text: "saw it"}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func (p *captureProvider) snapshot() []provider.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]provider.Request(nil), p.reqs...)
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
	ctx = jobs.WithSession(ctx, "parent-session")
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

// Background is the default only where a persisted parent session can carry
// the child; without one the omitted flag keeps the foreground path.
func TestSpawnDefaultsToForegroundWithoutAPersistedParentSession(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: oneTextProvider{},
		Store: NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := jobs.WithManager(context.Background(), jm)
	ctx = jobs.WithSession(ctx, "ephemeral")
	raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"t","task":"do it"}]}`))
	if err != nil {
		t.Fatalf("foreground default: %v", err)
	}
	var got struct {
		Background bool          `json:"background"`
		Agents     []spawnResult `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("answer is not the expected JSON: %v\n%s", err, raw)
	}
	if got.Background || len(got.Agents) != 1 || got.Agents[0].Head != "done" {
		t.Fatalf("answer = %+v, want the foreground child's answer", got)
	}
}

// An explicit background request needs both a manager and a persisted parent;
// without either it is refused instead of returning a batch that cannot run.
func TestSpawnRefusesExplicitBackgroundWithoutAPersistedParentSession(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	defer jm.CloseWithGrace(2 * time.Second)
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: oneTextProvider{},
		Store: NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := jobs.WithManager(context.Background(), jm)
	_, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"t","task":"do it"}],"run_in_background":true}`))
	if err == nil || !strings.Contains(err.Error(), "run_in_background is not available") {
		t.Fatalf("explicit background without a parent session = %v, want a refusal", err)
	}
}

// An empty started-id list means nothing opened, not "every job in the
// session": a failed batch must not wait on unrelated background work.
func TestSpawnForegroundDoesNotWaitOnUnrelatedJobsWhenEveryChildFailsToOpen(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	jm.StartForSession("parent-session", "bash", "blocker", func(ctx context.Context, _ io.Writer) (string, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "", nil
	})
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: oneTextProvider{},
		Store: NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ctx := agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session")
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	done := make(chan string, 1)
	go func() {
		raw, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"bad","task":"do it","tools":["grep"]}],"run_in_background":false}`))
		if err != nil {
			done <- "ERR: " + err.Error()
			return
		}
		done <- raw
	}()
	select {
	case raw := <-done:
		if strings.HasPrefix(raw, "ERR:") {
			t.Fatal(raw)
		}
		var got struct {
			Agents []spawnResult `json:"agents"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("answer is not the expected JSON: %v\n%s", err, raw)
		}
		if len(got.Agents) != 1 || !strings.Contains(got.Agents[0].Error, "read_file") {
			t.Fatalf("answer = %+v, want the tool-narrowing error", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the foreground spawn waited on an unrelated job")
	}
}

// A foreground spawn collects the children itself, so their receipts must
// enter the calling turn's ledger just as a background job's do.
func TestSpawnForegroundMergesChildEvidenceIntoTheCallingTurn(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(func() { jm.CloseWithGrace(2 * time.Second) })
	registry := tool.NewRegistry()
	registry.Add(fakeTool{name: "read_file", readOnly: true})
	registry.Add(fakeTool{name: "write_file"})
	runner := &Runner{RunnerOptions{
		Registry: registry, MaxDepth: 2, Provider: &toolCallThenTextProvider{},
		Store: NewSubagentStore(testenv.TempDir(t)), SystemPrompt: "sys",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options { return agent.Options{} },
	}}
	ledger := evidence.NewLedger()
	ctx := evidence.WithLedger(agent.WithParentSession(jobs.WithManager(context.Background(), jm), "parent-session"), ledger)
	ctx = jobs.WithSession(ctx, "parent-session")
	ctx = agent.WithCallContext(ctx, "call-1", event.Discard, nil, false)
	if _, err := NewSpawner(runner).Execute(ctx, json.RawMessage(`{"tasks":[{"title":"writer","task":"write a file"}],"run_in_background":false}`)); err != nil {
		t.Fatalf("foreground spawn: %v", err)
	}
	if _, ok := ledger.LatestSuccessfulMutationIndex(); !ok {
		t.Fatal("the foreground child's write did not reach the calling turn's ledger")
	}
}
