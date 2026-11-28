package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
)

// version is set at build time with -ldflags "-X .../internal/cli.version=...".
var version = "dev"

// buildVersion returns the build identity.
func buildVersion() string { return version }

// versionItem is the payload of the version command.
type versionItem struct {
	Version         string `json:"version"`
	ProtocolVersion string `json:"protocol_version"`
}

// versionPayload returns the payload of the version command.
func versionPayload() versionItem {
	return versionItem{Version: buildVersion(), ProtocolVersion: output.ProtocolVersion}
}

// newVersionCmd prints the build identity.
func newVersionCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the build identity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			item := versionPayload()
			printer := opts.printer(cmd)
			if err := printer.OK("version", output.Result{
				Data: item,
				Text: "libra-skill " + item.Version,
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	markImplemented(cmd)
	return cmd
}

// writeVersion writes the build identity through the protocol.
//
// The global --version flag answers here rather than in Cobra, because a
// caller that asked for JSON must get JSON: the flag is a command in every
// respect but its spelling.
func writeVersion(asJSON bool, stdout, stderr io.Writer) int {
	printer := output.NewPrinter(stdout, stderr, asJSON)
	item := versionPayload()
	if err := printer.OK("version", output.Result{
		Data: item,
		Text: "libra-skill " + item.Version,
	}); err != nil {
		return errs.CodeFailed
	}
	return errs.CodeOK
}
