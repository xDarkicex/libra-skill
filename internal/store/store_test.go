package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// publishedSkill returns a package record to write in a test.
func publishedSkill() model.Skill {
	return model.Skill{
		SkillID:      "01JQ8A",
		DBID:         "01JQ8B",
		Name:         "db-migration-auditor",
		DisplayName:  "DB Migration Auditor",
		Kind:         model.SkillHybrid,
		State:        model.StatePublished,
		Description:  "Audits PostgreSQL migrations for lock contention.",
		Version:      "1.4.0",
		Revision:     4,
		PublishedLSN: 4821,
		Mode:         model.ModeReadOnly,
		MaxSteps:     40,
		Triggers: model.TriggerSpec{
			Regex:  []string{"(?i)audit.*migration"},
			Glob:   []string{"**/migrations/**"},
			Always: false,
		},
		RequiredTools: []string{"read_file", "sql_query"},
		CleanupPolicy: []model.CleanupAction{{Type: model.CleanupRemoveSessionScratch}},
	}
}

func TestStoreWritesAndReadsThePackageRecord(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(ctx, dir, "db-migration-auditor")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	skill := publishedSkill()
	lsn, err := store.WriteSkill(ctx, skill)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if lsn == 0 {
		t.Fatal("write: want a commit LSN")
	}

	read, err := store.PublishedSkill(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	assertSkill(t, read, skill)
}

func TestStoreReportsASkillThatIsNotPublished(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, t.TempDir(), "draft-only")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	if _, err := store.PublishedSkill(ctx); !errors.Is(err, ErrSkillNotPublished) {
		t.Fatalf("read: %v, want %v", err, ErrSkillNotPublished)
	}
}

func TestStoreReopensTheSameDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(ctx, dir, "db-migration-auditor")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := store.WriteSkill(ctx, publishedSkill()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := Open(ctx, dir, "db-migration-auditor")
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	read, err := reopened.PublishedSkill(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	assertSkill(t, read, publishedSkill())
}

func TestStoreCreatesTheDatabaseInsideTheSkillDirectory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(ctx, dir, "db-migration-auditor")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	want := filepath.Join(dir, "db-migration-auditor.libravdb")
	if store.Path() != want {
		t.Fatalf("path = %q, want %q", store.Path(), want)
	}
	if store.Name() != "db-migration-auditor" {
		t.Fatalf("name = %q, want %q", store.Name(), "db-migration-auditor")
	}
}

func TestStoreKeepsTheCollectionSchemas(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, t.TempDir(), "db-migration-auditor")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	for _, name := range []string{
		CollectionSkill,
		CollectionNodes,
		CollectionResources,
		CollectionResourceChunks,
		CollectionDependencies,
		CollectionPublications,
		CollectionTags,
	} {
		if _, err := store.Collection(name); err != nil {
			t.Fatalf("collection %s: %v", name, err)
		}
	}
}

// assertSkill checks that a read record carries what was written.
func assertSkill(t *testing.T, read *model.Skill, want model.Skill) {
	t.Helper()
	assertIdentity(t, read, want)
	assertKinds(t, read, want)
	assertContracts(t, read, want)
}

// assertIdentity checks the identity and the version of a record.
func assertIdentity(t *testing.T, read *model.Skill, want model.Skill) {
	t.Helper()
	if read.SkillID != want.SkillID || read.DBID != want.DBID {
		t.Fatalf("identity = %q/%q, want %q/%q", read.SkillID, read.DBID, want.SkillID, want.DBID)
	}
	if read.Name != want.Name || read.DisplayName != want.DisplayName {
		t.Fatalf("name = %q/%q, want %q/%q", read.Name, read.DisplayName, want.Name, want.DisplayName)
	}
	if read.Version != want.Version || read.Revision != want.Revision {
		t.Fatalf("version/revision = %q/%d, want %q/%d", read.Version, read.Revision, want.Version, want.Revision)
	}
}

// assertKinds checks the kinds and the state of a record.
func assertKinds(t *testing.T, read *model.Skill, want model.Skill) {
	t.Helper()
	if read.Kind != want.Kind || read.State != want.State {
		t.Fatalf("kind/state = %q/%q, want %q/%q", read.Kind, read.State, want.Kind, want.State)
	}
	if read.Mode != want.Mode || read.MaxSteps != want.MaxSteps {
		t.Fatalf("mode/max steps = %q/%d, want %q/%d", read.Mode, read.MaxSteps, want.Mode, want.MaxSteps)
	}
}

