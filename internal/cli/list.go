package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// ListResult is the payload of the list command.
type ListResult struct {
	// Count is the number of skills listed.
	Count int `json:"count"`
	// Skills are the published skills.
	Skills []registry.Entry `json:"skills"`
}

// IndexResult is the payload of the index command.
type IndexResult struct {
	// Version is the registry's format version.
	Version int `json:"version"`
	// UpdatedAt is when the cache was written.
	UpdatedAt string `json:"updated_at"`
	// Count is the number of skills in the cache.
	Count int `json:"count"`
	// Skills are the routing entries.
	Skills []registry.Entry `json:"skills"`
}

// newListCmd lists the published skills.
//
// The command reads the routing cache and opens no skill database: the
// cache exists so that discovery costs nothing.
func newListCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the published skills",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			kind, err := cmd.Flags().GetString("kind")
			if err != nil {
				return errs.New(errs.CodeUsage, "read --kind: %v", err)
			}
			cache := registry.NewCache(opts.paths.root)
			loaded, err := cache.Load()
			if err != nil {
				return errs.New(errs.CodeConfig, "read registry: %v", err)
			}
			entries := filterEntries(loaded.VisibleEntries(opts.roots().Project), kind)
			result := &ListResult{Count: len(entries), Skills: entries}
			printer := opts.printer(cmd)
			if err := printer.OK("list", output.Result{
				Data: result,
				Text: renderList(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().String("kind", "", "filter by skill kind (workflow, knowledge, hybrid)")
	markImplemented(cmd)
	return cmd
}

// newIndexCmd prints the routing index.
func newIndexCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index",
		Short: "Print the routing index of published skills",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cache := registry.NewCache(opts.paths.root)
			loaded, err := cache.Load()
			if err != nil {
				return errs.New(errs.CodeConfig, "read registry: %v", err)
			}
			entries := loaded.VisibleEntries(opts.roots().Project)
			result := &IndexResult{
				Version:   loaded.Version,
				UpdatedAt: loaded.UpdatedAt,
				Count:     len(entries),
				Skills:    entries,
			}
			printer := opts.printer(cmd)
			if err := printer.OK("index", output.Result{
				Data: result,
				Text: renderIndex(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	markImplemented(cmd)
	return cmd
}

// renderList renders the list result as text.
func renderList(result *ListResult) string {
	if len(result.Skills) == 0 {
		return "no published skills"
	}
	lines := make([]string, 0, len(result.Skills))
	for _, entry := range result.Skills {
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s", entry.Name, entry.Kind, entry.Version, entry.Description))
	}
	return strings.Join(lines, "\n")
}

// renderIndex renders the index result as text.
func renderIndex(result *IndexResult) string {
	if len(result.Skills) == 0 {
		return "the routing index is empty"
	}
	lines := make([]string, 0, len(result.Skills))
	for _, entry := range result.Skills {
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s", entry.Name, entry.Version, renderTriggers(entry)))
	}
	return strings.Join(lines, "\n")
}

// renderTriggers renders a skill's triggers as text.
func renderTriggers(entry registry.Entry) string {
	parts := make([]string, 0, 3)
	if len(entry.Triggers.Regex) > 0 {
		parts = append(parts, "regex:"+strings.Join(entry.Triggers.Regex, ","))
	}
	if len(entry.Triggers.Glob) > 0 {
		parts = append(parts, "glob:"+strings.Join(entry.Triggers.Glob, ","))
	}
	if entry.Triggers.Always {
		parts = append(parts, "always")
	}
	if entry.Triggers.Exclusive {
		parts = append(parts, "exclusive")
	}
	return strings.Join(parts, " ")
}
