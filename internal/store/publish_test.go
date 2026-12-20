package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/testutil"
)

func mustCreateDraft(t *testing.T, dir string, name string, opts CreateOptions) *model.Draft {
	t.Helper()
	d, err := CreateDraft(dir, name, opts)
	if err != nil {
		t.Fatalf("CreateDraft(%s): %v", name, err)
	}
	return d
}

func mustUpdateDraft(t *testing.T, dir string, fn func(*model.Draft) error) *model.Draft {
	t.Helper()
	d, err := UpdateDraft(dir, fn)
	if err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	return d
}

func mustPublish(t *testing.T, dir string, cache *registry.Cache, opts PublishOptions) *PublishResult {
	t.Helper()
	res, err := Publish(context.Background(), dir, cache, "", opts)
	if err != nil {
		t.Fatalf("Publish(base=%d): %v", opts.ExpectedBase, err)
	}
	return res
}

func TestDraftCreateAndUpdate(t *testing.T) {
	dir := registry.SkillDirPath(t.TempDir(), "alpha")
	created := mustCreateDraft(t, dir, "alpha", CreateOptions{
		Kind:        model.SkillKnowledge,
		Description: "Initial description",
	})
	if created.DraftRev != 1 {
		t.Fatalf("DraftRev = %d, want 1", created.DraftRev)
	}
	if created.Skill.SkillID == "" || created.Skill.DBID == "" {
		t.Fatalf("missing generated IDs: %+v", created.Skill)
	}
	if _, err := CreateDraft(dir, "alpha", CreateOptions{}); !errors.Is(err, ErrSkillExists) {
		t.Fatalf("duplicate CreateDraft err = %v, want ErrSkillExists", err)
	}
	updated := mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Skill.Description = "Updated description"
		return nil
	})
	if updated.DraftRev != 2 || updated.Skill.Description != "Updated description" {
		t.Fatalf("unexpected updated draft: %+v", updated)
	}
}

func TestDraftCloneAssignsFreshIdentity(t *testing.T) {
	root := t.TempDir()
	srcDir := registry.SkillDirPath(root, "alpha")
	created := mustCreateDraft(t, srcDir, "alpha", CreateOptions{
		Kind:        model.SkillKnowledge,
		Description: "Source",
	})
	cloned, err := CloneDraft(srcDir, registry.SkillDirPath(root, "beta"), "beta")
	if err != nil {
		t.Fatalf("CloneDraft: %v", err)
	}
	if cloned.Skill.SkillID == created.Skill.SkillID || cloned.Skill.DBID == created.Skill.DBID {
		t.Fatal("cloned skill must receive fresh SkillID and DBID")
	}
	if cloned.BaseRevision != 0 || cloned.Skill.Name != "beta" {
		t.Fatalf("unexpected cloned metadata: %+v", cloned.Skill)
	}
}

func TestObjectStorePutGetAndChunkResource(t *testing.T) {
	dir := t.TempDir()
	content := []byte("# Intro\nHello world\n\n## Details\nMore details here.\n")

	hash, err := PutObject(dir, content)
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	got, err := GetObject(dir, hash)
	if err != nil || string(got) != string(content) {
		t.Fatalf("GetObject = %q, %v", got, err)
	}
	if _, err := ObjectPath(dir, "../escape"); !errors.Is(err, ErrInvalidHash) {
		t.Fatalf("bad hash err = %v, want ErrInvalidHash", err)
	}

	chunks := ChunkResource(model.Resource{
		ID:        "doc1",
		Name:      "guide.md",
		Kind:      model.ResourceReference,
		MediaType: "text/markdown",
		SHA256:    hash,
		Indexed:   true,
	}, content)
	if len(chunks) != 2 || chunks[0].Section != "Intro" || chunks[1].Section != "Intro > Details" {
		t.Fatalf("unexpected chunks: %+v", chunks)
	}
}

