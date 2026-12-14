package sessionstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/provider"
)

func writeMoveSubagent(t *testing.T, sessionDir, ref, parent string, status SubagentStatus) string {
	t.Helper()
	dir := filepath.Join(sessionDir, subagentsTreeName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := SubagentMeta{
		Ref: ref, Name: "child", Kind: "task", Status: status, ParentSession: parent,
		WorkspaceRoot: filepath.Dir(sessionDir), SystemPromptHash: "h",
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(dir, ref+".meta.json")
	if err := os.WriteFile(metaPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ref+".jsonl"), []byte(`{"role":"user","content":"child"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return metaPath
}

func TestMoveSessionCarriesItsSubagentRuns(t *testing.T) {
	from, to := testenv.TempDir(t), testenv.TempDir(t)
	src := filepath.Join(from, "parent.jsonl")
	s := NewSession("sys")
	s.Add(provider.Message{Role: provider.RoleUser, Content: "hello"})
	if err := s.SaveSnapshot(src); err != nil {
		t.Fatal(err)
	}
	writeMoveSubagent(t, from, "sa_child", BranchID(src), SubagentCompleted)

	dst, err := MoveSession(src, from, to, "/new/project")
	if err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(to, subagentsTreeName, "sa_child.meta.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("the run did not arrive: %v", err)
	}
	var meta SubagentMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ParentSession != BranchID(dst) {
		t.Fatalf("ParentSession = %q, want %q", meta.ParentSession, BranchID(dst))
	}
	if _, err := os.Stat(filepath.Join(from, subagentsTreeName, "sa_child.meta.json")); !os.IsNotExist(err) {
		t.Fatalf("the run stayed behind at the source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(to, subagentsTreeName, "sa_child.jsonl")); err != nil {
		t.Fatalf("the transcript did not arrive: %v", err)
	}
}

func TestMoveSessionRefusesARunningChild(t *testing.T) {
	from, to := testenv.TempDir(t), testenv.TempDir(t)
	src := filepath.Join(from, "parent.jsonl")
	s := NewSession("sys")
	s.Add(provider.Message{Role: provider.RoleUser, Content: "hello"})
	if err := s.SaveSnapshot(src); err != nil {
		t.Fatal(err)
	}
	writeMoveSubagent(t, from, "sa_running", BranchID(src), SubagentRunning)

	if _, err := MoveSession(src, from, to, "/new/project"); !errors.Is(err, ErrSubagentsRunning) {
		t.Fatalf("move = %v, want ErrSubagentsRunning", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("a refused move touched the source: %v", err)
	}
	if entries, err := os.ReadDir(to); err != nil || len(entries) != 0 {
		t.Fatalf("a refused move published a target: %v %v", entries, err)
	}
}
