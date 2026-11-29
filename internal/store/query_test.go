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
)

func TestValidateAndRewriteSQLBoundary(t *testing.T) {
	allowed := map[string]bool{"user_lock_rules": true}

	rewritten, err := ValidateAndRewriteSQL("SELECT operation, risk FROM lock_rules WHERE risk = 'critical'", allowed, 42)
	if err != nil {
		t.Fatalf("valid SELECT rejected: %v", err)
	}
	if !strings.Contains(rewritten, "FROM user_lock_rules AS OF LSN 42") {
		t.Fatalf("rewritten = %q, want user_lock_rules AS OF LSN 42", rewritten)
	}

	refused := []struct {
		name string
		sql  string
	}{
		{"multi-statement", "SELECT * FROM lock_rules; DROP TABLE lock_rules"},
		{"line comment", "SELECT * FROM lock_rules -- comment"},
		{"block comment", "SELECT /* hidden */ * FROM lock_rules"},
		{"dml delete", "DELETE FROM lock_rules"},
		{"ddl drop", "DROP TABLE lock_rules"},
		{"caller as of", "SELECT * FROM lock_rules AS OF LSN 1"},
		{"system collection", "SELECT * FROM nodes"},
		{"comma join system collection", "SELECT * FROM lock_rules, nodes"},
		{"comma join aliased system collection", "SELECT * FROM lock_rules a, skill b"},
		{"disallowed function", "SELECT read_file('/etc/passwd') FROM lock_rules"},
		{"cypher merge", "MERGE (n) RETURN n"},
	}
	for _, tc := range refused {
		if _, err := ValidateAndRewriteSQL(tc.sql, allowed, 42); !errors.Is(err, ErrSQLRefused) {
			t.Fatalf("case %q: err = %v, want ErrSQLRefused", tc.name, err)
		}
	}
	if _, err := ValidateAndRewriteSQL("SELECT * FROM unknown_table", allowed, 42); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("unknown table err = %v, want ErrCollectionNotFound", err)
	}
}

func setupKnowledgeQueryFixture(t *testing.T) (string, *PublishResult) {
	t.Helper()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "pg-kb")
	cache := registry.NewCache(root)

	mustCreateDraft(t, dir, "pg-kb", CreateOptions{Kind: model.SkillKnowledge, Description: "Postgres KB"})
	refPath := filepath.Join(dir, ReferencesDir, "locks.md")
	_ = os.WriteFile(refPath, []byte("# Advisory Locks\nPostgreSQL advisory locks prevent lock contention during migrations.\n"), 0o644)

	mustUpdateDraft(t, dir, func(d *model.Draft) error {
		d.Nodes = []model.Node{
			{ID: "k1", Kind: model.NodeKnowledge, Title: "Lock Contention", Instructions: "Always check PostgreSQL lock contention before running DDL."},
		}
		d.Resources = []model.DraftResource{{
			Resource:   model.Resource{ID: "locks", Name: "locks.md", Kind: model.ResourceReference, MediaType: "text/markdown", Indexed: true},
			SourcePath: filepath.Join(ReferencesDir, "locks.md"),
		}}
		d.Collections = []model.Collection{{
			Name: "lock_rules",
			Schema: model.CollectionSchema{Fields: map[string]model.CollectionField{
				"operation": {Type: "string", Indexed: true},
				"risk":      {Type: "string", Indexed: true},
			}},
			Records: []map[string]any{
				{"id": "r1", "operation": "DROP TABLE", "risk": "critical"},
				{"id": "r2", "operation": "CREATE INDEX CONCURRENTLY", "risk": "low"},
			},
		}}
		return nil
	})
	return dir, mustPublish(t, dir, cache, PublishOptions{ExpectedBase: 0, Version: "1.0.0"})
}

