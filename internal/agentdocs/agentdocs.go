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

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The fences that mark the managed block.
const (
	// BeginMarker opens the managed block.
	BeginMarker = "<!-- BEGIN LIBRA-SKILL -->"
	// EndMarker closes the managed block.
	EndMarker = "<!-- END LIBRA-SKILL -->"
)

// The hosts whose instruction files the block is written to.
const (
	// TargetClaude is the Claude Code host, whose file is CLAUDE.md.
	TargetClaude = "claude"
	// TargetCodex is the Codex CLI host, whose file is AGENTS.md.
	TargetCodex = "codex"
)

// The instruction file of each host.
const (
	// ClaudeFile is Claude Code's instruction file.
	ClaudeFile = "CLAUDE.md"
	// CodexFile is the Codex CLI's instruction file.
	CodexFile = "AGENTS.md"
)

// Targets returns the hosts a command addresses.
//
// No target means every host: the block belongs in both instruction files,
// and a host that has only one of them should still get it.
func Targets(targets []string) ([]string, error) {
	if len(targets) == 0 {
		return []string{TargetClaude, TargetCodex}, nil
	}
	seen := map[string]bool{}
	resolved := make([]string, 0, len(targets))
	for _, target := range targets {
		switch target {
		case TargetClaude, TargetCodex:
		default:
			return nil, fmt.Errorf("unknown host %q: want %s or %s", target, TargetClaude, TargetCodex)
		}
		if seen[target] {
			continue
		}
		seen[target] = true
		resolved = append(resolved, target)
	}
	return resolved, nil
}

// File returns the instruction file of a host.
func File(target string) (string, error) {
	switch target {
	case TargetClaude:
		return ClaudeFile, nil
	case TargetCodex:
		return CodexFile, nil
	default:
		return "", fmt.Errorf("unknown host %q: want %s or %s", target, TargetClaude, TargetCodex)
	}
}

// Block returns the managed block.
//
// The block is the same for every host: it describes the CLI, and the CLI is
// the same whichever agent is calling it.
func Block() string {
	return strings.Join([]string{
		BeginMarker,
		"",
		"## libra-skill",
		"",
		"This project stores agent skills as versioned packages. The `libra-skill`",
		"CLI discovers them, serves their context, and tracks workflow state. It",
		"never calls an LLM and never runs an agent: reasoning and tool use stay",
		"with you.",
		"",
		"Discover a skill before loading one:",
		"",
		"- `libra-skill list` — the published skills.",
		"- `libra-skill match --intent \"<what you need>\"` — the candidates, ranked.",
		"- `libra-skill index` — the routing index the match reads.",
		"",
		"Load a skill, follow it, and swap it:",
		"",
		"- `libra-skill start <skill>` — begin a workflow session; it returns the",
		"  entry node and the session id.",
		"- `libra-skill next <skill> --session <id> --from <node> --result <json>` — submit a",
		"  node result and advance the cursor.",
		"- `libra-skill resource list <skill>` / `libra-skill resource get <skill> <id> --mode content` —",
		"  hydrate a named reference (use `resource get`, not `context --resource`).",
		"- `libra-skill search \"<keywords>\" --skill <skill>` — lexical search across nodes,",
		"  indexed references, and collections.",
		"- `libra-skill context --skill <skill> --query \"<text>\"` — bounded context hydration.",
		"- `libra-skill collection list <skill>` / `libra-skill query <skill> --collection <name>`",
		"  or `--sql \"<SELECT ...>\"` — query the skill's structured knowledge.",
		"- `libra-skill script <skill> <name> --session <id> -- [args...]` — run a trusted helper.",
		"- `libra-skill resume <session>` — reconstruct a session you lost.",
		"",
		"Always work through the `libra-skill` CLI; never read `~/.libra-skill` files",
		"directly off disk or suppress stderr. Every command takes `--json` and answers",
		"with a versioned envelope whose failures carry documented exit codes.",
		"",
		"Author a skill with `libra-skill create`, `libra-skill node`, and",
		"`libra-skill commit`. A draft is invisible to routing and to sessions",
		"until it is committed.",
		"",
		EndMarker,
		"",
	}, "\n")
}

// Action names what a sync did to one file.
type Action string

// The actions a sync can take.
const (
	// ActionCreated means the file did not exist and was written.
	ActionCreated Action = "created"
	// ActionUpdated means the file existed and the block was replaced.
	ActionUpdated Action = "updated"
	// ActionUnchanged means the file already held the current block.
	ActionUnchanged Action = "unchanged"
)

