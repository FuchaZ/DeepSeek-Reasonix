package serve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/contract/tool"
	"reasonix/internal/session/control"
	"reasonix/internal/state/sessionstore"
)

func touchDispatchedTranscript(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func closeDispatchPane(t *testing.T, f *dispatchFixture, key string) {
	t.Helper()
	for _, rt := range f.hub.localRuntimes() {
		ctrl, ok := rt.Server.Controller().(*control.Controller)
		if ok && ctrl.PeerKey() == key {
			if err := f.hub.Close(rt.ID); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no open pane answers to %q", key)
}

func TestSameRoleReopensAClosedDispatchedChild(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root := f.project("alpha", true)
	f.project("billing", true)
	sender := f.sender(root)

	first, err := sender.DispatchToProject(context.Background(), "billing", "first task", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	if first.Session == "" {
		t.Fatal("the dispatch returned no durable session reference")
	}
	touchDispatchedTranscript(t, first.Session)
	closeDispatchPane(t, f, first.Key)

	again, err := sender.DispatchToProject(context.Background(), "billing", "follow up", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	if again.Session != first.Session || again.Key != first.Key {
		t.Fatalf("continued dispatch = %+v, want the closed child %q", again, first.Session)
	}
	if f.opened != 2 || f.requests[len(f.requests)-1].SessionPath != first.Session {
		t.Fatalf("opened %d runtimes with last request %+v, want the original session reopened", f.opened, f.requests[len(f.requests)-1])
	}
	child := f.paneOf(again.Key)
	if !sender.HasDispatchPair(again.Key) || !child.HasDispatchPair(sender.PeerKey()) {
		t.Fatal("reopening the child did not restore the signed dispatch pairing")
	}
}

func TestSameRoleStartsAgainWhenTheChildTranscriptWasDeleted(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root := f.project("alpha", true)
	f.project("billing", true)
	sender := f.sender(root)

	first, err := sender.DispatchToProject(context.Background(), "billing", "first task", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	touchDispatchedTranscript(t, first.Session)
	closeDispatchPane(t, f, first.Key)
	if err := os.Remove(first.Session); err != nil {
		t.Fatal(err)
	}

	again, err := sender.DispatchToProject(context.Background(), "billing", "new task", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	if again.Session == "" || again.Session == first.Session || again.Key == first.Key {
		t.Fatalf("dispatch after deleting the child = %+v, want a fresh child", again)
	}
}

func TestARestartRecoversTheDurableDispatchByIdentity(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root := f.project("alpha", true)
	f.project("billing", true)
	sender := f.sender(root)
	senderPath := sender.SessionPath()

	first, err := sender.DispatchToProject(context.Background(), "billing", "first task", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	touchDispatchedTranscript(t, first.Session)
	f.restartHub()
	sender = f.adopt(root, senderPath).Server.Controller().(*control.Controller)

	rows, err := sender.DispatchedSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Session != first.Session || rows[0].Role != "researcher" {
		t.Fatalf("recoverable dispatches = %+v, want session %q with role researcher", rows, first.Session)
	}

	again, err := sender.DispatchToProject(context.Background(), "billing", "after restart", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	if again.Session != first.Session || again.Key != first.Key {
		t.Fatalf("dispatch after restart = %+v, want the same child %q", again, first.Session)
	}
	if f.opened != 2 || f.requests[len(f.requests)-1].SessionPath != first.Session {
		t.Fatalf("restart opened %d runtimes with last request %+v, want the stored child reopened", f.opened, f.requests[len(f.requests)-1])
	}
}

func TestAnExplicitMissingSessionIsRefusedWithoutOpeningAnother(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root := f.project("alpha", true)
	f.project("billing", true)
	sender := f.sender(root)
	first, err := sender.DispatchToProject(context.Background(), "billing", "first task", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	opened := f.opened

	_, err = sender.DispatchSession(context.Background(), tool.DispatchRequest{
		Project: "billing", Text: "continue", Session: first.Session + ".missing",
	})
	if !errors.Is(err, control.ErrDispatchFailed) || !strings.Contains(err.Error(), "no new session was opened") {
		t.Fatalf("missing explicit session = %v, want a dispatch refusal naming the missing target", err)
	}
	if f.opened != opened {
		t.Fatalf("a missing explicit session opened %d new runtimes, want none", f.opened-opened)
	}
}

func TestAnExplicitSessionCannotStealAnotherConversationsChild(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root := f.project("alpha", true)
	f.project("billing", true)
	owner := f.sender(root)
	otherPath := sessionstore.NewSessionPath(SessionDirFor(root), "other-sender")
	other := f.adopt(root, otherPath).Server.Controller().(*control.Controller)
	first, err := other.DispatchToProject(context.Background(), "billing", "owned elsewhere", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	touchDispatchedTranscript(t, first.Session)
	opened := f.opened

	_, err = owner.DispatchSession(context.Background(), tool.DispatchRequest{
		Project: "billing", Text: "take over", Session: first.Session,
	})
	if !errors.Is(err, control.ErrDispatchFailed) || !strings.Contains(err.Error(), "not available to this sender") {
		t.Fatalf("foreign explicit session = %v, want an ownership refusal", err)
	}
	if f.opened != opened {
		t.Fatalf("a foreign explicit session opened %d runtimes, want none", f.opened-opened)
	}
}

func TestAnExplicitSessionOutranksANewerRoleAndItsHintedRole(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root := f.project("alpha", true)
	f.project("billing", true)
	sender := f.sender(root)

	first, err := sender.DispatchToProject(context.Background(), "billing", "first task", "researcher")
	if err != nil {
		t.Fatal(err)
	}
	touchDispatchedTranscript(t, first.Session)
	if _, err := sender.DispatchToProject(context.Background(), "billing", "separate task", "reviewer"); err != nil {
		t.Fatal(err)
	}
	closeDispatchPane(t, f, first.Key)

	again, err := sender.DispatchSession(context.Background(), tool.DispatchRequest{
		Project: "billing", Text: "continue the first", Role: "reviewer", Session: first.Session,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.Session != first.Session || again.Role != "researcher" || again.Key != first.Key {
		t.Fatalf("explicit continuation = %+v, want the researcher child %q", again, first.Session)
	}
}
