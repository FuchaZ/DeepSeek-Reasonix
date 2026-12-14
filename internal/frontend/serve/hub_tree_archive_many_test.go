package serve

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"reasonix/internal/base/testenv"
	"reasonix/internal/state/sessionstore"
)

func postArchiveSessions(t *testing.T, srv *httptest.Server, paths []string, archived bool) *http.Response {
	t.Helper()
	body, err := json.Marshal(map[string]any{"paths": paths, "archived": archived})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srv.URL+"/tree/sessions/archive-many", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestArchiveSessionsMovesEachPathInOneRequest(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	dir := SessionDirFor(root)
	a, b, c := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl"), filepath.Join(dir, "c.jsonl")
	for _, path := range []string{a, b, c} {
		writeSessionAt(t, path)
	}
	resp := postArchiveSessions(t, srv, []string{a, b}, true)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := readAllString(resp)
		t.Fatalf("POST /tree/sessions/archive-many = %d, want 200: %s", resp.StatusCode, body)
	}
	var result archiveManyResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if len(result.Archived) != 2 || len(result.Failed) != 0 {
		t.Fatalf("result = %+v, want two archived and none failed", result)
	}
	for path, want := range map[string]bool{a: true, b: true, c: false} {
		meta, ok, err := sessionstore.LoadBranchMeta(path)
		if err != nil || !ok {
			t.Fatalf("meta for %s: %v %v", path, ok, err)
		}
		if meta.Archived != want {
			t.Errorf("%s archived = %v, want %v", filepath.Base(path), meta.Archived, want)
		}
	}
}

func TestArchiveSessionsDeduplicatesAndRefusesAnEmptyList(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	path := filepath.Join(SessionDirFor(root), "a.jsonl")
	writeSessionAt(t, path)
	resp := postArchiveSessions(t, srv, []string{path, path}, true)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate batch = %d, want 200", resp.StatusCode)
	}
	var result archiveManyResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if len(result.Archived) != 1 {
		t.Fatalf("archived = %v, want one path once", result.Archived)
	}

	empty := postArchiveSessions(t, srv, nil, true)
	defer empty.Body.Close()
	if empty.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty batch = %d, want 400", empty.StatusCode)
	}
}

func TestArchiveSessionsRefusesAPathOutsideTheWorkspace(t *testing.T) {
	t.Setenv("REASONIX_HOME", testenv.TempDir(t))
	root := testenv.TempDir(t)
	h := NewHub(HubOptions{})
	hubRuntime(t, h, root)
	srv := httptest.NewServer(operatorHandler(h))
	defer srv.Close()

	outside := filepath.Join(testenv.TempDir(t), "elsewhere.jsonl")
	writeSessionAt(t, outside)
	resp := postArchiveSessions(t, srv, []string{outside}, true)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("outside path = %d, want 403", resp.StatusCode)
	}
}
