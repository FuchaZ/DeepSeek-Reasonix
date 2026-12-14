package sessionstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxRecoveryArchiveLineageWalk = 16

// SetSessionLineageArchived changes the catalog state of a conversation and
// every recovery sibling that folds into the same sidebar row. Archiving only
// the visible lead lets a sibling surface as a new active row when recovery GC
// later reclaims the lead. Paths in except, normally sessions with a live pane,
// keep their current state.
func SetSessionLineageArchived(sessionPath string, archived bool, except ...string) error {
	paths, err := recoveryArchiveLineage(sessionPath, except)
	if err != nil {
		return err
	}
	if len(paths) == 1 {
		return SetSessionArchived(paths[0], archived)
	}
	return setSessionPathsArchivedWith(paths, archived, saveArchivedMeta)
}

// SetSessionsLineageArchived is SetSessionLineageArchived for a batch. Paths in
// one directory share a single listing, so archiving N conversations costs one
// folder scan instead of N.
func SetSessionsLineageArchived(sessionPaths []string, archived bool, except ...string) error {
	paths, err := RecoveryLineagePathsMany(sessionPaths, except...)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	return setSessionPathsArchivedWith(paths, archived, saveArchivedMeta)
}

// SetSessionPathsArchived changes the catalog state of an already-resolved set
// of conversations in one transaction.
func SetSessionPathsArchived(paths []string, archived bool) error {
	if len(paths) == 0 {
		return nil
	}
	return setSessionPathsArchivedWith(paths, archived, saveArchivedMeta)
}

// RecoveryLineagePaths lists sessionPath together with the recovery copies of
// the same conversation, minus the paths in except. It is what a row folded in
// the sidebar stands for when the whole row is acted on.
func RecoveryLineagePaths(sessionPath string, except ...string) ([]string, error) {
	return recoveryArchiveLineage(sessionPath, except)
}

