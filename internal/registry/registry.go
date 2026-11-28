// Package registry owns libra-skill's storage layout and its routing cache.
//
// The layout it names is the one SPEC.md fixes (§3.3):
//
//	<root>/
//	  registry.json            derived routing cache, published skills only
//	  registry.lock            flock guarding registry.json read-modify-write
//	  trust.json               global script trust approvals
//	  trust.lock               flock guarding trust.json read-modify-write
//	  sessions/<id>.json       durable session state
//	  sessions/<id>.lock       per-session flock
//	  scratch/<id>/            per-session scratch directory
//	  skills/<name>/           one self-contained skill directory
//
// A project overlay at <project>/.libra-skill/skills/ shadows the global
// root for a same-named skill.
//
// The registry itself is a derived cache: the skill's .libravdb is
// authoritative, and the cache may be deleted and rebuilt at any time.
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// The names of the files and directories in the storage layout.
const (
	// DirName is the storage directory created under the user's home.
	DirName = ".libra-skill"
	// EnvRoot names the environment variable that overrides the storage
	// root.
	EnvRoot = "LIBRA_SKILL_ROOT"
	// OverlayDirName is the storage directory a project overlay uses.
	OverlayDirName = ".libra-skill"

	// RegistryFile is the derived routing cache.
	RegistryFile = "registry.json"
	// RegistryLockFile guards the routing cache.
	RegistryLockFile = "registry.lock"
	// TrustFile holds the global script trust approvals.
	TrustFile = "trust.json"
	// TrustLockFile guards the trust file.
	TrustLockFile = "trust.lock"
	// SessionsDir holds durable session state.
	SessionsDir = "sessions"
	// ScratchDir holds per-session scratch directories.
	ScratchDir = "scratch"
	// SkillsDir holds skill directories.
	SkillsDir = "skills"
)

// RegistryVersion is the version of the registry file's format.
const RegistryVersion = 1

// ErrRegistryMissing is returned when the registry file does not exist.
//
// The registry is a cache: a missing one is an empty one, not an error.
var ErrRegistryMissing = errors.New("registry is not initialized")

// ErrLockTimeout is returned when a lock cannot be taken in time.
//
// The lock is held by something that is not making progress.
var ErrLockTimeout = errors.New("lock is held by another process")

// ErrRegistryConflict is returned when the registry changed while a caller
// was building its change.
//
// The caller read the registry, built a change from it, and found that
// another command had written a newer one. It can read the registry again
// and try once more.
var ErrRegistryConflict = errors.New("the registry changed while it was being read")

// Registry is the derived routing cache.
//
// It holds published skills only. A draft is never visible here.
//
// The global skills are in Skills. The skills of a project overlay are in
// Projects, under the overlay's path: a project skill is only ever visible
// in its own project, so indexing one project cannot leak it into another.
type Registry struct {
	Version   int              `json:"version"`
	UpdatedAt string           `json:"updated_at"`
	Skills    map[string]Entry `json:"skills"`
	// Projects holds the skills of project overlays, keyed by the
	// overlay's path.
	Projects map[string]map[string]Entry `json:"projects,omitempty"`
}

// Entry is one skill's routing metadata.
//
// The fields mirror the published package record so that a caller can route
// a request without opening the skill's database.
type Entry struct {
	SkillID           string            `json:"skill_id"`
	DBID              string            `json:"db_id"`
	Name              string            `json:"name"`
	DisplayName       string            `json:"display_name"`
	Kind              string            `json:"kind"`
	Path              string            `json:"path"`
	Version           string            `json:"version"`
	PublishedRevision int64             `json:"published_revision"`
	PublishedLSN      uint64            `json:"published_lsn"`
	Description       string            `json:"description"`
	Triggers          model.TriggerSpec `json:"triggers"`
	Mode              string            `json:"mode"`
	MaxSteps          int               `json:"max_steps"`
	Dependencies      []Dependency      `json:"dependencies"`
	ContentHash       string            `json:"content_hash"`
	PublishedAt       string            `json:"published_at"`
}

// Dependency is one cross-skill relationship as the registry records it.
type Dependency struct {
	Target     string `json:"target"`
	Kind       string `json:"kind"`
	Constraint string `json:"constraint"`
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{
		Version: RegistryVersion,
		Skills:  map[string]Entry{},
	}
}

