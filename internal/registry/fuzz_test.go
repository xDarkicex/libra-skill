package registry

import (
	"path/filepath"
	"strings"
	"testing"
)

// FuzzResolveRoot checks that any path a caller passes resolves to an
// absolute path, or fails cleanly.
func FuzzResolveRoot(f *testing.F) {
	f.Add("/tmp/libra-skill")
	f.Add("")
	f.Add("relative/path")
	f.Add("../escape")
	f.Add(".")

	f.Fuzz(func(t *testing.T, explicit string) {
		root, err := ResolveRoot(explicit)
		if err != nil {
			return
		}
		if !filepath.IsAbs(root) {
			t.Fatalf("root = %q, want an absolute path", root)
		}
		if filepath.Clean(root) != root {
			t.Fatalf("root = %q, want a cleaned path", root)
		}
	})
}

// FuzzSkillName checks that a skill's name can never point outside the
// skills directory.
//
// The name becomes a directory name, so this is the property that keeps a
// skill's files inside the storage root.
func FuzzSkillName(f *testing.F) {
	f.Add("db-audit")
	f.Add("../escape")
	f.Add("a/b")
	f.Add("")
	f.Add("..")

	f.Fuzz(func(t *testing.T, name string) {
		if !ValidSkillName(name) {
			return
		}
		skills := SkillsDirPath("/tmp/libra-skill")
		directory := SkillDirPath("/tmp/libra-skill", name)
		if !strings.HasPrefix(directory, skills+string(filepath.Separator)) {
			t.Fatalf("directory = %q, want it inside %q", directory, skills)
		}
	})
}
