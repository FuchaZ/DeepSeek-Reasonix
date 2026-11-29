package agent

import (
	"context"
	"testing"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/state/sessionstore"
)

func TestARefusalCauseReachesTheEventAndTheStoredFailure(t *testing.T) {
	reg := tool.NewRegistry()
	reg.Add(fakeTool{name: "refuse", err: tool.Refusal{Code: "test.refused", Message: "the call was refused", Detail: "the reason"}})
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{toolCallChunk("m1", "refuse", `{}`), {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "ok"}, {Type: provider.ChunkDone}},
	}}
	var detailed bool
	a := New(prov, reg, sessionstore.NewSession(""), Options{}, event.FuncSink(func(e event.Event) {
		if e.Kind == event.ToolResult {
			detailed = e.Tool.RefusalDetail == "the reason"
		}
	}))
	if err := a.Run(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	if !detailed {
		t.Fatal("the tool result event lost the refusal's cause")
	}
	for _, msg := range a.sess.conversation.Snapshot() {
		if msg.ToolCallID == "m1" && msg.Role == provider.RoleTool {
			if msg.ToolFailure == nil || msg.ToolFailure.Detail != "the reason" {
				t.Fatalf("stored failure = %+v, want the cause", msg.ToolFailure)
			}
			return
		}
	}
	t.Fatal("no stored tool result")
}
