package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/base/testenv"
	"reasonix/internal/state/sessionstore"
)

func writeServeSubagentMeta(t *testing.T, sessionDir, ref, parent, name string, status sessionstore.SubagentStatus) {
	t.Helper()
	dir := filepath.Join(sessionDir, "subagents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := sessionstore.SubagentMeta{
		Ref: ref, Name: name, Kind: "task", Status: status,
		ParentSession: parent, WorkspaceRoot: filepath.Dir(sessionDir),
		CreatedAt: time.Unix(1700000000, 0).UTC(), UpdatedAt: time.Unix(1700000010, 0).UTC(),
	}
	body, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ref+".meta.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ref+".jsonl"), []byte(`{"role":"user","content":"task"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTreeHangsSubagentRunsUnderTheirParent(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	sessionDir := SessionDirFor(root)
	parent := filepath.Join(sessionDir, "parent.jsonl")
	other := filepath.Join(sessionDir, "other.jsonl")
	writeSessionAt(t, parent)
	writeSessionAt(t, other)
	writeServeSubagentMeta(t, sessionDir, "sa_one", sessionstore.BranchID(parent), "review the patch", sessionstore.SubagentCompleted)
	writeServeSubagentMeta(t, sessionDir, "sa_two", sessionstore.BranchID(other), "someone else's run", sessionstore.SubagentRunning)

	tree := hubGet[[]treeWorkspace](t, srv, "/tree")
	if len(tree) != 1 {
		t.Fatalf("workspaces = %d, want one", len(tree))
	}
	ws := tree[0]
	if ws.Total != 2 {
		t.Fatalf("total = %d, want the two conversations only", ws.Total)
	}
	var row *treeSession
	for i := range ws.Sessions {
		if ws.Sessions[i].Path == parent {
			row = &ws.Sessions[i]
		}
	}
	if row == nil {
		t.Fatalf("parent row missing from %+v", ws.Sessions)
	}
	if len(row.Subagents) != 1 {
		t.Fatalf("parent subagents = %+v, want only its own run", row.Subagents)
	}
	got := row.Subagents[0]
	if got.Ref != "sa_one" || got.Name != "review the patch" || got.State != string(sessionstore.SubagentCompleted) {
		t.Fatalf("subagent row = %+v", got)
	}
}

func TestTreeKeepsChildrenOfAnArchivedParent(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	sessionDir := SessionDirFor(root)
	parent := filepath.Join(sessionDir, "parent.jsonl")
	writeSessionAt(t, parent)
	writeServeSubagentMeta(t, sessionDir, "sa_kept", sessionstore.BranchID(parent), "kept", sessionstore.SubagentCompleted)
	if err := sessionstore.SetSessionLineageArchived(parent, true); err != nil {
		t.Fatal(err)
	}
	tree := hubGet[[]treeWorkspace](t, srv, "/tree?scope=archived")
	if len(tree) != 1 || len(tree[0].Sessions) != 1 {
		t.Fatalf("archived tree = %+v", tree)
	}
	if len(tree[0].Sessions[0].Subagents) != 1 {
		t.Fatalf("archived parent lost its runs: %+v", tree[0].Sessions[0])
	}
}

func TestRemovingADatedTaskDeletesRunsFiledAtTheProjectRoot(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	sessionDir := SessionDirFor(root)
	parent := filepath.Join(sessionDir, "2026", "11", "14", "task.jsonl")
	writeSessionAt(t, parent)
	writeServeSubagentMeta(t, sessionDir, "sa_dated", sessionstore.BranchID(parent), "dated run", sessionstore.SubagentCompleted)

	resp := postRemoveSessions(t, srv, []string{parent})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		body, _ := readAllString(resp)
		t.Fatalf("remove-many = %d, want 204: %s", resp.StatusCode, body)
	}
	for _, name := range []string{"sa_dated.meta.json", "sa_dated.jsonl"} {
		if _, err := os.Stat(filepath.Join(sessionDir, "subagents", name)); !os.IsNotExist(err) {
			t.Errorf("%s survived the dated task delete", name)
		}
	}
}

func TestTreeReportsAStoredRunningRunWithNoLeaseAsInterrupted(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	dir := SessionDirFor(root)
	parent := filepath.Join(dir, "parent.jsonl")
	writeSessionAt(t, parent)
	writeServeSubagentMeta(t, dir, "sa_stale", sessionstore.BranchID(parent), "stale", sessionstore.SubagentRunning)

	tree := hubGet[[]treeWorkspace](t, srv, "/tree")
	for _, row := range tree[0].Sessions {
		if row.Path != parent || len(row.Subagents) != 1 {
			continue
		}
		if row.Subagents[0].State != string(sessionstore.SubagentInterrupted) {
			t.Fatalf("state = %q, want interrupted", row.Subagents[0].State)
		}
	}
}
