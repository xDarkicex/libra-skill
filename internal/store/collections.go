package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// UserCollectionPrefix is the namespace prefix for package-declared relational
// knowledge collections in .libravdb (§3.4, §8).
const UserCollectionPrefix = "user_"

// UserCollectionName returns the internal libraVDB collection name for a
// user-declared collection.
func UserCollectionName(name string) string {
	return UserCollectionPrefix + name
}

// ensureUserCollections creates any user_<name> collections declared in cols
// before the publication EpochTx runs.
func ensureUserCollections(ctx context.Context, st *Store, cols []model.Collection) error {
	for _, col := range cols {
		if err := ensureOneUserCollection(ctx, st, col); err != nil {
			return err
		}
	}
	return nil
}

func ensureOneUserCollection(ctx context.Context, st *Store, col model.Collection) error {
	internalName := UserCollectionName(col.Name)
	schema, indexed := buildUserLibraSchema(col)
	if existing, err := st.db.GetCollection(internalName); err == nil {
		return verifyCollection(collectionDecl{name: internalName, schema: schema, indexed: indexed}, existing)
	}
	opts := []libravdb.CollectionOption{
		libravdb.WithMetadataOnly(),
		libravdb.WithMetadataSchema(schema),
	}
	if len(indexed) > 0 {
		opts = append(opts, libravdb.WithIndexedFields(indexed...))
	}
	_, err := st.db.CreateCollection(ctx, internalName, opts...)
	if err != nil && !errors.Is(err, libravdb.ErrCollectionExists) {
		return fmt.Errorf("create user collection %q: %w", col.Name, err)
	}
	return nil
}

func buildUserLibraSchema(col model.Collection) (libravdb.MetadataSchema, []string) {
	schema := libravdb.MetadataSchema{"id": libravdb.StringField}
	var indexed []string
	if len(col.Schema.Fields) == 0 {
		inferSchemaFromRecords(col.Records, schema)
		return schema, nil
	}
	for name, field := range col.Schema.Fields {
		schema[name] = mapFieldType(field.Type)
		if field.Indexed {
			indexed = append(indexed, name)
		}
	}
	sort.Strings(indexed)
	return schema, indexed
}

func inferSchemaFromRecords(records []map[string]any, schema libravdb.MetadataSchema) {
	for _, rec := range records {
		for k, v := range rec {
			if k == "id" || v == nil {
				continue
			}
			if _, exists := schema[k]; exists {
				continue
			}
			schema[k] = inferFieldType(v)
		}
	}
}

func inferFieldType(v any) libravdb.FieldType {
	switch val := v.(type) {
	case bool:
		return libravdb.BoolField
	case int, int64:
		return libravdb.IntField
	case float64:
		if val == float64(int64(val)) {
			return libravdb.IntField
		}
		return libravdb.FloatField
	case map[string]any, []any:
		return libravdb.JSONField
	default:
		return libravdb.StringField
	}
}

func mapFieldType(t string) libravdb.FieldType {
	switch strings.ToLower(t) {
	case "int":
		return libravdb.IntField
	case "bigint":
		return libravdb.BigIntField
	case "float":
		return libravdb.FloatField
	case "bool", "boolean":
		return libravdb.BoolField
	case "time":
		return libravdb.TimeField
	case "json":
		return libravdb.JSONField
	case "string_array":
		return libravdb.StringArrayField
	default:
		return libravdb.StringField
	}
}

func reverseFieldType(ft libravdb.FieldType) string {
	switch ft {
	case libravdb.IntField:
		return "int"
	case libravdb.BigIntField:
		return "bigint"
	case libravdb.FloatField:
		return "float"
	case libravdb.BoolField:
		return "boolean"
	case libravdb.TimeField:
		return "time"
	case libravdb.JSONField, libravdb.JSONBField:
		return "json"
	case libravdb.StringArrayField:
		return "string_array"
	default:
		return "string"
	}
}

// syncUserCollectionsTx writes all declared user_<name> collection records and
// clears records from any removed user_<name> collections within the EpochTx.
func syncUserCollectionsTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, cols []model.Collection) error {
	declared := make(map[string]bool, len(cols))
	for _, col := range cols {
		internalName := UserCollectionName(col.Name)
		declared[internalName] = true
		if err := syncOneUserCollectionTx(ctx, st, tx, internalName, col); err != nil {
			return err
		}
	}
	return clearRemovedUserCollectionsTx(ctx, st, tx, declared)
}

func syncOneUserCollectionTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, internalName string, col model.Collection) error {
	existing, err := existingRecordIDs(ctx, st, internalName)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(col.Records))
	for i, rec := range col.Records {
		id, meta, err := prepareUserRecord(i, rec, col.Schema)
		if err != nil {
			return err
		}
		keep[id] = true
		if err := tx.Upsert(ctx, internalName, id, nil, meta); err != nil {
			return fmt.Errorf("upsert %s/%s: %w", col.Name, id, err)
		}
	}
	return deleteRemovedIDs(ctx, tx, internalName, existing, keep)
}

func prepareUserRecord(idx int, rec map[string]any, schema model.CollectionSchema) (string, map[string]any, error) {
	id, _ := rec["id"].(string)
	if strings.TrimSpace(id) == "" {
		id = fmt.Sprintf("row-%d", idx)
	}
	meta := make(map[string]any, len(rec)+1)
	meta["id"] = id
	for k, v := range rec {
		if k == "id" {
			continue
		}
		converted, err := coerceUserValue(v, schema.Fields[k].Type)
		if err != nil {
			return "", nil, err
		}
		meta[k] = converted
	}
	return id, meta, nil
}

func coerceUserValue(v any, fieldType string) (any, error) {
	switch strings.ToLower(fieldType) {
	case "int":
		if f, ok := v.(float64); ok {
			return int(f), nil
		}
	case "json":
		if _, isStr := v.(string); !isStr {
			b, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			return string(b), nil
		}
	}
	return v, nil
}

func clearRemovedUserCollectionsTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, declared map[string]bool) error {
	all, err := st.db.ListCollectionsWithContext(ctx)
	if err != nil {
		return err
	}
	for _, name := range all {
		if !strings.HasPrefix(name, UserCollectionPrefix) || declared[name] {
			continue
		}
		existing, err := existingRecordIDs(ctx, st, name)
		if err != nil {
			return err
		}
		if err := deleteRemovedIDs(ctx, tx, name, existing, map[string]bool{}); err != nil {
			return err
		}
	}
	return nil
}

// CollectionsAtLSN reconstructs all user_<name> collections visible at lsn.
func (s *Store) CollectionsAtLSN(ctx context.Context, lsn uint64) ([]model.Collection, error) {
	names, err := s.db.ListCollectionsWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("list collections: %w", err)
	}
	sort.Strings(names)
	var out []model.Collection
	for _, internalName := range names {
		if !strings.HasPrefix(internalName, UserCollectionPrefix) {
			continue
		}
		col, ok, err := s.readUserCollectionAtLSN(ctx, internalName, lsn)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, col)
		}
	}
	return out, nil
}

func (s *Store) readUserCollectionAtLSN(ctx context.Context, internalName string, lsn uint64) (model.Collection, bool, error) {
	col, err := s.Collection(internalName)
	if err != nil {
		return model.Collection{}, false, err
	}
	records := make([]map[string]any, 0)
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		row := make(map[string]any, len(rec.Metadata)+1)
		for k, v := range rec.Metadata {
			row[k] = v
		}
		row["id"] = rec.ID
		records = append(records, row)
		return true
	})
	if err != nil {
		return model.Collection{}, false, fmt.Errorf("list %s at LSN %d: %w", internalName, lsn, err)
	}
	if len(records) == 0 {
		return model.Collection{}, false, nil
	}
	sort.Slice(records, func(i, j int) bool {
		a, _ := records[i]["id"].(string)
		b, _ := records[j]["id"].(string)
		return a < b
	})
	return model.Collection{
		Name:    strings.TrimPrefix(internalName, UserCollectionPrefix),
		Schema:  schemaFromLibraConfig(col.Config()),
		Records: records,
	}, true, nil
}

func schemaFromLibraConfig(cfg libravdb.CollectionConfig) model.CollectionSchema {
	indexed := make(map[string]bool, len(cfg.IndexedFields))
	for _, f := range cfg.IndexedFields {
		indexed[f] = true
	}
	fields := make(map[string]model.CollectionField, len(cfg.MetadataSchema))
	for name, ft := range cfg.MetadataSchema {
		if name == "id" {
			continue
		}
		fields[name] = model.CollectionField{
			Type:    reverseFieldType(ft),
			Indexed: indexed[name],
		}
	}
	return model.CollectionSchema{Fields: fields}
}
