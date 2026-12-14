package boot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/delegation"
	"reasonix/internal/state/sessionstore"
)

// steerMessageProvider scripts a parent that starts one background child and
// then sends it guidance, and a child held in its first model call so the
// guidance lands before the child's first tool boundary.
type steerMessageProvider struct {
	mu          sync.Mutex
	parentTools int
	parent      int
	child       int
	childReqs   [][]provider.Message
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
}

func (p *steerMessageProvider) Name() string { return "boot-effect-subagent-message" }

func (p *steerMessageProvider) Stream(ctx context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	p.mu.Lock()
	if p.parentTools == 0 {
		p.parentTools = len(req.Tools)
	}
	isParent := len(req.Tools) == p.parentTools
	p.mu.Unlock()
	ch := make(chan provider.Chunk, 4)
	if len(req.Tools) == 0 {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "title"}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	if !isParent {
		p.mu.Lock()
		p.child++
		n := p.child
		p.childReqs = append(p.childReqs, append([]provider.Message(nil), req.Messages...))
		p.mu.Unlock()
		if n == 1 {
			p.startedOnce.Do(func() { close(p.started) })
			select {
			case <-p.release:
			case <-ctx.Done():
			}
			args, _ := json.Marshal(map[string]string{"path": "note.txt"})
			ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "read1", Name: "read_file", Arguments: string(args)}}
		} else {
			ch <- provider.Chunk{Type: provider.ChunkText, Text: "child done"}
		}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	p.mu.Lock()
	p.parent++
	n := p.parent
	p.mu.Unlock()
	switch n {
	case 1:
		args, _ := json.Marshal(map[string]any{
			"tasks":             []map[string]string{{"title": "survey", "task": "survey the repo"}},
			"run_in_background": true,
		})
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "t1", Name: "spawn_agents", Arguments: string(args)}}
	case 2:
		select {
		case <-p.started:
		case <-time.After(10 * time.Second):
		}
		args, _ := json.Marshal(map[string]string{"ref": subagentRefIn(req.Messages), "text": "prefer the shallow listing"})
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "t2", Name: "send_subagent_message", Arguments: string(args)}}
	default:
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "ok"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

var subagentRefPattern = regexp.MustCompile(`sa_[0-9a-z_]+`)

func subagentRefIn(msgs []provider.Message) string {
	for _, m := range slices.Backward(msgs) {
		if ref := subagentRefPattern.FindString(m.Content); ref != "" {
			return ref
		}
	}
	return ""
}

func messageContents(msgs []provider.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func TestEffectParentGuidanceReachesARunningSubagent(t *testing.T) {
	home := isolateConfigHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".reasonix", "sessions"), 0o755)
	dir := robustTempDir(t)
	t.Chdir(dir)
	writeFile(t, dir, "note.txt", "note")
	prov := &steerMessageProvider{started: make(chan struct{}), release: make(chan struct{})}
	kind := fmt.Sprintf("boot-effect-subagent-message-%s-%d", strings.ReplaceAll(t.Name(), "/", "-"), time.Now().UnixNano())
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
	sink := &childReceiptSink{done: make(chan struct{})}
	ctrl, err := Build(context.Background(), Options{Sink: sink})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer ctrl.Close()
	_ = os.WriteFile(filepath.Join(home, ".reasonix", "sessions", "o.execution.jsonl"), nil, 0o600)
	ctrl.SetSessionPath(filepath.Join(dir, ".reasonix", "sessions", "o.jsonl"))
	ctrl.SetBypass(true)
	ctrl.Submit("go")
	select {
	case <-sink.done:
	case <-time.After(30 * time.Second):
		t.Fatal("turn did not finish")
	}
	close(prov.release)
	deadline := time.Now().Add(30 * time.Second)
	for {
		runs, _ := ctrl.SubagentRuns()
		if len(runs) == 1 && runs[0].State == delegation.RunCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child never completed: %+v", runs)
		}
		time.Sleep(50 * time.Millisecond)
	}

	prov.mu.Lock()
	reqs := append([][]provider.Message(nil), prov.childReqs...)
	prov.mu.Unlock()
	if len(reqs) < 2 {
		t.Fatalf("the child made %d requests, want at least 2", len(reqs))
	}
	if strings.Contains(messageContents(reqs[0]), "prefer the shallow listing") {
		t.Fatal("guidance appeared in a request made before it was sent")
	}
	if got := messageContents(reqs[1]); !strings.Contains(got, sessionstore.HostNoticePrefix) || !strings.Contains(got, "prefer the shallow listing") {
		t.Fatalf("the child's request after its tool call did not carry the guidance:\n%s", got)
	}
}
