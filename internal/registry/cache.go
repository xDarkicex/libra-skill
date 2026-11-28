package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// LockTimeout is how long a command waits for a lock before giving up.
//
// A lock that is held for longer than this is held by something that is not
// making progress, and the taxonomy calls that unreachable.
const LockTimeout = 5 * time.Second

// Cache is the registry file and the lock that guards it.
type Cache struct {
	// Path is the registry file.
	Path string
	// LockPath is the file whose lock guards the registry.
	LockPath string
}

// NewCache returns the cache of the storage root.
func NewCache(root string) *Cache {
	return &Cache{
		Path:     RegistryPath(root),
		LockPath: RegistryLockPath(root),
	}
}

// Load reads the registry.
//
// A registry that does not exist is an empty one: the file is a cache, and a
// cache that has never been written says nothing about the skills on disk.
func (c *Cache) Load() (*Registry, error) {
	raw, err := os.ReadFile(c.Path)
	if errors.Is(err, os.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
	}
	registry := New()
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, registry); err != nil {
			return nil, fmt.Errorf("parse registry: %w", err)
		}
	}
	if registry.Skills == nil {
		registry.Skills = map[string]Entry{}
	}
	if registry.Version == 0 {
		registry.Version = RegistryVersion
	}
	return registry, nil
}

// Save writes the registry.
//
// The write is atomic: the file is written to a temporary name in the same
// directory, flushed, and renamed over the old one. A reader therefore sees
// either the old registry or the new one, never half of either.
func (c *Cache) Save(registry *Registry) error {
	registry.Version = RegistryVersion
	registry.UpdatedAt = nowStamp()
	if registry.Skills == nil {
		registry.Skills = map[string]Entry{}
	}
	encoded, err := marshalIndent(registry)
	if err != nil {
		return fmt.Errorf("encode registry: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
		return fmt.Errorf("create storage root: %w", err)
	}
	return writeFileAtomic(c.Path, encoded)
}

// Update reads the registry, changes it, and writes it back under the lock.
//
// The whole cycle happens under one exclusive lock, so two commands that
// change the registry at the same time cannot lose each other's work.
func (c *Cache) Update(change func(*Registry) error) error {
	lock, err := Acquire(c.LockPath, LockTimeout)
	if err != nil {
		return err
	}
	defer lock.Release()

	registry, err := c.Load()
	if err != nil {
		return err
	}
	if err := change(registry); err != nil {
		return err
	}
	return c.Save(registry)
}

// writeFileAtomic writes bytes to path through a temporary file.
//
// The temporary file is in the same directory, so the rename that replaces
// the target is atomic: it never crosses a file system boundary.
func writeFileAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	temporary, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	name := temporary.Name()
	defer os.Remove(name)

	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("flush temporary file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return syncDir(dir)
}

// syncDir flushes a directory so that a rename inside it survives a crash.
func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer handle.Close()
	if err := handle.Sync(); err != nil {
		return fmt.Errorf("flush %s: %w", dir, err)
	}
	return nil
}
