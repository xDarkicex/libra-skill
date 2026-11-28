package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// roots returns the storage roots a command works against.
//
// The project overlay is the working directory's: a project holds its own
// skills under .libra-skill/skills, and they shadow the global ones.
func (o *options) roots() registry.Roots {
	project, err := os.Getwd()
	if err != nil {
		project = ""
	}
	return registry.NewRoots(o.paths.root, project)
}

// skillEntry reads the published record of one skill and turns it into a
// registry entry.
//
// The database is opened, read, and closed before the caller opens the next
// one: a process holds at most one skill database at a time (§3.6).
func skillEntry(ctx context.Context, dir string, name string) (registry.Entry, error) {
	store, err := store.Open(ctx, dir, name)
	if err != nil {
		return registry.Entry{}, err
	}
	defer store.Close()

	skill, err := store.PublishedSkill(ctx)
	if err != nil {
		return registry.Entry{}, err
	}
	dependencies, err := store.Dependencies(ctx)
	if err != nil {
		return registry.Entry{}, err
	}
	return entryFor(dir, *skill, dependencies), nil
}

// entryFor builds a registry entry from a published record.
func entryFor(dir string, skill model.Skill, dependencies []model.Dependency) registry.Entry {
	entry := registry.Entry{
		SkillID:           skill.SkillID,
		DBID:              skill.DBID,
		Name:              skill.Name,
		DisplayName:       skill.DisplayName,
		Kind:              string(skill.Kind),
		Path:              dir,
		Version:           skill.Version,
		PublishedRevision: skill.Revision,
		PublishedLSN:      skill.PublishedLSN,
		Description:       skill.Description,
		Triggers:          skill.Triggers,
		Mode:              string(skill.Mode),
		MaxSteps:          skill.MaxSteps,
		ContentHash:       skill.ContentHash,
		PublishedAt:       skill.PublishedAt,
	}
	for _, dependency := range dependencies {
		entry.Dependencies = append(entry.Dependencies, registry.Dependency{
			Target:     dependency.TargetSkill,
			Kind:       string(dependency.Kind),
			Constraint: dependency.VersionConstraint,
		})
	}
	return entry
}

// rebuildRegistry reads every skill database and rebuilds the cache.
//
// A skill directory without a database, or with a database that holds no
// published revision, is a draft: it is not in the cache.
func rebuildRegistry(ctx context.Context, roots registry.Roots) (*registry.Registry, error) {
	directories, err := roots.Skills()
	if err != nil {
		return nil, err
	}
	rebuilt := registry.New()
	for _, dir := range directories {
		name := filepath.Base(dir)
		if !hasDatabase(dir, name) {
			continue
		}
		entry, err := skillEntry(ctx, dir, name)
		if errors.Is(err, store.ErrSkillNotPublished) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read skill %s: %w", name, err)
		}
		rebuilt.Skills[name] = entry
	}
	return rebuilt, nil
}

// hasDatabase reports whether a skill directory holds a database.
func hasDatabase(dir string, name string) bool {
	info, err := os.Stat(filepath.Join(dir, store.DatabaseFile(name)))
	return err == nil && !info.IsDir()
}

// filterEntries returns the entries of a kind.
//
// An empty kind keeps every entry.
func filterEntries(entries []registry.Entry, kind string) []registry.Entry {
	if kind == "" {
		return entries
	}
	filtered := make([]registry.Entry, 0, len(entries))
	for _, entry := range entries {
		if entry.Kind == kind {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

// sortedNames returns the names of a map, sorted.
func sortedNames[V any](values map[string]V) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// notFound builds the notfound error of a missing skill.
func notFound(kind string, name string) error {
	return errs.NotFound("no such %s: %s", kind, name)
}
