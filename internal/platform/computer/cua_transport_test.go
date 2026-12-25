package computer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"reasonix/internal/base/testenv"
)

func TestCUAInitializesAndPreservesStructuredResult(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REASONIX_CUA_FAKE", "1")
	h := NewDriver(exe, os.Environ())
	defer h.Close()
	var result DriverResult
	if err := h.Call(context.Background(), "list_apps", map[string]any{}, &result); err != nil {
		t.Fatal(err)
	}
	var apps struct {
		Apps []struct {
			PID int `json:"pid"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(result.Structured, &apps); err != nil || len(apps.Apps) != 1 || apps.Apps[0].PID <= 0 {
		t.Fatalf("result: %+v %v", result, err)
	}
}

func TestCUAToolRefusalCannotBecomeSuccess(t *testing.T) {
	exe, _ := os.Executable()
	t.Setenv("REASONIX_CUA_FAKE", "1")
	h := NewDriver(exe, os.Environ())
	defer h.Close()
	var result DriverResult
	if err := h.Call(context.Background(), "click", map[string]any{"reject": true}, &result); err == nil {
		t.Fatal("refused action accepted")
	}
}

func TestCUAStartsWithLegacyToolSurface(t *testing.T) {
	h := NewDriver("cua-driver", nil)
	if !containsArg(h.args, "mcp") || !containsArg(h.args, "--legacy-mcp") {
		t.Fatalf("direct driver args: %v", h.args)
	}
	if containsArg(h.args, "--direct") != (runtime.GOOS == "darwin") {
		t.Fatalf("direct flag for %s: %v", runtime.GOOS, h.args)
	}
	dir := testenv.TempDir(t)
	e := NewEmbeddedDriver("/driver", filepath.Join(dir, "driver.sock"), filepath.Join(dir, "abort.sock"), nil)
	for _, want := range []string{"mcp", "--embedded", "--legacy-mcp"} {
		if !containsArg(e.args, want) {
			t.Fatalf("embedded driver args miss %q: %v", want, e.args)
		}
	}
}

func TestCUAPackedToolSurfaceFailsClosed(t *testing.T) {
	t.Setenv("REASONIX_CUA_FAKE_PACKED", "1")
	s := fakeSession(t)
	if _, err := s.Apps(t.Context()); CodeOf(err) != CodeUnsupported {
		t.Fatalf("packed surface accepted: %v", err)
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}
