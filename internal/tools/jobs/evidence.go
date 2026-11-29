package jobs

import (
	"context"

	"reasonix/internal/safety/evidence"
)

// PublishEvidence records the mutation receipts a job's work produced, so the
// turn that collects the job merges them into its own ledger. The job's runner
// calls it before it returns; the job is readable once it is terminal.
func PublishEvidence(ctx context.Context, summary evidence.ChildEvidenceSummary) {
	j, _ := ctx.Value(jobCtxKey{}).(*Job)
	if j == nil {
		return
	}
	j.mu.Lock()
	j.evidence = summary
	j.mu.Unlock()
}
