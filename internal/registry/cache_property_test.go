package registry

import (
	"testing"
	"testing/quick"
)

// TestPropertyTheRegistryRoundTrips checks that what is saved is what is
// loaded.
//
// The cache is written by one command and read by another, so the two must
// agree about every field they share.
func TestPropertyTheRegistryRoundTrips(t *testing.T) {
	property := func(name string, revision int64, version string, description string) bool {
		cache := NewCache(t.TempDir())
		written := New()
		written.Skills[name] = Entry{
			Name:              name,
			PublishedRevision: revision,
			Version:           version,
			Description:       description,
		}
		if err := cache.Save(written); err != nil {
			return false
		}
		loaded, err := cache.Load()
		if err != nil {
			return false
		}
		entry, present := loaded.Skills[name]
		if !present {
			return false
		}
		return entry.PublishedRevision == revision &&
			entry.Version == version &&
			entry.Description == description
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyAnUpdateKeepsTheOtherEntries checks that a change to the
// cache leaves the entries it did not touch alone.
//
// Two commands may change the cache at once, and the lock makes them take
// turns; the turn that changes one entry must not lose the others.
func TestPropertyAnUpdateKeepsTheOtherEntries(t *testing.T) {
	property := func(kept string, added string) bool {
		cache := NewCache(t.TempDir())
		written := New()
		written.Skills[kept] = Entry{Name: kept}
		if err := cache.Save(written); err != nil {
			return false
		}
		err := cache.Update(func(registry *Registry) error {
			registry.Skills[added] = Entry{Name: added}
			return nil
		})
		if err != nil {
			return false
		}
		loaded, err := cache.Load()
		if err != nil {
			return false
		}
		_, keptPresent := loaded.Skills[kept]
		_, addedPresent := loaded.Skills[added]
		return keptPresent && addedPresent
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatal(err)
	}
}
