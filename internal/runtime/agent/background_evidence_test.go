package agent

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/tools/jobs"
)

// A background job's receipts must reach the next turn's ledger: the turn that
// started the child is over, so the job is the only carrier left.
func TestABackgroundJobsReceiptsMergeIntoTheNextTurn(t *testing.T) {
	jm := jobs.NewManager(event.Discard)
	t.Cleanup(jm.Close)
	rec := evidence.ReceiptFromToolCall("write_file", json.RawMessage(`{"path":"a.go"}`), true, evidence.ToolFacts{})
	jm.StartForSession("session", "task", "child", func(ctx context.Context, _ io.Writer) (string, error) {
		jobs.PublishEvidence(ctx, evidence.ChildEvidenceSummary{Receipts: []evidence.Receipt{rec}})
		return "done", nil
	})
	deadline := time.Now().Add(5 * time.Second)
	for jm.HasUnfinishedForSession("session") {
		if time.Now().After(deadline) {
			t.Fatal("the job did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}

	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{{Type: provider.ChunkText, Text: "ok"}, {Type: provider.ChunkDone}},
	}}
	a := New(prov, tool.NewRegistry(), sessionstore.NewSession(""), Options{Jobs: jm}, event.Discard)
	if err := a.Run(jobs.WithSession(context.Background(), "session"), "hi"); err != nil {
		t.Fatalf("run: %v", err)
	}
	found := false
	for _, r := range a.EvidenceSummary().Receipts {
		if r.ToolName == "write_file" {
			found = true
		}
	}
	if !found {
		t.Fatalf("turn ledger = %+v, want the background job's receipt", a.EvidenceSummary())
	}
}
