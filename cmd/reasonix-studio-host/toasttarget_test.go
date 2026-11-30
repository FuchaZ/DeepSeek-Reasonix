package main

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"reasonix/internal/frontend/serve"
)

// A toast for a pane names that pane and the transcript behind it, so a click
// reaches the conversation even when its runtime has changed since.
func TestAToastTargetNamesThePaneAndItsTranscript(t *testing.T) {
	targets := newPaneTargets()
	bc := serve.NewBroadcaster()
	rt := &serve.Runtime{ID: "r2", Events: bc}
	targets.open(rt)

	raw := targets.encode(paneKey(bc))
	if raw == "" {
		t.Fatal("an open pane produced no target")
	}
	body, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("target is not one opaque token: %v", err)
	}
	var got toastTarget
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("target did not decode: %v", err)
	}
	if got.Runtime != "r2" {
		t.Fatalf("runtime = %q, want the pane that sent the toast", got.Runtime)
	}

	targets.close(rt)
	if after := targets.encode(paneKey(bc)); after != "" {
		t.Fatalf("a closed pane still named a target: %q", after)
	}
}
