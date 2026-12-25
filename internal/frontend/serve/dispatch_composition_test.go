package serve

import (
	"errors"
	"testing"

	"reasonix/internal/contract/agentcomposition"
	"reasonix/internal/contract/config"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/session/control"
	"reasonix/internal/state/sessionstore"
)

func TestDispatchKeepsTheExactCompositionAndUsesTheTargetDefaultElsewhere(t *testing.T) {
	f := newDispatchFixture(t, dispatchOn)
	root, other := f.project("alpha", true), f.project("other", true)
	d := agentcomposition.Builtins()[1]
	b := &agentcomposition.Binding{Version: agentcomposition.Version{Definition: d, Revision: agentcomposition.Revision(d)}, Resolved: d, Workspace: root, SystemPrompt: "retained prompt"}
	b.Seal()
	session := sessionstore.NewSession(b.SystemPrompt)
	session.BindComposition(b)
	exec := agent.New(nil, tool.NewRegistry(), session, agent.Options{}, nil)
	ctrl := control.New(control.Options{Executor: exec, Runner: exec, WorkspaceRoot: root, SessionDir: SessionDirFor(root),
		SessionPath: sessionstore.NewSessionPath(SessionDirFor(root), "bound"), Peers: control.PeersOptions{Dir: f.peersDir}, Posture: control.PostureEvidence{Home: f.home}})
	t.Cleanup(ctrl.Close)
	bc := NewBroadcaster()
	rt, err := f.hub.Adopt(New(ctrl, bc, config.ServeConfig{}), bc)
	if err != nil {
		t.Fatal(err)
	}
	if _, rebased, err := f.hub.openDispatchSession(t.Context(), rt, ctrl, root, "", "", []byte("pair")); err != nil || rebased {
		t.Fatalf("same-workspace dispatch = %v, rebased %v; want the exact composition", err, rebased)
	}
	got := f.bindings[0]
	if got == nil || got.Digest != b.Digest || got.SystemPrompt != b.SystemPrompt {
		t.Fatalf("dispatched runtime lost its exact composition: %+v", got)
	}

	opened := f.opened
	if _, rebased, err := f.hub.openDispatchSession(t.Context(), rt, ctrl, other, "", "", []byte("pair")); err != nil || !rebased {
		t.Fatalf("cross-workspace dispatch = %v, rebased %v; want the target's default", err, rebased)
	}
	if f.opened != opened+1 {
		t.Fatal("cross-workspace dispatch did not open a runtime")
	}
	if got := f.bindings[1]; got != nil {
		t.Fatalf("cross-workspace dispatch carried a bound composition: %+v", got)
	}
	if got := f.requests[1].AgentComposition; got != "default" {
		t.Fatalf("cross-workspace composition = %q, want the target project's default", got)
	}

	before := len(f.hub.localRuntimes())
	if _, err := f.hub.openBound(t.Context(), OpenRequest{Root: other}, b); !errors.Is(err, agentcomposition.ErrUnavailable) {
		t.Fatalf("an invalid inherited binding opened a history-only runtime: %v", err)
	}
	if len(f.hub.localRuntimes()) != before {
		t.Fatal("a failed inherited binding still published a runtime")
	}
}
