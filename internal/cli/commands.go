package cli

import (
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
)

// argSpec describes one positional argument of a command.
type argSpec struct {
	// name is the argument's name, as it appears in the usage line.
	name string
	// required says the argument must be present.
	required bool
	// variadic says the argument repeats.
	variadic bool
	// usage describes the argument.
	usage string
}

// flagSpec describes one flag of a command.
//
// The flags exist from the start even where the command does not: a caller
// that asks `capabilities` what `commit` accepts gets an answer, and the
// answer does not change when the command is implemented.
type flagSpec struct {
	// name is the flag's long name.
	name string
	// shorthand is the flag's one-letter name, if it has one.
	shorthand string
	// usage describes the flag.
	usage string
	// kind is the type of the flag's value.
	kind flagKind
	// def is the flag's default value, rendered as text.
	def string
	// required says the flag must be present.
	required bool
}

// flagKind is the type of a flag's value.
type flagKind string

// The flag value types.
const (
	flagString flagKind = "string"
	flagBool   flagKind = "bool"
	flagInt    flagKind = "int"
)

// commandSpec describes one command in the CLI surface.
//
// The surface is declared as data rather than as code so that it can be
// reported by `capabilities` without a second list to keep in step.
type commandSpec struct {
	// name is the command's own name.
	name string
	// use is the command's usage line; it defaults to the name.
	use string
	// short is the one-line description shown in help.
	short string
	// args are the command's positional arguments.
	args []argSpec
	// flags are the command's own flags.
	flags []flagSpec
	// subs are the command's subcommands.
	subs []commandSpec
}

// The argument and flag vocabulary the surface is built from.
var (
	argSkill    = argSpec{name: "skill", required: true, usage: "the skill's name"}
	argSession  = argSpec{name: "session", required: true, usage: "the session identifier"}
	argNode     = argSpec{name: "node", required: true, usage: "the node identifier"}
	argResource = argSpec{name: "resource", required: true, usage: "the resource identifier"}
	argScript   = argSpec{name: "script", required: true, usage: "the script's name"}
)

