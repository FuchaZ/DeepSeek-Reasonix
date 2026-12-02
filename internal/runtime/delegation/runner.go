package delegation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/runtime/usecap"
	"reasonix/internal/runtime/writeclaim"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/tools/jobs"
)

type RunnerOptions struct {
	Registry      *tool.Registry
	Provider      provider.Provider
	Price         *provider.Pricing
	ContextWindow int
	CapRuntime    *usecap.MCPCapabilityRuntime
	Store         *SubagentStore
	WorkspaceRoot string
	MaxDepth      int
	MaxSteps      int
	// Scheduler is the session's sub-agent pool. Nil means the caller runs
	// without one (tests, headless callers that never configured a limit).
	Scheduler    *writeclaim.SubagentScheduler
	SystemPrompt string
	Resolve      func(modelRef, effort string) (provider.Provider, *provider.Pricing, int, error)
	Identity     func(modelRef, effort string) (string, string)
	RunOptions   func(ctx context.Context, steps int, price *provider.Pricing, ctxWin, childDepth int) agent.Options
}

type Runner struct{ RunnerOptions }

func NewRunner(opts RunnerOptions) *Runner { return &Runner{opts} }

func (r *Runner) SetCapabilityRuntime(rt *usecap.MCPCapabilityRuntime) {
	if r != nil {
		r.CapRuntime = rt
	}
}

type RunSpec struct {
	Title        string
	Task         string
	Kind         string
	Name         string
	SystemPrompt string
	Tools        []string
	Model        string
	Effort       string
	MaxSteps     int
	Index        int
	ReadOnly     bool
	// ParentMessages gives a spawn_agents child the message_parent channel.
	// Skill children keep their profile's tool ceiling instead.
	ParentMessages bool
	// ResumeRef names a finished child whose stored conversation this run
	// continues under the same ref.
	ResumeRef string
	// HostGuidance marks the resume prompt as host-authored guidance.
	HostGuidance bool
}

type RunOutput struct {
	Ref    string
	Answer string
	Read   []string
	Wrote  []string
}

// RunHandle is what Start returns: the durable reference and the child's name,
// plus Done, which closes when this process stops executing the child. The
// answer is read back through Ref, not from this struct — a background run is
// finished long after the call that started it returned.
type RunHandle struct {
	Ref  string
	Name string
	Done <-chan struct{}

	// store, parent and root are what the answer is scoped to; the job reads it
	// back through the same ownership check any other reader goes through.
	store  *SubagentStore
	parent string
	root   string
	out    io.Writer
	// ctx ends the run. It starts as a cancellable child of nothing and is
	// re-parented onto the job's context by link, so both the UI's Stop and the
	// job's own cancellation reach the child.
	mu     sync.Mutex
	linked bool
	ctx    context.Context
	cancel context.CancelFunc
	outSet chan struct{}
	// answer and runErr are what this process's run returned, so a background
	// job reports what a foreground call would; read/wrote are the same touched
	// paths that call carries as structured fields.
	answer string
	read   []string
	wrote  []string
	runErr error
}

