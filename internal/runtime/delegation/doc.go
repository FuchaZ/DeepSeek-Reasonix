// Package delegation runs work on sub-agents: the spawn tool that fans a batch
// out across fresh sessions, the reader that pages an archived answer back, and
// the durable record of each child run. A child is started with a profile and a
// capability grant; in the background it is carried by a session job so it
// outlives the call that asked for it. It drives agents only through the agent
// package's exported surface; the executor loop knows a tool spawns children
// only through the interfaces it declares.
package delegation
