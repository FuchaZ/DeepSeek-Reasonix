package serve

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"reasonix/internal/base/testenv"
	"reasonix/internal/session/control"
	"reasonix/internal/state/sessionstore"
)

func markDispatchLink(t *testing.T, path, opener, openerPath string) {
	t.Helper()
	if err := sessionstore.UpdateBranchMeta(path, false, func(m *sessionstore.BranchMeta) error {
		m.DispatchDepth, m.DispatchOpener, m.DispatchOpenerPath = 1, opener, openerPath
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTreeLinksADispatchedConversationToItsOpener(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	dir := SessionDirFor(root)
	parent := filepath.Join(dir, "parent.jsonl")
	child := filepath.Join(dir, "child.jsonl")
	writeSessionAt(t, parent)
	writeSessionAt(t, child)
	markDispatchLink(t, child, control.PeerKeyForSessionPath(parent), parent)

	tree := hubGet[[]treeWorkspace](t, srv, "/tree")
	if len(tree) != 1 || len(tree[0].Sessions) != 2 {
		t.Fatalf("tree = %+v", tree)
	}
	for _, row := range tree[0].Sessions {
		if row.Path == child && row.DispatchedFrom != parent {
			t.Fatalf("child dispatchedFrom = %q, want %q", row.DispatchedFrom, parent)
		}
		if row.Path == parent && row.DispatchedFrom != "" {
			t.Fatalf("opener was itself linked to %q", row.DispatchedFrom)
		}
	}
}

func TestTreeLinksAnOlderDispatchByItsPeerKey(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	dir := SessionDirFor(root)
	parent := filepath.Join(dir, "parent.jsonl")
	child := filepath.Join(dir, "child.jsonl")
	writeSessionAt(t, parent)
	writeSessionAt(t, child)
	markDispatchLink(t, child, control.PeerKeyForSessionPath(parent), "")

	tree := hubGet[[]treeWorkspace](t, srv, "/tree")
	for _, row := range tree[0].Sessions {
		if row.Path == child && row.DispatchedFrom != parent {
			t.Fatalf("older dispatch not linked: %+v", row)
		}
	}
}
