package delegation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/planmode"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/tools/jobs"
)

const (
	SpawnToolName    = "spawn_agents"
	maxSpawnTasks    = 8
	spawnHeadBudget  = 8000
	spawnHeadMin     = 600
	spawnHeadMax     = 2000
	spawnTitleRunes  = 80
	spawnReadToolRef = "read_subagent_result"
	// Names the paired tool inside a description, so producer and reader cannot
	// drift apart by a rename.
	spawnToolRef     = "spawn_agents"
	spawnWaitToolRef = "wait"
	// subagentHeartbeat is how often a background child reports that it is
	// still working. It must sit well under the manager's stalled window, or a
	// healthy child is reported silent between two beats.
	subagentHeartbeat = 30 * time.Second
)

type Spawner struct{ runner *Runner }

func NewSpawner(runner *Runner) *Spawner { return &Spawner{runner: runner} }

func (*Spawner) Name() string { return SpawnToolName }

func (*Spawner) Description() string {
	return "Run independent tasks in parallel, each in its own fresh session that does not see this conversation. A sub-agent has four tools: read_file, write_file, bash and message_parent. In plan mode it can only read. Give each task a short title and a self-contained task. Every sub-agent's full answer is archived; you get back its title, a reference, and the opening of its answer. When an answer is cut off, read the rest with " + spawnReadToolRef + " using the reference. Each result also lists the files the sub-agent read and wrote, so you can open the exact ones yourself. Do not delegate reading a file you are about to edit: read it yourself. Use sub-agents for broad searches, for questions that need only a conclusion, and for independent work that can run in parallel. Sub-agents cannot start sub-agents.\n\nIn a session with background jobs this call runs the sub-agents in the background: it returns at once with a job id per child, they keep running across turns, and each result arrives as a new turn. Set run_in_background=false to hold this turn until every task finishes; mid-turn guidance from the user cannot be read until it returns, so reserve that for short work. If the user's guidance does arrive while a foreground call is waiting, the unfinished sub-agents are left running in the background and the call returns their job ids; read the guidance at your next model request. In a session that cannot carry background work — no job manager or no persisted parent session — the call waits in the foreground, and an explicit background request is refused. Collect a background result with " + spawnWaitToolRef + " or " + spawnReadToolRef + " when you need it sooner. While a child runs, send it more guidance with send_subagent_message and its ref; it reads that at its next tool call. The job id in each result can be stopped with kill_shell."
}

func (*Spawner) Schema() json.RawMessage {
	return json.RawMessage(`{
"type":"object",
"properties":{
  "tasks":{
    "type":"array",
    "minItems":1,
    "maxItems":8,
    "description":"Independent tasks to run at the same time.",
    "items":{
      "type":"object",
      "properties":{
        "title":{"type":"string","description":"Short label for the task, shown to the user."},
        "task":{"type":"string","description":"What to find out. Be specific about the evidence or summary to return."},
        "tools":{"type":"array","items":{"type":"string"},"description":"Optional narrowing of the sub-agent tools: any of read_file, write_file, bash."}
      },
      "required":["title","task"],
      "additionalProperties":false
    }
  },
  "run_in_background":{"type":"boolean","description":"Defaults to true in a session with background jobs: return at once with a job id per child, and their results arrive as new turns. Set false to hold this turn until every task finishes; mid-turn guidance cannot be read until it returns, so use that only for short work. If the user's guidance arrives during a foreground wait, the unfinished children keep running in the background and the call returns their job ids. In a session that cannot carry background work (no job manager or no persisted parent session) the call waits in the foreground; true there is refused."}
},
"required":["tasks"],
"additionalProperties":false
}`)
}

func (*Spawner) ReadOnly() bool { return false }

func (*Spawner) PlanModeSafe() bool { return true }

func (*Spawner) CapabilityAliases() []string { return []string{"task:subagent"} }

func (*Spawner) ResolveProfile(args json.RawMessage) *event.Profile {
	var p struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(args, &p); err != nil || len(p.Tasks) == 0 {
		return &event.Profile{Name: SpawnToolName}
	}
	return &event.Profile{Name: SpawnToolName, Count: len(p.Tasks)}
}

