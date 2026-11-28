package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// ErrSkillNotPublished is returned when a skill's database holds no
// published package record.
//
// A skill directory may exist without a published revision: the skill is
// still a draft.
var ErrSkillNotPublished = errors.New("skill has no published revision")

// PublishedSkill reads the published package record.
//
// The record is read at the latest LSN, which is the revision a caller sees
// when it does not pin one.
func (s *Store) PublishedSkill(ctx context.Context) (*model.Skill, error) {
	collection, err := s.Collection(CollectionSkill)
	if err != nil {
		return nil, err
	}
	lsn, err := s.LatestLSN(ctx)
	if err != nil {
		return nil, err
	}
	var found *libravdb.Record
	err = collection.ListVisibleAtLSN(ctx, lsn, func(record *libravdb.Record) bool {
		found = record
		return false
	})
	if err != nil {
		return nil, fmt.Errorf("list skill records: %w", err)
	}
	if found == nil {
		return nil, ErrSkillNotPublished
	}
	skill, err := skillFromRecord(found)
	if err != nil {
		return nil, err
	}
	return skill, nil
}

// WriteSkill writes the package record of a published revision.
//
// This is the authoritative write of the package record: it is the one the
// registry cache is rebuilt from. It is not yet the publication protocol of
// §5.2 — that protocol adds the journal, the object store and the resource
// chunks around this write — so a caller that publishes through this
// function alone has published a record without its manifest.
func (s *Store) WriteSkill(ctx context.Context, skill model.Skill) (uint64, error) {
	metadata, err := skillToMetadata(skill)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginEpochTx(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin epoch transaction: %w", err)
	}
	if err := tx.Upsert(ctx, CollectionSkill, skill.SkillID, nil, metadata); err != nil {
		return 0, fmt.Errorf("write skill record: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit skill record: %w", err)
	}
	return s.LatestLSN(ctx)
}

