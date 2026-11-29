package delegation

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"reasonix/internal/contract/event"
)

// Preview pacing: one event per real phase change, and at most
// progressTailBytes of a body per chunk, so an idle child costs nothing.
const (
	progressTailBytes     = 2 << 10
	progressTerminalPhase = "completed"
)

// progressPhases names the states the status channel carries. Only terminals are
// distinguished from running: the UI groups by "still working" and which phase
// it is in is a detail of the child's own card.
const (
	phaseRunning    = "running"
	phaseReasoning  = "reasoning"
	phaseResponding = "responding"
	phaseTool       = "tool"
	phaseCompleted  = "completed"
	phaseFailed     = "failed"
	phaseCancelled  = "cancelled"
)

// progressTracker emits the reserved event.SubagentProgress* channels for one
// child: its live phase and bounded body previews, and exactly one terminal.
// childID is the card the frontend keys on; parentID is the spawning call.
type progressTracker struct {
	mu       sync.Mutex
	sink     event.Sink
	childID  string
	parentID string
	profile  *event.Profile
	phase    string
	started  time.Time
	done     bool
	// journal is the job's output buffer for a background run, so a person
	// watching that job sees the child's steps without the event stream. Nil in
	// the foreground, where the stream already carries them.
	journal io.Writer
	// steps counts the child's tool rounds; a background job reports them so a
	// running child reads as alive rather than silent.
	steps int
	// activity advances on every emitted event. The job heartbeat beats only
	// when it moves, so a stuck child stops looking alive.
	activity      uint64
	lastBeat      uint64
	reportedSteps int
	// note reports fresh activity to the job manager; nil in the foreground,
	// where there is no job to keep alive.
	note func(steps int)
}

func newProgressTracker(sink event.Sink, childID, parentID string, profile *event.Profile) *progressTracker {
	if sink == nil {
		sink = event.Discard
	}
	return &progressTracker{
		sink:     sink,
		childID:  childID,
		parentID: parentID,
		profile:  profile,
		started:  time.Now(),
	}
}

// status emits a phase transition once. A repeat of the phase already sent
// costs nothing; the terminal is emitted by finish.
func (p *progressTracker) status(phase string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.done || p.phase == phase {
		p.mu.Unlock()
		return
	}
	p.phase = phase
	journal := p.journal
	p.mu.Unlock()
	p.emit(event.SubagentProgressStatusName, phase, 0)
	if journal != nil {
		fmt.Fprintf(journal, "%s: %s\n", p.profile.Name, phase)
	}
}

// delta emits a preview chunk, keeping only its tail so one long body cannot
// grow the event without bound.
func (p *progressTracker) delta(name, text string) {
	if p == nil || text == "" {
		return
	}
	p.emit(name, utf8SafeTail(text, progressTailBytes), 0)
}

// finish emits the single terminal status and ignores everything after it.
func (p *progressTracker) finish(cancelled bool, err error) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.done {
		p.mu.Unlock()
		return
	}
	p.done = true
	p.mu.Unlock()
	phase := phaseCompleted
	switch {
	case cancelled:
		phase = phaseCancelled
	case err != nil:
		phase = phaseFailed
	}
	p.emit(event.SubagentProgressStatusName, phase, time.Since(p.started).Milliseconds())
}

func (p *progressTracker) emit(name, text string, durationMs int64) {
	p.mu.Lock()
	p.activity++
	p.mu.Unlock()
	p.sink.Emit(event.Event{Kind: event.ToolProgress, Tool: event.Tool{
		ID: p.childID, Name: name, ParentID: p.parentID, Output: text,
		DurationMs: durationMs, Profile: p.profile,
	}})
}

// advance reports what the job manager has not heard yet. ok is false when the
// child produced nothing since the last beat, so silence is never reported as
// life; steps is the count added since the previous call.
func (p *progressTracker) advance() (steps int, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activity == p.lastBeat && p.steps == p.reportedSteps {
		return 0, false
	}
	p.lastBeat = p.activity
	steps = p.steps - p.reportedSteps
	p.reportedSteps = p.steps
	return steps, true
}

// heartbeat keeps the job's activity stamp fresh only while the child is doing
// something. A child stuck in a provider call stops beating, which is what lets
// the manager's stalled notice fire.
func (p *progressTracker) heartbeat(ctx context.Context, stop <-chan struct{}, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-ticker.C:
			steps, ok := p.advance()
			if ok && p.note != nil {
				p.note(steps)
			}
		}
	}
}

// childSink is the event view one child runs under: the tracker sees every
// event so it can produce previews, and the same event is re-parented onto the
// parent's stream so the child's real tool activity draws under its card.
type childSink struct {
	event.AuditForwarder
	tracker *progressTracker
	parent  event.Sink
}

func newChildSink(parent event.Sink, tracker *progressTracker, _ ...any) event.Sink {
	if parent == nil {
		parent = event.Discard
	}
	return childSink{AuditForwarder: event.AuditForwarder{Inner: parent}, tracker: tracker, parent: parent}
}

func (s childSink) Emit(e event.Event) {
	s.tracker.track(e)
	switch e.Kind {
	case event.ToolDispatch, event.ToolResult, event.ToolProgress:
		// Re-parented onto the spawning call, and namespaced under it, so a
		// child's own calls nest inside the card instead of landing as the
		// session's own top-level work.
		e.Tool.ParentID = s.tracker.parentID
		e.Tool.ID = namespaceToolID(s.tracker.childID, e.Tool.ID)
		e.Source = event.UsageSourceSubagent
		s.parent.Emit(e)
	case event.Usage:
		if e.UsageSource == "" {
			e.UsageSource = event.UsageSourceSubagent
		}
		s.parent.Emit(e)
	}
}

func (p *progressTracker) track(e event.Event) {
	if p == nil {
		return
	}
	switch e.Kind {
	case event.Reasoning:
		p.status(phaseReasoning)
		p.delta(event.SubagentProgressReasoningName, e.Text)
	case event.Text:
		p.status(phaseResponding)
		p.delta(event.SubagentProgressTextName, e.Text)
	case event.Notice:
		text := e.Text
		if text == "" {
			text = e.Detail
		}
		p.delta(event.SubagentProgressNoticeName, text)
	case event.ToolDispatch:
		p.mu.Lock()
		p.steps++
		p.mu.Unlock()
		p.status(phaseTool)
	case event.ToolResult, event.ToolProgress:
		p.status(phaseTool)
	}
}

// utf8SafeTail keeps at most limit bytes from the end of s, starting on a rune
// boundary so a split surrogate or multi-byte character never reaches the UI.
func utf8SafeTail(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	cut := len(s) - limit
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}

// childProgressID names one child inside the batch a call dispatched. The
// parent's call id prefixes it, so a frontend that drew one card for the call
// finds every child's phase under that same prefix; the index keeps siblings
// apart, since a batch has one call and many children.
func childProgressID(parentID string, index int) string {
	if strings.TrimSpace(parentID) == "" {
		return "spawn-" + strconv.Itoa(index)
	}
	return parentID + "/" + strconv.Itoa(index)
}
