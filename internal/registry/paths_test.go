package registry

import (
	"os"
	"path/filepath"
	"testing"
)

// osUserHomeDir returns the home directory the way the resolver sees it.
func osUserHomeDir(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("home directory: %v", err)
	}
	return home
}

func TestResolveRootPrefersTheExplicitValue(t *testing.T) {
	t.Setenv(EnvRoot, filepath.Join(t.TempDir(), "from-env"))
	explicit := filepath.Join(t.TempDir(), "explicit")

	root, err := ResolveRoot(explicit)
	if err != nil {
		t.Fatalf("ResolveRoot: %v", err)
	}
	if root != explicit {
		t.Fatalf("root = %q, want %q", root, explicit)
	}
}

func TestResolveRootFallsBackToTheEnvironment(t *testing.T) {
	fromEnv := filepath.Join(t.TempDir(), "from-env")
	t.Setenv(EnvRoot, fromEnv)

	root, err := ResolveRoot("")
	if err != nil {
		t.Fatalf("ResolveRoot: %v", err)
	}
	if root != fromEnv {
		t.Fatalf("root = %q, want %q", root, fromEnv)
	}
}

func TestResolveRootFallsBackToTheHomeDirectory(t *testing.T) {
	t.Setenv(EnvRoot, "")
	t.Setenv("HOME", t.TempDir())

	root, err := ResolveRoot("")
	if err != nil {
		t.Fatalf("ResolveRoot: %v", err)
	}
	want := filepath.Join(osUserHomeDir(t), DirName)
	if root != want {
		t.Fatalf("root = %q, want %q", root, want)
	}
}

func TestResolveRootMakesThePathAbsolute(t *testing.T) {
	root, err := ResolveRoot("relative-root")
	if err != nil {
		t.Fatalf("ResolveRoot: %v", err)
	}
	if !filepath.IsAbs(root) {
		t.Fatalf("root = %q, want an absolute path", root)
	}
}

func TestPathHelpers(t *testing.T) {
	root := filepath.Join("/tmp", "libra-skill-root")
	cases := []struct {
		name string
		got  string
		want string
	}{
		{name: "registry", got: RegistryPath(root), want: filepath.Join(root, "registry.json")},
		{name: "registry lock", got: RegistryLockPath(root), want: filepath.Join(root, "registry.lock")},
		{name: "trust", got: TrustPath(root), want: filepath.Join(root, "trust.json")},
		{name: "trust lock", got: TrustLockPath(root), want: filepath.Join(root, "trust.lock")},
		{name: "sessions", got: SessionsDirPath(root), want: filepath.Join(root, "sessions")},
		{name: "scratch", got: ScratchDirPath(root), want: filepath.Join(root, "scratch")},
		{name: "skills", got: SkillsDirPath(root), want: filepath.Join(root, "skills")},
		{name: "skill", got: SkillDirPath(root, "db-audit"), want: filepath.Join(root, "skills", "db-audit")},
		{name: "database", got: SkillDirName("db-audit"), want: "db-audit.libravdb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("path = %q, want %q", tc.got, tc.want)
			}
		})
	}
}

func TestOverlaySkillsDir(t *testing.T) {
	got := OverlaySkillsDir(filepath.Join("/tmp", "project"))
	want := filepath.Join("/tmp", "project", ".libra-skill", "skills")
	if got != want {
		t.Fatalf("overlay = %q, want %q", got, want)
	}
}
