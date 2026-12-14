package serve

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"reasonix/internal/state/sessionstore"
	"reasonix/internal/state/store"
)

type archiveManyFailure struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

type archiveManyResult struct {
	Archived []string             `json:"archived"`
	Failed   []archiveManyFailure `json:"failed,omitempty"`
}

// archiveSessions changes catalog visibility for many conversations in one
// request. Every path is checked before anything is written; a running
// conversation fails alone, the way its single-row form does, so the rest of
// the selection still moves.
func (h *Hub) archiveSessions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Paths    []string `json:"paths"`
		Archived bool     `json:"archived"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil || len(body.Paths) == 0 {
		badBody(w)
		return
	}
	seen := make(map[string]bool, len(body.Paths))
	paths := make([]string, 0, len(body.Paths))
	for _, raw := range body.Paths {
		path, err := filepath.Abs(strings.TrimSpace(raw))
		if err != nil || !store.IsSessionTranscriptName(filepath.Base(path)) {
			refuse(w, http.StatusBadRequest, codeSessionBadPath, "a session path could not be resolved", nil)
			return
		}
		canonical := sessionstore.CanonicalSessionPath(path)
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		if !h.ownsSessionDir(filepath.Dir(path)) {
			refuse(w, http.StatusForbidden, "session.outside_workspace", "path outside a known workspace", nil)
			return
		}
		paths = append(paths, path)
	}
	result := archiveManyResult{Archived: make([]string, 0, len(paths))}
	requested := make(map[string]string, len(paths))
	for _, path := range paths {
		requested[sessionstore.CanonicalSessionPath(path)] = path
	}
	// An idle pane is closed first; one mid-turn fails its own path rather than
	// the whole batch.
	for _, rt := range h.panesWhere(func(rt *Runtime) bool {
		if rt.Server == nil {
			return false
		}
		_, ok := requested[sessionstore.CanonicalSessionPath(rt.Server.Controller().SessionPath())]
		return ok
	}) {
		canonical := sessionstore.CanonicalSessionPath(rt.Server.Controller().SessionPath())
		path := requested[canonical]
		if h.paneRunning(r.Context(), rt) {
			result.Failed = append(result.Failed, archiveManyFailure{Path: path, Code: "session.running"})
			delete(requested, canonical)
			continue
		}
		if err := h.Close(rt.ID); err != nil {
			result.Failed = append(result.Failed, archiveManyFailure{Path: path, Code: "session.close_failed"})
			delete(requested, canonical)
		}
	}
	run := make([]string, 0, len(paths))
	for _, path := range paths {
		if _, ok := requested[sessionstore.CanonicalSessionPath(path)]; ok {
			run = append(run, path)
		}
	}
	open := h.openSessions()
	excluded := make([]string, 0, len(open))
	for openPath := range open {
		excluded = append(excluded, openPath)
	}
	lineages, err := sessionstore.RecoveryLineagesFor(run, excluded...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, path := range run {
		lineage := lineages[path]
		if len(lineage) == 0 {
			lineage = []string{path}
		}
		if err := sessionstore.SetSessionPathsArchived(lineage, body.Archived); err != nil {
			result.Failed = append(result.Failed, archiveManyFailure{Path: path, Code: "session.archive_failed"})
			continue
		}
		result.Archived = append(result.Archived, path)
	}
	writeJSON(w, result)
}
