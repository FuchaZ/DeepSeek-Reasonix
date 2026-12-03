package agent

import (
	"testing"

	"reasonix/internal/state/sessionstore"
)

// The queue's own lock is what makes a cancel an answer rather than a guess: an
// entry is either still here to be taken back or already read, and there is no
// third state a caller has to interpret.
func TestSteerQueueGivesBackOnlyWhatItStillHolds(t *testing.T) {
	var q steerInbox
	q.open()
	if !q.admit(steerEntry{itemID: "a"}) || !q.admit(steerEntry{itemID: "b"}) {
		t.Fatal("intake refused an open queue")
	}
	if q.remove("") || q.remove("never-queued") {
		t.Fatal("removed something that was never queued")
	}
	if !q.remove("a") {
		t.Fatal("a queued entry could not be taken back")
	}
	if got := q.pending(); got != 1 {
		t.Fatalf("pending = %d, want the untouched entry to stay", got)
	}
	e, ok := q.take()
	if !ok || e.itemID != "b" {
		t.Fatalf("take = %+v ok=%v, want the entry that was left", e, ok)
	}
	if q.remove("b") {
		t.Fatal("an entry the loop had already read was reported as taken back")
	}
}

// The user's own guidance is the only source that may reshape a tool's run: a
// host notice or another session's message must not close the user wake.
func TestInboxSeparatesTheUsersGuidanceFromTheHosts(t *testing.T) {
	var q steerInbox
	q.open()
	anyWake, userWake := q.signal(), q.userSignal()
	q.admit(steerEntry{source: sessionstore.SteerByHost, load: func() (string, []string, error) { return "context is tight", nil, nil }})
	if !channelClosed(anyWake) {
		t.Fatal("a host notice did not wake the general signal")
	}
	if channelClosed(userWake) {
		t.Fatal("a host notice closed the user signal")
	}

	userWake = q.userSignal()
	q.admit(steerEntry{load: func() (string, []string, error) { return "use plan B", nil, nil }})
	if !channelClosed(userWake) {
		t.Fatal("the user's own guidance did not close the user signal")
	}
}

// Guidance already waiting when a tool starts is the user's, so the user wake
// reports it closed rather than waiting for the next admission.
func TestInboxReportsAUserSteerAlreadyQueued(t *testing.T) {
	var q steerInbox
	q.open()
	q.admit(steerEntry{load: func() (string, []string, error) { return "use plan B", nil, nil }})
	if !channelClosed(q.userSignal()) {
		t.Fatal("a queued user steer was not reported to the tool starting after it")
	}
}

func channelClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Guidance the host queued for itself carries no item id, and a cancel that
// matched on anything else would reach it.
func TestSteerQueueLeavesHostNoticesAlone(t *testing.T) {
	var q steerInbox
	q.open()
	q.admit(steerEntry{source: sessionstore.SteerByHost, load: func() (string, []string, error) { return "context is tight", nil, nil }})
	if q.remove("") {
		t.Fatal("a host notice was removed by an empty id")
	}
	if got := q.pending(); got != 1 {
		t.Fatalf("pending = %d, want the host notice kept", got)
	}
}
