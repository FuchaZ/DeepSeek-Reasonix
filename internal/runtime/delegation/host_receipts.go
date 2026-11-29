package delegation

import (
	"context"
	"errors"
	"time"

	"reasonix/internal/state/sessionstore"
)

func (s *SubagentStore) saveTerminal(run *SubagentRun, status sessionstore.SubagentStatus, reason string) error {
	if s == nil || run == nil || run.Ref == "" {
		return nil
	}
	if s.parentDestroyed(run) {
		return nil
	}
	branchErr := s.ensureBranchCreatedAt(run)
	var sessionErr error
	if run.Session != nil {
		sessionErr = run.Session.Save(s.sessionPath(run.Ref))
	}
	meta := run.Meta
	meta.Status, meta.TerminalReason = status, reason
	meta.UpdatedAt = time.Now().UTC()
	run.Meta = meta
	return errors.Join(branchErr, sessionErr, s.saveMeta(meta))
}

// saveCancelledOrFailed records how a child that returned an error ended. A
// cancelled context is the caller stopping the run, which is not the child
// failing: the two are told apart here, where the cause is still known, rather
// than reported downstream as a failure that never happened.
func (s *SubagentStore) saveCancelledOrFailed(run *SubagentRun, ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return s.saveTerminal(run, sessionstore.SubagentCancelled, context.Cause(ctx).Error())
	}
	return s.SaveFailed(run)
}
