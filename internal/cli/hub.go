package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/hub"
	"github.com/xDarkicex/libra-skill/internal/platform"
)

func hubSpec() commandSpec {
	all := flagSpec{name: "all", kind: flagBool, usage: "select all applicable skills"}
	version := flagSpec{name: "version", kind: flagString, usage: "select a captured version"}
	deps := flagSpec{name: "with-deps", kind: flagBool, usage: "include dependencies"}
	from := flagSpec{name: "from", kind: flagString, usage: "read from a saved name or URL without changing the default"}
	name := argSpec{name: "name", required: true, usage: "local repository name"}
	hash := argSpec{name: "hash", required: true, usage: "Git commit hash or unique prefix"}
	optional := []argSpec{{name: "skill", usage: "skill name"}}
	return commandSpec{name: "hub", short: "Synchronize full skill snapshots through Git", subs: []commandSpec{
		{name: "init", use: "init <url>", short: "Connect a dedicated GitHub repository", args: []argSpec{{name: "url", required: true, usage: "repository URL"}}},
		{name: "add", use: "add <name> <url>", short: "Validate and save a named repository", args: []argSpec{name, {name: "url", required: true, usage: "repository URL"}}},
		{name: "remove", use: "remove <name>", short: "Forget a local repository name", args: []argSpec{name}},
		{name: "list", flags: []flagSpec{from}, short: "List saved hubs offline, or skills with --from"},
		{name: "skills", flags: []flagSpec{from}, short: "List skills in a hub"},
		{name: "search", flags: []flagSpec{from}, use: "search <query>", short: "Search names and descriptions", args: []argSpec{{name: "query", required: true, usage: "search text"}}},
		{name: "info", flags: []flagSpec{from}, use: "info <skill>", short: "Inspect remote metadata", args: []argSpec{argSkill}},
		{name: "versions", flags: []flagSpec{from}, use: "versions <skill>", short: "List captured versions", args: []argSpec{argSkill}},
		{name: "log", use: "log <skill>", args: []argSpec{argSkill}, short: "Show Git commits for a skill", flags: []flagSpec{from}},
		{name: "track", use: "track [skill]", args: optional, short: "Enable versioned commit publishing for an existing snapshot", flags: []flagSpec{all, {name: "to", kind: flagString, usage: "saved destination"}, {name: "source-root", kind: flagString, usage: "local authoring parent"}}},
		{name: "tracking", use: "tracking <skill>", args: []argSpec{argSkill}, short: "Inspect local publishing and pin settings"},
		{name: "untrack", use: "untrack <skill>", args: []argSpec{argSkill}, short: "Forget a skill's repository"},
		{name: "pin", use: "pin <skill> <hash>", args: []argSpec{argSkill, hash}, short: "Restore and hold the snapshot at a Git commit"},
		{name: "unpin", use: "unpin <skill>", args: []argSpec{argSkill}, short: "Allow updates without changing installed files"},
		{name: "rollback", use: "rollback <skill> <hash>", args: []argSpec{argSkill, hash}, short: "Restore a clean installation from a Git commit"},
		{name: "push", use: "push [skill]", short: "Publish full snapshots including drafts and working files", args: optional, flags: []flagSpec{all, version, {name: "to", kind: flagString, usage: "publish to a saved hub name"}, {name: "history", kind: flagBool, usage: "also export historical YAML"}, {name: "source-root", kind: flagString, usage: "include original source trees, limiting --all to their names"}}},
		{name: "push-tests", short: "Publish private integration tests and project fixtures", flags: []flagSpec{{name: "to", kind: flagString, required: true, usage: "explicit saved private hub name"}}},
		{name: "download", use: "download [skill]", short: "Restore full snapshots", args: optional, flags: []flagSpec{all, version, deps, from, {name: "with-tests", kind: flagBool, usage: "restore private tests and fixtures in this checkout with --all"}}},
		{name: "status", flags: []flagSpec{from}, short: "Compare installed snapshots with the remote"},
		{name: "update", use: "update [skill]", short: "Advance unmodified installations", args: optional, flags: []flagSpec{all, deps, from, {name: "dry-run", kind: flagBool, usage: "preview changes"}}},
	}}
}

func bindHub(root *cobra.Command, opts *options) {
	group, _, _ := root.Find([]string{"hub"})
	markImplemented(group)
	for _, sub := range group.Commands() {
		bindSurface(group, sub.Name(), func(cmd *cobra.Command, args []string) error {
			o := hub.Options{Root: opts.paths.root, Action: cmd.Name(), Cache: opts.cache(), Entry: entryFor}
			if len(args) > 0 {
				o.Arg = args[0]
			}
			if len(args) > 1 {
				o.URL = args[1]
			}
			f := cmd.Flags()
			o.To, _ = f.GetString("to")
			if f.Changed("to") && o.To == "" {
				return errs.Usage("empty --to")
			}
			o.All, _ = f.GetBool("all")
			o.Version, _ = f.GetString("version")
			o.From, _ = f.GetString("from")
			o.Source, _ = f.GetString("source-root")
			o.WithTests, _ = f.GetBool("with-tests")
			o.History, _ = f.GetBool("history")
			o.Deps, _ = f.GetBool("with-deps")
			o.DryRun, _ = f.GetBool("dry-run")
			result, err := hub.Run(cmd.Context(), o)
			if err != nil {
				return err
			}
			return writeOK(cmd, opts, "hub "+cmd.Name(), result, result.Text())
		})
	}
}

// Shared locks keep ordinary commands concurrent. An exclusive directory lock
// survives the replacement of a skill and its per-skill lock files.
func guardStorage(cmd *cobra.Command, opts *options) {
	for _, child := range cmd.Commands() {
		guardStorage(child, opts)
	}
	run := cmd.RunE
	if run == nil || cmd.HasSubCommands() {
		return
	}
	switch cmd.Name() {
	case "capabilities", "schema", "version", "help":
		return
	}
	cmd.RunE = guardedRun(opts, run)
}

type commandHandler func(*cobra.Command, []string) error

func guardedRun(opts *options, run commandHandler) commandHandler {
	return func(cmd *cobra.Command, args []string) error {
		exclusive := exclusiveStorage(cmd)
		if exclusive {
			if err := os.MkdirAll(opts.paths.root, 0700); err != nil {
				return err
			}
		}
		dir, err := platform.OpenStorage(opts.paths.root)
		if os.IsNotExist(err) {
			return run(cmd, args)
		}
		if err != nil {
			return err
		}
		defer dir.Close()
		if err = platform.TryLock(dir, exclusive); err != nil {
			return errs.Unreachable("storage busy: %v", err)
		}
		return run(cmd, args)
	}
}

func exclusiveStorage(cmd *cobra.Command) bool {
	if cmd.Parent() != nil && cmd.Parent().Name() == "hub" {
		return true
	}
	return cmd.Name() == "commit" && cmd.Flags().Changed("version")
}
