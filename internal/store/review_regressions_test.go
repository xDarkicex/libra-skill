package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

func TestPublishRejectsEscapingDraftSkillName(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "legit")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "legit", CreateOptions{Kind: model.SkillKnowledge, Description: "desc"})
	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Skill.Name = "../../escape"
		return nil
	})

	_, err := Publish(ctx, dir, cache, "", PublishOptions{ExpectedBase: 0})
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("Publish err = %v, want *ValidationError", err)
	}
	if _, err := Open(ctx, dir, "../../escape"); !errors.Is(err, ErrInvalidSkillName) {
		t.Fatalf("Open err = %v, want ErrInvalidSkillName", err)
	}
	if fileExists(filepath.Join(root, "escape.libravdb")) {
		t.Fatal("escape database should never be created outside skill dir")
	}
}

func TestRecoveryRepairsUnstampedPublicationLSN(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "repair-lsn")
	cache := registry.NewCache(root)

	draft := mustCreateDraft(t, dir, "repair-lsn", CreateOptions{Kind: model.SkillKnowledge, Description: "repair"})
	pubID := "pub-unstamped-1"
	skill := buildPublishedSkill(draft.Skill, draft.EntryNode, 1, "1.0.0", "sha256:abc", nowRFC3339())
	pub := model.Publication{
		PublicationID:    pubID,
		Revision:         1,
		Version:          "1.0.0",
		ContentHash:      "sha256:abc",
		ResourceManifest: map[string]string{},
		CreatedAt:        skill.PublishedAt,
	}
	writeUnstampedEpochCommit(t, dir, skill, draft, pub)

	if err := writeJournal(dir, PublishJournal{
		PublicationID:  pubID,
		ExpectedBase:   0,
		TargetRevision: 1,
		Version:        "1.0.0",
		State:          JournalObjectsStaged,
		Entry:          buildRegistryEntry(dir, skill, nil),
	}); err != nil {
		t.Fatalf("write journal: %v", err)
	}

	recovered, err := RecoverPublication(ctx, dir, cache, "")
	if err != nil || !recovered {
		t.Fatalf("RecoverPublication = %v, %v", recovered, err)
	}
	assertRepairedLSNs(t, dir, pubID)
}

func writeUnstampedEpochCommit(t *testing.T, dir string, skill model.Skill, draft *model.Draft, pub model.Publication) {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, dir, skill.Name)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	tx, err := st.db.BeginEpochTx(ctx)
	if err != nil {
		t.Fatalf("BeginEpochTx: %v", err)
	}
	if err := stagePublishTx(ctx, st, tx, skill, draft, stagedPayload{}, pub, map[string]bool{}); err != nil {
		t.Fatalf("stagePublishTx: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}
}

func assertRepairedLSNs(t *testing.T, dir string, pubID string) {
	t.Helper()
	ctx := context.Background()
	st, err := OpenExisting(ctx, dir, "repair-lsn")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()
	repairedPub, err := st.PublicationByID(ctx, pubID)
	if err != nil || repairedPub == nil {
		t.Fatalf("PublicationByID: %+v, err=%v", repairedPub, err)
	}
	if repairedPub.LSN == 0 {
		t.Fatalf("expected repaired publication LSN > 0, got 0")
	}
	repairedSkill, err := st.PublishedSkill(ctx)
	if err != nil || repairedSkill.PublishedLSN != repairedPub.LSN {
		t.Fatalf("expected skill PublishedLSN == %d, got %+v, err=%v", repairedPub.LSN, repairedSkill, err)
	}
	assertTagLSN(t, st, repairedPub.LSN)
}

func assertTagLSN(t *testing.T, st *Store, want uint64) {
	t.Helper()
	tags, err := st.Tags(context.Background())
	if err != nil || len(tags) != 1 {
		t.Fatalf("Tags = %+v, err=%v", tags, err)
	}
	if tags[0].LSN != want {
		t.Fatalf("tag LSN = %d, want %d", tags[0].LSN, want)
	}
}

func TestPublishPersistsAndRollsBackUserCollections(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "rel-skill")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "rel-skill", CreateOptions{Kind: model.SkillKnowledge, Description: "Relational"})
	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Collections = []model.Collection{{
			Name: "lock_rules",
			Schema: model.CollectionSchema{Fields: map[string]model.CollectionField{
				"operation": {Type: "string", Indexed: true},
				"risk":      {Type: "string", Indexed: true},
			}},
			Records: []map[string]any{
				{"id": "r1", "operation": "DROP TABLE", "risk": "critical"},
			},
		}}
		return nil
	})
	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0"})

	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Collections[0].Records = []map[string]any{
			{"id": "r2", "operation": "CREATE INDEX CONCURRENTLY", "risk": "low"},
		}
		return nil
	})
	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 1, Version: "2.0.0"})

	rb, err := Rollback(ctx, dir, "rel-skill", cache, "", "1.0.0")
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	st, err := OpenExisting(ctx, dir, "rel-skill")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()
	cols, err := st.CollectionsAtLSN(ctx, rb.Publication.LSN)
	if err != nil || len(cols) != 1 || len(cols[0].Records) != 1 {
		t.Fatalf("CollectionsAtLSN = %+v, err=%v", cols, err)
	}
	if cols[0].Records[0]["operation"] != "DROP TABLE" {
		t.Fatalf("expected rolled-back DROP TABLE row, got %+v", cols[0].Records[0])
	}
}

