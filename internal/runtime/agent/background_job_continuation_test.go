package agent

import (
	"context"
	"testing"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent/testutil"
	"reasonix/internal/state/sessionstore"
)

func TestRunContinuesAfterAFinishedBackgroundJob(t *testing.T) {
	mp := testutil.NewMock("m",
		testutil.Turn{Text: "The job finished; I will read it."},
		testutil.Turn{Text: "Done."},
	)
	a := New(mp, tool.NewRegistry(), sessionstore.NewSession("sys"), Options{}, event.Discard)
	ctx := WithHostTurnBoundary(context.Background(), HostTurnBoundary{HostAuthored: true})
	if err := a.Run(ctx, "<background-jobs>\nbash-1 done\n</background-jobs>\n\ncontinue"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := mp.CallCount(); got != 2 {
		t.Fatalf("provider calls = %d, want the final and one continuation", got)
	}
	if got := countUserMessagesContaining(a.sess.conversation, "background job you started has finished"); got != 1 {
		t.Fatalf("background-job continuations = %d, want 1", got)
	}
	if got := lastAssistantContent(a.sess.conversation); got != "Done." {
		t.Fatalf("last assistant content = %q, want the final answer", got)
	}
}

func TestBackgroundJobContinuationRequiresAHostTurn(t *testing.T) {
	mp := testutil.NewMock("m", testutil.Turn{Text: "Done."})
	a := New(mp, tool.NewRegistry(), sessionstore.NewSession("sys"), Options{}, event.Discard)
	if err := a.Run(context.Background(), "<background-jobs>\nbash-1 done\n</background-jobs>\n\ncontinue"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := mp.CallCount(); got != 1 {
		t.Fatalf("provider calls = %d, want a plain user turn to end once", got)
	}
	if got := countUserMessagesContaining(a.sess.conversation, "background job you started has finished"); got != 0 {
		t.Fatalf("background-job continuations = %d, want 0", got)
	}
}

func TestBackgroundJobContinuationStopsAfterAUsedTool(t *testing.T) {
	mp := testutil.NewMock("m", testutil.Turn{Chunks: readFileToolRound()}, testutil.Turn{Text: "Done."})
	reg := tool.NewRegistry()
	reg.Add(fakeReadFileTool{})
	a := New(mp, reg, sessionstore.NewSession("sys"), Options{}, event.Discard)
	ctx := WithHostTurnBoundary(context.Background(), HostTurnBoundary{HostAuthored: true})
	if err := a.Run(ctx, "<background-jobs>\nbash-1 done\n</background-jobs>\n\ncontinue"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := mp.CallCount(); got != 2 {
		t.Fatalf("provider calls = %d, want tool round and final", got)
	}
	if got := countUserMessagesContaining(a.sess.conversation, "background job you started has finished"); got != 0 {
		t.Fatalf("background-job continuations = %d, want 0 after a tool was used", got)
	}
}
