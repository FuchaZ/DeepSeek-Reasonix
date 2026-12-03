// evidence_lease.go — a terminal job's receipts enter the collecting turn.
package jobs

import (
	"context"

	"reasonix/internal/safety/evidence"
)

// MergeEvidenceForSession merges a terminal job's receipts into the caller's
// per-turn ledger, once per turn. A non-Running status does not prove the run
// goroutine flushed its evidence; TryLease is ready only after done.
func (m *Manager) MergeEvidenceForSession(ctx context.Context, jobID string) {
	if m == nil {
		return
	}
	ledger, ok := evidence.FromContext(ctx)
	if !ok || ledger == nil {
		return
	}
	session := SessionFromContext(ctx)
	summary, ready := m.TryLeaseEvidenceForSession(session, jobID)
	if !ready {
		return
	}
	// Note the lease first so a second collection in this turn cannot
	// double-count; a failed turn leaves it uncommitted for the next turn.
	if !ledger.NoteBackgroundLease(session, jobID) {
		return
	}
	ledger.MergeChild(summary)
}
