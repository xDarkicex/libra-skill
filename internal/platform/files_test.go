package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageLocks(t *testing.T) {
	root := t.TempDir()
	a, b := openTestStorage(t, root), openTestStorage(t, root)
	var err error
	if err = TryLock(a, false); err != nil {
		t.Fatal(err)
	}
	if err = TryLock(b, false); err != nil {
		t.Fatal(err)
	}
	if err = Unlock(b); err != nil {
		t.Fatal(err)
	}
	if TryLock(b, true) == nil {
		t.Fatal("writer entered during read")
	}
	if err = Unlock(a); err != nil {
		t.Fatal(err)
	}
	if err = TryLock(b, true); err != nil {
		t.Fatal(err)
	}
	if TryLock(a, false) == nil {
		t.Fatal("reader entered during write")
	}
}
func TestReplace(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "source"), filepath.Join(root, "target")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte(p), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Replace(a, b); err != nil {
		t.Fatal(err)
	}
	if Replace(a, b) == nil {
		t.Fatal("missing source accepted")
	}
	if data, err := os.ReadFile(b); err != nil || string(data) != a {
		t.Fatal("unexpected replacement", err)
	}
}

func openTestStorage(t *testing.T, root string) *os.File {
	t.Helper()
	f, err := OpenStorage(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