// commandSurface is every command SPEC.md names in §13.2.
var commandSurface = []commandSpec{
	// Discovery and routing.
	{name: "list", short: "List the published skills", flags: []flagSpec{
		{name: "kind", usage: "filter by skill kind (workflow, knowledge, hybrid)", kind: flagString},
	}},
	{name: "show", use: "show <skill>", short: "Show a skill's published metadata", args: []argSpec{argSkill}},
	{name: "index", short: "Print the routing index of published skills"},
	{name: "match", short: "Match an intent or a file path to candidate skills", flags: []flagSpec{
		{name: "intent", usage: "the intent to match, in free text", kind: flagString},
		{name: "file", usage: "a path whose triggers are evaluated", kind: flagString},
		{name: "kind", usage: "filter by skill kind (workflow, knowledge, hybrid)", kind: flagString},
		{name: "limit", usage: "how many candidates to return", kind: flagInt, def: "10"},
	}},
	{name: "search", use: "search <query>", short: "Search a skill's nodes and resources", args: []argSpec{
		{name: "query", required: true, usage: "the text to search for"},
	}, flags: []flagSpec{
		{name: "skill", usage: "the skill to search", kind: flagString, required: true},
		{name: "session", usage: "search within a session's pinned revision", kind: flagString},
	}},
	{name: "graph", use: "graph <skill>", short: "Print a skill's node graph", args: []argSpec{argSkill}},
	{name: "status", short: "Report storage, registry and session health", flags: []flagSpec{
		{name: "integrity", usage: "verify content hashes against the published manifests", kind: flagBool},
	}},
	{name: "verify-integrity", short: "Verify stored content against published hashes"},
	{name: "schema", use: "schema <command>", short: "Print a command's input and output schema", args: []argSpec{
		{name: "command", required: true, usage: "the command to describe"},
	}},

	// Lifecycle.
	{name: "init", short: "Create the storage root"},
	{name: "create", use: "create <skill>", short: "Create a skill draft", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "kind", usage: "the skill kind (workflow, knowledge, hybrid)", kind: flagString, def: "knowledge"},
		{name: "description", usage: "the semantic trigger summary", kind: flagString},
		{name: "mode", usage: "the execution mode (read_only, plan_first, autonomous, requires_human_approval)", kind: flagString},
		{name: "max-steps", usage: "the step budget before checkpoint or escalation", kind: flagInt},
	}},
	{name: "update", use: "update <skill>", short: "Update a skill's package metadata", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "description", usage: "the semantic trigger summary", kind: flagString},
		{name: "mode", usage: "the execution mode", kind: flagString},
		{name: "max-steps", usage: "the step budget before checkpoint or escalation", kind: flagInt},
		{name: "kind", usage: "the skill kind", kind: flagString},
	}},
	{name: "delete", use: "delete <skill>", short: "Delete a skill and its published revisions", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "force", usage: "delete without confirming", kind: flagBool},
	}},
	{name: "clone", use: "clone <source> <target>", short: "Copy a skill into a new draft", args: []argSpec{
		{name: "source", required: true, usage: "the skill to copy"},
		{name: "target", required: true, usage: "the name of the copy"},
	}},
	{name: "ingest", use: "ingest <skill> <path>", short: "Import a skill from skill.yaml or SKILL.md", args: []argSpec{
		argSkill,
		{name: "path", required: true, usage: "the file or directory to import"},
	}, flags: []flagSpec{
		{name: "format", usage: "the interchange format (skill-yaml, agent-skill)", kind: flagString, def: "skill-yaml"},
	}},
	{name: "export", use: "export <skill>", short: "Export a skill as skill.yaml", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "revision", usage: "the revision or version to export", kind: flagString},
	}},
	{name: "validate", use: "validate <skill>", short: "Validate a skill draft against the specification", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "allow-unreachable", usage: "accept control-flow nodes that the entry node cannot reach", kind: flagBool},
	}},
	{name: "commit", use: "commit <skill>", short: "Publish a skill draft", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "base", usage: "the revision the draft was based on", kind: flagString, required: true},
		{name: "version", usage: "the SemVer tag to bind to the publication", kind: flagString},
		{name: "message", usage: "the publication message", kind: flagString},
	}},
	{name: "rollback", use: "rollback <skill> <revision>", short: "Publish a new revision from an earlier one", args: []argSpec{
		argSkill,
		{name: "revision", required: true, usage: "the revision or version to roll back to"},
	}},
	{name: "tag", use: "tag <skill> <semver>", short: "Bind a SemVer tag to a publication", args: []argSpec{
		argSkill,
		{name: "semver", required: true, usage: "the SemVer tag to bind"},
	}, flags: []flagSpec{
		{name: "message", usage: "the tag message", kind: flagString},
	}},
	{name: "history", use: "history <skill>", short: "Show a skill's publication history", args: []argSpec{argSkill}},
	{name: "reindex", short: "Rebuild registry.json from the skill databases"},
	{name: "gc", short: "Remove unreferenced objects from the object store"},

	// Authoring CRUD.
	{
		name:  "node",
		short: "Work with a skill's nodes",
		subs: []commandSpec{
			{name: "list", short: "List a skill's nodes", args: []argSpec{argSkill}},
			{name: "get", use: "get <skill> <node>", short: "Show one node", args: []argSpec{argSkill, argNode}},
			{name: "add", short: "Add a node to the draft", args: []argSpec{argSkill}, flags: []flagSpec{
				{name: "id", usage: "the node's identifier", kind: flagString, required: true},
				{name: "kind", usage: "the node kind (step, knowledge, branch, checkpoint, subskill)", kind: flagString, def: "step"},
				{name: "title", usage: "the node's title", kind: flagString},
				{name: "instructions", usage: "the node's canonical text", kind: flagString},
				{name: "mode", usage: "the node's execution mode override", kind: flagString},
				{name: "max-steps", usage: "the node's step cap", kind: flagInt},
			}},
			{name: "update", use: "update <skill> <node>", short: "Update a node in the draft", args: []argSpec{argSkill, argNode}, flags: []flagSpec{
				{name: "title", usage: "the node's title", kind: flagString},
				{name: "instructions", usage: "the node's canonical text", kind: flagString},
				{name: "mode", usage: "the node's execution mode override", kind: flagString},
				{name: "max-steps", usage: "the node's step cap", kind: flagInt},
			}},
			{name: "remove", use: "remove <skill> <node>", short: "Remove a node from the draft", args: []argSpec{argSkill, argNode}},
		},
	},
	{
		name:  "edge",
		short: "Work with a skill's edges",
		subs: []commandSpec{
			{name: "list", short: "List a skill's edges", args: []argSpec{argSkill}},
			{name: "add", short: "Add an edge to the draft", args: []argSpec{argSkill}, flags: []flagSpec{
				{name: "from", usage: "the source node's identifier", kind: flagString, required: true},
				{name: "to", usage: "the target node's identifier", kind: flagString, required: true},
				{name: "kind", usage: "the edge kind", kind: flagString, def: "next"},
				{name: "label", usage: "the branch label", kind: flagString},
				{name: "predicate", usage: "the branch predicate, as JSON", kind: flagString},
			}},
			{name: "remove", use: "remove <skill> <edge>", short: "Remove an edge from the draft", args: []argSpec{
				argSkill,
				{name: "edge", required: true, usage: "the edge's identifier"},
			}},
		},
	},
	{
		name:  "resource",
		short: "Work with a skill's typed resources",
		subs: []commandSpec{
			{name: "list", short: "List a skill's resources", args: []argSpec{argSkill}},
			{name: "get", use: "get <skill> <resource>", short: "Show one resource", args: []argSpec{argSkill, argResource}},
			{name: "add", short: "Add a resource to the draft", args: []argSpec{argSkill}, flags: []flagSpec{
				{name: "id", usage: "the resource's identifier", kind: flagString, required: true},
				{name: "name", usage: "the resource's name", kind: flagString, required: true},
				{name: "kind", usage: "the resource kind (script, reference, asset)", kind: flagString, def: "reference"},
				{name: "path", usage: "the working file the resource is copied from", kind: flagString},
				{name: "description", usage: "the resource's description", kind: flagString},
				{name: "indexed", usage: "include the resource's text in lexical search", kind: flagBool},
				{name: "read-only", usage: "mark a script as read-only", kind: flagBool},
			}},
			{name: "update", use: "update <skill> <resource>", short: "Update a resource in the draft", args: []argSpec{argSkill, argResource}, flags: []flagSpec{
				{name: "path", usage: "the working file the resource is copied from", kind: flagString},
				{name: "description", usage: "the resource's description", kind: flagString},
				{name: "indexed", usage: "include the resource's text in lexical search", kind: flagBool},
				{name: "read-only", usage: "mark a script as read-only", kind: flagBool},
			}},
			{name: "remove", use: "remove <skill> <resource>", short: "Remove a resource from the draft", args: []argSpec{argSkill, argResource}},
			{name: "bind", use: "bind <skill> <resource> <node>", short: "Bind a resource to a node", args: []argSpec{
				argSkill, argResource, argNode,
			}, flags: []flagSpec{
				{name: "kind", usage: "the binding's edge kind", kind: flagString, def: "reference"},
			}},
			{name: "unbind", use: "unbind <skill> <resource> <node>", short: "Unbind a resource from a node", args: []argSpec{
				argSkill, argResource, argNode,
			}},
		},
	},
	{
		name:  "collection",
		short: "Work with a skill's relational collections",
		subs: []commandSpec{
			{name: "list", short: "List a skill's collections", args: []argSpec{argSkill}},
			{name: "get", use: "get <skill> <collection>", short: "Show one collection", args: []argSpec{
				argSkill,
				{name: "collection", required: true, usage: "the collection's name"},
			}},
			{name: "add", short: "Add a collection to the draft", args: []argSpec{argSkill}, flags: []flagSpec{
				{name: "name", usage: "the collection's name", kind: flagString, required: true},
				{name: "schema", usage: "the collection's schema, as JSON", kind: flagString},
				{name: "record", usage: "a record to add, as JSON", kind: flagString},
			}},
			{name: "update", use: "update <skill> <collection>", short: "Update a collection in the draft", args: []argSpec{
				argSkill,
				{name: "collection", required: true, usage: "the collection's name"},
			}, flags: []flagSpec{
				{name: "schema", usage: "the collection's schema, as JSON", kind: flagString},
				{name: "record", usage: "a record to add, as JSON", kind: flagString},
			}},
			{name: "remove", use: "remove <skill> <collection>", short: "Remove a collection from the draft", args: []argSpec{
				argSkill,
				{name: "collection", required: true, usage: "the collection's name"},
			}},
		},
	},
	{
		name:  "dep",
		short: "Work with a skill's cross-skill dependencies",
		subs: []commandSpec{
			{name: "list", short: "List a skill's dependencies", args: []argSpec{argSkill}},
			{name: "add", short: "Add a dependency to the draft", args: []argSpec{argSkill}, flags: []flagSpec{
				{name: "target", usage: "the depended-on skill's name", kind: flagString, required: true},
				{name: "kind", usage: "the dependency kind", kind: flagString, def: "depends_on"},
				{name: "constraint", usage: "the SemVer constraint", kind: flagString},
			}},
			{name: "remove", use: "remove <skill> <dependency>", short: "Remove a dependency from the draft", args: []argSpec{
				argSkill,
				{name: "dependency", required: true, usage: "the dependency's target name"},
			}},
		},
	},

	// Execution and knowledge.
	{name: "start", use: "start <skill>", short: "Start a workflow session", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "parent-session", usage: "the session this one is linked to", kind: flagString},
	}},
	{name: "next", use: "next <skill>", short: "Submit a node result and advance the cursor", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "session", usage: "the session identifier", kind: flagString, required: true},
		{name: "from", usage: "the node the result belongs to", kind: flagString, required: true},
		{name: "result", usage: "the node result, as JSON or @path", kind: flagString},
		{name: "branch", usage: "the branch label to take", kind: flagString},
		{name: "status", usage: "the outcome of the node (ok, fail)", kind: flagString, def: "ok"},
		{name: "request-id", usage: "an idempotency key for the transition", kind: flagString},
	}},
	{name: "context", short: "Hydrate bounded context for a skill", flags: []flagSpec{
		{name: "skill", usage: "the skill to hydrate", kind: flagString, required: true},
		{name: "query", usage: "the text to hydrate against", kind: flagString},
		{name: "max-bytes", usage: "the byte budget for the hydration", kind: flagInt},
		{name: "session", usage: "hydrate within a session's pinned revision", kind: flagString},
	}},
	{name: "query", use: "query <skill>", short: "Query a skill's relational knowledge", args: []argSpec{argSkill}, flags: []flagSpec{
		{name: "collection", usage: "the collection to read", kind: flagString},
		{name: "where", usage: "a structured filter, as JSON", kind: flagString},
		{name: "sql", usage: "a read-only SELECT statement", kind: flagString},
		{name: "limit", usage: "how many rows to return", kind: flagInt, def: "100"},
		{name: "max-bytes", usage: "the byte budget for the reply", kind: flagInt, def: "262144"},
		{name: "session", usage: "read within a session's pinned revision", kind: flagString},
		{name: "as-of", usage: "the revision or LSN to read at", kind: flagString},
	}},
	{name: "script", use: "script <skill> <script>", short: "Run a trusted helper script", args: []argSpec{
		argSkill,
		// The script's own arguments follow the separator.
		{name: "script", required: true, variadic: true, usage: "the script's name, followed by its arguments"},
	}, flags: []flagSpec{
		{name: "session", usage: "resolve the script within a session's pinned revision", kind: flagString},
	}},
	{name: "verify", short: "Validate an artifact against the skill's output schema", flags: []flagSpec{
		{name: "session", usage: "the session identifier", kind: flagString, required: true},
		{name: "artifact", usage: "the artifact to validate", kind: flagString, required: true},
	}},
	{name: "resume", use: "resume <session>", short: "Reconstruct a session's recovery context", args: []argSpec{argSession}, flags: []flagSpec{
		{name: "max-bytes", usage: "the byte budget for the reply", kind: flagInt},
	}},
	{name: "finish", short: "Finalize a session and run its cleanup policy", flags: []flagSpec{
		{name: "session", usage: "the session identifier", kind: flagString, required: true},
		{name: "force", usage: "finish without the required verification", kind: flagBool},
	}},
	{name: "abort", short: "Terminate a session and run its cleanup policy", flags: []flagSpec{
		{name: "session", usage: "the session identifier", kind: flagString, required: true},
	}},

	// Sessions and trust.
	{
		name:  "sessions",
		short: "Work with durable sessions",
		subs: []commandSpec{
			{name: "list", short: "List the sessions", flags: []flagSpec{
				{name: "skill", usage: "list only the sessions of one skill", kind: flagString},
			}},
			{name: "show", use: "show <session>", short: "Show one session", args: []argSpec{argSession}},
			{name: "abandon", use: "abandon <session>", short: "Abandon a session", args: []argSpec{argSession}},
			{name: "prune", short: "Delete terminal and abandoned sessions", flags: []flagSpec{
				{name: "older-than", usage: "how old a session must be to be pruned", kind: flagString},
			}},
		},
	},
	{name: "trust", use: "trust <skill> <script>", short: "Approve a script for execution", args: []argSpec{argSkill, argScript}},
	{name: "untrust", use: "untrust <skill> <script>", short: "Withdraw a script approval", args: []argSpec{argSkill, argScript}},

	// Host integration.
	{
		name:  "agentdocs",
		short: "Manage the managed instruction block in host agent files",
		subs: []commandSpec{
			{name: "sync", short: "Inject or update the managed block", flags: []flagSpec{
				{name: "target", usage: "the host to write (claude, codex)", kind: flagString, def: "claude"},
			}},
			{name: "status", short: "Report the managed block's state"},
		},
	},
	{name: "shim", short: "Export a static SKILL.md or AGENTS.md shim for one skill", flags: []flagSpec{
		{name: "target", usage: "the host to write (claude, codex)", kind: flagString, def: "claude"},
		{name: "skill", usage: "the skill to export", kind: flagString, required: true},
		{name: "out", usage: "the directory to write into", kind: flagString, required: true},
	}},
}