type spawnTask struct {
	Title string   `json:"title"`
	Task  string   `json:"task"`
	Tools []string `json:"tools"`
}

// backgroundResult is one child a background call started, or one a promoted
// foreground call reports: the ref an answer is read back through, the job that
// carries it, and for a promoted child that already finished, its answer.
type backgroundResult struct {
	Title  string      `json:"title"`
	Ref    string      `json:"ref,omitempty"`
	Job    string      `json:"job,omitempty"`
	Status jobs.Status `json:"status,omitempty"`
	Chars  int         `json:"chars,omitempty"`
	Head   string      `json:"head,omitempty"`
	More   bool        `json:"more,omitempty"`
	Read   []string    `json:"read,omitempty"`
	Wrote  []string    `json:"wrote,omitempty"`
	Error  string      `json:"error,omitempty"`
}

type spawnResult struct {
	Title string   `json:"title"`
	Ref   string   `json:"ref,omitempty"`
	Job   string   `json:"job,omitempty"`
	Chars int      `json:"chars"`
	Head  string   `json:"head,omitempty"`
	More  bool     `json:"more,omitempty"`
	Read  []string `json:"read,omitempty"`
	Wrote []string `json:"wrote,omitempty"`
	Error string   `json:"error,omitempty"`
}

func (s *Spawner) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if s == nil || s.runner == nil {
		return "", fmt.Errorf("sub-agents are not available in this session")
	}
	var p struct {
		Tasks           []spawnTask `json:"tasks"`
		RunInBackground *bool       `json:"run_in_background"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", fmt.Errorf("arguments must be {tasks: [{title, task}]}: %w", err)
	}
	if len(p.Tasks) == 0 {
		return "", fmt.Errorf("tasks must not be empty")
	}
	if len(p.Tasks) > maxSpawnTasks {
		return "", fmt.Errorf("at most %d tasks per call", maxSpawnTasks)
	}
	for i, t := range p.Tasks {
		if strings.TrimSpace(t.Task) == "" {
			return "", fmt.Errorf("task %d has no task text", i+1)
		}
	}
	// Background is the default only where the session can carry it: a job
	// manager and a persisted parent session. Without both, an omitted flag
	// takes the foreground path; an explicit request is refused.
	_, hasJobs := jobs.FromContext(ctx)
	hasParent := strings.TrimSpace(agent.ParentSession(ctx)) != ""
	if p.RunInBackground == nil {
		if hasJobs && hasParent {
			return s.background(ctx, p.Tasks)
		}
	} else if *p.RunInBackground {
		if !hasJobs || !hasParent {
			return "", fmt.Errorf("run_in_background is not available in this session (needs a background job manager and a persisted parent session); call %s without it to wait for the results", spawnToolRef)
		}
		return s.background(ctx, p.Tasks)
	}
	return s.foreground(ctx, p.Tasks)
}

// background opens every task under jobs.Manager and answers at once. Each job
// carries one child: the child outlives this turn, and the job completing is
// what opens the next turn with its result. The call refuses when the session
// has no job manager (a headless run), because falling back to a blocking call
// would be the opposite of what run_in_background asked for.
func (s *Spawner) background(ctx context.Context, tasks []spawnTask) (string, error) {
	jm, ok := jobs.FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("run_in_background is not available in this session (no background job manager); call %s without it to wait for the results", spawnToolRef)
	}
	session := jobs.SessionFromContext(ctx)
	out := make([]backgroundResult, len(tasks))
	for i, t := range tasks {
		child := s.startChild(ctx, jm, session, t, i, true)
		if child.err != nil {
			out[i] = backgroundResult{Title: child.title, Error: child.err.Error()}
			continue
		}
		out[i] = backgroundResult{Title: child.title, Ref: child.handle.Ref, Job: child.job.ID, Status: jobs.Running}
	}
	b, err := json.Marshal(map[string]any{"background": true, "agents": out})
	if err != nil {
		return "", err
	}
	msg := "\n\nThese sub-agents run across turns. Each result arrives as a new turn when it finishes; if you need one sooner, wait for its job, or read it with " + spawnReadToolRef + " using its ref. Mid-turn guidance from the user can be read while they run."
	return string(b) + msg, nil
}

type startedChild struct {
	title  string
	handle *RunHandle
	job    *jobs.Job
	err    error
}

// startChild prepares one child and starts the job carrying it. The foreground
// path starts with notification off: it collects the result itself, and only
// turns notification on for a child that guidance leaves running.
func (s *Spawner) startChild(ctx context.Context, jm *jobs.Manager, session string, t spawnTask, index int, notify bool) startedChild {
	title := truncateRunes(strings.TrimSpace(t.Title), spawnTitleRunes)
	handle, err := s.runner.Start(ctx, RunSpec{Title: title, Task: t.Task, Kind: "task", Name: title, Tools: t.Tools, Index: index, ParentMessages: true})
	if err != nil {
		return startedChild{title: title, err: err}
	}
	job := startJobForHandle(jm, session, title, handle, notify)
	return startedChild{title: title, handle: handle, job: job}
}

// startJobForHandle puts one prepared child under a job. The job owns the
// child's lifetime; notification decides whether its terminal event may open a
// turn or the caller collects it.
func startJobForHandle(jm *jobs.Manager, session, title string, h *RunHandle, notify bool) *jobs.Job {
	opts := []jobs.StartOption{}
	if !notify {
		opts = append(opts, jobs.WithoutCompletionNotification())
	}
	return jm.StartForSession(session, "subagent", title, func(jobCtx context.Context, w io.Writer) (string, error) {
		h.SetJobWriter(jobCtx, w)
		select {
		case <-h.Done:
			return h.Answer()
		case <-jobCtx.Done():
			// The job was stopped: end the child with it instead of waiting
			// for work nobody wants any more, and report what it had.
			h.Stop()
			<-h.Done
			answer, err := h.Answer()
			return answer, errors.Join(jobCtx.Err(), err)
		}
	}, opts...)
}

// foreground waits for every child unless the user steers. Without a job
// manager it blocks for each child in turn; promotion needs jobs to leave
// unfinished children running under.
func (s *Spawner) foreground(ctx context.Context, tasks []spawnTask) (string, error) {
	if _, ok := jobs.FromContext(ctx); !ok || strings.TrimSpace(agent.ParentSession(ctx)) == "" {
		return s.foregroundBlocking(ctx, tasks)
	}
	return s.foregroundJobs(ctx, tasks)
}

func (s *Spawner) foregroundBlocking(ctx context.Context, tasks []spawnTask) (string, error) {
	head := min(max(spawnHeadBudget/len(tasks), spawnHeadMin), spawnHeadMax)
	results := make([]spawnResult, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Go(func() { results[i] = s.one(ctx, i, t, head) })
	}
	wg.Wait()
	out, err := json.Marshal(map[string]any{"agents": results})
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (s *Spawner) foregroundJobs(ctx context.Context, tasks []spawnTask) (string, error) {
	jm, _ := jobs.FromContext(ctx)
	session := jobs.SessionFromContext(ctx)
	head := min(max(spawnHeadBudget/len(tasks), spawnHeadMin), spawnHeadMax)
	children := make([]startedChild, len(tasks))
	ids := make([]string, 0, len(tasks))
	for i, t := range tasks {
		children[i] = s.startChild(ctx, jm, session, t, i, false)
		if children[i].job != nil {
			ids = append(ids, children[i].job.ID)
		}
	}
	if len(ids) == 0 {
		return s.failedForeground(children, head)
	}
	signal, _ := tool.UserSteerSignalFrom(ctx)
	results, outcome, steered := jm.WaitForSessionSignal(ctx, session, ids, jobs.WaitOptions{}, signal)
	if ctx.Err() != nil {
		for _, child := range children {
			if child.job != nil {
				jm.KillForSession(session, child.job.ID)
			}
		}
		return "", ctx.Err()
	}
	collectForegroundEvidence(ctx, jm, children, results)
	if steered && outcome == jobs.WaitCancelled {
		return s.promote(jm, session, children, results, head)
	}
	out := make([]spawnResult, len(tasks))
	for i, child := range children {
		out[i] = s.foregroundResult(child, results, head)
	}
	b, err := json.Marshal(map[string]any{"agents": out})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// failedForeground reports a batch where nothing opened, without passing an
// empty id list to the manager's "every running job" selection.
func (s *Spawner) failedForeground(children []startedChild, head int) (string, error) {
	out := make([]spawnResult, len(children))
	for i, child := range children {
		out[i] = s.foregroundResult(child, nil, head)
	}
	b, err := json.Marshal(map[string]any{"agents": out})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// collectForegroundEvidence merges the receipts of children that already
// finished; a running child keeps them on its job for its collecting turn.
func collectForegroundEvidence(ctx context.Context, jm *jobs.Manager, children []startedChild, results []jobs.Result) {
	if planmode.Active(ctx) {
		return
	}
	status := make(map[string]jobs.Status, len(results))
	for _, result := range results {
		status[result.ID] = result.Status
	}
	for _, child := range children {
		if child.job == nil {
			continue
		}
		if st, ok := status[child.job.ID]; ok && st != jobs.Running {
			jm.MergeEvidenceForSession(ctx, child.job.ID)
		}
	}
}

func (s *Spawner) foregroundResult(child startedChild, results []jobs.Result, head int) spawnResult {
	res := spawnResult{Title: child.title}
	if child.err != nil {
		res.Error = child.err.Error()
		return res
	}
	res.Ref = child.handle.Ref
	res.Job = child.job.ID
	answer, read, wrote, err := child.handle.Result()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	answer = strings.TrimSpace(answer)
	res.Chars = utf8.RuneCountInString(answer)
	res.Head = truncateRunes(answer, head)
	res.More = res.Chars > head
	res.Read, res.Wrote = read, wrote
	for _, result := range results {
		if result.ID == child.job.ID && result.Status != jobs.Done {
			res.Error = fmt.Sprintf("background job %s ended %s", result.ID, result.Status)
			break
		}
	}
	return res
}

// promote leaves the foreground call without stopping its children. Finished
// children carry their answer in the background shape; each still-running job
// starts notifying its completion so the parent can collect it in a later turn.
func (s *Spawner) promote(jm *jobs.Manager, session string, children []startedChild, results []jobs.Result, head int) (string, error) {
	status := make(map[string]jobs.Status, len(results))
	for _, result := range results {
		status[result.ID] = result.Status
	}
	out := make([]backgroundResult, len(children))
	for i, child := range children {
		if child.err != nil {
			out[i] = backgroundResult{Title: child.title, Error: child.err.Error()}
			continue
		}
		st, known := jm.PromoteCompletion(session, child.job.ID)
		if !known {
			st = status[child.job.ID]
		}
		if st != "" && st != jobs.Running {
			res := s.foregroundResult(child, results, head)
			out[i] = backgroundResult{
				Title: res.Title, Ref: res.Ref, Job: res.Job, Status: st,
				Chars: res.Chars, Head: res.Head, More: res.More, Read: res.Read, Wrote: res.Wrote, Error: res.Error,
			}
			continue
		}
		out[i] = backgroundResult{Title: child.title, Ref: child.handle.Ref, Job: child.job.ID, Status: jobs.Running}
	}
	b, err := json.Marshal(map[string]any{"background": true, "agents": out})
	if err != nil {
		return "", err
	}
	msg := "\n\nMid-turn guidance arrived while this foreground call was waiting, so the unfinished sub-agents were left running in the background. Read the guidance at your next model request. A finished child is listed with its answer here; a still-running one reports its result as a new turn when it finishes, and you can also wait for its job or read it with " + spawnReadToolRef + " using its ref. The job id in each entry can be stopped with kill_shell."
	return string(b) + msg, nil
}

func (s *Spawner) one(ctx context.Context, index int, t spawnTask, head int) spawnResult {
	title := truncateRunes(strings.TrimSpace(t.Title), spawnTitleRunes)
	res := spawnResult{Title: title}
	out, err := s.runner.Run(ctx, RunSpec{Title: title, Task: t.Task, Kind: "task", Name: title, Tools: t.Tools, Index: index, ParentMessages: true})
	res.Ref = out.Ref
	if err != nil {
		res.Error = err.Error()
		return res
	}
	answer := strings.TrimSpace(out.Answer)
	res.Chars = utf8.RuneCountInString(answer)
	res.Head = truncateRunes(answer, head)
	res.More = res.Chars > head
	res.Read, res.Wrote = out.Read, out.Wrote
	return res
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n])
}
