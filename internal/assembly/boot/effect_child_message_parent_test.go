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

type childMessageProvider struct {
	mu         sync.Mutex
	parent     int
	parentReqs []provider.Request
	child      int
	started    chan struct{}
	startedOne sync.Once
}

func (p *childMessageProvider) Name() string { return "boot-effect-child-message" }

func (p *childMessageProvider) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	ch := make(chan provider.Chunk, 3)
	if len(req.Tools) == 0 {
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "title"}
		ch <- provider.Chunk{Type: provider.ChunkDone}
		close(ch)
		return ch, nil
	}
	if len(req.Tools) <= 4 {
		p.mu.Lock()
		p.child++
		n := p.child
		p.mu.Unlock()
		if n == 1 {
			p.startedOne.Do(func() { close(p.started) })
			args, _ := json.Marshal(map[string]string{"text": "child interim finding"})
			ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "pm1", Name: "message_parent", Arguments: string(args)}}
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
			"run_in_background": true,
		})
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "t1", Name: "spawn_agents", Arguments: string(args)}}
	case 2:
		ch <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "w1", Name: "wait", Arguments: `{"timeout_seconds":30}`}}
	default:
		ch <- provider.Chunk{Type: provider.ChunkText, Text: "ok"}
	}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func TestEffectChildMessageReachesTheWaitingParent(t *testing.T) {
	home := isolateConfigHome(t)
	_ = os.MkdirAll(filepath.Join(home, ".reasonix", "sessions"), 0o755)
	dir := robustTempDir(t)
	t.Chdir(dir)
	prov := &childMessageProvider{started: make(chan struct{})}
	kind := fmt.Sprintf("boot-effect-child-message-%d", time.Now().UnixNano())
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
	ctrl, err := Build(context.Background(), Options{Sink: event.Discard})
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
		t.Fatal("the child never started")
	}

	deadline := time.Now().Add(30 * time.Second)
	for {
		prov.mu.Lock()
		reqs := append([]provider.Request(nil), prov.parentReqs...)
		prov.mu.Unlock()
		for _, req := range reqs {
			text := messageContents(req.Messages)
			if strings.Contains(text, "child interim finding") {
				if !strings.Contains(text, sessionstore.HostNoticePrefix) || !strings.Contains(text, "From sub-agent") {
					t.Fatalf("the child message reached the parent without its host framing:\n%s", text)
				}
				goto delivered
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the child's interim message never reached the parent")
		}
		time.Sleep(50 * time.Millisecond)
	}
delivered:
	deadline = time.Now().Add(30 * time.Second)
	for {
		runs, _ := ctrl.SubagentRuns()
		if len(runs) == 1 && runs[0].State == delegation.RunCompleted {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child never completed: %+v", runs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
