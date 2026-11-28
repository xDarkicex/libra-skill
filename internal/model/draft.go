package model

// DraftVersion is the schema version of draft.json.
const DraftVersion = 1

// Draft is the staged, unpublished state of a skill package (§5.1).
//
// Authoring commands mutate Draft in draft.json under draft.lock; active
// sessions and routing never observe draft changes until commit publishes
// an immutable revision to .libravdb.
type Draft struct {
	Version      int             `json:"version"`
	DraftRev     int64           `json:"draft_rev"`
	BaseRevision int64           `json:"base_revision"`
	EntryNode    string          `json:"entry_node,omitempty"`
	Skill        Skill           `json:"skill"`
	Nodes        []Node          `json:"nodes"`
	Edges        []Edge          `json:"edges"`
	Resources    []DraftResource `json:"resources"`
	Dependencies []Dependency    `json:"dependencies"`
	Collections  []Collection    `json:"collections"`
}

// DraftResource pairs a typed resource descriptor with an optional working
// file path relative to the skill directory.
type DraftResource struct {
	Resource
	SourcePath string `json:"source_path,omitempty"`
}

// Publication is one immutable entry in the publications ledger (§3.4, §5.2).
type Publication struct {
	PublicationID    string            `json:"publication_id"`
	Revision         int64             `json:"revision"`
	LSN              uint64            `json:"lsn"`
	Version          string            `json:"version,omitempty"`
	SourceRevision   int64             `json:"source_revision,omitempty"`
	Message          string            `json:"message,omitempty"`
	ContentHash      string            `json:"content_hash"`
	ResourceManifest map[string]string `json:"resource_manifest"`
	CreatedAt        string            `json:"created_at"`
}

// Tag is an immutable SemVer pointer onto a durable publication LSN (§5.3).
type Tag struct {
	Version       string `json:"version"`
	LSN           uint64 `json:"lsn"`
	Revision      int64  `json:"revision"`
	PublicationID string `json:"publication_id"`
	CreatedAt     string `json:"created_at"`
}

// ResourceChunk is one versioned searchable text chunk extracted at commit
// from an indexed text or Markdown resource (§3.4, §6).
type ResourceChunk struct {
	ID           string `json:"id"`
	ResourceID   string `json:"resource_id"`
	ResourceName string `json:"resource_name"`
	SHA256       string `json:"sha256"`
	ChunkIndex   int    `json:"chunk_index"`
	Section      string `json:"section"`
	StartLine    int    `json:"start_line"`
	EndLine      int    `json:"end_line"`
	StartByte    int    `json:"start_byte"`
	EndByte      int    `json:"end_byte"`
	Content      string `json:"content"`
}
