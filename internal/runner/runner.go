// Package runner executes the helper scripts a skill declares.
//
// The runner is a restricted runner, not an OS sandbox. It enforces what it
// can: an explicit trust approval keyed by content hash, a declaration
// allowlist, path containment, a mode gate, a minimal environment, and a
// wall-clock and output budget enforced by killing the child's process
// group.
//
// It does not and cannot isolate a script from the user's own privileges.
// That limitation is stated in the CLI's help and in its capability report,
// because a caller who believes otherwise will trust it wrongly.
package runner
