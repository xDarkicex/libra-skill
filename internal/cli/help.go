package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
)

// newHelpCmd builds the help command.
//
// The help command is for humans. A JSON caller is told that help is not
// available in JSON mode rather than being handed a page of text on stdout,
// because the reply of a --json invocation is always an envelope.
func newHelpCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.json {
				return errs.Usage("help is not available in JSON mode")
			}
			target, _, err := cmd.Root().Find(args)
			if err != nil {
				return errs.NotFound("no such command: %s", strings.Join(args, " "))
			}
			return target.Help()
		},
	}
}