// assertContracts checks the triggers and the policies of a record.
func assertContracts(t *testing.T, read *model.Skill, want model.Skill) {
	t.Helper()
	if len(read.Triggers.Regex) != 1 || read.Triggers.Regex[0] != want.Triggers.Regex[0] {
		t.Fatalf("triggers = %v, want %v", read.Triggers, want.Triggers)
	}
	if len(read.Triggers.Glob) != 1 || read.Triggers.Glob[0] != want.Triggers.Glob[0] {
		t.Fatalf("triggers = %v, want %v", read.Triggers, want.Triggers)
	}
	if len(read.RequiredTools) != len(want.RequiredTools) {
		t.Fatalf("required tools = %v, want %v", read.RequiredTools, want.RequiredTools)
	}
	if len(read.CleanupPolicy) != 1 || read.CleanupPolicy[0].Type != model.CleanupRemoveSessionScratch {
		t.Fatalf("cleanup policy = %v, want %v", read.CleanupPolicy, want.CleanupPolicy)
	}
}

func TestStoreRefusesACollectionWithoutItsGraph(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeRawDatabase(t, ctx, dir, "db-migration-auditor", false, true)

	_, err := Open(ctx, dir, "db-migration-auditor")
	if !errors.Is(err, ErrSchemaMismatch) {
		t.Fatalf("open = %v, want %v", err, ErrSchemaMismatch)
	}
}

func TestStoreRefusesACollectionWithoutItsIndexes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeRawDatabase(t, ctx, dir, "db-migration-auditor", true, false)

	_, err := Open(ctx, dir, "db-migration-auditor")
	if !errors.Is(err, ErrSchemaMismatch) {
		t.Fatalf("open = %v, want %v", err, ErrSchemaMismatch)
	}
}

func TestOpenExistingRefusesAMissingDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := OpenExisting(ctx, dir, "db-migration-auditor"); !errors.Is(err, ErrDatabaseMissing) {
		t.Fatalf("open = %v, want %v", err, ErrDatabaseMissing)
	}
	if _, err := os.Stat(filepath.Join(dir, DatabaseFile("db-migration-auditor"))); !os.IsNotExist(err) {
		t.Fatal("the failed open created a database")
	}
}

// writeRawDatabase writes a skill database directly, so that a test can
// give it a configuration this build would not write.
//
// The collections carry the schemas of §3.4; what the test changes is the
// graph and the indexes.
func writeRawDatabase(t *testing.T, ctx context.Context, dir string, name string, withGraph bool, withIndexes bool) {
	t.Helper()
	db, err := libravdb.Open(libravdb.WithStoragePath(filepath.Join(dir, DatabaseFile(name))))
	if err != nil {
		t.Fatalf("open raw database: %v", err)
	}
	defer db.Close()

	schemas := map[string]libravdb.MetadataSchema{
		CollectionSkill:          SkillSchema,
		CollectionNodes:          NodesSchema,
		CollectionResources:      ResourcesSchema,
		CollectionResourceChunks: ResourceChunksSchema,
		CollectionDependencies:   DependenciesSchema,
		CollectionPublications:   PublicationsSchema,
		CollectionTags:           TagsSchema,
	}
	for collection, schema := range schemas {
		options := rawOptions(t, collection, schema, withGraph, withIndexes)
		if _, err := db.CreateCollection(ctx, collection, options...); err != nil {
			t.Fatalf("create collection %s: %v", collection, err)
		}
	}
}

// rawOptions returns the options of one raw collection.
func rawOptions(t *testing.T, collection string, schema libravdb.MetadataSchema, withGraph bool, withIndexes bool) []libravdb.CollectionOption {
	t.Helper()
	options := []libravdb.CollectionOption{libravdb.WithMetadataOnly(), libravdb.WithMetadataSchema(schema)}
	if withGraph && collection == CollectionNodes {
		graph, err := libravdb.NewGraph(libravdb.GraphConfig{})
		if err != nil {
			t.Fatalf("create graph: %v", err)
		}
		options = append(options, libravdb.WithGraph(graph))
	}
	if withIndexes {
		switch collection {
		case CollectionResources:
			options = append(options, libravdb.WithIndexedFields("kind", "name"))
		case CollectionResourceChunks:
			options = append(options, libravdb.WithIndexedFields("resource_id"))
		}
	}
	return options
}
