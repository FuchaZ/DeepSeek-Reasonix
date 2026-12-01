package jobs

import "fmt"

// startInvalid registers a job that failed validation BEFORE any goroutine or
// artifact was created. The job is observable to Wait / list calls as Failed
// with the validation error recorded in artifactErr, and no run goroutine is
// started so the manager's wg is unaffected.
func (m *Manager) startInvalid(parentSession, kind, label string, validationErr error, opts ...StartOption) *Job {
	finishedAt := nowMs()
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("invalid-%d", m.seq)
	j := &Job{
		ID:               id,
		Kind:             kind,
		Label:            label,
		SessionID:        parentSession,
		status:           Running,
		times:            jobTimes{started: finishedAt, activity: finishedAt, finished: finishedAt},
		runReturned:      true,
		cancel:           func() {},
		done:             make(chan struct{}),
		notifyCompletion: true,
		artifact:         jobArtifact{complete: false, err: validationErr.Error()},
	}
	applyOptions(j, opts)
	key := jobKey(parentSession, id)
	m.jobs[key] = j
	m.order = append(m.order, key)
	m.mu.Unlock()
	m.finishUninvokedJob(j, Failed, validationErr)
	return j
}
