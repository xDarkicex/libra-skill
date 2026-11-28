package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
)

func setupHydrateFixture(t *testing.T) (string, model.Resource) {
	t.Helper()
	dir := t.TempDir()
	doc := "# Locks\nLine two.\n\n## Advisory\nAdvisory locks are fast.\nLine six.\n"
	hash, err := PutObject(dir, []byte(doc))
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	return dir, model.Resource{ID: "locks", Name: "locks.md", Kind: model.ResourceReference, SHA256: hash}
}

func TestHydrateMetadataPathAndContent(t *testing.T) {
	dir, res := setupHydrateFixture(t)

	meta, err := HydrateResource(dir, res, "", HydrateRequest{})
	if err != nil || meta.Mode != HydrateMetadata || meta.Content != "" {
		t.Fatalf("metadata mode = %+v, err=%v", meta, err)
	}
	pathRes, err := HydrateResource(dir, res, "", HydrateRequest{Mode: HydratePath})
	if err != nil || !strings.Contains(pathRes.Path, res.SHA256) {
		t.Fatalf("path mode = %+v, err=%v", pathRes, err)
	}
	contentRes, err := HydrateResource(dir, res, "", HydrateRequest{Mode: HydrateContent, MaxBytes: 12})
	if err != nil || len(contentRes.Content) > 12 || !contentRes.Truncated {
		t.Fatalf("content bounded = %+v, err=%v", contentRes, err)
	}
}

func TestHydrateRangeAndSection(t *testing.T) {
	dir, res := setupHydrateFixture(t)

	rangeRes, err := HydrateResource(dir, res, "", HydrateRequest{Lines: "1:2", MaxBytes: 100})
	if err != nil || rangeRes.Content != "# Locks\nLine two.\n" {
		t.Fatalf("line range = %+v, err=%v", rangeRes, err)
	}
	byteRes, err := HydrateResource(dir, res, "", HydrateRequest{Bytes: "0:7", MaxBytes: 100})
	if err != nil || byteRes.Content != "# Locks" {
		t.Fatalf("byte range = %+v, err=%v", byteRes, err)
	}
	secRes, err := HydrateResource(dir, res, "", HydrateRequest{Section: "Advisory", MaxBytes: 20})
	if err != nil || secRes.Section != "Locks > Advisory" || len(secRes.Content) > 20 || !secRes.Truncated {
		t.Fatalf("section mode = %+v, err=%v", secRes, err)
	}
}

func TestHydrateRejectsEscapingDraftSourcePaths(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("secret"), 0o644)
	_ = os.Symlink(outside, filepath.Join(dir, "escape-link"))

	res := model.Resource{ID: "r1", Name: "r1.txt", Kind: model.ResourceReference}
	for _, bad := range []string{outside, "../outside.txt", "escape-link"} {
		if _, err := HydrateResource(dir, res, bad, HydrateRequest{Mode: HydrateContent}); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("HydrateResource(%q) err = %v, want ErrPathEscape", bad, err)
		}
	}
}
