package computer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/base/testenv"
)

func TestCUAWindowSharingIndicatorIsNotAWindow(t *testing.T) {
	t.Setenv("REASONIX_CUA_SHARING_INDICATOR", "1")
	s := fakeSession(t)
	apps, err := s.Apps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || len(apps[0].Windows) != 1 || apps[0].Windows[0].ID != 1 {
		t.Fatalf("indicator entered the application windows: %+v", apps)
	}
	if _, err := s.Snapshot(t.Context(), "com.example.Notes"); err != nil {
		t.Fatalf("indicator broke single-window resolution: %v", err)
	}
	if _, err := s.Act(t.Context(), "com.example.Notes", []Step{{Action: "key", Key: "Enter"}}, 99); CodeOf(err) != CodeNoWindow {
		t.Fatalf("indicator window id accepted: %v", err)
	}
}

func TestCUARequestsBoundedScreenshots(t *testing.T) {
	log := filepath.Join(testenv.TempDir(t), "requests.jsonl")
	t.Setenv("REASONIX_CUA_REQUEST_LOG", log)
	s := fakeSession(t)
	if _, _, err := s.Screenshot(t.Context(), "com.example.Notes"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var dimension float64
	found := false
	for line := range strings.SplitSeq(string(body), "\n") {
		var req struct {
			Name      string         `json:"Name"`
			Arguments map[string]any `json:"Arguments"`
		}
		if json.Unmarshal([]byte(line), &req) == nil && req.Name == "get_window_state" {
			dimension, _ = req.Arguments["max_image_dimension"].(float64)
			found = true
		}
	}
	if !found || int(dimension) != maxScreenshotDimension {
		t.Fatalf("screenshot max_image_dimension: found=%v value=%v", found, dimension)
	}
}
