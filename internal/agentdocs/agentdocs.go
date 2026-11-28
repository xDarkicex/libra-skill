// Package agentdocs manages the instruction block that teaches a host agent
// how to use libra-skill.
//
// `libra-skill init` and `libra-skill agentdocs sync` inject or update a
// clearly fenced, managed block in the host's CLAUDE.md and AGENTS.md. The
// block is managed, not authored: sync replaces the block it owns and leaves
// everything around it alone.
//
// The block exists because agents discover and swap skills through the CLI.
// A host does not need dozens of static skill files loaded into its context
// at startup; it needs to know how to ask for one.
package agentdocs