// newSurfaceCommands builds the commands of the declared surface.
func newSurfaceCommands(parent *cobra.Command, opts *options) []*cobra.Command {
	commands := make([]*cobra.Command, 0, len(commandSurface))
	for _, spec := range commandSurface {
		commands = append(commands, newSurfaceCmd(spec, parent, opts))
	}
	return commands
}

// newSurfaceCmd builds one command of the declared surface.
//
// A command with subcommands refuses to run without one, because a group
// name on its own is a usage error rather than a request to do the group's
// work.
//
// The command is attached to its parent before its children are built, so
// that every command knows its own path — which is how the capability
// report finds the metadata that belongs to it.
func newSurfaceCmd(spec commandSpec, parent *cobra.Command, opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   spec.useLine(),
		Short: spec.short,
	}
	parent.AddCommand(cmd)
	registerFlags(cmd, spec.flags)
	if len(spec.subs) == 0 {
		cmd.Args = argsValidator(spec)
		cmd.PreRunE = func(cmd *cobra.Command, _ []string) error { return requireFlags(cmd, spec) }
		cmd.RunE = notImplemented
	} else {
		cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			return errs.Usage("%s requires a subcommand: %s", cmd.CommandPath(), strings.Join(spec.subNames(), ", "))
		}
		for _, sub := range spec.subs {
			newSurfaceCmd(sub, cmd, opts)
		}
	}
	opts.specs[cmd.CommandPath()] = spec
	return cmd
}

