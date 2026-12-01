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
	"reasonix/internal/state/sessionstore"
)

// waitSteerProvider scripts a parent that starts a slow background job and then
// waits on it. The wait is released by the steer the test sends while it runs.
type waitSteerProvider struct {
	mu      sync.Mutex
	parent  int
	reqs    []provider.Request
	waiting chan struct{}
	once    sync.Once
}

func (p *waitSteerProvider) Name() string { return "boot-effect-wait-steer" }

func (p *waitSteerProvider) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 3)
	if len(req.Tools) == 0 {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "title"}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	p.mu.Lock()
	p.parent++
	n := p.parent
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	switch n {
	case 1:
		args, _ := json.Marshal(map[string]any{"command": "sleep 30", "run_in_background": true, "description": "slow"})
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "bash1", Name: "bash", Arguments: string(args)}}
	case 2:
		p.once.Do(func() { close(p.waiting) })
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "wait1", Name: "wait", Arguments: `{"timeout_seconds":30}`}}
	default:
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "ok"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func TestEffectWaitYieldsToASteerAndLeavesTheJobRunning(t *testing.T) {
	home := isolateConfigHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".reasonix", "sessions"), 0o755)
	dir := robustTempDir(t)
	t.Chdir(dir)
	prov := &waitSteerProvider{waiting: make(chan struct{})}
	kind := fmt.Sprintf("boot-effect-wait-steer-%s-%d", strings.ReplaceAll(t.Name(), "/", "-"), time.Now().UnixNano())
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
	turnDone := make(chan struct{})
	var doneOnce sync.Once
	ctrl, err := Build(context.Background(), Options{Sink: event.FuncSink(func(e event.Event) {
		if e.Kind == event.TurnDone {
			doneOnce.Do(func() { close(turnDone) })
		}
	})})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer ctrl.Close()
	_ = os.WriteFile(filepath.Join(home, ".reasonix", "sessions", "o.execution.jsonl"), nil, 0o600)
	ctrl.SetSessionPath(filepath.Join(dir, ".reasonix", "sessions", "o.jsonl"))
	ctrl.SetBypass(true)

	steered := make(chan bool, 1)
	go func() {
		select {
		case <-prov.waiting:
			steered <- ctrl.TrySteer("hurry up")
		case <-time.After(20 * time.Second):
			steered <- false
		}
	}()
	start := time.Now()
	ctrl.Submit("go")
	select {
	case <-turnDone:
	case <-time.After(15 * time.Second):
		t.Fatal("the turn did not finish; the wait did not yield to the steer")
	}
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Fatalf("the wait held the turn for %s; it did not yield to the steer", elapsed)
	}
	if !<-steered {
		t.Fatal("the running turn did not accept the steer")
	}

	result := ctrl.ToolResult("wait1")
	if result == nil || !strings.Contains(result.Output, "mid-turn guidance is waiting") {
		t.Fatalf("wait result = %+v, want the early-return guidance note", result)
	}
	prov.mu.Lock()
	reqs := append([]provider.Request(nil), prov.reqs...)
	prov.mu.Unlock()
	if len(reqs) < 3 {
		t.Fatalf("parent made %d requests, want the spawn, the wait, and the request after it", len(reqs))
	}
	after := messageContents(reqs[len(reqs)-1].Messages)
	if !strings.Contains(after, sessionstore.MidTurnSteerPrefix) || !strings.Contains(after, "hurry up") {
		t.Fatalf("the request after the wait did not carry the steer:\n%s", after)
	}
}
