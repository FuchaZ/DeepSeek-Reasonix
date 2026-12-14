package sessionstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/base/fileutil"
)

// ErrSubagentsRunning refuses a move whose conversation still owns a running
// sub-agent: the run's transcript is being written under the old parent.
var ErrSubagentsRunning = errors.New("a sub-agent of this conversation is still running")

// moveSubagentsToParent carries every run owned by srcParent into dstSessionDir
// and rewrites its ownership. The capsule's ParentSession stays as it was: it
// records what the child was given, not who owns the transcript now.
func moveSubagentsToParent(srcSessionDir, dstSessionDir, srcParent, dstParent string) error {
	artifacts, err := ListSubagentsByParent(srcSessionDir, srcParent)
	if err != nil {
		return err
	}
	if len(artifacts) == 0 {
		return nil
	}
	srcDir := filepath.Join(srcSessionDir, subagentsTreeName)
	dstDir := filepath.Join(dstSessionDir, subagentsTreeName)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	moved := make([]subagentMove, 0, len(artifacts))
	for _, artifact := range artifacts {
		record, err := moveSubagentArtifact(srcDir, dstDir, artifact.Ref, srcParent, dstParent)
		if err != nil {
			for i := range moved {
				moved[i].rollback()
			}
			return err
		}
		moved = append(moved, record)
	}
	return nil
}

type subagentMove struct {
	srcDir, dstDir string
	names          []string
	metaPath       string
	meta           SubagentMeta
}

func (m subagentMove) rollback() {
	for _, name := range m.names {
		_ = movePath(filepath.Join(m.dstDir, name), filepath.Join(m.srcDir, name))
	}
	_ = writeSubagentMeta(filepath.Join(m.srcDir, filepath.Base(m.metaPath)), m.meta)
}

func moveSubagentArtifact(srcDir, dstDir, ref, srcParent, dstParent string) (subagentMove, error) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return subagentMove{}, err
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() == ref || strings.HasPrefix(entry.Name(), ref+".") {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return subagentMove{}, nil
	}
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(dstDir, name)); err == nil {
			return subagentMove{}, fmt.Errorf("sub-agent artifact %s already exists at the destination", name)
		}
	}
	metaPath := filepath.Join(dstDir, ref+".meta.json")
	original, err := loadSubagentMetaFile(filepath.Join(srcDir, ref+".meta.json"))
	if err != nil {
		return subagentMove{}, err
	}
	for _, name := range names {
		if err := movePath(filepath.Join(srcDir, name), filepath.Join(dstDir, name)); err != nil {
			for _, moved := range names {
				_ = movePath(filepath.Join(dstDir, moved), filepath.Join(srcDir, moved))
			}
			return subagentMove{}, err
		}
	}
	meta := original
	if meta.Ref == "" {
		meta.Ref = ref
	}
	meta.ParentSession = dstParent
	if err := writeSubagentMeta(metaPath, meta); err != nil {
		for _, name := range names {
			_ = movePath(filepath.Join(dstDir, name), filepath.Join(srcDir, name))
		}
		return subagentMove{}, err
	}
	return subagentMove{srcDir: srcDir, dstDir: dstDir, names: names, metaPath: metaPath, meta: original}, nil
}

func loadSubagentMetaFile(path string) (SubagentMeta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SubagentMeta{}, err
	}
	var meta SubagentMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return SubagentMeta{}, err
	}
	return meta, nil
}

func writeSubagentMeta(path string, meta SubagentMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fileutil.AtomicWriteFile(path, data, 0o600)
}

// movePath renames one artifact, falling back to a copy when the projects sit
// on different volumes.
func movePath(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := copyDir(src, dst); err != nil {
			return err
		}
		return os.RemoveAll(src)
	}
	if err := copyFile(src, dst, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return nil
}

func copyDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		from := filepath.Join(src, entry.Name())
		to := filepath.Join(dst, entry.Name())
		info, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyDir(from, to); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(from, to, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}
