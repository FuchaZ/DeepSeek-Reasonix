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
	if !m.SetCompletionNotification("s", promoted.ID, true) {
		t.Fatal("could not promote the job")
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
