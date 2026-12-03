package tool

import "context"

type steerSignalKey struct{}

// WithSteerSignal stamps ctx with a channel that closes when the running agent
// admits mid-turn guidance. A blocking tool selects on it so guidance is not
// held behind the call; a nil channel leaves the context unchanged.
func WithSteerSignal(ctx context.Context, ch <-chan struct{}) context.Context {
	if ch == nil {
		return ctx
	}
	return context.WithValue(ctx, steerSignalKey{}, ch)
}

// SteerSignalFrom returns the channel stamped by WithSteerSignal. ok is false
// outside an agent run, so a tool can keep its ordinary blocking path.
func SteerSignalFrom(ctx context.Context) (<-chan struct{}, bool) {
	ch, ok := ctx.Value(steerSignalKey{}).(<-chan struct{})
	return ch, ok && ch != nil
}

type userSteerSignalKey struct{}

// WithUserSteerSignal stamps ctx with a channel that closes only when guidance
// the person sent is admitted. A tool that reshapes its own run on guidance
// selects on it, so a host notice or another session's message does not stand
// in for the user. A nil channel leaves the context unchanged.
func WithUserSteerSignal(ctx context.Context, ch <-chan struct{}) context.Context {
	if ch == nil {
		return ctx
	}
	return context.WithValue(ctx, userSteerSignalKey{}, ch)
}

// UserSteerSignalFrom returns the channel stamped by WithUserSteerSignal. ok is
// false outside an agent run, so a tool can keep its ordinary blocking path.
func UserSteerSignalFrom(ctx context.Context) (<-chan struct{}, bool) {
	ch, ok := ctx.Value(userSteerSignalKey{}).(<-chan struct{})
	return ch, ok && ch != nil
}
