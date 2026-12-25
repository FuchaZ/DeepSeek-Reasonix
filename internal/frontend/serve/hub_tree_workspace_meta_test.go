package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/base/testenv"
)

func TestAddedWorkspaceResponseIsItsSidebarRow(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	srv := httptest.NewServer(operatorHandler(NewHub(HubOptions{})))
	defer srv.Close()

	resp := postJSON(t, srv.URL+"/tree/workspaces", map[string]string{"path": root})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add workspace status = %d, want 200", resp.StatusCode)
	}
	var row treeWorkspace
	if err := json.NewDecoder(resp.Body).Decode(&row); err != nil {
		t.Fatalf("decode added workspace: %v", err)
	}
	if row.Root != root || !row.Remembered || row.Sessions == nil {
		t.Fatalf("added workspace = %+v, want its complete sidebar row", row)
	}
}

func TestWorkspaceDisplayNameReachesTheTree(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	rememberWorkspace(root)
	h := NewHub(HubOptions{})
	t.Cleanup(h.Shutdown)
	rt := hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	resp := postJSON(t, srv.URL+"/tree/workspaces/display-name", map[string]any{"path": root, "name": "外设驱动"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename status = %d, want 200", resp.StatusCode)
	}
	tree := hubGet[[]treeWorkspace](t, srv, "/tree")
	if len(tree) != 1 {
		t.Fatalf("tree = %+v, want the remembered project", tree)
	}
	if got := tree[0].DisplayName; got != "外设驱动" {
		t.Fatalf("display name = %q, want 外设驱动", got)
	}
	if got := tree[0].Name; got == "外设驱动" {
		t.Fatalf("folder name = %q, want the folder's own name kept apart", got)
	}
	views := hubGet[[]RuntimeView](t, srv, "/runtimes")
	if len(views) != 1 || views[0].ID != rt.ID || views[0].DisplayName != "外设驱动" {
		t.Fatalf("runtime views = %+v, want the pane naming the project by its display name", views)
	}
}

func TestWorkspaceSearchReadsTheDisplayName(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	rememberWorkspace(root)
	writeSessionAt(t, filepath.Join(SessionDirFor(root), "20260815-090000.jsonl"))
	h := NewHub(HubOptions{})
	t.Cleanup(h.Shutdown)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	resp := postJSON(t, srv.URL+"/tree/workspaces/display-name", map[string]any{"path": root, "name": "发布会"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename status = %d, want 200", resp.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		tree := hubGet[[]treeWorkspace](t, srv, "/tree?progressive=1&q="+url.QueryEscape("发布会"))
		if len(tree) == 1 && tree[0].CountsComplete != nil && *tree[0].CountsComplete {
			if len(tree[0].Sessions) != 1 {
				t.Fatalf("rows under the display-name search = %d, want the project's own row", len(tree[0].Sessions))
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("listing did not settle: %+v", tree)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
