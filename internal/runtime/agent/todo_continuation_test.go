package agent

import (
	"context"
	"encoding/json"
	"testing"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent/testutil"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
)

func TestRunContinuesANarrationWhileTheTaskListIsUnfinished(t *testing.T) {
	mp := testutil.NewMock("m",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "t0", Name: "todo_write", Arguments: `{"todos":[{"content":"test","status":"in_progress","step_id":"s1"},{"content":"vet","status":"pending","step_id":"s2"}]}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "b1", Name: "bash", Arguments: `{"command":"go test ./..."}`}}},
		testutil.Turn{Text: "The parser is next."},
		testutil.Turn{Text: "Still working on it."},
		testutil.Turn{Text: "Ending here."},
	)
	a := New(mp, evidenceRegistry(), sessionstore.NewSession("sys"), Options{}, event.Discard)
	if err := a.Run(context.Background(), "do the task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := mp.CallCount(); got != 5 {
		t.Fatalf("provider calls = %d, want two tool rounds and three finals", got)
	}
	if got := countUserMessagesContaining(a.sess.conversation, "Host fact"); got != maxTodoContinuations {
		t.Fatalf("host continuations = %d, want %d", got, maxTodoContinuations)
	}
	if !sessionHasUserMessageContaining(a.sess.conversation, "[s1] test") {
		t.Fatal("the continuation did not name the current step by its stable id")
	}
	if got := lastAssistantContent(a.sess.conversation); got != "Ending here." {
		t.Fatalf("last assistant content = %q, want the final answer after the cap", got)
	}
}

func TestTodoContinuationRequiresToolWorkAndAnUnfinishedList(t *testing.T) {
	unfinished := []evidence.TodoItem{{Content: "finish parser", Status: "in_progress", StepID: "s1"}}
	completed := []evidence.TodoItem{{Content: "finish parser", Status: "completed", StepID: "s1"}}
	cases := []struct {
		name  string
		work  bool
		todos []evidence.TodoItem
		plan  bool
		maxed bool
		gated bool
		want  bool
	}{
		{name: "after work", work: true, todos: unfinished, want: true},
		{name: "without work", todos: unfinished},
		{name: "completed list", work: true, todos: completed},
		{name: "planning phase", work: true, todos: unfinished, plan: true},
		{name: "cap reached", work: true, todos: unfinished, maxed: true},
		{name: "handed back to user", work: true, todos: unfinished, gated: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := New(testutil.NewMock("m"), tool.NewRegistry(), sessionstore.NewSession("sys"), Options{}, event.Discard)
			a.SeedTodoState(tc.todos)
			state := &turnRuntime{didWork: tc.work}
			if tc.plan {
				a.SetPlanMode(true)
			}
			if tc.maxed {
				state.todoContinuations = maxTodoContinuations
			}
			if tc.gated {
				a.task.ledger.Record(evidence.ReceiptFromToolCall("await_user", json.RawMessage(`{"need":"your view"}`), true, evidence.ToolFacts{ReadOnly: true}))
			}
			if got := a.owesTodoContinuation(state); got != tc.want {
				t.Fatalf("owesTodoContinuation = %t, want %t", got, tc.want)
			}
		})
	}
}
