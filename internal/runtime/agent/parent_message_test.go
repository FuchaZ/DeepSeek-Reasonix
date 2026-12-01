package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/contract/tool"
)

func TestParentMessageToolDeliversToTheParent(t *testing.T) {
	var got string
	ctx := tool.WithParentNotifier(context.Background(), func(text string) bool {
		got = text
		return true
	})
	out, err := NewParentMessageTool().Execute(ctx, json.RawMessage(`{"text":"found the caller"}`))
	if err != nil {
		t.Fatalf("message_parent: %v", err)
	}
	if got != "found the caller" {
		t.Fatalf("parent received %q", got)
	}
	if !strings.Contains(out, "delivered") {
		t.Fatalf("result = %q", out)
	}
}

func TestParentMessageToolRefusesWhatItCannotDeliver(t *testing.T) {
	msg := NewParentMessageTool()
	if _, err := msg.Execute(context.Background(), json.RawMessage(`{"text":"hello"}`)); err == nil || !strings.Contains(err.Error(), "parent.message_unavailable") {
		t.Fatalf("no parent = %v", err)
	}
	ctx := tool.WithParentNotifier(context.Background(), func(string) bool { return false })
	if _, err := msg.Execute(ctx, json.RawMessage(`{"text":"hello"}`)); err == nil || !strings.Contains(err.Error(), "parent.not_running") {
		t.Fatalf("closed parent = %v", err)
	}
	if _, err := msg.Execute(ctx, json.RawMessage(`{"text":"  "}`)); err == nil || !strings.Contains(err.Error(), "parent.message_empty") {
		t.Fatalf("blank = %v", err)
	}
	if _, err := msg.Execute(ctx, json.RawMessage(`{"text":"`+strings.Repeat("x", maxParentMessageBytes+1)+`"}`)); err == nil || !strings.Contains(err.Error(), "parent.message_too_large") {
		t.Fatalf("oversize = %v", err)
	}
}

func TestParentMessageToolRateLimitsOneChild(t *testing.T) {
	msg := NewParentMessageTool()
	ctx := tool.WithParentNotifier(context.Background(), func(string) bool { return true })
	for i := range maxParentMessagesPerMinute {
		if _, err := msg.Execute(ctx, json.RawMessage(`{"text":"progress"}`)); err != nil {
			t.Fatalf("message %d: %v", i+1, err)
		}
	}
	if _, err := msg.Execute(ctx, json.RawMessage(`{"text":"progress"}`)); err == nil || !strings.Contains(err.Error(), "parent.message_rate_limited") {
		t.Fatalf("message over the limit = %v", err)
	}
}
