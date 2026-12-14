package boot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/delegation"
	"reasonix/internal/state/sessionstore"
)

const resumedSubagentRef = "sa_0123456789abcdef"

// resumeEffectProvider scripts a parent that relays guidance to a child
// recorded before the session opened, and captures the resumed child's first
// request.
type resumeEffectProvider struct {
	mu          sync.Mutex
	parentTools int
	parent      int
	parentReqs  []provider.Request
	child       chan provider.Request
}

func (*resumeEffectProvider) Name() string { return "boot-effect-subagent-resume" }

func (p *resumeEffectProvider) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 3)
	if len(req.Tools) == 0 {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "title"}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	p.mu.Lock()
	if p.parentTools == 0 {
		p.parentTools = len(req.Tools)
	}
	isParent := len(req.Tools) == p.parentTools
	p.mu.Unlock()
	if !isParent {
		select {
		case p.child <- req:
		default:
		}
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "resumed answer"}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	p.mu.Lock()
	p.parent++
	n := p.parent
	p.parentReqs = append(p.parentReqs, req)
	p.mu.Unlock()
	if n == 1 {
		args, _ := json.Marshal(map[string]string{"ref": resumedSubagentRef, "text": "continue"})
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "m1", Name: "send_subagent_message", Arguments: string(args)}}
	} else {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "ok"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

// A finished child recorded before the session opened is resumed through the
// real assembly: the stored conversation and its read-only ceiling come back,
// and the guidance arrives host-framed.
func TestEffectResumeRestartsAFinishedChildInTheOwnerConversation(t *testing.T) {
	home := isolateConfigHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".reasonix", "sessions"), 0o755)
	dir := robustTempDir(t)
	t.Chdir(dir)
	prov := &resumeEffectProvider{child: make(chan provider.Request, 2)}
	kind := fmt.Sprintf("boot-effect-subagent-resume-%d", time.Now().UnixNano())
	provider.Register(kind, func(provider.Config) (provider.Provider, error) { return prov, nil })
	writeFile(t, dir, "reasonix.toml", `
default_model = "test-model"

[agent]
system_prompt = "BASE"

[[providers]]
name = "test-model"
kind = "`+kind+`"
model = "x"
`)
	approveWorkspace(t, dir)
	storeDir := filepath.Join(home, ".reasonix", "sessions")
	ctrl, err := Build(context.Background(), Options{Sink: event.Discard, SessionDir: storeDir})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer ctrl.Close()
	_ = os.WriteFile(filepath.Join(storeDir, "o.execution.jsonl"), nil, 0o600)
	ctrl.SetSessionPath(filepath.Join(dir, ".reasonix", "sessions", "o.jsonl"))
	ctrl.SetBypass(true)
	writeResumableSubagent(t, storeDir, dir)

	ctrl.Submit("go")
	var childReq provider.Request
	select {
	case childReq = <-prov.child:
	case <-time.After(30 * time.Second):
		prov.mu.Lock()
		reqs := append([]provider.Request(nil), prov.parentReqs...)
		prov.mu.Unlock()
		for i, req := range reqs {
			t.Logf("parent request %d:\n%s", i, messageContents(req.Messages))
		}
		t.Fatal("the finished child was never resumed")
	}
	if len(childReq.Messages) == 0 || childReq.Messages[0].Role != provider.RoleSystem || childReq.Messages[0].Content != "CHILD-SYSTEM" {
		t.Fatalf("resumed child did not start from its stored system prompt: %+v", childReq.Messages)
	}
	text := messageContents(childReq.Messages)
	for _, want := range []string{sessionstore.HostNoticePrefix, "From the parent session", "survey the repo", "continue"} {
		if !strings.Contains(text, want) {
			t.Fatalf("resumed request missing %q:\n%s", want, text)
		}
	}
	if requestHasTool(childReq, "write_file") {
		t.Fatalf("resumed read-only child regained write_file: %v", toolNames(childReq))
	}
	if !requestToolSchemaContains(childReq, "bash", "Read-only shell command") {
		t.Fatal("the resumed child's bash is not the read-only wrapper")
	}

	deadline := time.Now().Add(30 * time.Second)
	for {
		runs, _ := ctrl.SubagentRuns()
		if len(runs) == 1 && runs[0].State == delegation.RunCompleted {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the resumed run never completed: %+v", runs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func writeResumableSubagent(t *testing.T, sessionDir, root string) {
	t.Helper()
	subDir := filepath.Join(sessionDir, "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subagents: %v", err)
	}
	transcript := `{"role":"system","content":"CHILD-SYSTEM"}` + "\n" +
		`{"role":"user","content":"survey the repo"}` + "\n" +
		`{"role":"assistant","content":"first answer"}` + "\n"
	if err := os.WriteFile(filepath.Join(subDir, resumedSubagentRef+".jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	now := time.Now().UTC()
	readOnly := true
	meta := sessionstore.SubagentMeta{
		Ref: resumedSubagentRef, CreatedAt: now, UpdatedAt: now,
		Status: sessionstore.SubagentCompleted, Kind: "task", Name: "survey",
		WorkspaceRoot: root, ParentSession: "o", ExecutionID: "exec-1",
		ToolScope: []string{"read_file", "bash"}, Model: "test-model", ReadOnly: &readOnly,
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("encode meta: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, resumedSubagentRef+".meta.json"), data, 0o600); err != nil {
		t.Fatalf("write meta: %v", err)
	}
}
