package jobs

import "context"

// NoteProgress records that the job's runner is alive: it refreshes the job's
// activity stamp, and counts the work unit when steps is non-zero. A sub-agent
// writes a transcript and calls tools; none of that is job output, so counting
// bytes alone reports a busy job as silent for its whole life. This claims
// liveness and step count, never that any output text was produced.
func NoteProgress(ctx context.Context, steps int) {
	j, _ := ctx.Value(jobCtxKey{}).(*Job)
	if j == nil {
		return
	}
	j.mu.Lock()
	if steps > 0 {
		j.times.steps += int64(steps)
	}
	j.times.touch()
	j.mu.Unlock()
}

// IDFromContext returns the background job carrying ctx, empty when ctx is not
// running inside one.
func IDFromContext(ctx context.Context) string {
	j, _ := ctx.Value(jobCtxKey{}).(*Job)
	if j == nil {
		return ""
	}
	return j.ID
}
