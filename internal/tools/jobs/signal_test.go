package jobs

import (
	"context"
	"io"
	"testing"
	"time"

	"reasonix/internal/contract/event"
)

func TestWaitForSessionSignalStopsTheWaitAndLeavesTheJobRunning(t *testing.T) {
	m := NewManager(event.Discard)
	defer m.Close()
	release := make(chan struct{})
	defer close(release)
	j := m.StartForSession("s", "task", "slow", func(ctx context.Context, _ io.Writer) (string, error) {
		select {
		case <-release:
			return "done", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	signal := make(chan struct{})
	type outcome struct {
		results []Result
		steered bool
	}
	done := make(chan outcome, 1)
	go func() {
		results, _, steered := m.WaitForSessionSignal(context.Background(), "s", []string{j.ID}, WaitOptions{}, signal)
		done <- outcome{results: results, steered: steered}
	}()
	close(signal)
	select {
	case got := <-done:
		if !got.steered {
			t.Fatal("wait did not report the steer")
		}
		if len(got.results) != 1 || got.results[0].Status != Running {
			t.Fatalf("results = %+v, want the job still running", got.results)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wait did not return after the steer")
	}
	if peek, ok := m.PeekForSession("s", j.ID, 1<<10); !ok || peek.Status != Running {
		t.Fatalf("job after the steered wait = %+v, %v; want it still running", peek, ok)
	}
}

// A wait that already finished must not report a steer: the signal can close
// in the same instant, and callers treat a steer as "results are incomplete".
func TestWaitForSessionSignalDoesNotClaimASteerWhenTheWaitFinished(t *testing.T) {
	m := NewManager(event.Discard)
	defer m.Close()
	j := m.StartForSession("s", "task", "quick", func(context.Context, io.Writer) (string, error) {
		return "done", nil
	})
	select {
	case <-j.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the job did not finish")
	}
	signal := make(chan struct{})
	close(signal)
	for i := 0; i < 20; i++ {
		results, outcome, steered := m.WaitForSessionSignal(context.Background(), "s", []string{j.ID}, WaitOptions{}, signal)
		if steered {
			t.Fatalf("iteration %d: a finished wait reported a steer", i)
		}
		if outcome != WaitFinished {
			t.Fatalf("iteration %d: outcome = %q, want finished", i, outcome)
		}
		if len(results) != 1 || results[0].Status != Done || results[0].Output != "done" {
			t.Fatalf("iteration %d: results = %+v, want the finished job's output", i, results)
		}
	}
}

type notificationObserver struct{ events chan CompletionEvent }

func (o notificationObserver) OnJobCompletion(_ context.Context, ev CompletionEvent) error {
	o.events <- ev
	return nil
}

func TestCompletionNotificationCanBeSuppressedAndPromoted(t *testing.T) {
	m := NewManager(event.Discard)
	defer m.Close()
	observed := make(chan CompletionEvent, 4)
	m.SetCompletionObserver(notificationObserver{events: observed})

	quietDone := make(chan struct{})
	quiet := m.StartForSession("s", "task", "quiet", func(context.Context, io.Writer) (string, error) {
		close(quietDone)
		return "quiet", nil
	}, WithoutCompletionNotification())
	<-quietDone
	select {
	case ev := <-observed:
		t.Fatalf("a suppressed job notified completion: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}

	release := make(chan struct{})
	promoted := m.StartForSession("s", "task", "promoted", func(context.Context, io.Writer) (string, error) {
		<-release
		return "promoted", nil
	}, WithoutCompletionNotification())
	if st, ok := m.PromoteCompletion("s", promoted.ID); !ok || st != Running {
		t.Fatalf("could not promote the running job: status=%q ok=%v", st, ok)
	}
	close(release)
	select {
	case ev := <-observed:
		if ev.JobID != promoted.ID {
			t.Fatalf("completion = %+v, want the promoted job %s", ev, promoted.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("promoted job %s did not notify (quiet job %s)", promoted.ID, quiet.ID)
	}
}

// A job that already finished cannot be promoted into a second completion: its
// terminal status comes back instead, so the caller can report the answer it
// would otherwise report as still running.
func TestPromoteCompletionReportsAnAlreadyTerminalJob(t *testing.T) {
	m := NewManager(event.Discard)
	defer m.Close()
	observed := make(chan CompletionEvent, 1)
	m.SetCompletionObserver(notificationObserver{events: observed})
	j := m.StartForSession("s", "task", "finished", func(context.Context, io.Writer) (string, error) {
		return "answer", nil
	}, WithoutCompletionNotification())
	select {
	case <-j.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the job did not finish")
	}
	st, ok := m.PromoteCompletion("s", j.ID)
	if !ok || st != Done {
		t.Fatalf("promote = (%q, %v), want the terminal status", st, ok)
	}
	select {
	case ev := <-observed:
		t.Fatalf("a terminal job was promoted into a notification: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}
