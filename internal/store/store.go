// Package store owns a skill's authoritative database and its publication
// protocol.
//
// A skill directory holds three durable things: the .libravdb that carries
// the published revisions, the draft.json that stages unpublished edits, and
// the content-addressed object store that holds resource bytes by hash.
//
// Publication spans all three and cannot be one atomic operation, so it is
// written as a recoverable protocol: stage objects, journal the intent,
// commit the database in a single epoch transaction, then update the
// registry under its own lock. A crash at any point leaves a journal that
// the next command reconciles.
//
// What is here today is the read side of that protocol and the collection
// schemas it publishes: the database is opened with the schema of §3.4, the
// published package record is read back, and one record is written. The
// journal, the object store and the resource chunks come with the
// publication protocol itself.
package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/registry"
)

// The names of the collections a skill's database holds (§3.4).
const (
	// CollectionSkill holds the single authoritative package record.
	CollectionSkill = "skill"
	// CollectionNodes holds the workflow and knowledge nodes.
	CollectionNodes = "nodes"
	// CollectionEdges holds versioned edge records for lossless AS OF LSN history.
	CollectionEdges = "edges"
	// CollectionResources holds the typed resource manifests.
	CollectionResources = "resources"
	// CollectionResourceChunks holds the versioned searchable chunks.
	CollectionResourceChunks = "resource_chunks"
	// CollectionDependencies holds the cross-skill relationships.
	CollectionDependencies = "dependencies"
	// CollectionPublications holds the immutable publication ledger.
	CollectionPublications = "publications"
	// CollectionTags holds the immutable SemVer tag pointers.
	CollectionTags = "tags"
)

// ErrDatabaseMissing is returned when a skill's database is not there.
var ErrDatabaseMissing = errors.New("the skill has no database")

// ErrSchemaMismatch is returned when a database was written with a
// different collection schema.
//
// The schema is the contract of a published revision, so a database that
// does not match this build is refused rather than migrated.
var ErrSchemaMismatch = errors.New("collection schema does not match")

// ErrInvalidSkillName is returned when a skill name is not a safe single-segment identifier.
var ErrInvalidSkillName = errors.New("invalid skill name")

// DatabaseFile returns the name of a skill's database inside its directory.
func DatabaseFile(name string) string { return name + ".libravdb" }

// Store is an open skill database.
//
// A store opens one database and holds it open until it is closed. A
// command that opens a store closes it before it opens another: the
// invariant of §3.6 is that a process holds at most one skill database.
type Store struct {
	db   *libravdb.Database
	dir  string
	name string
}

// Open opens the database of the skill in dir, creating it if it is not
// there yet.
//
// The standard collections are declared with the schema of §3.4. A database
// whose collections carry a different schema is refused rather than
// migrated: the schema is the contract, and a store that quietly changed
// it would change what a published revision means.
func Open(ctx context.Context, dir string, name string) (*Store, error) {
	if !registry.ValidSkillName(name) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidSkillName, name)
	}
	RegisterEdgeKinds()
	path := filepath.Join(dir, DatabaseFile(name))
	db, err := libravdb.Open(libravdb.WithStoragePath(path))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := declareCollections(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, dir: dir, name: name}, nil
}

// OpenExisting opens the database of a skill that is already there.
//
// A read that creates what it reads is a read that lies: a caller asking
// what is published would be handed a fresh, empty database and told that
// the skill has no published revision. A caller that means to create a
// database asks Open for one.
func OpenExisting(ctx context.Context, dir string, name string) (*Store, error) {
	if !registry.ValidSkillName(name) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidSkillName, name)
	}
	path := filepath.Join(dir, DatabaseFile(name))
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrDatabaseMissing, path)
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return Open(ctx, dir, name)
}

// Close closes the database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Dir returns the skill's directory.
func (s *Store) Dir() string { return s.dir }

// Name returns the skill's name.
func (s *Store) Name() string { return s.name }

// Path returns the path of the skill's database.
func (s *Store) Path() string { return filepath.Join(s.dir, DatabaseFile(s.name)) }

// LatestLSN returns the LSN of the last commit to the database.
//
// It is the LSN a session pins and the LSN a publication is read at.
func (s *Store) LatestLSN(ctx context.Context) (uint64, error) {
	lsn, err := s.db.LatestCommitLSN(ctx)
	if err != nil {
		return 0, fmt.Errorf("read latest LSN: %w", err)
	}
	return lsn, nil
}

// Collection returns a collection of the database.
func (s *Store) Collection(name string) (*libravdb.Collection, error) {
	collection, err := s.db.GetCollection(name)
	if err != nil {
		return nil, fmt.Errorf("open collection %s: %w", name, err)
	}
	return collection, nil
}

