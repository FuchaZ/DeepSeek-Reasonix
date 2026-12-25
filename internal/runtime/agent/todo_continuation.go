package agent

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/contract/provider"
	"reasonix/internal/safety/evidence"
)

// maxTodoContinuations bounds consecutive host nudges for an unfinished task list.
const maxTodoContinuations = 2

// maxBackgroundContinuations bounds host nudges after a background-job note.
const maxBackgroundContinuations = 1

// backgroundJobNoteTurn reports whether the host composed this turn with a
// background-job completion block rather than the user typing that tag.
func backgroundJobNoteTurn(ctx context.Context, input, raw string) bool {
	if !strings.Contains(input, "<background-jobs>") {
		return false
	}
	if !strings.Contains(raw, "<background-jobs>") {
		return true
	}
	boundary, ok := HostTurnBoundaryFrom(ctx)
	return ok && boundary.HostAuthored
}

// owesBackgroundContinuation reports whether a model that answered a finished
// background job without using a tool owes one host continuation.
func (a *Agent) owesBackgroundContinuation(state *turnRuntime) bool {
	return state.backgroundJobNote && !state.usedAnyTool && !state.graceRound && !a.PlanningPhase() &&
		state.backgroundContinuations < maxBackgroundContinuations
}

func backgroundJobContinuationMessage() string {
	return "Host fact: the background job you started has finished. Read its result with bash_output or wait, then continue the work it was part of. If nothing is left, give the final answer; do not end with a plan for the next step."
}

// owesTodoContinuation reports whether the host should keep a turn going
// because the model stopped after work with an unfinished task list.
func (a *Agent) owesTodoContinuation(state *turnRuntime) bool {
	// A successful await_user is the model handing the open list back to the
	// user. Continuing it here would talk over the hand-back the user has yet
	// to answer; the controller's timeout is the only host continuation.
	if _, gated := a.UserGate(); gated {
		return false
	}
	return state.didWork && !state.graceRound && !a.PlanningPhase() &&
		state.todoContinuations < maxTodoContinuations && a.hasIncompleteCanonicalCriteria()
}

// roundAdvancedTask reports whether a tool batch did work beyond reading
// context and maintaining the task list.
func (a *Agent) roundAdvancedTask(calls []provider.ToolCall) bool {
	if a == nil || a.svc.tools == nil {
		return false
	}
	for _, call := range calls {
		t, canonical, ambiguous := a.svc.tools.ResolveCall(call.Name)
		if t == nil || len(ambiguous) > 0 || canonical == "todo_write" {
			continue
		}
		if canonical == "complete_step" || !t.ReadOnly() {
			return true
		}
	}
	return false
}

// todoContinuationMessage states the host fact that the model ended a turn with
// visible text while its canonical task list still has unfinished steps.
func todoContinuationMessage(todos []evidence.TodoItem) string {
	incomplete := evidence.IncompleteTodos(todos)
	current, ok := evidence.InProgressTodo(todos)
	if !ok && len(incomplete) > 0 {
		current = incomplete[0]
		if current.StepID == "" && current.Index > 0 && current.Index <= len(todos) {
			current.StepID = todos[current.Index-1].StepID
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Host fact: your previous reply ended the turn without calling a tool, but the task list still has %d unfinished step(s).", len(incomplete))
	if current.Found {
		fmt.Fprintf(&b, " Current step: %s [%s].", evidence.TodoCitation(current.StepID, current.Index, current.Content), canonicalTodoStatus(current.Status))
	}
	b.WriteString("\n\nContinue the same task now by calling the next tool. If the current step is done, sign it off with complete_step; if the list itself is stale, update it with todo_write. If a decision only the user can make is blocking you, call ask. Do not end with another summary.")
	return b.String()
}
