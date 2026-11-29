package cli

import (
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
)

// newHelpCmd builds the help command.
//
// Help is a request for a description, and a JSON caller deserves a
// description it can read: the same structured payload the help flag
// answers with, rather than a page of text on stdout.
func newHelpCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		RunE: func(cmd *cobra.Command, args []string) error {
			target, found := helpSubject(cmd.Root(), args)
			if !found {
				return errs.NotFound("no such command: %s", strings.Join(args, " "))
			}
			if opts.json {
				return writeHelpPayload(opts, target, true)
			}
			return target.Help()
		},
	}
}

// writeHelp answers a help request in JSON mode.
//
// The subject is the command the request is about: the command the caller
// named, or the root when they named none.
func writeHelp(cmd *cobra.Command, opts *options, args []string, stdout, stderr io.Writer) int {
	if err := opts.resolve(cmd); err != nil {
		printer := output.NewPrinter(stdout, stderr, true)
		if writeErr := printer.Fail(cmd.Root().Name(), errs.CodeOf(err), errs.Kind(errs.CodeOf(err)), err.Error()); writeErr != nil {
			return errs.CodeFailed
		}
		return errs.CodeOf(err)
	}
	target, found := helpTarget(cmd.Root(), args)
	if !found {
		printer := output.NewPrinter(stdout, stderr, true)
		if writeErr := printer.Fail(cmd.Root().Name(), errs.CodeNotFound, errs.Kind(errs.CodeNotFound), "no such command"); writeErr != nil {
			return errs.CodeFailed
		}
		return errs.CodeNotFound
	}
	if err := writeHelpPayload(opts, target, true); err != nil {
		return errs.CodeOf(err)
	}
	return errs.CodeOK
}

// writeHelpPayload writes the description of a command through the
// protocol.
func writeHelpPayload(opts *options, target *cobra.Command, asJSON bool) error {
	root := target.Root()
	var data any
	if target == root {
		data = buildCapabilities(root, opts)
	} else {
		data = describeCommand(target, opts)
	}
	printer := output.NewPrinter(root.OutOrStdout(), root.ErrOrStderr(), asJSON)
	if err := printer.OK(target.Name(), output.Result{
		Data: data,
		Text: renderHelp(target, data),
	}); err != nil {
		return errs.New(errs.CodeFailed, "write output: %v", err)
	}
	return nil
}

// helpTarget finds the command a help request is about.
//
// A request that names no command is about the root. A request for a command
// that does not exist is not a help request at all.
func helpTarget(root *cobra.Command, args []string) (*cobra.Command, bool) {
	found, remaining, err := root.Find(args)
	if err != nil {
		return nil, false
	}
	if found == root {
		return root, true
	}
	if found.Name() == "help" {
		return helpSubject(root, remaining)
	}
	return found, true
}

// helpSubject finds the command a help command names.
//
// The first argument that is not a flag must name a command; anything else
// is a request for something that does not exist.
func helpSubject(root *cobra.Command, args []string) (*cobra.Command, bool) {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		for _, child := range root.Commands() {
			if child.Name() == arg {
				return child, true
			}
		}
		return nil, false
	}
	return root, true
}

// renderHelp renders a help payload as text.
func renderHelp(target *cobra.Command, data any) string {
	if capability, ok := data.(CommandCapability); ok {
		return capability.Path + ": " + capability.Short
	}
	return target.Short
}
