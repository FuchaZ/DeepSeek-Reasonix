package jobs

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/safety/evidence"
)

func TestPublishedEvidenceIsLeasedOnceTheJobEnds(t *testing.T) {
	m := NewManager(event.Discard)
	t.Cleanup(m.Close)
	rec := evidence.ReceiptFromToolCall("write_file", json.RawMessage(`{"path":"a.go"}`), true, evidence.ToolFacts{})
	job := m.Start("task", "child", func(ctx context.Context, _ io.Writer) (string, error) {
		PublishEvidence(ctx, evidence.ChildEvidenceSummary{Receipts: []evidence.Receipt{rec}})
		return "done", nil
	})
	deadline := time.Now().Add(5 * time.Second)
	for m.HasUnfinishedForSession("") {
		if time.Now().After(deadline) {
			t.Fatal("the job did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, ready := m.TryLeaseEvidenceForSession("", job.ID)
	if !ready || len(got.Receipts) != 1 || got.Receipts[0].ToolName != "write_file" {
		t.Fatalf("leased evidence = %+v ready=%v", got, ready)
	}
	if again, _ := m.TryLeaseEvidenceForSession("", job.ID); len(again.Receipts) != 1 {
		t.Fatal("a lease must not consume the evidence before the turn commits")
	}
	m.CommitEvidenceForSession("", job.ID)
	if committed, _ := m.TryLeaseEvidenceForSession("", job.ID); len(committed.Receipts) != 0 {
		t.Fatal("committed evidence was leased again")
	}
}