// Result reports what a sync did to one instruction file.
type Result struct {
	// Target is the host the file belongs to.
	Target string `json:"target"`
	// Path is the instruction file.
	Path string `json:"path"`
	// Action is what the sync did.
	Action Action `json:"action"`
}

// State reports the managed block's presence in an instruction file.
type State struct {
	// Target is the host the file belongs to.
	Target string `json:"target"`
	// Path is the instruction file.
	Path string `json:"path"`
	// Exists says whether the file is there.
	Exists bool `json:"exists"`
	// Present says whether the file holds a managed block.
	Present bool `json:"present"`
	// Current says whether the block is the one this build writes.
	Current bool `json:"current"`
	// Malformed says whether the file's fences do not pair.
	Malformed bool `json:"malformed"`
}

// ErrMalformedBlock is returned when an instruction file's fences do not
// pair.
//
// The block cannot be found in such a file, and the text between two
// unmatched fences is the host's own: it is not touched.
var ErrMalformedBlock = errors.New("the managed block's fences do not pair")

// Sync writes the managed block into the instruction files of the hosts.
//
// The block is replaced where it is and appended where it is not. Everything
// around it is left exactly as it was: the file belongs to the host, and only
// the fenced block belongs to libra-skill.
func Sync(dir string, targets []string) ([]Result, error) {
	hosts, err := Targets(targets)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(hosts))
	for _, host := range hosts {
		name, err := File(host)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, name)
		action, err := syncFile(path, Block())
		if err != nil {
			return nil, err
		}
		results = append(results, Result{Target: host, Path: path, Action: action})
	}
	return results, nil
}

// Status reports the managed block's state in the instruction files.
func Status(dir string, targets []string) ([]State, error) {
	hosts, err := Targets(targets)
	if err != nil {
		return nil, err
	}
	states := make([]State, 0, len(hosts))
	for _, host := range hosts {
		name, err := File(host)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, name)
		state := State{Target: host, Path: path}
		content, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				states = append(states, state)
				continue
			}
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		state.Exists = true
		block, present, malformed := extract(string(content))
		state.Present = present
		state.Malformed = malformed
		state.Current = present && block == strings.TrimSuffix(Block(), "\n")
		states = append(states, state)
	}
	return states, nil
}

// syncFile writes the block into one instruction file.
func syncFile(path string, block string) (Action, error) {
	content, err := os.ReadFile(path)
	exists := true
	if err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("read %s: %w", path, err)
		}
		exists = false
	}
	updated, action, err := replace(string(content), block)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if action == ActionUnchanged {
		return action, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := writeFileAtomic(path, []byte(updated)); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	if !exists {
		return ActionCreated, nil
	}
	return ActionUpdated, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// replace puts the block into content and reports what it did.
//
// A file that already holds the block has it replaced; a file that does not
// has it appended. The rest of the file is untouched.
//
// A file whose fences are malformed is refused: the block cannot be found
// in it, and appending to a file whose fences do not pair would leave the
// host's own text inside a block the next sync would replace.
func replace(content string, block string) (string, Action, error) {
	trimmed := strings.TrimSuffix(block, "\n")
	existing, present, malformed := extract(content)
	if malformed {
		return "", "", ErrMalformedBlock
	}
	if present {
		if existing == trimmed {
			return content, ActionUnchanged, nil
		}
		return strings.Replace(content, existing, trimmed, 1), ActionUpdated, nil
	}
	if strings.TrimSpace(content) == "" {
		return block, ActionCreated, nil
	}
	return strings.TrimRight(content, "\n") + "\n\n" + block, ActionUpdated, nil
}

// extract returns the managed block of a file, whether it has one, and
// whether its fences are malformed.
//
// The fences have to pair. A begin marker with no end marker after it, an
// end marker with no begin marker before it, or a second begin marker
// before the end: none of them is a block, and none of them may be treated
// as one, because the text between two unmatched fences is the host's own.
func extract(content string) (string, bool, bool) {
	start := strings.Index(content, BeginMarker)
	if start < 0 {
		// An end marker with no begin marker is a broken fence.
		return "", false, strings.Contains(content, EndMarker)
	}
	if strings.Contains(content[:start], EndMarker) {
		return "", false, true
	}
	rest := content[start+len(BeginMarker):]
	end := strings.Index(rest, EndMarker)
	if end < 0 {
		return "", false, true
	}
	if strings.Contains(rest[:end], BeginMarker) {
		return "", false, true
	}
	trailing := rest[end+len(EndMarker):]
	if strings.Contains(trailing, BeginMarker) || strings.Contains(trailing, EndMarker) {
		return "", false, true
	}
	return content[start : start+len(BeginMarker)+end+len(EndMarker)], true, false
}
