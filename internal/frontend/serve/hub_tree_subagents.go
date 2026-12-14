package serve

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"reasonix/internal/state/sessionstore"
)

// subagentTreeSource is one project's sub-agent rows, kept while the metadata
// sidecars behind it are unchanged. The stamp is built from names, sizes and
// modification times, so a status write is seen without opening every sidecar.
type subagentTreeSource struct {
	stamp    string
	byParent map[string][]subagentRunView
}

// subagentChildren answers one session directory's runs grouped by parent
// session id. A missing or unreadable subagents tree reads as none: a sidebar
// refresh must not fail because one run's bookkeeping is damaged.
func (h *Hub) subagentChildren(sessionDir string) map[string][]subagentRunView {
	stamp := subagentDirStamp(sessionDir)
	h.mu.RLock()
	cached := h.subagentRows[sessionDir]
	h.mu.RUnlock()
	if cached != nil && cached.stamp == stamp {
		return cached.byParent
	}
	artifacts, listErr := sessionstore.ListSubagentsInDir(sessionDir)
	if len(artifacts) == 0 {
		return nil
	}
	byParent := make(map[string][]subagentRunView, len(artifacts))
	running := false
	for _, artifact := range artifacts {
		parent := strings.TrimSpace(artifact.Meta.ParentSession)
		if parent == "" {
			continue
		}
		if artifact.Meta.Status == sessionstore.SubagentRunning {
			running = true
		}
		byParent[parent] = append(byParent[parent], subagentRunViewOf(artifact))
	}
	for parent := range byParent {
		rows := byParent[parent]
		slices.SortFunc(rows, func(a, b subagentRunView) int {
			if a.StartedAt != b.StartedAt {
				return cmp.Compare(b.StartedAt, a.StartedAt)
			}
			return strings.Compare(a.Ref, b.Ref)
		})
	}
	// A running row's state also depends on its parent's lease, which no
	// sidecar stamp covers; only a settled set is safe to keep.
	if listErr == nil && !running {
		h.mu.Lock()
		if h.subagentRows == nil {
			h.subagentRows = map[string]*subagentTreeSource{}
		}
		h.subagentRows[sessionDir] = &subagentTreeSource{stamp: stamp, byParent: byParent}
		h.mu.Unlock()
	}
	return byParent
}

func subagentRunViewOf(artifact sessionstore.SubagentArtifact) subagentRunView {
	meta := artifact.Meta
	name := strings.TrimSpace(meta.Name)
	if name == "" {
		name = "task"
	}
	kind := strings.TrimSpace(meta.Kind)
	if kind == "" {
		kind = "task"
	}
	state := string(meta.Status)
	// A run says running until its writer finishes. With no process holding
	// the parent's lease, that record is a crash leftover, not live work.
	if meta.Status == sessionstore.SubagentRunning {
		parent := filepath.Join(filepath.Dir(filepath.Dir(artifact.SessionPath)), meta.ParentSession+".jsonl")
		if !sessionstore.SessionLeaseHeld(parent) {
			state = string(sessionstore.SubagentInterrupted)
		}
	}
	return subagentRunView{
		Ref: artifact.Ref, Name: name, Kind: kind, Model: meta.Model, Effort: meta.Effort,
		State: state, ParentCall: meta.ParentToolCallID, JobID: meta.JobID,
		StartedAt: meta.CreatedAt.UnixMilli(), UpdatedAt: meta.UpdatedAt.UnixMilli(),
	}
}

// subagentDirStamp fingerprints a project's run metadata without opening it.
func subagentDirStamp(sessionDir string) string {
	entries, err := os.ReadDir(filepath.Join(sessionDir, "subagents"))
	if err != nil {
		return ""
	}
	var stamp strings.Builder
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".meta.json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		stamp.WriteString(entry.Name())
		stamp.WriteByte(':')
		stamp.WriteString(strconv.FormatInt(info.Size(), 10))
		stamp.WriteByte(':')
		stamp.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
		stamp.WriteByte('\n')
	}
	return stamp.String()
}

// attachSubagents hangs each row's runs under it. A dated task transcript lives
// below its project's session directory while the runs are filed at the root,
// so membership is tested by the tree, not by the immediate folder.
func attachSubagents(rows []treeSession, sessionDir string, byParent map[string][]subagentRunView) {
	if len(byParent) == 0 {
		return
	}
	for i := range rows {
		if !withinDir(sessionDir, filepath.Dir(rows[i].Path)) {
			continue
		}
		rows[i].Subagents = byParent[sessionstore.BranchID(rows[i].Path)]
	}
}

func withinDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
