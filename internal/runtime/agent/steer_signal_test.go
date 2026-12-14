package agent

import (
	"testing"
	"time"
)

func TestSteerSignalClosesOnAdmissionAndStaysClosedWhileQueued(t *testing.T) {
	var a Agent
	a.steer.open()
	defer a.steer.close()
	ch := a.steer.signal()
	select {
	case <-ch:
		t.Fatal("signal closed before guidance was admitted")
	default:
	}
	if !a.Steer("hurry") {
		t.Fatal("a running agent refused guidance")
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("signal did not close after guidance was admitted")
	}
	// A waiter that starts after the admission must not block while the entry
	// is still queued for the next model request.
	next := a.steer.signal()
	select {
	case <-next:
	default:
		t.Fatal("a waiter arriving with queued guidance did not wake")
	}
}