// RecoveryLineagePathsMany is the union of every path's recovery lineage. A
// directory is listed once however many of the requested paths it holds.
func RecoveryLineagePathsMany(sessionPaths []string, except ...string) ([]string, error) {
	lineages, err := RecoveryLineagesFor(sessionPaths, except...)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, paths := range lineages {
		for _, path := range paths {
			canonical := CanonicalSessionPath(path)
			if canonical != "" {
				if seen[canonical] {
					continue
				}
				seen[canonical] = true
			}
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out, nil
}

// RecoveryLineagesFor answers each requested path's lineage, sharing one
// directory listing across the paths in it. A path in except answers with an
// empty lineage.
func RecoveryLineagesFor(sessionPaths []string, except ...string) (map[string][]string, error) {
	excluded := exclusionSet(except)
	byDir := map[string][]string{}
	out := make(map[string][]string, len(sessionPaths))
	for _, raw := range sessionPaths {
		abs, err := filepath.Abs(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		if excluded[CanonicalSessionPath(abs)] {
			out[abs] = nil
			continue
		}
		dir := filepath.Dir(abs)
		byDir[dir] = append(byDir[dir], abs)
	}
	for dir, targets := range byDir {
		listed, err := ListSessionOrder(dir)
		if err != nil {
			return nil, err
		}
		if err := unreadableSidecarErr(listed); err != nil {
			return nil, fmt.Errorf("list recovery lineage for %s: %w", filepath.Base(dir), err)
		}
		byID := make(map[string]SessionOrderInfo, len(listed))
		for _, info := range listed {
			byID[BranchID(info.Path)] = info
		}
		for _, abs := range targets {
			info, ok := byID[BranchID(abs)]
			if !ok {
				out[abs] = []string{abs}
				continue
			}
			root := recoveryArchiveRoot(info, byID)
			paths := []string{abs}
			for _, sibling := range listed {
				if sibling.Path == abs || !sibling.Recovered || recoveryArchiveRoot(sibling, byID) != root ||
					excluded[CanonicalSessionPath(sibling.Path)] {
					continue
				}
				paths = append(paths, sibling.Path)
			}
			slices.Sort(paths)
			out[abs] = paths
		}
	}
	return out, nil
}

func exclusionSet(paths []string) map[string]bool {
	out := make(map[string]bool, len(paths))
	for _, path := range paths {
		if canonical := CanonicalSessionPath(path); canonical != "" {
			out[canonical] = true
		}
	}
	return out
}

// branchMetaSaveFunc writes one archived-state change. persisted is the meta
// the caller already read, so the production writer does not open the sidecar
// a second time; nil asks it to read what is there.
type branchMetaSaveFunc func(path string, meta BranchMeta, touchUpdated bool, persisted *BranchMeta) error

func saveArchivedMeta(path string, meta BranchMeta, touchUpdated bool, persisted *BranchMeta) error {
	if persisted != nil {
		return saveBranchMetaAfter(path, meta, touchUpdated, persisted)
	}
	return saveBranchMeta(path, meta, touchUpdated)
}

type archivedMetaSnapshot struct {
	path    string
	meta    BranchMeta
	existed bool
}

func setSessionLineageArchivedWith(sessionPath string, archived bool, except []string, save branchMetaSaveFunc) error {
	paths, err := recoveryArchiveLineage(sessionPath, except)
	if err != nil {
		return err
	}
	return setSessionPathsArchivedWith(paths, archived, save)
}

func setSessionPathsArchivedWith(paths []string, archived bool, save branchMetaSaveFunc) error {
	unlocks := make([]func(), 0, len(paths))
	for _, path := range paths {
		unlock, err := LockSessionMetaPath(path)
		if err != nil {
			for _, unlock := range slices.Backward(unlocks) {
				unlock()
			}
			return err
		}
		unlocks = append(unlocks, unlock)
	}
	defer func() {
		for _, unlock := range slices.Backward(unlocks) {
			unlock()
		}
	}()

	snapshots := make([]archivedMetaSnapshot, 0, len(paths))
	for _, path := range paths {
		meta, existed, err := LoadBranchMeta(path)
		if err != nil {
			return err
		}
		if !existed {
			meta, err = ensureBranchMetaUnlocked(path)
			if err != nil {
				return err
			}
		}
		snapshots = append(snapshots, archivedMetaSnapshot{path: path, meta: meta, existed: existed})
	}

	written := make([]archivedMetaSnapshot, 0, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot.meta.Archived == archived {
			continue
		}
		next := snapshot.meta
		next.Archived = archived
		written = append(written, snapshot)
		if err := save(snapshot.path, next, false, &snapshot.meta); err != nil {
			rollbackErr := rollbackArchivedMetaSnapshots(written, save)
			return errors.Join(fmt.Errorf("archive session lineage: %w", err), rollbackErr)
		}
	}
	return nil
}

func rollbackArchivedMetaSnapshots(snapshots []archivedMetaSnapshot, save branchMetaSaveFunc) error {
	var errs []error
	for _, snapshot := range slices.Backward(snapshots) {
		if !snapshot.existed {
			if err := os.Remove(BranchMetaPath(snapshot.path)); err != nil && !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("remove new sidecar for %s: %w", snapshot.path, err))
			}
			continue
		}
		if err := save(snapshot.path, snapshot.meta, false, nil); err != nil {
			errs = append(errs, fmt.Errorf("restore sidecar for %s: %w", snapshot.path, err))
		}
	}
	return errors.Join(errs...)
}

func recoveryArchiveLineage(sessionPath string, except []string) ([]string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(sessionPath))
	if err != nil {
		return nil, err
	}
	excluded := exclusionSet(except)
	if excluded[CanonicalSessionPath(abs)] {
		return nil, nil
	}
	listed, err := ListSessionOrder(filepath.Dir(abs))
	if err != nil {
		return nil, err
	}
	if err := unreadableSidecarErr(listed); err != nil {
		return nil, fmt.Errorf("list recovery lineage for %s: %w", filepath.Base(abs), err)
	}
	byID := make(map[string]SessionOrderInfo, len(listed))
	for _, info := range listed {
		byID[BranchID(info.Path)] = info
	}
	target, ok := byID[BranchID(abs)]
	if !ok {
		return []string{abs}, nil
	}
	root := recoveryArchiveRoot(target, byID)
	paths := []string{abs}
	for _, info := range listed {
		if info.Path == abs || !info.Recovered || recoveryArchiveRoot(info, byID) != root || (len(excluded) > 0 && excluded[CanonicalSessionPath(info.Path)]) {
			continue
		}
		paths = append(paths, info.Path)
	}
	slices.Sort(paths)
	return paths, nil
}

// unreadableSidecarErr reports every listing row whose branch-meta sidecar
// could not be read. ListSessionOrder keeps such a row so one broken sibling
// cannot hide the rest of a folder, but its columns are then zero values, and a
// zero Recovered is indistinguishable from "not a recovery copy of this
// conversation", so the archive lineage walk must refuse the transaction.
func unreadableSidecarErr(listed []SessionOrderInfo) error {
	var errs []error
	for _, info := range listed {
		if _, _, err := LoadBranchMeta(info.Path); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func recoveryArchiveRoot(info SessionOrderInfo, byID map[string]SessionOrderInfo) string {
	if root := strings.TrimSpace(info.RecoveryRootID); root != "" {
		return root
	}
	id := BranchID(info.Path)
	for range maxRecoveryArchiveLineageWalk {
		current, ok := byID[id]
		if !ok || !current.Recovered {
			return id
		}
		parent := strings.TrimSpace(current.ParentID)
		if parent == "" || parent == id {
			return id
		}
		id = parent
	}
	return id
}
