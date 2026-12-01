package boot

import (
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/delegation"
)

func addDelegationTools(reg *tool.Registry, runner *delegation.Runner, store *delegation.SubagentStore, root string) {
	reg.Add(delegation.NewSpawner(runner))
	reg.Add(delegation.NewSubagentMessageTool(runner, store, root))
	// The relay tool is a first-class model tool: a child already exists by the
	// time the parent needs it, and hiding it behind use_capability made the
	// model discover it only when a prompt named it.
	reg.ShowToProvider(true, "send_subagent_message")
	reg.Add(delegation.NewSubagentResultTool(store, root))
}
