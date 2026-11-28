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
// A project overlay at <project>/.libra-skill/skills/ shadows the global root
// for a same-named skill.
//
// The registry itself is a derived cache: the skill's .libravdb is
// authoritative, and the cache may be deleted and rebuilt at any time.
package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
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