func TestPublishReconcilesUpdatedEdgePropertiesAndMultiEdges(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "edge-skill")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "edge-skill", CreateOptions{Kind: model.SkillWorkflow, Description: "Edges", MaxSteps: 5})
	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Nodes = []model.Node{{ID: "scan", Kind: model.NodeBranch}, {ID: "done", Kind: model.NodeStep}}
		d.Edges = []model.Edge{
			{ID: "e1", Kind: model.EdgeBranch, From: "scan", To: "done", Label: "a"},
			{ID: "e2", Kind: model.EdgeBranch, From: "scan", To: "done", Label: "b"},
		}
		return nil
	})
	pub1 := mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0"})

	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Edges = []model.Edge{
			{ID: "e1", Kind: model.EdgeBranch, From: "scan", To: "done", Label: "a2"},
		}
		return nil
	})
	pub2 := mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 1, Version: "2.0.0"})

	st, err := OpenExisting(ctx, dir, "edge-skill")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()
	nodes := []model.Node{{ID: "scan"}, {ID: "done"}}

	edges2, err := st.EdgesAtLSN(ctx, pub2.Publication.LSN, nodes)
	if err != nil || len(edges2) != 1 || edges2[0].Label != "a2" {
		t.Fatalf("rev 2 edges = %+v, err=%v; want single label 'a2'", edges2, err)
	}
	edges1, err := st.EdgesAtLSN(ctx, pub1.Publication.LSN, nodes)
	if err != nil || len(edges1) != 2 {
		t.Fatalf("rev 1 historical edges = %+v, err=%v; want 2 edges", edges1, err)
	}
}

func TestChunkResourceSubSplitsOversizedSingleLine(t *testing.T) {
	// Single ~10 KiB line containing multi-byte UTF-8 runes.
	payload := strings.Repeat("αβγδε12345", 700)
	chunks := ChunkResource(model.Resource{
		ID:        "big",
		Name:      "data.json",
		Kind:      model.ResourceReference,
		MediaType: "application/json",
		Indexed:   true,
	}, []byte(payload))
	if len(chunks) < 3 {
		t.Fatalf("expected >= 3 chunks for oversized line, got %d", len(chunks))
	}
	var rebuilt strings.Builder
	for _, c := range chunks {
		if len(c.Content) > MaxChunkBytes {
			t.Fatalf("chunk %s size = %d exceeds MaxChunkBytes %d", c.ID, len(c.Content), MaxChunkBytes)
		}
		if !utf8.ValidString(c.Content) {
			t.Fatalf("chunk %s split inside a UTF-8 rune", c.ID)
		}
		rebuilt.WriteString(c.Content)
	}
	if rebuilt.String() != payload {
		t.Fatal("concatenated chunks do not match original payload")
	}
}

func TestGCFailsClosedOnMalformedDraft(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "corrupt-draft")
	mustCreateDraft(t, dir, "corrupt-draft", CreateOptions{Kind: model.SkillKnowledge, Description: "gc"})

	hash, err := PutObject(dir, []byte("precious bytes"))
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if err := os.WriteFile(DraftPath(dir), []byte("{not valid json"), 0o644); err != nil {
		t.Fatalf("corrupt draft: %v", err)
	}
	if _, err := GC(ctx, dir, "corrupt-draft"); err == nil {
		t.Fatal("GC must fail closed when draft.json is malformed")
	}
	if _, err := GetObject(dir, hash); err != nil {
		t.Fatalf("object was deleted despite malformed draft: %v", err)
	}
}

func TestRollbackPreservesMonotonicDraftRev(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "mono-rev")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "mono-rev", CreateOptions{Kind: model.SkillKnowledge, Description: "v1"})
	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0"})

	for i := 0; i < 5; i++ {
		mustUpdateDraft(t, dir, func(d *model.Draft) error {
			d.Skill.Description = "v2"
			return nil
		})
	}
	beforeRollback, err := LoadDraft(dir)
	if err != nil {
		t.Fatalf("LoadDraft: %v", err)
	}
	mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 1, Version: "2.0.0"})

	if _, err := Rollback(ctx, dir, "mono-rev", cache, "", "1.0.0"); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	afterRollback, err := LoadDraft(dir)
	if err != nil {
		t.Fatalf("LoadDraft after rollback: %v", err)
	}
	if afterRollback.DraftRev <= beforeRollback.DraftRev {
		t.Fatalf("DraftRev regressed: before=%d, after=%d", beforeRollback.DraftRev, afterRollback.DraftRev)
	}
}

func TestRemoveJournalIfExists(t *testing.T) {
	dir := t.TempDir()
	if err := removeJournalIfExists(dir); err != nil {
		t.Fatalf("removeJournalIfExists(missing) = %v, want nil", err)
	}
	jPath := PublishJournalPath(dir)
	if err := os.MkdirAll(filepath.Join(jPath, "nonempty"), 0o755); err != nil {
		t.Fatalf("mkdir journal dir: %v", err)
	}
	if err := removeJournalIfExists(dir); err == nil {
		t.Fatal("removeJournalIfExists(non-empty dir) = nil, want error")
	}
}