// declareCollections declares the standard collections of a skill database.
//
// The nodes collection carries a native graph: the skill's edges live in
// it, and the two projections of §3.5 are read from it.
//
// A collection that already exists keeps the schema it was written with.
// The stored schema is checked against this build's, and a database that
// does not match is refused rather than migrated: the schema says what a
// published revision means.
func declareCollections(ctx context.Context, db *libravdb.Database) error {
	for _, declaration := range collectionDeclarations() {
		if err := declareCollection(ctx, db, declaration); err != nil {
			return err
		}
	}
	return nil
}

// collectionDeclarations returns the collections of a skill database.
func collectionDeclarations() []collectionDecl {
	return []collectionDecl{
		{name: CollectionSkill, schema: SkillSchema},
		{name: CollectionNodes, schema: NodesSchema, graph: true},
		{name: CollectionEdges, schema: EdgesSchema, indexed: []string{"from", "to", "kind"}},
		{name: CollectionResources, schema: ResourcesSchema, indexed: []string{"kind", "name"}},
		{name: CollectionResourceChunks, schema: ResourceChunksSchema, indexed: []string{"resource_id"}},
		{name: CollectionDependencies, schema: DependenciesSchema},
		{name: CollectionPublications, schema: PublicationsSchema},
		{name: CollectionTags, schema: TagsSchema},
	}
}

// declareCollection declares one collection, or checks an existing one.
func declareCollection(ctx context.Context, db *libravdb.Database, declaration collectionDecl) error {
	if existing, err := db.GetCollection(declaration.name); err == nil {
		return verifyCollection(declaration, existing)
	}
	options, graph, err := buildCollectionOptions(declaration)
	if err != nil {
		return err
	}
	_, err = db.CreateCollection(ctx, declaration.name, options...)
	if err == nil {
		return nil
	}
	if graph != nil {
		_ = graph.Close()
	}
	if !errors.Is(err, libravdb.ErrCollectionExists) {
		return fmt.Errorf("declare collection %s: %w", declaration.name, err)
	}
	collection, err := db.GetCollection(declaration.name)
	if err != nil {
		return fmt.Errorf("open collection %s: %w", declaration.name, err)
	}
	return verifyCollection(declaration, collection)
}

// buildCollectionOptions constructs the options for creating a new collection.
func buildCollectionOptions(declaration collectionDecl) ([]libravdb.CollectionOption, libravdb.Graph, error) {
	options := []libravdb.CollectionOption{
		libravdb.WithMetadataOnly(),
		libravdb.WithMetadataSchema(declaration.schema),
	}
	if len(declaration.indexed) > 0 {
		options = append(options, libravdb.WithIndexedFields(declaration.indexed...))
	}
	var graph libravdb.Graph
	if declaration.graph {
		g, err := libravdb.NewGraph(libravdb.GraphConfig{})
		if err != nil {
			return nil, nil, fmt.Errorf("create graph: %w", err)
		}
		graph = g
		options = append(options, libravdb.WithGraph(graph))
	}
	return options, graph, nil
}

// verifyCollection checks that an existing collection is the one this build
// expects.
//
// The stored collection is authoritative: a database written by another
// build is refused, because reading it with the wrong schema, without its
// graph, or without its indexes would silently mean something else.
func verifyCollection(declaration collectionDecl, collection *libravdb.Collection) error {
	config := collection.Config()
	if !schemasEqual(config.MetadataSchema, declaration.schema) {
		return fmt.Errorf("%w: collection %q was written with a different schema", ErrSchemaMismatch, declaration.name)
	}
	if !indexedFieldsEqual(config.IndexedFields, declaration.indexed) {
		return fmt.Errorf("%w: collection %q was written with different indexes", ErrSchemaMismatch, declaration.name)
	}
	if declaration.graph && collection.GetGraph() == nil {
		return fmt.Errorf("%w: collection %q was written without its graph", ErrSchemaMismatch, declaration.name)
	}
	return nil
}

// schemasEqual reports whether two metadata schemas hold the same fields.
func schemasEqual(stored libravdb.MetadataSchema, want libravdb.MetadataSchema) bool {
	if len(stored) != len(want) {
		return false
	}
	for field, fieldType := range want {
		if stored[field] != fieldType {
			return false
		}
	}
	return true
}

// indexedFieldsEqual reports whether a collection indexes the same fields.
//
// The order does not matter: the fields are a set.
func indexedFieldsEqual(stored []string, want []string) bool {
	if len(stored) != len(want) {
		return false
	}
	indexed := make(map[string]bool, len(stored))
	for _, field := range stored {
		indexed[field] = true
	}
	for _, field := range want {
		if !indexed[field] {
			return false
		}
	}
	return true
}

// collectionDecl is one collection of a skill database.
type collectionDecl struct {
	name    string
	schema  libravdb.MetadataSchema
	indexed []string
	graph   bool
}
