package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/agentdocs"
	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
)

// AgentdocsSyncResult is the payload of the agentdocs sync command.
type AgentdocsSyncResult struct {
	// Files are the instruction files that were written.
	Files []agentdocs.Result `json:"files"`
}

// AgentdocsStatusResult is the payload of the agentdocs status command.
type AgentdocsStatusResult struct {
	// Files are the instruction files and the state of their block.
	Files []agentdocs.State `json:"files"`
}

// newAgentdocsCmd manages the managed instruction block.
func newAgentdocsCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agentdocs",
		Short: "Manage the managed instruction block in host agent files",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return errs.Usage("agentdocs requires a subcommand: sync, status")
		},
	}
	cmd.AddCommand(newAgentdocsSyncCmd(opts))
	cmd.AddCommand(newAgentdocsStatusCmd(opts))
	markImplemented(cmd)
	return cmd
}

// newAgentdocsSyncCmd writes the managed block into the host's files.
func newAgentdocsSyncCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Inject or update the managed block",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := cmd.Flags().GetString("target")
			if err != nil {
				return errs.New(errs.CodeUsage, "read --target: %v", err)
			}
			files, err := agentdocs.Sync(projectDir(), targetList(target))
			if err != nil {
				return errs.New(errs.CodeUsage, "%v", err)
			}
			result := &AgentdocsSyncResult{Files: files}
			printer := opts.printer(cmd)
			if err := printer.OK("agentdocs sync", output.Result{
				Data: result,
				Text: renderAgentdocsSync(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().String("target", "", "the host to write (claude, codex); every host by default")
	markImplemented(cmd)
	return cmd
}

// newAgentdocsStatusCmd reports the managed block's state.
func newAgentdocsStatusCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report the managed block's state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := cmd.Flags().GetString("target")
			if err != nil {
				return errs.New(errs.CodeUsage, "read --target: %v", err)
			}
			files, err := agentdocs.Status(projectDir(), targetList(target))
			if err != nil {
				return errs.New(errs.CodeUsage, "%v", err)
			}
			result := &AgentdocsStatusResult{Files: files}
			printer := opts.printer(cmd)
			if err := printer.OK("agentdocs status", output.Result{
				Data: result,
				Text: renderAgentdocsStatus(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().String("target", "", "the host to report on (claude, codex); every host by default")
	markImplemented(cmd)
	return cmd
}

// targetList returns the hosts a flag names.
//
// An empty flag means every host.
func targetList(target string) []string {
	if target == "" {
		return nil
	}
	return []string{target}
}

// renderAgentdocsSync renders the sync result as text.
func renderAgentdocsSync(result *AgentdocsSyncResult) string {
	lines := make([]string, 0, len(result.Files))
	for _, file := range result.Files {
		lines = append(lines, string(file.Action)+": "+file.Path)
	}
	return strings.Join(lines, "\n")
}

// renderAgentdocsStatus renders the status result as text.
func renderAgentdocsStatus(result *AgentdocsStatusResult) string {
	lines := make([]string, 0, len(result.Files))
	for _, file := range result.Files {
		state := "missing"
		switch {
		case file.Current:
			state = "current"
		case file.Present:
			state = "outdated"
		case file.Exists:
			state = "absent"
		}
		lines = append(lines, file.Path+": "+state)
	}
	return strings.Join(lines, "\n")
}