// registerFlags adds a command's own flags to it.
func registerFlags(cmd *cobra.Command, specs []flagSpec) {
	for _, spec := range specs {
		switch spec.kind {
		case flagBool:
			cmd.Flags().BoolP(spec.name, spec.shorthand, spec.def == "true", spec.usage)
		case flagInt:
			cmd.Flags().IntP(spec.name, spec.shorthand, intFlagDefault(spec), spec.usage)
		default:
			cmd.Flags().StringP(spec.name, spec.shorthand, spec.def, spec.usage)
		}
	}
}

// intFlagDefault returns the default value of an integer flag.
func intFlagDefault(spec flagSpec) int {
	if spec.def == "" {
		return 0
	}
	value, err := strconv.Atoi(spec.def)
	if err != nil {
		return 0
	}
	return value
}

// argsValidator returns the positional-argument check of a command.
func argsValidator(spec commandSpec) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		return validateArgs(spec, args)
	}
}

// validateArgs checks the positional arguments of a command.
//
// The check is by count, not by name: the names are for help and for the
// capability report.
func validateArgs(spec commandSpec, args []string) error {
	required := spec.requiredArgs()
	switch {
	case len(args) < required:
		return errs.Usage("%s requires %d argument(s): %s", spec.name, required, strings.Join(spec.argNames(), ", "))
	case len(args) > len(spec.args) && !spec.variadicArgs():
		return errs.Usage("%s accepts at most %d argument(s)", spec.name, len(spec.args))
	}
	return nil
}

