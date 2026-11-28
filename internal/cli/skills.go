package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// cache returns the registry cache for the resolved options, honoring
// --registry when set.
func (o *options) cache() *registry.Cache {
	if o.paths.registry != "" {
		return registry.NewCacheAt(o.paths.registry)
	}
	return registry.NewCache(o.paths.root)
}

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
	store, err := store.OpenExisting(ctx, dir, name)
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
// The global root's skills go in the global section; the project overlay's
// skills go in that project's own section, so a project skill is only ever
// visible in its project.
//
// A skill directory without a database, or with a database that holds no
// published revision, is a draft: it is not in the cache.
func rebuildRegistry(ctx context.Context, roots registry.Roots) (*registry.Registry, error) {
	rebuilt := registry.New()
	global, err := readSkills(ctx, registry.SkillsDirPath(roots.Global))
	if err != nil {
		return nil, err
	}
	rebuilt.Skills = global
	if roots.Project != "" {
		project, err := readSkills(ctx, roots.Project)
		if err != nil {
			return nil, err
		}
		rebuilt.Projects = map[string]map[string]registry.Entry{roots.Project: project}
	}
	return rebuilt, nil
}

// readSkills reads the published skills of one skills directory.
func readSkills(ctx context.Context, skillsDir string) (map[string]registry.Entry, error) {
	directories, err := registry.SkillDirs(skillsDir)
	if err != nil {
		return nil, err
	}
	entries := map[string]registry.Entry{}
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
		entries[name] = entry
	}
	return entries, nil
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
