package gosource

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/testutil"
)

func TestTreeSnapshot(t *testing.T) {
	root := snapshotFixture(t)
	names, digest, err := TreeSnapshot(root)
	wantNames := []string{"a/p.go", "z.go"}
	wantDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(`["a/p.go","z.go"]`)))
	if err != nil || !slices.Equal(names, wantNames) || digest != wantDigest {
		t.Fatalf("snapshot %s %v %v, want %s %v", digest, names, err, wantDigest, wantNames)
	}
	for _, name := range []string{"linked", "absent", "z.go"} {
		if _, _, err := TreeSnapshot(filepath.Join(root, name)); err == nil {
			t.Errorf("expected %q to fail", name)
		}
	}
}

func snapshotFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"z.go", "a/p.go", "a/readme", "_scratch/z.go", ".git/x.go", "vendor/x.go", "testdata/x.go"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("link fixture", func(t *testing.T) {
		if err := testutil.Symlink(t, filepath.Join(root, "a"), filepath.Join(root, "linked")); err != nil {
			t.Fatal(err)
		}
	})
	return root
}