// requireFlags checks that the flags a command marks as required are present.
func requireFlags(cmd *cobra.Command, spec commandSpec) error {
	for _, flag := range spec.flags {
		if !flag.required {
			continue
		}
		if !cmd.Flags().Changed(flag.name) {
			return errs.Usage("%s requires --%s", spec.name, flag.name)
		}
	}
	return nil
}

// notImplemented answers a command that has no implementation yet.
//
// The failure is a plain failure rather than a usage error: the invocation
// was well formed, the work simply has not been written.
func notImplemented(cmd *cobra.Command, _ []string) error {
	return errs.New(errs.CodeFailed, "%s is not implemented yet", cmd.CommandPath())
}

// useLine returns the command's usage line.
func (s commandSpec) useLine() string {
	if s.use != "" {
		return s.use
	}
	return s.name
}

// subNames returns the names of the command's subcommands.
func (s commandSpec) subNames() []string {
	names := make([]string, 0, len(s.subs))
	for _, sub := range s.subs {
		names = append(names, sub.name)
	}
	return names
}

// argNames returns the names of the command's positional arguments.
func (s commandSpec) argNames() []string {
	names := make([]string, 0, len(s.args))
	for _, arg := range s.args {
		names = append(names, arg.name)
	}
	return names
}

// requiredArgs returns how many positional arguments the command requires.
func (s commandSpec) requiredArgs() int {
	required := 0
	for _, arg := range s.args {
		if arg.required {
			required++
		}
	}
	return required
}

// variadicArgs reports whether the command's last argument repeats.
func (s commandSpec) variadicArgs() bool {
	if len(s.args) == 0 {
		return false
	}
	return s.args[len(s.args)-1].variadic
}
