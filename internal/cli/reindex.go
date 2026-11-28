package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// ReindexResult reports what a reindex rebuilt.
type ReindexResult struct {
	// Count is the number of published skills in the cache.
	Count int `json:"count"`
	// Skills are the names of the skills in the cache.
	Skills []string `json:"skills"`
	// Dropped names the skills that were in the cache and are not
	// published any more.
	Dropped []string `json:"dropped"`
}

// newReindexCmd rebuilds the routing cache.
//
// The cache is derived: the skill databases are authoritative, and this
// command reads them and writes the cache back.
func newReindexCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild registry.json from the skill databases",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := reindex(cmd.Context(), opts)
			if err != nil {
				return err
			}
			printer := opts.printer(cmd)
			if err := printer.OK("reindex", output.Result{
				Data: result,
				Text: renderReindex(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	markImplemented(cmd)
	return cmd
}

// reindex rebuilds the cache from the skill databases and writes it.
//
// The rebuild happens outside the lock and the write happens inside it, with
// a compare-and-set against the cache the rebuild was built from: a
// publisher that wrote the cache in between is not overwritten.
func reindex(ctx context.Context, opts *options) (*ReindexResult, error) {
	cache := opts.cache()
	roots := opts.roots()
	if err := recoverAllJournals(ctx, roots, cache); err != nil {
		return nil, errs.New(errs.CodeConfig, "recover publications: %v", err)
	}
	base, err := cache.Load()
	if err != nil {
		return nil, errs.New(errs.CodeConfig, "read registry: %v", err)
	}
	rebuilt, err := rebuildRegistry(ctx, roots)
	if err != nil {
		return nil, errs.New(errs.CodeConfig, "rebuild registry: %v", err)
	}
	err = cache.UpdateIf(base, func(current *registry.Registry) error {
		applyRebuilt(current, rebuilt, roots.Project)
		return nil
	})
	if errors.Is(err, registry.ErrRegistryConflict) {
		return nil, errs.Conflict("the registry changed while it was being rebuilt; run reindex again")
	}
	if err != nil {
		return nil, errs.New(errs.CodeFailed, "write registry: %v", err)
	}
	visible := visibleNames(rebuilt, roots.Project)
	result := &ReindexResult{
		Count:   len(visible),
		Skills:  visible,
		Dropped: droppedSkills(base, rebuilt, roots.Project),
	}
	return result, nil
}

// applyRebuilt merges rebuilt global and current-project skills into current.
//
// Other projects' sections are preserved; the current project's section is
// deleted if its last overlay skill was removed from disk.
func applyRebuilt(current *registry.Registry, rebuilt *registry.Registry, project string) {
	current.Skills = rebuilt.Skills
	if project == "" {
		return
	}
	entries := rebuilt.Projects[project]
	if len(entries) == 0 {
		delete(current.Projects, project)
		return
	}
	if current.Projects == nil {
		current.Projects = map[string]map[string]registry.Entry{}
	}
	current.Projects[project] = entries
}

// visibleNames returns the sorted names visible in project.
func visibleNames(reg *registry.Registry, project string) []string {
	entries := reg.VisibleEntries(project)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}

// droppedSkills names the skills that were cached for this scope and are not
// published any more.
func droppedSkills(previous *registry.Registry, rebuilt *registry.Registry, project string) []string {
	kept := map[string]bool{}
	for _, name := range visibleNames(rebuilt, project) {
		kept[name] = true
	}
	dropped := make([]string, 0)
	for _, name := range visibleNames(previous, project) {
		if !kept[name] {
			dropped = append(dropped, name)
		}
	}
	return dropped
}

// renderReindex renders the reindex result as text.
func renderReindex(result *ReindexResult) string {
	text := "reindexed " + itoa(result.Count) + " skill(s)\n"
	for _, name := range result.Skills {
		text += "  " + name + "\n"
	}
	for _, name := range result.Dropped {
		text += "dropped: " + name + "\n"
	}
	return strings.TrimRight(text, "\n")
}

// itoa renders a count.
func itoa(count int) string { return strconv.Itoa(count) }

// StatusResult reports the state of the storage and the cache.
type StatusResult struct {
	// Root is the storage root.
	Root string `json:"root"`
	// RegistryPath is the routing cache.
	RegistryPath string `json:"registry_path"`
	// RegistryPresent says whether the cache has been written.
	RegistryPresent bool `json:"registry_present"`
	// Registered is the number of skills in the cache.
	Registered int `json:"registered"`
	// OnDisk is the number of skill directories on disk.
	OnDisk int `json:"on_disk"`
	// MissingDirs names the cached skills that have no directory.
	MissingDirs []string `json:"missing_dirs"`
	// UnregisteredDirs names the skill directories that are not cached.
	UnregisteredDirs []string `json:"unregistered_dirs"`
	// PendingJournals names the skills with an unfinished publication.
	PendingJournals []string `json:"pending_journals"`
	// Integrity is the content-hash check, when it was asked for.
	Integrity []IntegrityEntry `json:"integrity,omitempty"`
}

// IntegrityEntry is the outcome of one skill's content-hash check.
type IntegrityEntry struct {
	// Name is the skill's name.
	Name string `json:"name"`
	// OK says whether the cached hash matches the published one.
	OK bool `json:"ok"`
	// Expected is the hash the cache holds.
	Expected string `json:"expected"`
	// Actual is the hash the database holds.
	Actual string `json:"actual"`
}

// newStatusCmd reports the state of the storage and the cache.
//
// The check is cheap: it compares the cache with the file system. The
// content-hash check reads the skill databases, and runs only when it is
// asked for.
func newStatusCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report storage, registry and session health",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			integrity, err := cmd.Flags().GetBool("integrity")
			if err != nil {
				return errs.New(errs.CodeUsage, "read --integrity: %v", err)
			}
			result, err := status(cmd.Context(), opts, integrity)
			if err != nil {
				return err
			}
			printer := opts.printer(cmd)
			if err := printer.OK("status", output.Result{
				Data: result,
				Text: renderStatus(result),
			}); err != nil {
				return errs.New(errs.CodeFailed, "write output: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().Bool("integrity", false, "verify content hashes against the published records")
	markImplemented(cmd)
	return cmd
}

// status compares the cache with the file system.
func status(ctx context.Context, opts *options, integrity bool) (*StatusResult, error) {
	cache := opts.cache()
	roots := opts.roots()
	if err := recoverAllJournals(ctx, roots, cache); err != nil {
		return nil, errs.New(errs.CodeConfig, "recover publications: %v", err)
	}
	loaded, err := cache.Load()
	if err != nil {
		return nil, errs.New(errs.CodeConfig, "read registry: %v", err)
	}
	directories, err := roots.Skills()
	if err != nil {
		return nil, errs.New(errs.CodeConfig, "list skills: %v", err)
	}
	visible := loaded.VisibleEntries(roots.Project)
	result := &StatusResult{
		Root:             opts.paths.root,
		RegistryPath:     cache.Path,
		RegistryPresent:  fileExists(cache.Path),
		Registered:       len(visible),
		OnDisk:           len(directories),
		MissingDirs:      make([]string, 0),
		UnregisteredDirs: make([]string, 0),
		PendingJournals:  make([]string, 0),
	}
	onDisk := indexDirectories(directories)
	reportDrift(result, visible, onDisk, directories)
	if integrity {
		checks, err := verifyIntegrity(ctx, visible, onDisk)
		if err != nil {
			return nil, err
		}
		result.Integrity = checks
	}
	return result, nil
}

// indexDirectories maps the skill directories by the name they hold.
func indexDirectories(directories []string) map[string]string {
	onDisk := map[string]string{}
	for _, dir := range directories {
		onDisk[filepath.Base(dir)] = dir
	}
	return onDisk
}

// reportDrift records what the cache and the file system disagree about.
//
// A skill the cache holds but the disk does not is a missing directory; a
// directory the cache does not hold is an unregistered one; a skill with a
// publication journal has an unfinished publication.
func reportDrift(result *StatusResult, visible []registry.Entry, onDisk map[string]string, directories []string) {
	cached := map[string]bool{}
	for _, entry := range visible {
		cached[entry.Name] = true
	}
	for _, dir := range directories {
		name := filepath.Base(dir)
		if !cached[name] {
			result.UnregisteredDirs = append(result.UnregisteredDirs, name)
		}
		if fileExists(filepath.Join(dir, "publish.journal.json")) {
			result.PendingJournals = append(result.PendingJournals, name)
		}
	}
	for _, entry := range visible {
		if _, present := onDisk[entry.Name]; !present {
			result.MissingDirs = append(result.MissingDirs, entry.Name)
		}
	}
}

// verifyIntegrity compares the cached content hashes with the published
// ones.
func verifyIntegrity(ctx context.Context, visible []registry.Entry, onDisk map[string]string) ([]IntegrityEntry, error) {
	checks := make([]IntegrityEntry, 0)
	for _, entry := range visible {
		name := entry.Name
		dir, present := onDisk[name]
		if !present {
			continue
		}
		published, err := publishedHash(ctx, dir, name)
		if err != nil {
			return nil, errs.New(errs.CodeConfig, "read skill %s: %v", name, err)
		}
		checks = append(checks, IntegrityEntry{
			Name:     name,
			OK:       published == entry.ContentHash,
			Expected: entry.ContentHash,
			Actual:   published,
		})
	}
	return checks, nil
}

// publishedHash reads the content hash of a published skill.
//
// A skill whose database is not there has no published hash: the check says
// so rather than creating a database to find out.
func publishedHash(ctx context.Context, dir string, name string) (string, error) {
	opened, err := store.OpenExisting(ctx, dir, name)
	if err != nil {
		if errors.Is(err, store.ErrDatabaseMissing) {
			return "", nil
		}
		return "", err
	}
	defer opened.Close()
	skill, err := opened.PublishedSkill(ctx)
	if err != nil {
		if errors.Is(err, store.ErrSkillNotPublished) {
			return "", nil
		}
		return "", err
	}
	return skill.ContentHash, nil
}

// renderStatus renders the status result as text.
func renderStatus(result *StatusResult) string {
	lines := []string{
		"root: " + result.Root,
		"registry: " + result.RegistryPath,
		"registered: " + itoa(result.Registered),
		"on disk: " + itoa(result.OnDisk),
	}
	for _, name := range result.MissingDirs {
		lines = append(lines, "missing directory: "+name)
	}
	for _, name := range result.UnregisteredDirs {
		lines = append(lines, "not registered: "+name)
	}
	for _, name := range result.PendingJournals {
		lines = append(lines, "pending publication: "+name)
	}
	for _, check := range result.Integrity {
		state := "ok"
		if !check.OK {
			state = "mismatch"
		}
		lines = append(lines, "integrity "+check.Name+": "+state)
	}
	return strings.Join(lines, "\n")
}

// recoverAllJournals reconciles any pending publication journals across the
// global and project roots before status or reindex runs (§5.2).
func recoverAllJournals(ctx context.Context, roots registry.Roots, cache *registry.Cache) error {
	dirs, err := roots.Skills()
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if !fileExists(store.PublishJournalPath(dir)) {
			continue
		}
		projectOverlay := ""
		if roots.Project != "" && filepath.Dir(dir) == roots.Project {
			projectOverlay = roots.Project
		}
		if _, err := store.RecoverPublication(ctx, dir, cache, projectOverlay); err != nil {
			return err
		}
	}
	return nil
}

// fileExists reports whether a path is there.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
