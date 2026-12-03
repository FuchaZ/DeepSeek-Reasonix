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

// promoteProvider scripts a parent that starts one foreground child and a
// child that holds its first model call, so the test can steer the waiting
// parent call into the background.
type promoteProvider struct {
	mu         sync.Mutex
	parent     int
	parentReqs []provider.Request
	childReqs  int
	started    chan struct{}
	release    chan struct{}
	startedOne sync.Once
}

func (p *promoteProvider) Name() string { return "boot-effect-foreground-promote" }

func (p *promoteProvider) Stream(ctx context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 3)
	if len(req.Tools) == 0 {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "title"}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	// The child has fewer tools than the parent; the parent carries the executor
	// surface.
	if len(req.Tools) <= 4 {
		p.mu.Lock()
		p.childReqs++
		n := p.childReqs
		p.mu.Unlock()
		if n == 1 {
			p.startedOne.Do(func() { close(p.started) })
			select {
			case <-p.release:
			case <-ctx.Done():
			}
			ch <- provider.Chunk{Type: provider.ChunkText, Text: "child done"}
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
	p.parentReqs = append(p.parentReqs, req)
	p.mu.Unlock()
	switch n {
	case 1:
		args, _ := json.Marshal(map[string]any{
			"tasks":             []map[string]string{{"title": "hold", "task": "hold still"}},
			"run_in_background": false,
		})
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "t1", Name: "spawn_agents", Arguments: string(args)}}
	default:
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "ok"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func TestEffectForegroundSpawnPromotesWhenSteered(t *testing.T) {
	home := isolateConfigHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".reasonix", "sessions"), 0o755)
	dir := robustTempDir(t)
	t.Chdir(dir)
	prov := &promoteProvider{started: make(chan struct{}), release: make(chan struct{})}
	kind := fmt.Sprintf("boot-effect-foreground-promote-%d", time.Now().UnixNano())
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
	turnDone := make(chan struct{}, 4)
	ctrl, err := Build(context.Background(), Options{Sink: event.FuncSink(func(e event.Event) {
		if e.Kind == event.TurnDone {
			turnDone <- struct{}{}
		}
	})})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer ctrl.Close()
	_ = os.WriteFile(filepath.Join(home, ".reasonix", "sessions", "o.execution.jsonl"), nil, 0o600)
	ctrl.SetSessionPath(filepath.Join(dir, ".reasonix", "sessions", "o.jsonl"))
	ctrl.SetBypass(true)
	ctrl.Submit("go")
	select {
	case <-prov.started:
	case <-time.After(20 * time.Second):
		t.Fatal("the foreground child never started")
	}
	if !ctrl.TrySteer("hurry up") {
		t.Fatal("the running turn did not accept the steer")
	}
	select {
	case <-turnDone:
	case <-time.After(30 * time.Second):
		t.Fatal("the promoted foreground turn did not finish")
	}
	prov.mu.Lock()
	reqs := append([]provider.Request(nil), prov.parentReqs...)
	prov.mu.Unlock()
	if len(reqs) < 2 {
		t.Fatalf("parent made %d requests, want the spawn and the request after it", len(reqs))
	}
	after := messageContents(reqs[1].Messages)
	if !strings.Contains(after, sessionstore.MidTurnSteerPrefix) || !strings.Contains(after, "hurry up") {
		t.Fatalf("the request after the foreground spawn did not carry the steer:\n%s", after)
	}
	if !strings.Contains(after, `"background":true`) {
		t.Fatalf("the spawn result did not promote to the background shape:\n%s", after)
	}

	close(prov.release)
	deadline := time.Now().Add(30 * time.Second)
	for {
		runs, _ := ctrl.SubagentRuns()
		if len(runs) == 1 && runs[0].State == delegation.RunCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the promoted child never completed: %+v", runs)
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case <-turnDone:
	case <-time.After(30 * time.Second):
		t.Fatal("the promoted job's completion did not open a turn")
	}
	prov.mu.Lock()
	reqs = append([]provider.Request(nil), prov.parentReqs...)
	prov.mu.Unlock()
	if len(reqs) < 3 {
		t.Fatalf("parent made %d requests, want a turn opened by the completed job", len(reqs))
	}
	if after := messageContents(reqs[2].Messages); !strings.Contains(after, "subagent-1 (hold) — done") {
		t.Fatalf("the completion turn did not report the finished job (%d requests):\n%s", len(reqs), after)
	}
}
