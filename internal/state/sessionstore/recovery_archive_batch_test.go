package sessionstore

import (
	"testing"

	"reasonix/internal/base/testenv"
)

// A batch archive pays one folder listing and one sidecar check for the whole
// selection. The single-row form pays both per path, which is what made a
// fifty-row archive quadratic.
func TestArchivingManySessionsScansTheFolderOnce(t *testing.T) {
	dir := testenv.TempDir(t)
	const n = 40
	writeSessions(t, dir, n)
	if _, err := ListSessionOrder(dir); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, n)
	for i := range n {
		paths = append(paths, sessionPath(dir, i))
	}
	reads := countSidecarReads(t)
	if err := SetSessionsLineageArchived(paths, true); err != nil {
		t.Fatal(err)
	}
	if got := reads(); got > 2*n+4 {
		t.Fatalf("archiving %d sessions read %d sidecars, want at most %d: one listing check plus one write per row", n, got, 2*n+4)
	}
	for _, path := range paths {
		meta, ok, err := LoadBranchMeta(path)
		if err != nil || !ok || !meta.Archived {
			t.Fatalf("%s was not archived: ok=%v err=%v meta=%+v", path, ok, err, meta)
		}
	}
}

func TestArchivingManySessionsLeavesExceptAlone(t *testing.T) {
	dir := testenv.TempDir(t)
	writeSessions(t, dir, 3)
	paths := []string{sessionPath(dir, 0), sessionPath(dir, 1), sessionPath(dir, 2)}
	if err := SetSessionsLineageArchived(paths, true, paths[1]); err != nil {
		t.Fatal(err)
	}
	for i, path := range paths {
		meta, _, err := LoadBranchMeta(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := i != 1; meta.Archived != want {
			t.Errorf("%s archived = %v, want %v", path, meta.Archived, want)
		}
	}
}