// Names returns the names of the published skills, sorted.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.Skills))
	for name := range r.Skills {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Entries returns the published skills of the global root, sorted by name.
func (r *Registry) Entries() []Entry {
	entries := make([]Entry, 0, len(r.Skills))
	for _, name := range r.Names() {
		entries = append(entries, r.Skills[name])
	}
	return entries
}

// VisibleEntries returns the skills a caller may see.
//
// The project overlay shadows the global root: a skill of the same name in
// the project is the one that is listed. A project that is not the
// caller's own contributes nothing, so indexing one project never exposes
// its skills to another.
func (r *Registry) VisibleEntries(projectOverlay string) []Entry {
	visible := r.Entries()
	if projectOverlay == "" {
		return visible
	}
	project, present := r.Projects[projectOverlay]
	if !present {
		return visible
	}
	shadowed := make(map[string]bool, len(project))
	for name := range project {
		shadowed[name] = true
	}
	merged := make([]Entry, 0, len(visible)+len(project))
	for _, entry := range visible {
		if shadowed[entry.Name] {
			continue
		}
		merged = append(merged, entry)
	}
	for _, name := range entryNames(project) {
		merged = append(merged, project[name])
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Name < merged[j].Name })
	return merged
}

// entryNames returns the names of a map of entries, sorted.
func entryNames(entries map[string]Entry) []string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ResolveRoot returns the storage root.
//
// The explicit value wins, then the environment, then the user's home. The
// root is not created here: a command that only reads the registry should
// not leave a storage directory behind it.
func ResolveRoot(explicit string) (string, error) {
	if explicit != "" {
		return absolute(explicit)
	}
	if fromEnv := os.Getenv(EnvRoot); fromEnv != "" {
		return absolute(fromEnv)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, DirName), nil
}

// RegistryPath returns the path of the routing cache under root.
func RegistryPath(root string) string { return filepath.Join(root, RegistryFile) }

// RegistryLockPath returns the path of the routing cache's lock under root.
func RegistryLockPath(root string) string { return filepath.Join(root, RegistryLockFile) }

// TrustPath returns the path of the trust file under root.
func TrustPath(root string) string { return filepath.Join(root, TrustFile) }

// TrustLockPath returns the path of the trust file's lock under root.
func TrustLockPath(root string) string { return filepath.Join(root, TrustLockFile) }

// SessionsDirPath returns the path of the sessions directory under root.
func SessionsDirPath(root string) string { return filepath.Join(root, SessionsDir) }

// ScratchDirPath returns the path of the scratch directory under root.
func ScratchDirPath(root string) string { return filepath.Join(root, ScratchDir) }

// SkillsDirPath returns the path of the skills directory under root.
func SkillsDirPath(root string) string { return filepath.Join(root, SkillsDir) }

// SkillDirPath returns the path of one skill's directory under root.
func SkillDirPath(root, name string) string {
	return filepath.Join(SkillsDirPath(root), name)
}

// OverlaySkillsDir returns the path of the skills directory in a project
// overlay rooted at project.
func OverlaySkillsDir(project string) string {
	return filepath.Join(project, OverlayDirName, SkillsDir)
}

// SkillDirName returns the file name of a skill's database inside its
// directory.
func SkillDirName(name string) string { return name + ".libravdb" }

// ValidSkillName reports whether a name may be used as a skill's name.
//
// A skill's name becomes a directory name inside the skills directory, so
// it must not be able to point anywhere else: no separators, no traversal,
// and nothing that a file system would read as a different name.
func ValidSkillName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if !isNameRune(r) {
			return false
		}
	}
	return true
}

// nameRunes are the characters a skill's name may contain.
const nameRunes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_."

// isNameRune reports whether a rune may appear in a skill's name.
func isNameRune(r rune) bool {
	return r < utf8.RuneSelf && strings.ContainsRune(nameRunes, r)
}

// absolute returns the cleaned absolute form of path.
func absolute(path string) (string, error) {
	resolved, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", path, err)
	}
	return filepath.Clean(resolved), nil
}

// nowStamp returns the current time in the format the registry uses.
func nowStamp() string { return time.Now().UTC().Format(time.RFC3339) }

// marshalIndent renders a value as the pretty JSON the registry uses.
func marshalIndent(value any) ([]byte, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
