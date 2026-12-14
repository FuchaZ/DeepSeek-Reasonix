package builtin

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/tool"
	"reasonix/internal/tools/jobs"
)

func TestWaitReturnsEarlyOnSteerWithoutKillingTheJob(t *testing.T) {
	m := jobs.NewManager(event.Discard)
	defer m.Close()
	ctx := jobs.WithSession(jobs.WithManager(context.Background(), m), "session")
	release := make(chan struct{})
	defer close(release)
	j := m.StartForSession("session", "subagent", "slow", func(jobCtx context.Context, _ io.Writer) (string, error) {
		select {
		case <-release:
			return "done", nil
		case <-jobCtx.Done():
			return "", jobCtx.Err()
		}
	})
	defer m.Kill(j.ID)

	signal := make(chan struct{})
	done := make(chan string, 1)
	go func() {
		out, err := (waitJob{}).Execute(tool.WithSteerSignal(ctx, signal), []byte(`{"job_ids":["`+j.ID+`"],"timeout_seconds":30}`))
		if err != nil {
			done <- "ERR: " + err.Error()
			return
		}
		done <- out
	}()
	close(signal)
	select {
	case out := <-done:
		if !strings.Contains(out, "mid-turn guidance is waiting") {
			t.Fatalf("wait output = %q, want the guidance note", out)
		}
		if !strings.Contains(out, string(jobs.Running)) {
			t.Fatalf("wait output = %q, want the job still running", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wait did not return after guidance arrived")
	}
	peek, ok := m.PeekForSession("session", j.ID, 1<<10)
	if !ok || peek.Status != jobs.Running {
		t.Fatalf("job after the early wait = %+v, %v; want it still running", peek, ok)
	}
}
