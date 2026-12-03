package delegation

import (
	"context"
	"strings"
	"time"

	"reasonix/internal/contract/planmode"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/state/memory"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/tools/jobs"
)

func metaFromSpec(ref string, status sessionstore.SubagentStatus, created, updated time.Time, spec SubagentSpec) sessionstore.SubagentMeta {
	scope, schemaHash := toolIdentity(spec.Registry, spec.ToolContext)
	readOnly := spec.ReadOnly
	capsule := sessionstore.ContextCapsule{
		WorkspaceRoot:      strings.TrimSpace(spec.WorkspaceRoot),
		SystemPromptSource: strings.TrimSpace(spec.Kind),
		SystemPromptHash:   bytesHash([]byte(spec.SystemPrompt)),
		ToolScope:          scope,
		ToolSchemaHash:     schemaHash,
		Model:              strings.TrimSpace(spec.Model),
		Effort:             strings.TrimSpace(spec.Effort),
		ParentSession:      strings.TrimSpace(spec.ParentSession),
		ParentToolCallID:   strings.TrimSpace(spec.ParentToolCallID),
	}
	return sessionstore.SubagentMeta{
		Ref:              ref,
		CreatedAt:        created,
		UpdatedAt:        updated,
		Status:           status,
		Kind:             strings.TrimSpace(spec.Kind),
		Name:             strings.TrimSpace(spec.Name),
		ExecutionID:      strings.TrimSpace(spec.ExecutionID),
		WorkspaceRoot:    capsule.WorkspaceRoot,
		ParentSession:    capsule.ParentSession,
		ParentToolCallID: capsule.ParentToolCallID,
		ParentTurn:       strings.TrimSpace(spec.ParentTurn),
		SystemPromptHash: capsule.SystemPromptHash,
		ToolScope:        capsule.ToolScope,
		ToolSchemaHash:   capsule.ToolSchemaHash,
		Model:            capsule.Model,
		Effort:           capsule.Effort,
		ReadOnly:         &readOnly,
		Capsule:          capsule,
		CapsuleHash:      capsule.Hash(),
	}
}

// DefaultSubagentSystemPrompt is the child prefix when no profile or skill body
// supplies one. It states what the tool set is rather than guessing: a child may
// be read-only or writer-capable, and a prompt that claims the narrower of the
// two is how a writer was told to report instead of fix.
const DefaultSubagentSystemPrompt = `You are a sub-agent invoked by a parent coding agent. Do only what the task asks, within the tools you were given.
Return a concise, self-contained final answer: what you found or changed, the evidence the parent needs (file:line for claims about code), and anything you could not finish.`

func childToolIdentityContext(ctx context.Context) context.Context {
	ctx = tool.WithoutGoalTurnRecorder(ctx)
	ctx = memory.WithoutQueue(ctx)
	ctx = jobs.WithoutManager(ctx)
	return planmode.WithActive(ctx, agent.PlanModeFromContext(ctx))
}

type liveRun struct {
	sess  *sessionstore.Session
	steer agent.Steerer
}
