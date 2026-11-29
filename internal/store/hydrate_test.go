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

func TestMarkdownChunkingAndHydrationIgnoreFencedCodeComments(t *testing.T) {
	dir := t.TempDir()
	doc := "# Real Heading\n" +
		"```bash\n" +
		"# not a heading\n" +
		"echo hi\n" +
		"```\n" +
		"~~~python\n" +
		"## also not a heading\n" +
		"print(1)\n" +
		"~~~\n" +
		"## Second Real Heading\n" +
		"Body text.\n"
	hash, err := PutObject(dir, []byte(doc))
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	res := model.Resource{ID: "doc", Name: "doc.md", Kind: model.ResourceReference, MediaType: "text/markdown", Indexed: true, SHA256: hash}

	chunks := ChunkResource(res, []byte(doc))
	if len(chunks) != 2 {
		t.Fatalf("ChunkResource produced %d chunks, want 2: %+v", len(chunks), chunks)
	}
	if chunks[0].Section != "Real Heading" || chunks[1].Section != "Real Heading > Second Real Heading" {
		t.Fatalf("unexpected chunk sections: %q, %q", chunks[0].Section, chunks[1].Section)
	}

	sec, err := HydrateResource(dir, res, "", HydrateRequest{Section: "Real Heading", MaxBytes: 1024})
	if err != nil {
		t.Fatalf("HydrateResource(Real Heading): %v", err)
	}
	if !strings.Contains(sec.Content, "# not a heading") || !strings.Contains(sec.Content, "## also not a heading") {
		t.Fatalf("fenced comments should remain inside Real Heading section: %q", sec.Content)
	}
	if _, err := HydrateResource(dir, res, "", HydrateRequest{Section: "not a heading"}); !errors.Is(err, ErrSectionNotFound) {
		t.Fatalf("missing section err = %v, want ErrSectionNotFound", err)
	}
}

func TestHydrateSectionMatchesInlineBackticks(t *testing.T) {
	dir := t.TempDir()
	doc := "# Types\n## Generics, `any`, and Tags\nUse generics.\n"
	hash, err := PutObject(dir, []byte(doc))
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	res := model.Resource{ID: "types", Name: "types.md", Kind: model.ResourceReference, MediaType: "text/markdown", SHA256: hash}
	got, err := HydrateResource(dir, res, "", HydrateRequest{Section: "Generics, any, and Tags", MaxBytes: 256})
	if err != nil {
		t.Fatalf("HydrateResource backtick heading: %v", err)
	}
	if !strings.Contains(got.Content, "Use generics.") {
		t.Fatalf("content = %q, want 'Use generics.'", got.Content)
	}
}