func TestKnowledgeOnlyQueryStructuredAndSQL(t *testing.T) {
	ctx := context.Background()
	dir, pub1 := setupKnowledgeQueryFixture(t)
	st, err := OpenExisting(ctx, dir, "pg-kb")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()

	sRes, err := st.QueryStructured(ctx, "lock_rules", map[string]any{"risk": "critical"}, pub1.Publication.LSN, 10, 0)
	if err != nil || sRes.Count != 1 || sRes.Rows[0]["operation"] != "DROP TABLE" {
		t.Fatalf("QueryStructured = %+v, err=%v", sRes, err)
	}
	sqlRes, err := st.QuerySQL(ctx, "SELECT id, operation, risk FROM lock_rules WHERE risk = 'low'", pub1.Publication.LSN, 10, 0)
	if err != nil || sqlRes.Count != 1 || sqlRes.Rows[0]["operation"] != "CREATE INDEX CONCURRENTLY" {
		t.Fatalf("QuerySQL = %+v, err=%v", sqlRes, err)
	}
}

func TestVersionedFTSSearchOverNodesAndChunks(t *testing.T) {
	ctx := context.Background()
	dir, pub1 := setupKnowledgeQueryFixture(t)
	st, err := OpenExisting(ctx, dir, "pg-kb")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()

	hits, err := st.Search(ctx, "advisory locks", pub1.Publication.LSN, 10)
	if err != nil || len(hits) == 0 {
		t.Fatalf("Search = %+v, err=%v", hits, err)
	}
	for _, h := range hits {
		if h.Kind == "resource" && h.Section == "Advisory Locks" && h.StartLine == 1 {
			return
		}
	}
	t.Fatalf("expected resource_chunks hit with section 'Advisory Locks', got %+v", hits)
}

func TestComputePublishedContentHashDetectsNodeTampering(t *testing.T) {
	ctx := context.Background()
	dir, pub := setupKnowledgeQueryFixture(t)
	st, err := OpenExisting(ctx, dir, "pg-kb")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()

	recomputed, err := st.ComputePublishedContentHash(ctx, pub.Publication.LSN)
	if err != nil {
		t.Fatalf("ComputePublishedContentHash: %v", err)
	}
	if recomputed != pub.Skill.ContentHash {
		t.Fatalf("recomputed = %q, want %q", recomputed, pub.Skill.ContentHash)
	}

	// Tamper a node directly in .libravdb without updating skill.ContentHash.
	col, _ := st.Collection(CollectionNodes)
	rec, _ := col.GetAtLSN(ctx, "k1", pub.Publication.LSN)
	meta := rec.Metadata
	meta["instructions"] = "TAMPERED INSTRUCTIONS"
	if err := col.Upsert(ctx, "k1", nil, meta); err != nil {
		t.Fatalf("tamper node: %v", err)
	}
	latestLSN, _ := st.LatestLSN(ctx)
	afterTamper, err := st.ComputePublishedContentHash(ctx, latestLSN)
	if err != nil {
		t.Fatalf("ComputePublishedContentHash after tamper: %v", err)
	}
	if afterTamper == pub.Skill.ContentHash {
		t.Fatal("recomputed hash failed to detect tampered node instructions")
	}
}

func TestSQLGuardSupportsJoinsCTEsAndAggregates(t *testing.T) {
	allowed := map[string]bool{"user_lock_rules": true, "user_remediations": true}
	queries := []struct {
		name string
		sql  string
		want string
	}{
		{
			name: "multi_table_join_and_order",
			sql:  "SELECT l.id, r.fix FROM lock_rules l JOIN remediations r ON l.id = r.rule_id WHERE l.lock IN ('ACCESS EXCLUSIVE', 'SHARE') AND l.statement LIKE 'ALTER%' ORDER BY l.id LIMIT 10",
			want: "user_lock_rules AS OF LSN 42 l JOIN user_remediations AS OF LSN 42 r",
		},
		{
			name: "with_cte_and_group_count",
			sql:  "WITH blocking AS (SELECT lock, COUNT(*) AS cnt FROM lock_rules GROUP BY lock) SELECT lock, cnt FROM blocking ORDER BY cnt DESC",
			want: "FROM user_lock_rules AS OF LSN 42 GROUP BY lock",
		},
	}
	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			rewritten, err := ValidateAndRewriteSQL(tc.sql, allowed, 42)
			if err != nil {
				t.Fatalf("ValidateAndRewriteSQL(%s) failed: %v", tc.name, err)
			}
			if !strings.Contains(rewritten, tc.want) {
				t.Fatalf("rewritten = %q, want substring %q", rewritten, tc.want)
			}
		})
	}
}
