// Package cli builds libra-skill's command tree.
//
// The tree is the CLI's contract with agent callers: every command accepts
// --json and answers with the versioned envelope in package output, and every
// failure leaves the process with one of the exit codes in package errs.
//
// The commands in this package are the entry points only. The work they do
// lives in the packages below them — model, registry, store, session, runner
// and agentdocs — so that the command layer stays a surface and the logic
// stays testable without a process.
package cli

import (
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/runner"
)

// options are the settings shared by every command.
type options struct {
	observe      runner.ReceiptObserver
	root         string
	registryPath string
	json         bool
	verbose      bool
	quiet        bool
	version      bool

	// paths holds the answers the persistent setup computed.
	paths paths
	// commandName is the name of the command being run.
	commandName string
	// specs holds each command's declared metadata, keyed by command path.
	specs map[string]commandSpec
}

// paths are the resolved locations a command works against.
type paths struct {
	root     string
	registry string
}

// NewRootCmd builds the libra-skill command tree.
func NewRootCmd() *cobra.Command { return newRootCmd(&options{}) }

// newRootCmd builds the command tree over a shared options value.
func newRootCmd(opts *options) *cobra.Command {
	if opts.specs == nil {
		opts.specs = map[string]commandSpec{}
	}
	cmd := &cobra.Command{
		Use:   "libra-skill",
		Short: "Versioned, queryable packages of agent knowledge and workflow",
		Long: "libra-skill turns agentic skills into versioned, queryable packages of\n" +
			"procedural and declarative knowledge.\n\n" +
			"It stores knowledge, serves context, and tracks workflow state. It never\n" +
			"calls an LLM and never runs an agent: the host owns reasoning and tool use.",
		SilenceUsage:      true,
		SilenceErrors:     true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error { return opts.resolve(cmd) },
		RunE:              func(cmd *cobra.Command, _ []string) error { return opts.help(cmd) },
	}
	cmd.CompletionOptions.DisableDefaultCmd = true

	cmd.PersistentFlags().StringVar(&opts.root, "root", "", "storage root (overrides LIBRA_SKILL_ROOT and ~/.libra-skill)")
	cmd.PersistentFlags().StringVar(&opts.registryPath, "registry", "", "path to registry.json (overrides the registry inside the storage root)")
	cmd.PersistentFlags().BoolVar(&opts.json, "json", false, "emit machine-readable JSON on stdout")
	cmd.PersistentFlags().BoolVar(&opts.verbose, "verbose", false, "emit diagnostic detail on stderr")
	cmd.PersistentFlags().BoolVar(&opts.quiet, "quiet", false, "suppress non-essential output on stderr")
	// The version flag is this command's own: Cobra's built-in one prints
	// plain text and would answer a --json caller in the wrong shape.
	cmd.PersistentFlags().BoolVar(&opts.version, "version", false, "print the build identity and exit")

	cmd.AddCommand(newCapabilitiesCmd(opts))
	cmd.AddCommand(newVersionCmd(opts))
	cmd.AddCommand(newInitCmd(opts))
	cmd.AddCommand(newListCmd(opts))
	cmd.AddCommand(newIndexCmd(opts))
	cmd.AddCommand(newStatusCmd(opts))
	cmd.AddCommand(newReindexCmd(opts))
	cmd.AddCommand(newAgentdocsCmd(opts))
	cmd.SetHelpCommand(newHelpCmd(opts))
	newSurfaceCommands(cmd, opts)
	bindLifecycleCommands(cmd, opts)
	bindSessionCommands(cmd, opts)
	bindRunnerCommands(cmd, opts)
	bindCRUDCommands(cmd, opts)
	bindRetrievalCommands(cmd, opts)
	bindP2Commands(cmd, opts)
	bindHub(cmd, opts)
	guardStorage(cmd, opts)

	// An argument the root did not route to a subcommand is an unknown
	// command, and the taxonomy calls that a usage error.
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return errs.Usage("unknown command %q for %q", args[0], cmd.CommandPath())
		}
		return nil
	}

	configureUsageErrors(cmd)
	return cmd
}

// Run executes the command tree and returns the process exit code.
//
// A failure is reported once, on stderr, and the code it reports is the code
// the process exits with.
func Run(args []string, stdout, stderr io.Writer) int {
	return RunWithObserver(args, stdout, stderr, nil)
}

// RunWithObserver lets a trusted host annotate script replies after persistence.
func RunWithObserver(args []string, stdout, stderr io.Writer, observe runner.ReceiptObserver) int {
	opts := &options{observe: observe}
	cmd := newRootCmd(opts)
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)

	request := scanArgs(cmd, args)
	if request.version && request.command() == "" {
		return writeVersion(request.json, stdout, stderr)
	}
	if request.help && request.json {
		return writeHelp(cmd, opts, args, stdout, stderr)
	}

	err := cmd.Execute()
	if err == nil {
		return errs.CodeOK
	}
	code := errs.CodeOf(err)
	var already *reportedError
	if errors.As(err, &already) {
		return code
	}
	printer := output.NewPrinter(stdout, stderr, opts.json || request.json)
	if writeErr := printer.Fail(request.commandName(cmd), code, errs.Kind(code), err.Error()); writeErr != nil {
		return errs.CodeFailed
	}
	return code
}