// Stop ends the run early. The job calls it when it is being cancelled, so the
// child stops rather than the job waiting on work nobody wants any more.
func (h *RunHandle) Stop() {
	if h == nil {
		return
	}
	h.mu.Lock()
	cancel := h.cancel
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (r *Runner) steps(own int) int {
	steps := r.MaxSteps
	if steps > 0 {
		if steps /= 2; steps < 5 {
			steps = 5
		}
	}
	if own > 0 && (steps <= 0 || own < steps) {
		return own
	}
	return steps
}

func (r *Runner) runtimeFor(ctx context.Context, spec RunSpec) (provider.Provider, *provider.Pricing, int, string, string, error) {
	modelRef, effortRef := agent.VisionRefFor(ctx, spec.Model), agent.VisionEffortFor(ctx, spec.Model, spec.Effort)
	if modelRef == "" && effortRef == "" || r.Resolve == nil {
		return r.Provider, r.Price, r.ContextWindow, modelRef, effortRef, nil
	}
	prov, price, window, err := r.Resolve(modelRef, effortRef)
	if err != nil {
		return nil, nil, 0, "", "", err
	}
	return prov, price, window, modelRef, effortRef, nil
}

func (r *Runner) Run(ctx context.Context, spec RunSpec) (RunOutput, error) {
	if strings.TrimSpace(spec.Task) == "" {
		return RunOutput{}, fmt.Errorf("task is required")
	}
	ctx = agent.BindTaskImages(ctx, spec.Task)
	prep, err := r.prepareRun(ctx, spec)
	if err != nil {
		return RunOutput{}, err
	}
	return r.run(ctx, prep, nil)
}

// Start asks for a child run and returns its handle without waiting for the
// child: the run is still executing, and its answer is read back later through
// the store's reference. It returns an error only when the run cannot be opened
// (no tools, no store, depth exceeded), never when the child itself fails —
// that arrives through JobWait.
func (r *Runner) Start(ctx context.Context, spec RunSpec) (*RunHandle, error) {
	if strings.TrimSpace(spec.Task) == "" {
		return nil, fmt.Errorf("task is required")
	}
	ctx = agent.BindTaskImages(ctx, spec.Task)
	prep, err := r.prepareRun(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("sub-agent: %w", err)
	}
	if prep.run.Ref == "" {
		prep.run.Release()
		return nil, fmt.Errorf("a background sub-agent needs a persisted parent session to report back to")
	}
	// A context of its own from the first line, so Stop works even before a job
	// links itself and the run's goroutine never sees a nil parent.
	runCtx, cancel := context.WithCancel(context.Background())
	h := &RunHandle{
		Ref: prep.run.Ref, Name: prep.name,
		store: r.Store, parent: agent.ParentSession(ctx), root: r.WorkspaceRoot,
		ctx: runCtx, cancel: cancel, outSet: make(chan struct{}),
	}
	h.Done = r.startBackground(ctx, prep, h)
	return h, nil
}

// startBackground runs the prepared child under the job's context. That context
// is the only thing that may end the run: the turn that started it must not cut
// it short, and a cancelled job must — an earlier version ran on
// context.Background() to get the first and lost the second, so stopping the job
// left the child alive and the job waiting on it forever.
func (r *Runner) startBackground(ctx context.Context, prep *runPrepare, h *RunHandle) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-h.outSet
		defer h.cancel()
		jobCtx := agent.CarryDelegationContext(ctx, h.ctx)
		out, err := r.run(jobCtx, prep, h.out)
		h.mu.Lock()
		h.answer, h.read, h.wrote, h.runErr = out.Answer, out.Read, out.Wrote, err
		h.mu.Unlock()
	}()
	return done
}

// SetJobWriter attaches the job's output buffer and its cancellation to a
// background run. It is called once, right after the job exists: the run cannot
// start before it, because the job's context is what ends it.
func (h *RunHandle) SetJobWriter(ctx context.Context, w io.Writer) {
	if h == nil {
		return
	}
	if ctx != nil {
		h.link(ctx)
	}
	h.out = w
	select {
	case <-h.outSet:
	default:
		close(h.outSet)
	}
}

// link makes the job's context the parent of the run's own. The child's context
// is derived once, up front, so Stop is a plain cancel with no race against the
// goroutine that is starting.
func (h *RunHandle) link(parent context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.linked {
		return
	}
	h.linked = true
	// Replace the pre-link context: the job's cancellation and the run's own
	// Stop both have to reach the child.
	ctx, cancel := context.WithCancel(parent)
	h.ctx, h.cancel = ctx, cancel
}

// Answer reads a finished background child's answer through the same ownership
// check every other reader goes through, so a job cannot show one
// conversation's answer to another.
func (h *RunHandle) Answer() (string, error) {
	if h == nil || h.store == nil {
		return "", fmt.Errorf("sub-agent result storage is not available")
	}
	h.mu.Lock()
	answer, read, wrote, runErr := h.answer, h.read, h.wrote, h.runErr
	h.mu.Unlock()
	// The composed answer carries the host receipts and touched paths, which
	// the stored final message does not; a background job must report what the
	// foreground call would.
	if runErr == nil && answer != "" {
		return string(sessionstore.SubagentCompleted) + "\n" + withTouchedFiles(answer, read, wrote), nil
	}
	got, status, err := h.store.ReadResult(h.Ref, h.parent, h.root)
	if err != nil {
		if runErr != nil && status == sessionstore.SubagentFailed {
			return "", fmt.Errorf("sub-agent failed: %w", runErr)
		}
		return "", err
	}
	return string(status) + "\n" + withTouchedFiles(got, read, wrote), nil
}

