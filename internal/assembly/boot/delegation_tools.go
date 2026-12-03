package boot

import (
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/delegation"
)

func addDelegationTools(reg *tool.Registry, runner *delegation.Runner, store *delegation.SubagentStore, root string) {
	reg.Add(delegation.NewSpawner(runner))
	reg.Add(delegation.NewSubagentMessageTool(runner, store, root))
	// The relay tool is provider-visible: a child already exists by the time the
	// parent needs it, so showing it only through use_capability would hide it
	// at the moment it is usable.
	reg.ShowToProvider(true, "send_subagent_message")
	reg.Add(delegation.NewSubagentResultTool(store, root))
}