func TestPutObjectValidatesExistingObjectBeforeDeduplicating(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*testing.T, string, []byte)
		wantErr bool
	}{
		{name: "valid object is deduplicated", prepare: keepExistingObject},
		{name: "corrupt object is rejected", prepare: corruptExistingObject, wantErr: true},
		{name: "symlinked object is rejected", prepare: symlinkExistingObject, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertObjectDedup(t, tt.prepare, tt.wantErr)
		})
	}
}

func assertObjectDedup(t *testing.T, prepare func(*testing.T, string, []byte), wantErr bool) {
	t.Helper()
	dir := t.TempDir()
	content := []byte("stable object payload")
	hash, err := PutObject(dir, content)
	if err != nil {
		t.Fatalf("initial PutObject: %v", err)
	}
	path, err := ObjectPath(dir, hash)
	if err != nil {
		t.Fatalf("ObjectPath: %v", err)
	}
	prepare(t, path, content)
	got, err := PutObject(dir, content)
	if wantErr {
		if !errors.Is(err, ErrObjectIntegrity) {
			t.Fatalf("PutObject err = %v, want ErrObjectIntegrity", err)
		}
		return
	}
	if err != nil || got != hash {
		t.Fatalf("PutObject = (%q, %v), want (%q, nil)", got, err, hash)
	}
}

func keepExistingObject(t *testing.T, _ string, _ []byte) { t.Helper() }

func corruptExistingObject(t *testing.T, path string, _ []byte) {
	t.Helper()
	if err := os.WriteFile(path, []byte("tampered payload"), 0o600); err != nil {
		t.Fatalf("corrupt object: %v", err)
	}
}

func symlinkExistingObject(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove object: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "object")
	if err := os.WriteFile(outside, content, 0o600); err != nil {
		t.Fatalf("write symlink target: %v", err)
	}
	if err := testutil.Symlink(t, outside, path); err != nil {
		t.Fatalf("symlink object: %v", err)
	}
}

func setupAuditorDraft(t *testing.T, root string) (string, *registry.Cache) {
	t.Helper()
	dir := registry.SkillDirPath(root, "auditor")
	cache := registry.NewCache(root)
	mustCreateDraft(t, dir, "auditor", CreateOptions{
		Kind:        model.SkillHybrid,
		Description: "Migration auditor v1",
		Mode:        model.ModeReadOnly,
		MaxSteps:    10,
	})
	refPath := filepath.Join(dir, ReferencesDir, "locks.md")
	if err := os.WriteFile(refPath, []byte("# Locks\nAccess exclusive locks block reads.\n"), 0o644); err != nil {
		t.Fatalf("write ref: %v", err)
	}
	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Nodes = []model.Node{
			{ID: "scan", Kind: model.NodeStep, Title: "Scan", References: []string{"locks"}},
			{ID: "done", Kind: model.NodeStep, Title: "Done"},
		}
		d.Edges = []model.Edge{
			{ID: "e1", Kind: model.EdgeBranch, From: "scan", To: "done", Label: "ok"},
		}
		d.Resources = []model.DraftResource{{
			Resource:   model.Resource{ID: "locks", Name: "locks.md", Kind: model.ResourceReference, MediaType: "text/markdown", Indexed: true},
			SourcePath: filepath.Join(ReferencesDir, "locks.md"),
		}}
		return nil
	})
	return dir, cache
}

func TestPublishDraftIsolationAndConflict(t *testing.T) {
	ctx := context.Background()
	dir, cache := setupAuditorDraft(t, t.TempDir())

	pub1 := mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0", Message: "first"})
	if pub1.Publication.Revision != 1 || pub1.Publication.LSN == 0 {
		t.Fatalf("unexpected pub1: %+v", pub1.Publication)
	}
	if _, err := Publish(ctx, dir, cache, "", PublishOptions{ExpectedBase: 0}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale publish err = %v, want ErrRevisionConflict", err)
	}

	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Skill.Description = "Migration auditor v2"
		return nil
	})
	st, err := OpenExisting(ctx, dir, "auditor")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()
	pubSkill, err := st.PublishedSkill(ctx)
	if err != nil || pubSkill.Description != "Migration auditor v1" {
		t.Fatalf("draft leaked into published skill: %+v, err=%v", pubSkill, err)
	}
}