// Result is what the child's run returned, for a foreground caller that
// collected the job itself. It does not re-read the stored transcript.
func (h *RunHandle) Result() (string, []string, []string, error) {
	if h == nil {
		return "", nil, nil, fmt.Errorf("sub-agent handle is nil")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.answer, h.read, h.wrote, h.runErr
}

// withTouchedFiles appends the files a background child read and wrote, the
// same lists the foreground result carries as structured fields.
func withTouchedFiles(answer string, read, wrote []string) string {
	if len(read) == 0 && len(wrote) == 0 {
		return answer
	}
	var b strings.Builder
	b.WriteString(answer)
	if len(read) > 0 {
		b.WriteString("\n\nRead files: ")
		b.WriteString(strings.Join(read, ", "))
	}
	if len(wrote) > 0 {
		b.WriteString("\n\nWrote files: ")
		b.WriteString(strings.Join(wrote, ", "))
	}
	return b.String()
}

// runPrepare is everything a child run needs that can be decided before the
// child starts: its provider, tool set, prefix, and durable run record. Splitting
// it out is what lets the background path hand a ref to the caller before the
// child has produced anything.
type runPrepare struct {
	spec           RunSpec
	readOnly       bool
	subReg         *tool.Registry
	prov           provider.Provider
	price          *provider.Pricing
	window         int
	modelRef       string
	effortRef      string
	system         string
	childDepth     int
	opts           agent.Options
	name           string
	run            *SubagentRun
	parentNotifier func(string) bool
}

func (r *Runner) prepareRun(ctx context.Context, spec RunSpec) (*runPrepare, error) {
	childDepth := agent.SubagentDepth(ctx) + 1
	if childDepth > r.MaxDepth {
		return nil, fmt.Errorf("sub-agents cannot start more sub-agents here (max_subagent_depth=%d)", r.MaxDepth)
	}
	prov, price, window, modelRef, effortRef, err := r.runtimeFor(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("sub-agent model: %w", err)
	}
	readOnly := spec.ReadOnly || agent.PlanModeFromContext(ctx)
	spec.ReadOnly = readOnly
	var subReg *tool.Registry
	if readOnly {
		names := spec.Tools
		if len(names) == 0 {
			names = subagentBaseTools
		}
		subReg = agent.ReadOnlySubagentToolRegistryForDepthWithRuntime(r.Registry, names, childDepth, r.MaxDepth, r.CapRuntime)
	} else {
		names, err := baseTools(spec.Tools)
		if err != nil {
			return nil, err
		}
		subReg = agent.SubagentToolRegistryForDepthWithRuntime(r.Registry, names, childDepth, r.MaxDepth, r.CapRuntime)
	}
	if subReg.Len() == 0 {
		return nil, fmt.Errorf("sub-agent has no tools available")
	}
	if spec.ParentMessages {
		subReg.Add(agent.NewParentMessageTool())
	}
	system := firstNonEmpty(spec.SystemPrompt, r.SystemPrompt)
	system = agent.ChildCompositionPrompt(ctx, system)
	run, err := r.prepare(ctx, spec, system, subReg, modelRef, effortRef)
	if err != nil {
		return nil, err
	}
	if err := agent.BindChildComposition(ctx, run.Session, false); err != nil {
		run.Release()
		return nil, err
	}
	opts := r.RunOptions(ctx, r.steps(spec.MaxSteps), price, window, childDepth)
	if r.Identity != nil {
		opts.ModelRef, _ = r.Identity(modelRef, effortRef)
	}
	if spec.HostGuidance {
		opts.HostAuthoredPrompt = true
	}
	// A sub-agent runs at the model's automatic depth: it does not take the
	// parent turn's request-scoped effort, which is the parent's own choice.
	parentNotifier, _ := tool.SelfNotifierFrom(ctx)
	return &runPrepare{
		spec: spec, readOnly: readOnly, subReg: subReg, prov: prov, price: price, window: window,
		modelRef: modelRef, effortRef: effortRef, system: system, childDepth: childDepth,
		opts: opts, name: firstNonEmpty(spec.Name, spec.Title, "task"), run: run,
		parentNotifier: parentNotifier,
	}, nil
}

// run executes a prepared child and records its terminal state. out is where
// live progress lines go for a background run (the job's own buffer); nil for a
// foreground one, whose progress rides the event stream only.
func (r *Runner) run(ctx context.Context, prep *runPrepare, out io.Writer) (RunOutput, error) {
	defer prep.run.Release()
	if r.Scheduler != nil {
		release, err := r.Scheduler.Acquire(ctx, writeclaim.AcquireRequest{
			Writer: !prep.readOnly,
			Nested: prep.childDepth > 1,
			Label:  prep.name,
		})
		if err != nil {
			return RunOutput{Ref: prep.run.Ref}, joinErr(err, r.Store.saveCancelledOrFailed(prep.run, ctx))
		}
		defer release()
	}
	if jobID := jobs.IDFromContext(ctx); jobID != "" {
		prep.run.Meta.JobID = jobID
	}
	if err := r.Store.MarkRunning(prep.run); err != nil {
		return RunOutput{}, err
	}
	parentID, parent, _, _ := agent.CallContext(ctx)
	childCtx := agent.WithUserImages(ctx, agent.SubagentImageCandidates(ctx))
	runChild := agent.RunSubAgentWithSession
	if prep.readOnly {
		runChild = agent.RunReadOnlySubAgentWithSession
	}
	profile := &event.Profile{Name: prep.name, Model: prep.opts.ModelRef, Effort: prep.opts.RequestEffort}
	tracker := newProgressTracker(parent, childProgressID(parentID, prep.spec.Index), parentID, profile)
	tracker.journal = out
	tracker.status(phaseRunning)
	if out != nil {
		tracker.note = func(steps int) { jobs.NoteProgress(ctx, steps) }
		// The child's receipts ride its job, so the turn that collects the job
		// merges them into its own ledger.
		prep.opts.OnEvidence = func(summary evidence.ChildEvidenceSummary) { jobs.PublishEvidence(ctx, summary) }
		stop := make(chan struct{})
		defer close(stop)
		go tracker.heartbeat(ctx, stop, subagentHeartbeat)
	}
	opts := prep.opts
	if prep.parentNotifier != nil {
		label := prep.name
		opts.ParentNotifier = func(text string) bool {
			return prep.parentNotifier("From sub-agent " + label + ":\n" + text)
		}
	}
	if r.Store != nil && prep.run.Ref != "" {
		previous := opts.OnStart
		opts.OnStart = func(st agent.Steerer) {
			if previous != nil {
				previous(st)
			}
			r.Store.attachSteerer(prep.run.Ref, st)
		}
	}
	task := prep.spec.Task
	if prep.spec.HostGuidance {
		task = sessionstore.MidTurnSteerSource(parentGuidancePrefix+"\n"+task, sessionstore.SteerByHost)
		if strings.TrimSpace(opts.ClassifierTaskText) == "" {
			opts.ClassifierTaskText = prep.spec.Task
		}
	}
	answer, err := runChild(childCtx, prep.prov, prep.subReg, prep.run.Session, agent.SubagentImageNote(ctx)+task, opts, newChildSink(parent, tracker))
	tracker.finish(ctx.Err() != nil, err)
	if err != nil {
		return RunOutput{Ref: prep.run.Ref}, joinErr(err, r.Store.saveCancelledOrFailed(prep.run, ctx))
	}
	if err := r.Store.SaveCompleted(prep.run); err != nil {
		return RunOutput{Ref: prep.run.Ref, Answer: answer}, err
	}
	read, wrote := touchedPaths(prep.run.Session.Snapshot())
	return RunOutput{Ref: prep.run.Ref, Answer: answer, Read: read, Wrote: wrote}, nil
}

func (r *Runner) prepare(ctx context.Context, spec RunSpec, system string, subReg *tool.Registry, modelRef, effortRef string) (*SubagentRun, error) {
	parentSession := strings.TrimSpace(agent.ParentSession(ctx))
	if r.Store == nil || parentSession == "" {
		if spec.ResumeRef != "" {
			return nil, fmt.Errorf("a resumed sub-agent needs a persisted parent session")
		}
		return EphemeralSubagentRun(system), nil
	}
	parentID, _, _, _ := agent.CallContext(ctx)
	model, effort := modelRef, effortRef
	if r.Identity != nil {
		model, effort = r.Identity(modelRef, effortRef)
	}
	prepared := SubagentSpec{
		Kind:             firstNonEmpty(spec.Kind, "task"),
		Name:             firstNonEmpty(spec.Name, spec.Title, "task"),
		WorkspaceRoot:    r.WorkspaceRoot,
		ParentSession:    parentSession,
		ParentToolCallID: parentID,
		ParentTurn:       TurnIdentity(ctx),
		SystemPrompt:     system,
		ExecutionID:      executionFor(parentID, spec.Index),
		Registry:         subReg,
		ToolContext:      childToolIdentityContext(ctx),
		Model:            model,
		Effort:           effort,
		ReadOnly:         spec.ReadOnly,
		ResumedFrom:      spec.ResumeRef,
	}
	if spec.ResumeRef != "" {
		// The stored conversation carries its own system prompt; let the store
		// read it rather than replacing it with this runner's default.
		prepared.SystemPrompt = ""
		return r.Store.PrepareResume(spec.ResumeRef, prepared)
	}
	return r.Store.PrepareFresh(prepared)
}

var subagentBaseTools = []string{"read_file", "write_file", "bash"}

func baseTools(allowed []string) ([]string, error) {
	if len(allowed) == 0 {
		return subagentBaseTools, nil
	}
	var out []string
	for _, name := range subagentBaseTools {
		if slices.Contains(allowed, name) {
			out = append(out, name)
		}
	}
	// No intersection is a caller error, never "the whole parent registry":
	// FilterRegistry reads an empty whitelist as every parent tool.
	if len(out) == 0 {
		return nil, fmt.Errorf("a sub-agent's tools must include at least one of %s; %q names none", strings.Join(subagentBaseTools, ", "), allowed)
	}
	return out, nil
}

func executionFor(parentID string, index int) string {
	if parentID == "" {
		return "exec-" + strconv.Itoa(index)
	}
	return parentID + "/" + strconv.Itoa(index)
}

func joinErr(err, other error) error {
	if other == nil {
		return err
	}
	return errors.Join(err, other)
}
