package registry

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
)

// TestPropertyValidSkillNamesStayInsideTheSkillsDirectory checks that a
// skill's directory is inside the skills directory whenever its name is one
// the store will accept.
//
// The name becomes a directory name, so a name that could point elsewhere
// would let a caller write outside the storage root.
func TestPropertyValidSkillNamesStayInsideTheSkillsDirectory(t *testing.T) {
	property := func(root string, name string) bool {
		if !ValidSkillName(name) {
			return true
		}
		skills := SkillsDirPath(root)
		directory := SkillDirPath(root, name)
		return strings.HasPrefix(directory, skills+string(filepath.Separator))
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyValidSkillNamesCannotEscape checks that every name the store
// accepts is a plain directory name.
//
// A name with a separator, or one that reads as the parent directory, could
// take a skill's files outside the storage root.
func TestPropertyValidSkillNamesCannotEscape(t *testing.T) {
	property := func(name string) bool {
		if !ValidSkillName(name) {
			return true
		}
		return !strings.ContainsAny(name, `/\`) && name != "." && name != ".."
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyInvalidSkillNamesAreRejected checks that the names that could
// escape the skills directory are the names the store refuses.
func TestPropertyInvalidSkillNamesAreRejected(t *testing.T) {
	property := func(name string) bool {
		escapes := name == "" || name == "." || name == ".." ||
			strings.ContainsAny(name, `/\`)
		if escapes {
			return !ValidSkillName(name)
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyPathsStayInsideTheRoot checks that the storage layout's paths
// are all inside the root they belong to.
func TestPropertyPathsStayInsideTheRoot(t *testing.T) {
	property := func(root string) bool {
		paths := []string{
			RegistryPath(root),
			RegistryLockPath(root),
			TrustPath(root),
			TrustLockPath(root),
			SessionsDirPath(root),
			ScratchDirPath(root),
			SkillsDirPath(root),
		}
		for _, path := range paths {
			if !strings.HasPrefix(path, root) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyResolveRootIsAbsolute checks that a resolved root is always an
// absolute path, whatever the caller asked for.
func TestPropertyResolveRootIsAbsolute(t *testing.T) {
	t.Setenv(EnvRoot, filepath.Join(t.TempDir(), "from-env"))
	property := func(explicit string) bool {
		root, err := ResolveRoot(explicit)
		if err != nil {
			return false
		}
		return filepath.IsAbs(root)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyResolveRootPrefersTheExplicitValue checks that an explicit
// root is the root that is used, and that it is the same path every time.
func TestPropertyResolveRootPrefersTheExplicitValue(t *testing.T) {
	t.Setenv(EnvRoot, filepath.Join(t.TempDir(), "from-env"))
	property := func(explicit string) bool {
		first, err := ResolveRoot(explicit)
		if err != nil {
			return false
		}
		second, err := ResolveRoot(explicit)
		if err != nil {
			return false
		}
		if first != second {
			return false
		}
		if explicit == "" {
			return first != ""
		}
		want, err := filepath.Abs(explicit)
		if err != nil {
			return false
		}
		return first == want
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}
