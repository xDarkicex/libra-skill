package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
)

// annotationImplemented marks a command that answers for real.
const annotationImplemented = "libra.skill/implemented"

// Capability describes what this build of the CLI supports.
//
// It is the discovery surface for a host agent: the protocol version, the
// commands and their flags, the limits a caller must respect, and the
// security notes that keep the boundaries honest.
type Capability struct {
	ProtocolVersion string              `json:"protocol_version"`
	Version         string              `json:"version"`
	Root            string              `json:"root"`
	RegistryPath    string              `json:"registry_path"`
	Commands        []CommandCapability `json:"commands"`
	ErrorKinds      []ErrorKind         `json:"error_kinds"`
	Limits          Limits              `json:"limits"`
	Security        []string            `json:"security"`
}

// CommandCapability describes one command of the surface.
type CommandCapability struct {
	Name        string               `json:"name"`
	Path        string               `json:"path"`
	Short       string               `json:"short"`
	Implemented bool                 `json:"implemented"`
	Args        []ArgumentCapability `json:"args"`
	Flags       []FlagCapability     `json:"flags"`
	Subcommands []string             `json:"subcommands"`
}

// ArgumentCapability describes one positional argument of a command.
type ArgumentCapability struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Variadic bool   `json:"variadic"`
	Usage    string `json:"usage"`
}

// FlagCapability describes one flag of a command.
type FlagCapability struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Usage   string `json:"usage"`
	Default string `json:"default"`
}

// ErrorKind names one exit code's meaning.
type ErrorKind struct {
	Code int    `json:"code"`
	Kind string `json:"kind"`
}

// Limits are the bounds a caller must respect.
type Limits struct {
	MatchLimitDefault    int `json:"match_limit_default"`
	QueryRowLimitDefault int `json:"query_row_limit_default"`
	QueryRowLimitMax     int `json:"query_row_limit_max"`
	QueryMaxBytesDefault int `json:"query_max_bytes_default"`
	ScriptTimeoutSeconds int `json:"script_timeout_seconds_default"`
	ScriptOutputBytes    int `json:"script_output_bytes_default"`
}

// securityNotes state the boundaries the CLI does not cross.
var securityNotes = []string{
	"libra-skill makes no LLM calls and holds no API keys; the host agent owns reasoning and tool use.",
	"The script runner is not an OS sandbox: a declared script runs with the user's own privileges.",
	"libra-skill enforces only its own CLI boundary and cannot intercept the host agent's tool calls.",
	"The registry is a derived cache; each skill's .libravdb is authoritative.",
	"Drafts are staged in draft.json and are invisible to routing and to sessions until they are committed.",
}

// defaultLimits are the bounds SPEC.md fixes.
func defaultLimits() Limits {
	return Limits{
		MatchLimitDefault:    10,
		QueryRowLimitDefault: 100,
		QueryRowLimitMax:     1000,
		QueryMaxBytesDefault: 256 * 1024,
		ScriptTimeoutSeconds: 30,
		ScriptOutputBytes:    1024 * 1024,
	}
}

// newCapabilitiesCmd reports the CLI's protocol, surface and limits.
func newCapabilitiesCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capabilities",
		Short: "Report the CLI's protocol, commands, limits and security notes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			capability := buildCapabilities(cmd.Root(), opts)
			printer := opts.printer(cmd)
			if err := printer.OK("capabilities", output.Result{
				Data: capability,
				Text: renderCapabilities(capability),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	markImplemented(cmd)
	return cmd
}

// buildCapabilities collects the capability report from the command tree.
func buildCapabilities(root *cobra.Command, opts *options) Capability {
	return Capability{
		ProtocolVersion: output.ProtocolVersion,
		Version:         buildVersion(),
		Root:            opts.paths.root,
		RegistryPath:    opts.paths.registry,
		Commands:        collectCommands(root, opts),
		ErrorKinds:      collectErrorKinds(),
		Limits:          defaultLimits(),
		Security:        securityNotes,
	}
}

// collectCommands walks the command tree and describes every command in it.
func collectCommands(root *cobra.Command, opts *options) []CommandCapability {
	commands := make([]CommandCapability, 0)
	for _, child := range root.Commands() {
		if child.Hidden {
			continue
		}
		commands = append(commands, describeCommand(child, opts))
		commands = append(commands, collectCommands(child, opts)...)
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].Path < commands[j].Path })
	return commands
}

// describeCommand describes one command, its arguments and its flags.
func describeCommand(cmd *cobra.Command, opts *options) CommandCapability {
	return CommandCapability{
		Name:        cmd.Name(),
		Path:        cmd.CommandPath(),
		Short:       cmd.Short,
		Implemented: cmd.Annotations[annotationImplemented] == "true",
		Args:        describeArguments(opts.specs[cmd.CommandPath()]),
		Flags:       collectFlags(cmd),
		Subcommands: subcommandNames(cmd),
	}
}

// describeArguments lists a command's positional arguments.
func describeArguments(spec commandSpec) []ArgumentCapability {
	arguments := make([]ArgumentCapability, 0, len(spec.args))
	for _, arg := range spec.args {
		arguments = append(arguments, ArgumentCapability{
			Name:     arg.name,
			Required: arg.required,
			Variadic: arg.variadic,
			Usage:    arg.usage,
		})
	}
	return arguments
}

// collectFlags lists a command's own flags and the ones it inherits.
func collectFlags(cmd *cobra.Command) []FlagCapability {
	flags := make([]FlagCapability, 0)
	seen := map[string]bool{}
	for _, set := range []*pflag.FlagSet{cmd.LocalFlags(), cmd.InheritedFlags()} {
		set.VisitAll(func(flag *pflag.Flag) {
			if seen[flag.Name] || flag.Hidden {
				return
			}
			seen[flag.Name] = true
			flags = append(flags, FlagCapability{
				Name:    flag.Name,
				Type:    flag.Value.Type(),
				Usage:   flag.Usage,
				Default: flag.DefValue,
			})
		})
	}
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	return flags
}

// collectErrorKinds lists every exit code and the kind it carries.
func collectErrorKinds() []ErrorKind {
	kinds := make([]ErrorKind, 0, 9)
	for code := 0; code <= 8; code++ {
		kinds = append(kinds, ErrorKind{Code: code, Kind: errs.Kind(code)})
	}
	return kinds
}

// subcommandNames lists a command's subcommand names.
func subcommandNames(cmd *cobra.Command) []string {
	names := make([]string, 0)
	for _, child := range cmd.Commands() {
		if child.Hidden {
			continue
		}
		names = append(names, child.Name())
	}
	sort.Strings(names)
	return names
}

// markImplemented records that a command answers for real.
func markImplemented(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[annotationImplemented] = "true"
}

// renderCapabilities renders the capability report as text.
func renderCapabilities(capability Capability) string {
	var b strings.Builder
	fmt.Fprintf(&b, "libra-skill %s (protocol %s)\n", capability.Version, capability.ProtocolVersion)
	fmt.Fprintf(&b, "root: %s\n", capability.Root)
	fmt.Fprintf(&b, "registry: %s\n", capability.RegistryPath)
	fmt.Fprintf(&b, "commands: %d\n", len(capability.Commands))
	for _, note := range capability.Security {
		fmt.Fprintf(&b, "note: %s\n", note)
	}
	return strings.TrimRight(b.String(), "\n")
}
