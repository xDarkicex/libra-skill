package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/agentdocs"
	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// InitResult reports what init created.
type InitResult struct {
	// Root is the storage root.
	Root string `json:"root"`
	// Created lists the directories that were made.
	Created []string `json:"created"`
	// RegistryPath is the routing cache.
	RegistryPath string `json:"registry_path"`
	// Docs reports the managed instruction blocks.
	Docs []agentdocs.Result `json:"docs,omitempty"`
}

// newInitCmd creates the storage root.
func newInitCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create the storage root",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			skipDocs, err := cmd.Flags().GetBool("no-docs")
			if err != nil {
				return errs.New(errs.CodeUsage, "read --no-docs: %v", err)
			}
			result, err := initialize(opts, skipDocs)
			if err != nil {
				return err
			}
			printer := opts.printer(cmd)
			if err := printer.OK("init", output.Result{
				Data: result,
				Text: renderInit(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().Bool("no-docs", false, "do not write the managed instruction block")
	markImplemented(cmd)
	return cmd
}

// initialize creates the storage root and the routing cache.
//
// The instruction block is written unless the caller asks for it not to be:
// an agent that discovers skills through the CLI needs to be told how.
func initialize(opts *options, skipDocs bool) (*InitResult, error) {
	root := opts.paths.root
	created := make([]string, 0, 4)
	for _, dir := range []string{root, registry.SkillsDirPath(root), registry.SessionsDirPath(root), registry.ScratchDirPath(root)} {
		if _, err := os.Stat(dir); err == nil {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, errs.New(errs.CodeConfig, "create %s: %v", dir, err)
		}
		created = append(created, dir)
	}
	cache := registry.NewCache(root)
	if _, err := os.Stat(cache.Path); os.IsNotExist(err) {
		if err := cache.Save(registry.New()); err != nil {
			return nil, errs.New(errs.CodeFailed, "write registry: %v", err)
		}
	}
	result := &InitResult{Root: root, Created: created, RegistryPath: cache.Path}

	if !skipDocs {
		docs, err := agentdocs.Sync(projectDir(), nil)
		if err != nil {
			return nil, errs.New(errs.CodeConfig, "write instruction block: %v", err)
		}
		result.Docs = docs
	}
	return result, nil
}

// renderInit renders the init result as text.
func renderInit(result *InitResult) string {
	text := "storage root: " + result.Root + "\n"
	for _, dir := range result.Created {
		text += "created: " + dir + "\n"
	}
	for _, doc := range result.Docs {
		text += string(doc.Action) + ": " + doc.Path + "\n"
	}
	return text
}

// projectDir returns the directory the host's instruction files live in.
func projectDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}
