package store

import "github.com/xDarkicex/libravdb/libravdb"

// The metadata schemas of a skill's collections (§3.4).
//
// The field names are the names the schema fixes. They are the names a
// record is written under, read back under, and exported under, so a
// database written by one version of libra-skill is readable by the next.
var (
	// SkillSchema is the schema of the package record.
	//
	// It carries the display name as well as the fields §3.4 lists: the
	// registry entry of §4 has a display name, and the cache is rebuilt
	// from the database, so the database has to be the place it comes from.
	SkillSchema = libravdb.MetadataSchema{
		"skill_id":           libravdb.StringField,
		"db_id":              libravdb.StringField,
		"name":               libravdb.StringField,
		"display_name":       libravdb.StringField,
		"kind":               libravdb.StringField,
		"state":              libravdb.StringField,
		"published_revision": libravdb.IntField,
		"published_lsn":      libravdb.IntField,
		"version":            libravdb.StringField,
		"description":        libravdb.StringField,
		"triggers":           libravdb.JSONField,
		"mode":               libravdb.StringField,
		"max_steps":          libravdb.IntField,
		"entry_node":         libravdb.StringField,
		"output_schema":      libravdb.JSONField,
		"required_tools":     libravdb.JSONField,
		"cleanup_policy":     libravdb.JSONField,
		"content_hash":       libravdb.StringField,
		"published_at":       libravdb.StringField,
	}

	// NodesSchema is the schema of the node collection.
	NodesSchema = libravdb.MetadataSchema{
		"id":            libravdb.StringField,
		"kind":          libravdb.StringField,
		"title":         libravdb.StringField,
		"instructions":  libravdb.StringField,
		"tools":         libravdb.JSONField,
		"scripts":       libravdb.JSONField,
		"references":    libravdb.JSONField,
		"assets":        libravdb.JSONField,
		"fewshot":       libravdb.JSONField,
		"input_schema":  libravdb.JSONField,
		"output_schema": libravdb.JSONField,
		"mode":          libravdb.StringField,
		"max_steps":     libravdb.IntField,
		"subskill_ref":  libravdb.StringField,
		"revision":      libravdb.IntField,
		"created_at":    libravdb.StringField,
		"updated_at":    libravdb.StringField,
	}

	// EdgesSchema is the schema of the versioned edge record collection.
	//
	// Native graph edges on `nodes` power live traversal, while `edges`
	// provides durable, reopen-safe AS OF LSN history for multigraph edges
	// and edge property updates (branch labels and predicates).
	EdgesSchema = libravdb.MetadataSchema{
		"id":         libravdb.StringField,
		"kind":       libravdb.StringField,
		"from":       libravdb.StringField,
		"to":         libravdb.StringField,
		"label":      libravdb.StringField,
		"predicate":  libravdb.JSONField,
		"properties": libravdb.JSONField,
	}

	// ResourcesSchema is the schema of the resource manifest collection.
	ResourcesSchema = libravdb.MetadataSchema{
		"id":          libravdb.StringField,
		"name":        libravdb.StringField,
		"kind":        libravdb.StringField,
		"description": libravdb.StringField,
		"media_type":  libravdb.StringField,
		"size":        libravdb.IntField,
		"sha256":      libravdb.StringField,
		"tags":        libravdb.JSONField,
		"indexed":     libravdb.BoolField,
		"read_only":   libravdb.BoolField,
		"timeout_ms":  libravdb.IntField,
	}

	// ResourceChunksSchema is the schema of the searchable chunk collection.
	ResourceChunksSchema = libravdb.MetadataSchema{
		"id":            libravdb.StringField,
		"resource_id":   libravdb.StringField,
		"resource_name": libravdb.StringField,
		"sha256":        libravdb.StringField,
		"chunk_index":   libravdb.IntField,
		"section":       libravdb.StringField,
		"start_line":    libravdb.IntField,
		"end_line":      libravdb.IntField,
		"start_byte":    libravdb.IntField,
		"end_byte":      libravdb.IntField,
		"content":       libravdb.StringField,
	}

	// DependenciesSchema is the schema of the dependency collection.
	DependenciesSchema = libravdb.MetadataSchema{
		"id":                 libravdb.StringField,
		"target_skill":       libravdb.StringField,
		"target_skill_id":    libravdb.StringField,
		"kind":               libravdb.StringField,
		"version_constraint": libravdb.StringField,
		"input_schema":       libravdb.JSONField,
		"output_schema":      libravdb.JSONField,
	}

	// PublicationsSchema is the schema of the publication ledger.
	PublicationsSchema = libravdb.MetadataSchema{
		"publication_id":    libravdb.StringField,
		"revision":          libravdb.IntField,
		"lsn":               libravdb.IntField,
		"version":           libravdb.StringField,
		"source_revision":   libravdb.IntField,
		"message":           libravdb.StringField,
		"content_hash":      libravdb.StringField,
		"resource_manifest": libravdb.JSONField,
		"created_at":        libravdb.StringField,
	}

	// TagsSchema is the schema of the SemVer tag collection.
	TagsSchema = libravdb.MetadataSchema{
		"version":        libravdb.StringField,
		"lsn":            libravdb.IntField,
		"revision":       libravdb.IntField,
		"publication_id": libravdb.StringField,
		"created_at":     libravdb.StringField,
	}
)