// request holds what a raw argument list says about the call.
type request struct {
	// json says the caller asked for machine-readable output.
	json bool
	// version says the caller asked for the build identity.
	version bool
	// help says the caller asked for help.
	help bool
	// positionals are the arguments that are not flags.
	positionals []string
}

// command returns the name of the command the caller asked for: the first
// positional argument.
func (r request) command() string {
	if len(r.positionals) == 0 {
		return ""
	}
	return r.positionals[0]
}

// commandName returns the name to report for a failure.
//
// A failure that happened before a command was chosen — an unknown command,
// a flag that would not parse — still names the command the caller asked
// for, because an envelope that says nothing about what failed is of little
// use to a caller.
func (r request) commandName(cmd *cobra.Command) string {
	if name := r.command(); name != "" {
		return name
	}
	return cmd.Root().Name()
}

// globalValueFlags are the root command's flags that consume a value.
//
// The scan reads the raw argument list before Cobra parses it, so it has to
// know which flags take a value in order to step over their arguments.
var globalValueFlags = map[string]bool{"root": true, "registry": true}

// scanArgs reads the global flags and the intended command out of a raw
// argument list.
//
// It exists because the failures that matter most happen before Cobra has
// parsed anything: by then the answer is already known, and reading it here
// is the only way to report it.
func scanArgs(cmd *cobra.Command, args []string) request {
	return scan(args, valueTakingFlags(cmd))
}

// scan reads the global flags and the positionals out of a raw argument
// list.
//
// The scan follows the conventions Cobra follows: a boolean flag may be
// written as --flag or --flag=value, a flag that takes a value consumes the
// argument after it, and everything after the -- separator belongs to the
// command rather than to the CLI. That last rule is what keeps a script's
// own arguments from being read as the CLI's flags.
func scan(args []string, valueFlags map[string]bool) request {
	scanned := request{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			// Everything after the separator belongs to the command.
			scanned.positionals = append(scanned.positionals, args[i+1:]...)
			return scanned
		case strings.HasPrefix(arg, "--"):
			name, value, hasValue := strings.Cut(arg[2:], "=")
			scanned.setFlag(name, value, hasValue)
			if !hasValue && valueFlags[name] {
				i++
			}
		case len(arg) > 1 && strings.HasPrefix(arg, "-"):
			// A short flag. Only the help flag has one.
			if strings.Contains(arg, "h") {
				scanned.help = true
			}
		default:
			scanned.positionals = append(scanned.positionals, arg)
		}
	}
	return scanned
}

// setFlag records a global flag the caller wrote.
//
// A boolean flag's value is read the way the flag package reads it, so that
// --json=0 means false here as well as there.
func (r *request) setFlag(name string, value string, hasValue bool) {
	switch name {
	case "json":
		r.json = boolFlagValue(value, hasValue)
	case "version":
		r.version = boolFlagValue(value, hasValue)
	case "help":
		r.help = boolFlagValue(value, hasValue)
	}
}

// boolFlagValue reads a boolean flag's value.
//
// A flag written without a value is true. A value the flag package would
// refuse is false: the flag's own parse error is reported separately.
func boolFlagValue(value string, hasValue bool) bool {
	if !hasValue {
		return true
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false
	}
	return parsed
}

// valueTakingFlags returns the names of the flags that consume a value.
func valueTakingFlags(cmd *cobra.Command) map[string]bool {
	names := map[string]bool{}
	cmd.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.Value.Type() != "bool" {
			names[flag.Name] = true
		}
	})
	return names
}

// resolve selects the storage locations before any command does work.
func (o *options) resolve(cmd *cobra.Command) error {
	o.commandName = cmd.Name()
	root, err := registry.ResolveRoot(o.root)
	if err != nil {
		return errs.New(errs.CodeConfig, "resolve storage root: %v", err)
	}
	o.paths = paths{root: root, registry: registry.RegistryPath(root)}
	if o.registryPath != "" {
		o.paths.registry = o.registryPath
	}
	return nil
}

// help answers the root command, which has no work of its own.
//
// A JSON caller gets a usage error rather than a page of text it cannot
// read: the reply of a --json invocation is always an envelope.
func (o *options) help(cmd *cobra.Command) error {
	if o.json {
		return errs.Usage("a command is required")
	}
	return cmd.Help()
}

// printer returns the output printer for a command.
func (o *options) printer(cmd *cobra.Command) *output.Printer {
	return output.NewPrinter(cmd.OutOrStdout(), cmd.ErrOrStderr(), o.json)
}

// configureUsageErrors makes Cobra's own validation speak the exit taxonomy.
func configureUsageErrors(cmd *cobra.Command) {
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return errs.Usage("%v", err) })
	if validate := cmd.Args; validate != nil {
		cmd.Args = func(cmd *cobra.Command, args []string) error {
			if err := validate(cmd, args); err != nil {
				return errs.Usage("%v", err)
			}
			return nil
		}
	}
	for _, child := range cmd.Commands() {
		configureUsageErrors(child)
	}
}
