package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"reasonix/internal/contract/tool"
)

const (
	maxParentMessageBytes      = 4 * 1024
	maxParentMessagesPerMinute = 10
)

// parentMessageTool lets a child report an interim finding to the agent that
// delegated it without ending its run. The parent reads it at its next model
// request, framed as host-authored guidance rather than the user's words.
type parentMessageTool struct {
	mu   sync.Mutex
	sent []time.Time
}

func NewParentMessageTool() tool.Tool { return &parentMessageTool{} }

func (*parentMessageTool) Name() string { return "message_parent" }

func (*parentMessageTool) Description() string {
	return "Send a short interim message to the parent session that delegated this task. The parent reads it at its next model request; keep working after sending. Use it for a meaningful finding the parent should act on before your final answer, not instead of that answer."
}

func (*parentMessageTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The message to the parent. Keep it short and specific."}},"required":["text"],"additionalProperties":false}`)
}

// ReadOnly is true for the child's workspace: the message changes the parent's
// conversation, not this run's files, and a read-only child may still report.
func (*parentMessageTool) ReadOnly() bool { return true }

func (*parentMessageTool) PlanModeSafe() bool { return true }

func (t *parentMessageTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", fmt.Errorf("message_parent needs {\"text\": ...}: %w", err)
	}
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return "", fmt.Errorf("parent.message_empty: the message needs some text")
	}
	if len(text) > maxParentMessageBytes {
		return "", fmt.Errorf("parent.message_too_large: keep one message to %d bytes", maxParentMessageBytes)
	}
	now := time.Now()
	t.mu.Lock()
	recent := t.sent[:0]
	for _, at := range t.sent {
		if now.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	if len(recent) >= maxParentMessagesPerMinute {
		t.sent = recent
		t.mu.Unlock()
		return "", fmt.Errorf("parent.message_rate_limited: at most %d messages per minute", maxParentMessagesPerMinute)
	}
	t.sent = append(recent, now)
	t.mu.Unlock()
	notify, ok := tool.ParentNotifierFrom(ctx)
	if !ok || notify == nil {
		t.releaseStamp(now)
		return "", fmt.Errorf("parent.message_unavailable: this run has no parent session accepting messages")
	}
	if !notify(text) {
		t.releaseStamp(now)
		return "", fmt.Errorf("parent.not_running: the parent turn is no longer accepting messages")
	}
	return "Message delivered to the parent session; it reads it at its next model request.", nil
}

// releaseStamp returns the reservation of a message that was never delivered.
func (t *parentMessageTool) releaseStamp(at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, sent := range t.sent {
		if sent.Equal(at) {
			t.sent = append(t.sent[:i], t.sent[i+1:]...)
			return
		}
	}
}
