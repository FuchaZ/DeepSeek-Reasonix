package serve

import (
	"errors"
	"log/slog"

	"reasonix/internal/runtime/delegation"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/state/store"
	"reasonix/internal/tools/jobs"
)

// removeSessionFiles erases a conversation: hidden first, swept second. The
// sweep can die halfway — Windows refuses to unlink an event log a reader still
// has open — and the transcript is the first file to go, which left the
// conversation neither present nor gone. The marker makes it one act: whatever
// survives keeps it, and ReconcileCleanupPending finishes on the next start.
func removeSessionFiles(absDir, abs string) error {
	if err := sessionstore.MarkCleanupPending(abs, "remove"); err != nil {
		return err
	}
	// The marker already hides them all, so stopping at the first refusal would
	// strand the rest for no gain.
	held := errors.Join(store.RemoveSessionArtifacts(abs), removeSessionVersions(absDir, abs))
	if err := delegation.DeleteSubagentsByParent(sessionstore.SubagentSessionDir(absDir), sessionstore.BranchID(abs)); err != nil {
		held = errors.Join(held, err)
	}
	if err := jobs.RemoveArtifacts(abs); err != nil {
		held = errors.Join(held, err)
	}
	if held != nil {
		// Not an error: the conversation is gone from every list, resume and
		// search surface, and cannot return. Only the bytes are late.
		slog.Warn("serve: session hidden, artifacts still held; cleanup stays pending",
			"path", abs, "err", held)
		return nil
	}
	return sessionstore.ClearCleanupPending(abs)
}
