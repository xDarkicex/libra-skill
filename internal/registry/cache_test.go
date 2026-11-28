package registry

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xDarkicex/libra-skill/internal/model"
)

func TestCacheLoadOnAMissingRegistryIsEmpty(t *testing.T) {
	cache := NewCache(t.TempDir())
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded.Skills) != 0 {
		t.Fatalf("skills = %v, want none", loaded.Names())
	}
	if loaded.Version != RegistryVersion {
		t.Fatalf("version = %d, want %d", loaded.Version, RegistryVersion)
	}
}

func TestCacheSavesAndLoads(t *testing.T) {
	cache := NewCache(t.TempDir())
	registry := New()
	registry.Skills["db-migration-auditor"] = Entry{
		SkillID:           "01JQ8A",
		Name:              "db-migration-auditor",
		Kind:              "hybrid",
		Version:           "1.4.0",
		PublishedRevision: 4,
		PublishedLSN:      4821,
		Triggers:          model.TriggerSpec{Regex: []string{"(?i)audit.*migration"}},
	}
	if err := cache.Save(registry); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	entry, present := loaded.Skills["db-migration-auditor"]
	if !present {
		t.Fatalf("skills = %v, want the saved skill", loaded.Names())
	}
	if entry.Version != "1.4.0" || entry.PublishedLSN != 4821 {
		t.Fatalf("entry = %+v, want what was saved", entry)
	}
	if len(entry.Triggers.Regex) != 1 {
		t.Fatalf("triggers = %v, want what was saved", entry.Triggers)
	}
	if loaded.UpdatedAt == "" {
		t.Fatal("the saved registry carries no timestamp")
	}
}

func TestCacheUpdateChangesTheRegistryUnderTheLock(t *testing.T) {
	cache := NewCache(t.TempDir())
	err := cache.Update(func(registry *Registry) error {
		registry.Skills["new-skill"] = Entry{Name: "new-skill"}
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, present := loaded.Skills["new-skill"]; !present {
		t.Fatalf("skills = %v, want the added skill", loaded.Names())
	}
}

func TestCacheUpdateLeavesTheRegistryAloneWhenTheChangeFails(t *testing.T) {
	cache := NewCache(t.TempDir())
	if err := cache.Update(func(registry *Registry) error {
		registry.Skills["half-written"] = Entry{Name: "half-written"}
		return errTest
	}); err != errTest {
		t.Fatalf("update = %v, want the change's own error", err)
	}
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, present := loaded.Skills["half-written"]; present {
		t.Fatal("a failed change was written anyway")
	}
}

func TestCacheWritesTheRegistryAtomically(t *testing.T) {
	root := t.TempDir()
	cache := NewCache(root)
	if err := cache.Save(New()); err != nil {
		t.Fatalf("save: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read root: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != RegistryFile && entry.Name() != RegistryLockFile {
			t.Fatalf("root holds %q, want only the registry and its lock", entry.Name())
		}
	}
}

func TestLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.lock")
	first, err := Acquire(path, time.Second)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := Acquire(path, 100*time.Millisecond); err == nil {
		t.Fatal("a second lock was taken while the first was held")
	}
	if err := first.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	second, err := Acquire(path, time.Second)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	if err := second.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestLockTimesOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.lock")
	held, err := Acquire(path, time.Second)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer held.Release()

	_, err = Acquire(path, 50*time.Millisecond)
	if err == nil {
		t.Fatal("a lock was taken while another was held")
	}
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("error = %v, want a lock timeout", err)
	}
}

func TestRootsListTheSkillDirectories(t *testing.T) {
	global := t.TempDir()
	skills := SkillsDirPath(global)
	for _, name := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(skills, name), 0o755); err != nil {
			t.Fatalf("create skill directory: %v", err)
		}
	}
	roots := NewRoots(global, "")
	directories, err := roots.Skills()
	if err != nil {
		t.Fatalf("skills: %v", err)
	}
	if len(directories) != 2 {
		t.Fatalf("directories = %v, want the two skills", directories)
	}
}

func TestRootsShadowTheGlobalSkills(t *testing.T) {
	global := t.TempDir()
	if err := os.MkdirAll(filepath.Join(SkillsDirPath(global), "alpha"), 0o755); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	project := t.TempDir()
	overlay := OverlaySkillsDir(project)
	if err := os.MkdirAll(filepath.Join(overlay, "alpha"), 0o755); err != nil {
		t.Fatalf("create overlay skill: %v", err)
	}

	roots := NewRoots(global, project)
	directory, found := roots.SkillDir("alpha")
	if !found {
		t.Fatal("the overlay's skill was not found")
	}
	if directory != filepath.Join(overlay, "alpha") {
		t.Fatalf("directory = %q, want the overlay's", directory)
	}
	directories, err := roots.Skills()
	if err != nil {
		t.Fatalf("skills: %v", err)
	}
	if len(directories) != 1 {
		t.Fatalf("directories = %v, want the shadowed skill once", directories)
	}
}

func TestRootsIgnoreADirectoryWithoutAnOverlay(t *testing.T) {
	global := t.TempDir()
	project := t.TempDir()
	roots := NewRoots(global, project)
	if roots.Project != "" {
		t.Fatalf("project = %q, want no overlay", roots.Project)
	}
}

// errTest is the error a failing change returns.
var errTest = errTestError{}

type errTestError struct{}

func (errTestError) Error() string { return "the change failed" }