// Dependencies reads the cross-skill relationships of a skill.
//
// They are read at the latest LSN, like the package record.
func (s *Store) Dependencies(ctx context.Context) ([]model.Dependency, error) {
	collection, err := s.Collection(CollectionDependencies)
	if err != nil {
		return nil, err
	}
	lsn, err := s.LatestLSN(ctx)
	if err != nil {
		return nil, err
	}
	dependencies := make([]model.Dependency, 0)
	var failure error
	err = collection.ListVisibleAtLSN(ctx, lsn, func(record *libravdb.Record) bool {
		dependency, err := dependencyFromRecord(record)
		if err != nil {
			failure = err
			return false
		}
		dependencies = append(dependencies, dependency)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list dependencies: %w", err)
	}
	if failure != nil {
		return nil, failure
	}
	return dependencies, nil
}

// dependencyFromRecord reads a dependency record into the domain model.
func dependencyFromRecord(record *libravdb.Record) (model.Dependency, error) {
	dependency := model.Dependency{
		ID:                metadataString(record, "id"),
		TargetSkill:       metadataString(record, "target_skill"),
		TargetSkillID:     metadataString(record, "target_skill_id"),
		Kind:              model.DependencyKind(metadataString(record, "kind")),
		VersionConstraint: metadataString(record, "version_constraint"),
	}
	return dependency, nil
}

// skillFromRecord reads a package record into the domain model.
func skillFromRecord(record *libravdb.Record) (*model.Skill, error) {
	skill := &model.Skill{
		SkillID:      metadataString(record, "skill_id"),
		DBID:         metadataString(record, "db_id"),
		Name:         metadataString(record, "name"),
		DisplayName:  metadataString(record, "display_name"),
		Kind:         model.SkillKind(metadataString(record, "kind")),
		State:        model.SkillState(metadataString(record, "state")),
		Description:  metadataString(record, "description"),
		Version:      metadataString(record, "version"),
		Revision:     metadataInt(record, "published_revision"),
		PublishedLSN: uint64(metadataInt(record, "published_lsn")),
		ContentHash:  metadataString(record, "content_hash"),
		PublishedAt:  metadataString(record, "published_at"),
		Mode:         model.ExecutionMode(metadataString(record, "mode")),
		MaxSteps:     int(metadataInt(record, "max_steps")),
		EntryNode:    metadataString(record, "entry_node"),
	}
	triggers, err := metadataJSON[model.TriggerSpec](record, "triggers")
	if err != nil {
		return nil, err
	}
	skill.Triggers = triggers
	tools, err := metadataJSON[[]string](record, "required_tools")
	if err != nil {
		return nil, err
	}
	skill.RequiredTools = tools
	cleanup, err := metadataJSON[[]model.CleanupAction](record, "cleanup_policy")
	if err != nil {
		return nil, err
	}
	skill.CleanupPolicy = cleanup
	outputSchema, err := metadataJSON[map[string]any](record, "output_schema")
	if err != nil {
		return nil, err
	}
	if outputSchema != nil {
		schema := model.JSONSchema(outputSchema)
		skill.OutputSchema = &schema
	}
	return skill, nil
}

// skillToMetadata writes the domain model into a package record.
func skillToMetadata(skill model.Skill) (map[string]any, error) {
	triggers, err := json.Marshal(skill.Triggers)
	if err != nil {
		return nil, fmt.Errorf("encode triggers: %w", err)
	}
	tools, err := json.Marshal(skill.RequiredTools)
	if err != nil {
		return nil, fmt.Errorf("encode required tools: %w", err)
	}
	cleanup, err := json.Marshal(skill.CleanupPolicy)
	if err != nil {
		return nil, fmt.Errorf("encode cleanup policy: %w", err)
	}
	// A JSON column holds a document, so an absent schema is written as
	// the null document rather than as nothing at all.
	outputSchema := []byte("null")
	if skill.OutputSchema != nil {
		outputSchema, err = json.Marshal(*skill.OutputSchema)
		if err != nil {
			return nil, fmt.Errorf("encode output schema: %w", err)
		}
	}
	return map[string]any{
		"skill_id":           skill.SkillID,
		"db_id":              skill.DBID,
		"name":               skill.Name,
		"display_name":       skill.DisplayName,
		"kind":               string(skill.Kind),
		"state":              string(skill.State),
		"published_revision": skill.Revision,
		"published_lsn":      int64(skill.PublishedLSN),
		"version":            skill.Version,
		"description":        skill.Description,
		"triggers":           string(triggers),
		"mode":               string(skill.Mode),
		"max_steps":          int64(skill.MaxSteps),
		"entry_node":         skill.EntryNode,
		"output_schema":      string(outputSchema),
		"required_tools":     string(tools),
		"cleanup_policy":     string(cleanup),
		"content_hash":       skill.ContentHash,
		"published_at":       skill.PublishedAt,
	}, nil
}

// metadataString reads a string field of a record.
func metadataString(record *libravdb.Record, field string) string {
	value, _ := record.Metadata[field].(string)
	return value
}

// metadataInt reads an integer field of a record.
func metadataInt(record *libravdb.Record, field string) int64 {
	switch value := record.Metadata[field].(type) {
	case int64:
		return value
	case int:
		return int64(value)
	case int32:
		return int64(value)
	case float64:
		return int64(value)
	case string:
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return 0
		}
		return parsed
	}
	return 0
}

// metadataJSON reads a JSON field of a record.
//
// A JSON column comes back decoded: the value is the document itself, not
// its text. A value that is still text is read as a document.
func metadataJSON[T any](record *libravdb.Record, field string) (T, error) {
	var decoded T
	value, present := record.Metadata[field]
	if !present || value == nil {
		return decoded, nil
	}
	raw, err := jsonBytes(value)
	if err != nil {
		return decoded, fmt.Errorf("decode %s: %w", field, err)
	}
	if len(raw) == 0 {
		return decoded, nil
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return decoded, fmt.Errorf("decode %s: %w", field, err)
	}
	return decoded, nil
}

// jsonBytes renders a metadata value as JSON bytes.
func jsonBytes(value any) ([]byte, error) {
	switch typed := value.(type) {
	case string:
		return []byte(typed), nil
	case []byte:
		return typed, nil
	default:
		return json.Marshal(value)
	}
}
