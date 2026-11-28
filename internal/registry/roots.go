package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Roots are the places a skill may live.
//
// The global root holds every published skill. A project overlay holds the
// skills of one project and shadows the global root for a same-named skill.
type Roots struct {
	// Global is the storage root.
	Global string
	// Project is the project overlay's skills directory. It is empty when
	// the command runs outside a project.
	Project string
}

// NewRoots returns the roots of a storage root and a project directory.
//
// The project overlay is used only when the project actually has one, so
// that a directory which merely exists does not shadow the global skills.
func NewRoots(global string, project string) Roots {
	roots := Roots{Global: global}
	if project == "" {
		return roots
	}
	overlay := OverlaySkillsDir(project)
	if info, err := os.Stat(overlay); err == nil && info.IsDir() {
		roots.Project = overlay
	}
	return roots
}

// SkillDir returns the directory of a named skill.
//
// The project overlay shadows the global root: a skill of the same name in
// the project is the one that is found.
func (r Roots) SkillDir(name string) (string, bool) {
	if !ValidSkillName(name) {
		return "", false
	}
	if r.Project != "" {
		candidate := filepath.Join(r.Project, name)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, true
		}
	}
	candidate := SkillDirPath(r.Global, name)
	if info, err := os.Stat(candidate); err == nil && info.IsDir() {
		return candidate, true
	}
	return "", false
}

// Skills lists the skill directories of every root.
//
// The overlay shadows the global root: a name that appears in both is
// listed once, at the overlay's path.
func (r Roots) Skills() ([]string, error) {
	seen := map[string]bool{}
	directories := make([]string, 0)
	for _, root := range r.skillsRoots() {
		found, err := SkillDirs(root)
		if err != nil {
			return nil, err
		}
		for _, dir := range found {
			name := filepath.Base(dir)
			if seen[name] {
				continue
			}
			seen[name] = true
			directories = append(directories, dir)
		}
	}
	sort.Strings(directories)
	return directories, nil
}

// skillsRoots returns the skills directories of every root.
//
// The project overlay is already a skills directory; the global root is not.
func (r Roots) skillsRoots() []string {
	roots := make([]string, 0, 2)
	if r.Project != "" {
		roots = append(roots, r.Project)
	}
	if r.Global != "" {
		roots = append(roots, SkillsDirPath(r.Global))
	}
	return roots
}

// SkillDirs lists the skill directories of one skills directory.
//
// The directories that are not skill directories — a file, a name that could
// point elsewhere — are left out.
func SkillDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	directories := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !ValidSkillName(name) {
			continue
		}
		directories = append(directories, filepath.Join(root, name))
	}
	return directories, nil
}
