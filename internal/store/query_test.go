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
		{name: "multi-statement", sql: "SELECT * FROM lock_rules; DROP TABLE lock_rules"},
		{name: "line comment", sql: "SELECT * FROM lock_rules -- comment"},
		{name: "block comment", sql: "SELECT /* hidden */ * FROM lock_rules"},
		{name: "dml delete", sql: "DELETE FROM lock_rules"},
		{name: "ddl drop", sql: "DROP TABLE lock_rules"},
		{name: "caller as of", sql: "SELECT * FROM lock_rules AS OF LSN 1"},
		{name: "system collection", sql: "SELECT * FROM publications"},
		{name: "comma join system collection", sql: "SELECT * FROM lock_rules, publications"},
		{name: "comma join aliased system collection", sql: "SELECT * FROM lock_rules a, skill b"},
		{name: "disallowed function", sql: "SELECT read_file('/etc/passwd') FROM lock_rules"},
		{name: "cypher merge", sql: "MERGE (n) RETURN n"},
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
			if h.Score <= 0 {
				t.Fatalf("expected positive FTS score, got %v", h.Score)
			}
			return
		}
	}
	t.Fatalf("expected resource_chunks hit with section 'Advisory Locks', got %+v", hits)
}

func TestSearchFallbackMultiTopicSymbolsAndCollections(t *testing.T) {
	ctx := context.Background()
	dir, pub1 := setupKnowledgeQueryFixture(t)
	st, err := OpenExisting(ctx, dir, "pg-kb")
	if err != nil {
		t.Fatalf("OpenExisting: %v", err)
	}
	defer st.Close()

	// Multi-topic query fails strict AND, succeeds via Pass 2 OR fallback across nodes, chunks, and collections.
	hits, err := st.Search(ctx, "advisory locks, DROP TABLE, nonexistenttopic", pub1.Publication.LSN, 20)
	if err != nil {
		t.Fatalf("Search multi-topic: %v", err)
	}
	seenKind := map[string]bool{}
	for _, h := range hits {
		seenKind[h.Kind] = true
		if h.Kind == "collection" && h.Collection != "lock_rules" {
			t.Errorf("unexpected collection hit %+v", h)
		}
	}
	for _, want := range []string{"node", "resource", "collection"} {
		if !seenKind[want] {
			t.Errorf("expected hit kind %q in %+v", want, hits)
		}
	}

	// Punctuation / kebab-case query ("@advisory-locks" previously broke websearch_to_tsquery).
	symHits, err := st.Search(ctx, "@advisory-locks", pub1.Publication.LSN, 10)
	if err != nil || len(symHits) == 0 {
		t.Fatalf("Search symbol/kebab = %+v, err=%v", symHits, err)
	}

	// Title search matches node title.
	titleHits, err := st.Search(ctx, "Lock Contention", pub1.Publication.LSN, 10)
	if err != nil || len(titleHits) == 0 {
		t.Fatalf("Search node title = %+v, err=%v", titleHits, err)
	}

	// Unmatched query returns empty slice cleanly.
	emptyHits, err := st.Search(ctx, "zzzzunmatchedtoken", pub1.Publication.LSN, 10)
	if err != nil || len(emptyHits) != 0 {
		t.Fatalf("Search unmatched = %+v, err=%v", emptyHits, err)
	}
}

func TestExtractFallbackTermsAndMatchTextTerms(t *testing.T) {
	got := extractFallbackTerms("  @oob, alpine-csp, the AND for, x, alpine, a1, a2, a3, a4, a5, a6, a7, a8, a9, a10, a11  ")
	if len(got) != maxFallbackTerms {
		t.Fatalf("len(extractFallbackTerms) = %d, want %d (%v)", len(got), maxFallbackTerms, got)
	}
	if got[0] != "oob" || got[1] != "alpine" || got[2] != "csp" {
		t.Fatalf("extractFallbackTerms prefix = %v", got[:3])
	}
	if s := matchTextTerms("DROP TABLE critical", []string{"drop", "missing"}, true); s != 0 {
		t.Fatalf("strict match = %v, want 0", s)
	}
	if s := matchTextTerms("DROP TABLE critical", []string{"drop", "missing"}, false); s != 0.5 {
		t.Fatalf("relaxed match = %v, want 0.5", s)
	}
}

