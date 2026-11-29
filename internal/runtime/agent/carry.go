package agent

import "context"

// CarryDelegationContext copies the turn-resolved state a background child
// needs onto base: composition, the spawning call's event context, plan mode,
// and the task's image candidates. It copies values, never the turn's own
// cancellation — base must already be cancel-safe.
func CarryDelegationContext(ctx, base context.Context) context.Context {
	if ctx == nil {
		return base
	}
	base = CarryComposition(ctx, base)
	if cc, ok := ctx.Value(callContextKey{}).(callContext); ok {
		// The turn's asker is not carried: a background child has no turn to
		// ask through.
		base = WithCallContext(base, cc.parentID, cc.sink, nil, cc.planMode)
	}
	if images := SubagentImageCandidates(ctx); len(images) > 0 {
		base = WithSubagentImageCandidates(base, images)
	}
	return base
}
