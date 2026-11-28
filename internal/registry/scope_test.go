package registry

import (
	"errors"
	"testing"
)

func TestUpdateIfRefusesAStaleBase(t *testing.T) {
	cache := NewCache(t.TempDir())
	base, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// Another command writes the cache in between.
	if err := cache.Update(func(registry *Registry) error {
		registry.Skills["written-by-someone-else"] = Entry{Name: "written-by-someone-else"}
		return nil
	}); err != nil {
		t.Fatalf("update: %v", err)
	}

	err = cache.UpdateIf(base, func(registry *Registry) error {
		registry.Skills["mine"] = Entry{Name: "mine"}
		return nil
	})
	if !errors.Is(err, ErrRegistryConflict) {
		t.Fatalf("update = %v, want a conflict", err)
	}
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, present := loaded.Skills["mine"]; present {
		t.Fatal("a stale change was written over a newer registry")
	}
	if _, present := loaded.Skills["written-by-someone-else"]; !present {
		t.Fatal("the other command's change was lost")
	}
}

func TestUpdateIfWritesWhenTheBaseStillHolds(t *testing.T) {
	cache := NewCache(t.TempDir())
	base, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	err = cache.UpdateIf(base, func(registry *Registry) error {
		registry.Skills["mine"] = Entry{Name: "mine"}
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, present := loaded.Skills["mine"]; !present {
		t.Fatal("the change was not written")
	}
}

func TestVisibleEntriesHidesAnotherProjectsSkills(t *testing.T) {
	registry := New()
	registry.Skills["global-skill"] = Entry{Name: "global-skill", Path: "/root/skills/global-skill"}
	registry.Projects = map[string]map[string]Entry{
		"/project-a/.libra-skill/skills": {
			"project-skill": {Name: "project-skill", Path: "/project-a/.libra-skill/skills/project-skill"},
		},
	}

	visible := registry.VisibleEntries("/project-b/.libra-skill/skills")
	if len(visible) != 1 || visible[0].Name != "global-skill" {
		t.Fatalf("visible = %v, want only the global skill", visible)
	}
}

func TestVisibleEntriesShowsTheCallersProject(t *testing.T) {
	registry := New()
	registry.Skills["global-skill"] = Entry{Name: "global-skill", Path: "/root/skills/global-skill"}
	registry.Projects = map[string]map[string]Entry{
		"/project-a/.libra-skill/skills": {
			"project-skill": {Name: "project-skill", Path: "/project-a/.libra-skill/skills/project-skill"},
		},
	}

	visible := registry.VisibleEntries("/project-a/.libra-skill/skills")
	if len(visible) != 2 {
		t.Fatalf("visible = %v, want both skills", visible)
	}
}

func TestVisibleEntriesLetsTheProjectShadowTheGlobalRoot(t *testing.T) {
	registry := New()
	registry.Skills["shared"] = Entry{Name: "shared", Path: "/root/skills/shared", Version: "1.0.0"}
	registry.Projects = map[string]map[string]Entry{
		"/project-a/.libra-skill/skills": {
			"shared": {Name: "shared", Path: "/project-a/.libra-skill/skills/shared", Version: "2.0.0"},
		},
	}

	visible := registry.VisibleEntries("/project-a/.libra-skill/skills")
	if len(visible) != 1 {
		t.Fatalf("visible = %v, want the project's copy only", visible)
	}
	if visible[0].Version != "2.0.0" {
		t.Fatalf("version = %q, want the project's copy", visible[0].Version)
	}

	elsewhere := registry.VisibleEntries("")
	if len(elsewhere) != 1 || elsewhere[0].Version != "1.0.0" {
		t.Fatalf("visible = %v, want the global copy", elsewhere)
	}
}

func TestUpdateIfDetectsConcurrentProjectOverlayChange(t *testing.T) {
	root := t.TempDir()
	cache := NewCache(root)

	base, err := cache.Load()
	if err != nil {
		t.Fatalf("load base: %v", err)
	}
	err = cache.Update(func(r *Registry) error {
		r.Projects = map[string]map[string]Entry{
			"/project-a/.libra-skill/skills": {
				"local-skill": {Name: "local-skill", Version: "1.0.0"},
			},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("concurrent project update: %v", err)
	}

	err = cache.UpdateIf(base, func(r *Registry) error {
		r.Skills["global"] = Entry{Name: "global"}
		return nil
	})
	if !errors.Is(err, ErrRegistryConflict) {
		t.Fatalf("UpdateIf err = %v, want ErrRegistryConflict", err)
	}
}