func TestTagAndRollback(t *testing.T) {
	ctx := context.Background()
	dir, cache := setupAuditorDraft(t, t.TempDir())

	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0", Message: "first"})
	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Skill.Description = "Migration auditor v2"
		return nil
	})
	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 1, Message: "second"})

	if _, err := BindTag(ctx, dir, "auditor", "1.0.0"); !errors.Is(err, ErrTagExists) {
		t.Fatalf("duplicate BindTag err = %v, want ErrTagExists", err)
	}
	rb, err := Rollback(ctx, dir, "auditor", cache, "", "1.0.0")
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rb.Publication.Revision != 3 || rb.Publication.SourceRevision != 1 {
		t.Fatalf("unexpected rollback publication: %+v", rb.Publication)
	}
	if rb.Skill.Description != "Migration auditor v1" {
		t.Fatalf("rollback description = %q, want v1", rb.Skill.Description)
	}
}

func TestGCSweepsOnlyUnreferencedObjects(t *testing.T) {
	ctx := context.Background()
	dir, cache := setupAuditorDraft(t, t.TempDir())
	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0"})

	orphanHash, err := PutObject(dir, []byte("orphan payload"))
	if err != nil {
		t.Fatalf("PutObject orphan: %v", err)
	}
	gcRes, err := GC(ctx, dir, "auditor")
	if err != nil {
		t.Fatalf("GC: %v", err)
	}
	if gcRes.Removed != 1 || gcRes.Kept < 1 {
		t.Fatalf("GC = %+v, want removed=1 kept>=1", gcRes)
	}
	if _, err := GetObject(dir, orphanHash); err == nil {
		t.Fatal("orphan object should have been removed by GC")
	}
}

func TestRecoverPublicationDiscardsUncommittedObjectsStaged(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "crash-a")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "crash-a", CreateOptions{Kind: model.SkillKnowledge, Description: "Crash A"})
	if err := writeJournal(dir, PublishJournal{
		PublicationID:  "uncommitted-pub",
		ExpectedBase:   0,
		TargetRevision: 1,
		State:          JournalObjectsStaged,
		Entry:          registry.Entry{Name: "crash-a", PublishedRevision: 1},
	}); err != nil {
		t.Fatalf("write journal: %v", err)
	}
	recovered, err := RecoverPublication(ctx, dir, cache, "")
	if err != nil || !recovered {
		t.Fatalf("RecoverPublication = %v, %v", recovered, err)
	}
	if fileExists(PublishJournalPath(dir)) {
		t.Fatal("journal should be removed after discarding uncommitted publish")
	}
}

func TestRecoverPublicationCompletesPostCommitObjectsStaged(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "crash-b")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "crash-b", CreateOptions{Kind: model.SkillKnowledge, Description: "Crash B"})
	pub := mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0"})

	if err := cache.Save(registry.New()); err != nil {
		t.Fatalf("reset cache: %v", err)
	}
	if err := writeJournal(dir, PublishJournal{
		PublicationID:  pub.Publication.PublicationID,
		ExpectedBase:   0,
		TargetRevision: 1,
		State:          JournalObjectsStaged,
		Entry:          pub.Entry,
	}); err != nil {
		t.Fatalf("write post-commit journal: %v", err)
	}

	recovered, err := RecoverPublication(ctx, dir, cache, "")
	if err != nil || !recovered {
		t.Fatalf("RecoverPublication = %v, %v", recovered, err)
	}
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load cache: %v", err)
	}
	entry, ok := loaded.Skills["crash-b"]
	if !ok || !strings.HasPrefix(entry.ContentHash, "sha256:") {
		t.Fatalf("expected recovered registry entry, got %+v", loaded.Skills)
	}
}