func TestNumericFloatHandlesFloat32(t *testing.T) {
	if got, ok := numericFloat(float32(0.5)); !ok || got != 0.5 {
		t.Fatalf("numericFloat(float32(0.5)) = %v, %v, want 0.5, true", got, ok)
	}
	if got := extractSearchScore(nil); got != 0 {
		t.Fatalf("extractSearchScore(nil) = %v, want 0", got)
	}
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
			want: "user_lock_rules l AS OF LSN 42 JOIN user_remediations r AS OF LSN 42",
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

func TestUnifiedSQLCypherTemporalQuery(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	skillDir, pub1 := publishUnifiedGraphFixture(t, ctx, root)

	st, err := OpenExisting(ctx, skillDir, "graph-sql")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	res, err := st.QuerySQL(ctx, "SELECT tgt.id, tgt.title FROM nodes src JOIN MATCH (src)-[:next]->(tgt) WHERE src.id = 'inspect'", pub1.Publication.LSN, 10, 65536)
	if err != nil || res.Count != 1 || res.Rows[0]["id"] != "report" {
		t.Fatalf("single-hop err=%v count=%d rows=%+v", err, res.Count, res.Rows)
	}
	multi, err := st.QuerySQL(ctx, "SELECT doc.id FROM nodes src JOIN MATCH (src)-[e1:next]->(mid) JOIN MATCH (mid)-[e2:reference]->(doc) WHERE src.id = 'inspect'", pub1.Publication.LSN, 10, 65536)
	if err != nil || !rowsContainID(multi.Rows, "locks") {
		t.Fatalf("multi-hop err=%v rows=%+v", err, multi.Rows)
	}
	st.Close()

	verifyUnifiedGraphV2(t, ctx, root, skillDir)
}

func publishUnifiedGraphFixture(t *testing.T, ctx context.Context, root string) (string, *PublishResult) {
	t.Helper()
	skillDir := filepath.Join(root, "skills", "graph-sql")
	if _, err := CreateDraft(skillDir, "graph-sql", CreateOptions{
		Kind:        model.SkillHybrid,
		Description: "Unified SQL + Cypher + Temporal test",
		Mode:        model.ModeReadOnly,
		MaxSteps:    5,
	}); err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := UpdateDraft(skillDir, func(d *model.Draft) error {
		d.EntryNode = "inspect"
		d.Skill.EntryNode = "inspect"
		d.Nodes = []model.Node{
			{ID: "inspect", Kind: model.NodeStep, Title: "Inspect"},
			{ID: "report", Kind: model.NodeStep, Title: "Report"},
			{ID: "locks", Kind: model.NodeKnowledge, Title: "Lock Rules"},
		}
		d.Edges = []model.Edge{
			{ID: "e1", From: "inspect", To: "report", Kind: model.EdgeNext},
			{ID: "e2", From: "report", To: "locks", Kind: model.EdgeReference},
		}
		return nil
	}); err != nil {
		t.Fatalf("update draft: %v", err)
	}
	pub1, err := Publish(ctx, skillDir, registry.NewCache(root), "", PublishOptions{ExpectedBase: 0, Version: "1.0.0"})
	if err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	return skillDir, pub1
}

func verifyUnifiedGraphV2(t *testing.T, ctx context.Context, root string, skillDir string) {
	t.Helper()
	if _, err := UpdateDraft(skillDir, func(d *model.Draft) error {
		d.Nodes = append(d.Nodes, model.Node{ID: "extra", Kind: model.NodeKnowledge, Title: "Extra"})
		d.Edges = append(d.Edges, model.Edge{ID: "e3", From: "inspect", To: "extra", Kind: model.EdgeReference})
		return nil
	}); err != nil {
		t.Fatalf("update draft v2: %v", err)
	}
	pub2, err := Publish(ctx, skillDir, registry.NewCache(root), "", PublishOptions{ExpectedBase: 1, Version: "2.0.0"})
	if err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	st2, err := OpenExisting(ctx, skillDir, "graph-sql")
	if err != nil {
		t.Fatalf("reopen v2: %v", err)
	}
	defer st2.Close()

	v2Refs, err := st2.QuerySQL(ctx, "SELECT tgt.id FROM nodes src JOIN MATCH (src)-[:reference]->(tgt) WHERE src.id = 'inspect'", pub2.Publication.LSN, 10, 65536)
	if err != nil || !rowsContainID(v2Refs.Rows, "extra") {
		t.Fatalf("v2 unified query err=%v rows=%+v, want extra", err, v2Refs.Rows)
	}
}

func rowsContainID(rows []map[string]any, want string) bool {
	for _, r := range rows {
		if r["id"] == want {
			return true
		}
	}
	return false
}

func TestSQLQueryInfersSchemaWhenCollectionSchemaOmitted(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	skillDir := filepath.Join(root, "skills", "infer-sql")
	if _, err := CreateDraft(skillDir, "infer-sql", CreateOptions{
		Kind:        model.SkillKnowledge,
		Description: "Schema inference test",
		Mode:        model.ModeReadOnly,
	}); err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := UpdateDraft(skillDir, func(d *model.Draft) error {
		d.Collections = []model.Collection{{
			Name: "go_rules",
			Records: []map[string]any{
				{"id": "r1", "severity": "blocking", "blocks_merge": true},
				{"id": "r2", "severity": "nit", "blocks_merge": false},
			},
		}}
		return nil
	}); err != nil {
		t.Fatalf("update draft: %v", err)
	}
	pub, err := Publish(ctx, skillDir, registry.NewCache(root), "", PublishOptions{ExpectedBase: 0, Version: "1.0.0"})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	st, err := OpenExisting(ctx, skillDir, "infer-sql")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	res, err := st.QuerySQL(ctx, "SELECT id, severity FROM go_rules WHERE severity = 'blocking'", pub.Publication.LSN, 10, 65536)
	if err != nil || res.Count != 1 || res.Rows[0]["id"] != "r1" {
		t.Fatalf("inferred SQL query err=%v count=%d rows=%+v", err, res.Count, res.Rows)
	}
}

func TestSQLGuardRejectsQuotedAliasBypassAndCaseMismatch(t *testing.T) {
	allowed := map[string]bool{"user_lock_rules": true}
	refused := []struct {
		name string
		sql  string
	}{
		{"quoted_alias_comment_lsn_bypass", `SELECT * FROM lock_rules AS "x --"`},
		{"quoted_alias_union_publications", `SELECT * FROM lock_rules AS "x UNION SELECT id, version FROM publications --"`},
		{"quoted_table_name", `SELECT * FROM "lock_rules"`},
		{"quoted_bare_alias", `SELECT * FROM lock_rules "x --"`},
	}
	for _, tc := range refused {
		if _, err := ValidateAndRewriteSQL(tc.sql, allowed, 90); !errors.Is(err, ErrSQLRefused) {
			t.Fatalf("%s: err = %v, want ErrSQLRefused", tc.name, err)
		}
	}
	if _, err := ValidateAndRewriteSQL("SELECT * FROM Lock_Rules", allowed, 90); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("uppercase collection err = %v, want ErrCollectionNotFound", err)
	}
}
