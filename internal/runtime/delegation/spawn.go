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
	return "Run independent tasks in parallel, each in its own fresh session that does not see this conversation. A sub-agent has three tools: read_file, write_file and bash. In plan mode it can only read. Give each task a short title and a self-contained task. Every sub-agent's full answer is archived; you get back its title, a reference, and the opening of its answer. When an answer is cut off, read the rest with " + spawnReadToolRef + " using the reference. Each result also lists the files the sub-agent read and wrote, so you can open the exact ones yourself. Do not delegate reading a file you are about to edit: read it yourself. Use sub-agents for broad searches, for questions that need only a conclusion, and for independent work that can run in parallel. Sub-agents cannot start sub-agents.\n\nIn a session with background jobs this call runs the sub-agents in the background: it returns at once with a job id per child, they keep running across turns, and each result arrives as a new turn. Set run_in_background=false to hold this turn until every task finishes; mid-turn guidance from the user cannot be read until it returns, so reserve that for short work. In a session without background jobs the call waits in the foreground, and asking for background there is refused. Collect a background result with " + spawnWaitToolRef + " or " + spawnReadToolRef + " when you need it sooner. While a child runs, send it more guidance with send_subagent_message and its ref; it reads that at its next tool call."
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
  "run_in_background":{"type":"boolean","description":"Defaults to true in a session with background jobs: return at once with a job id per child, and their results arrive as new turns. Set false to hold this turn until every task finishes; mid-turn guidance cannot be read until it returns, so use that only for short work. In a session without background jobs the call waits in the foreground; true there is refused."}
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

// backgroundResult is one child a background call started: the durable
// reference an answer is read back through, and the job that carries it.
type backgroundResult struct {
	Title string `json:"title"`
	Ref   string `json:"ref,omitempty"`
	Job   string `json:"job,omitempty"`
	Error string `json:"error,omitempty"`
}

type spawnResult struct {
	Title string   `json:"title"`
	Ref   string   `json:"ref,omitempty"`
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
	// Background is the default where the session can carry it. Without a job
	// manager, an omitted flag means this session has no background path, so
	// the call waits instead of refusing; only an explicit request is refused.
	if p.RunInBackground == nil || *p.RunInBackground {
		if _, ok := jobs.FromContext(ctx); ok || p.RunInBackground != nil {
			return s.background(ctx, p.Tasks)
		}
	}
	head := min(max(spawnHeadBudget/len(p.Tasks), spawnHeadMin), spawnHeadMax)
	results := make([]spawnResult, len(p.Tasks))
	var wg sync.WaitGroup
	for i, t := range p.Tasks {
		wg.Go(func() { results[i] = s.one(ctx, i, t, head) })
	}
	wg.Wait()
	out, err := json.Marshal(map[string]any{"agents": results})
	if err != nil {
		return "", err
	}
	return string(out), nil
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
		title := truncateRunes(strings.TrimSpace(t.Title), spawnTitleRunes)
		handle, err := s.runner.Start(ctx, RunSpec{Title: title, Task: t.Task, Kind: "task", Name: title, Tools: t.Tools, Index: i})
		if err != nil {
			out[i] = backgroundResult{Title: title, Error: err.Error()}
			continue
		}
		h := handle
		job := jm.StartForSession(session, "subagent", title, func(jobCtx context.Context, w io.Writer) (string, error) {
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
		})
		out[i] = backgroundResult{Title: title, Ref: h.Ref, Job: job.ID}
	}
	b, err := json.Marshal(map[string]any{"background": true, "agents": out})
	if err != nil {
		return "", err
	}
	msg := "\n\nThese sub-agents run across turns. Each result arrives as a new turn when it finishes; if you need one sooner, wait for its job, or read it with " + spawnReadToolRef + " using its ref. Mid-turn guidance from the user can be read while they run."
	return string(b) + msg, nil
}

func (s *Spawner) one(ctx context.Context, index int, t spawnTask, head int) spawnResult {
	title := truncateRunes(strings.TrimSpace(t.Title), spawnTitleRunes)
	res := spawnResult{Title: title}
	out, err := s.runner.Run(ctx, RunSpec{Title: title, Task: t.Task, Kind: "task", Name: title, Tools: t.Tools, Index: index})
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
