package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// PublishedSkillAtLSN reads the package record visible at snapshotLSN.
func (s *Store) PublishedSkillAtLSN(ctx context.Context, lsn uint64) (*model.Skill, error) {
	col, err := s.Collection(CollectionSkill)
	if err != nil {
		return nil, err
	}
	var found *libravdb.Record
	err = col.ListVisibleAtLSN(ctx, lsn, func(record *libravdb.Record) bool {
		found = record
		return false
	})
	if err != nil {
		return nil, fmt.Errorf("list skill at LSN %d: %w", lsn, err)
	}
	if found == nil {
		return nil, ErrSkillNotPublished
	}
	return skillFromRecord(found)
}

// Publications returns all publications in the ledger ordered by revision ascending.
func (s *Store) Publications(ctx context.Context) ([]model.Publication, error) {
	col, err := s.Collection(CollectionPublications)
	if err != nil {
		return nil, err
	}
	lsn, err := s.LatestLSN(ctx)
	if err != nil {
		return nil, err
	}
	var out []model.Publication
	var failure error
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		pub, decErr := publicationFromRecord(rec)
		if decErr != nil {
			failure = decErr
			return false
		}
		out = append(out, pub)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list publications: %w", err)
	}
	if failure != nil {
		return nil, failure
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision < out[j].Revision })
	return out, nil
}

// PublicationByID looks up a publication record by its unique publication_id.
func (s *Store) PublicationByID(ctx context.Context, pubID string) (*model.Publication, error) {
	col, err := s.Collection(CollectionPublications)
	if err != nil {
		return nil, err
	}
	lsn, err := s.LatestLSN(ctx)
	if err != nil {
		return nil, err
	}
	rec, err := col.GetAtLSN(ctx, pubID, lsn)
	if err != nil {
		return nil, fmt.Errorf("get publication %s: %w", pubID, err)
	}
	if rec == nil {
		return nil, nil
	}
	pub, err := publicationFromRecord(rec)
	if err != nil {
		return nil, err
	}
	return &pub, nil
}

// Tags returns all immutable SemVer tags sorted by revision ascending.
func (s *Store) Tags(ctx context.Context) ([]model.Tag, error) {
	col, err := s.Collection(CollectionTags)
	if err != nil {
		return nil, err
	}
	lsn, err := s.LatestLSN(ctx)
	if err != nil {
		return nil, err
	}
	var out []model.Tag
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		out = append(out, tagFromRecord(rec))
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Revision != out[j].Revision {
			return out[i].Revision < out[j].Revision
		}
		return out[i].Version < out[j].Version
	})
	return out, nil
}

// ResolveRevision resolves a revision number ("3") or SemVer tag ("1.0.0")
// to its Publication record.
func (s *Store) ResolveRevision(ctx context.Context, ref string) (*model.Publication, error) {
	if rev, err := strconv.ParseInt(ref, 10, 64); err == nil && rev > 0 {
		return s.findPublicationByRevision(ctx, rev)
	}
	tags, err := s.Tags(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tags {
		if t.Version == ref {
			return s.findPublicationByRevision(ctx, t.Revision)
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrRevisionNotFound, ref)
}

func (s *Store) findPublicationByRevision(ctx context.Context, rev int64) (*model.Publication, error) {
	pubs, err := s.Publications(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		if p.Revision == rev {
			cp := p
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("%w: revision %d", ErrRevisionNotFound, rev)
}

// NodesAtLSN returns all nodes visible at snapshotLSN sorted by ID.
func (s *Store) NodesAtLSN(ctx context.Context, lsn uint64) ([]model.Node, error) {
	col, err := s.Collection(CollectionNodes)
	if err != nil {
		return nil, err
	}
	var out []model.Node
	var failure error
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		n, decErr := nodeFromRecord(rec)
		if decErr != nil {
			failure = decErr
			return false
		}
		out = append(out, n)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list nodes at LSN %d: %w", lsn, err)
	}
	if failure != nil {
		return nil, failure
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// EdgesAtLSN returns all edges visible at snapshotLSN from the versioned edges
// collection, preserving multigraph edges and edge properties across reopens.
func (s *Store) EdgesAtLSN(ctx context.Context, lsn uint64, _ []model.Node) ([]model.Edge, error) {
	col, err := s.Collection(CollectionEdges)
	if err != nil {
		return nil, err
	}
	var edges []model.Edge
	var failure error
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		e, decErr := edgeFromRecord(rec)
		if decErr != nil {
			failure = decErr
			return false
		}
		edges = append(edges, e)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list edges at LSN %d: %w", lsn, err)
	}
	if failure != nil {
		return nil, failure
	}
	sortEdges(edges)
	return edges, nil
}

func edgeToMetadata(e model.Edge) (map[string]any, error) {
	pred, err := jsonString(e.Predicate)
	if err != nil {
		return nil, err
	}
	props, err := jsonString(e.Properties)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":         e.ID,
		"kind":       string(e.Kind),
		"from":       e.From,
		"to":         e.To,
		"label":      e.Label,
		"predicate":  pred,
		"properties": props,
	}, nil
}

func edgeFromRecord(rec *libravdb.Record) (model.Edge, error) {
	pred, err := metadataJSON[*model.Predicate](rec, "predicate")
	if err != nil {
		return model.Edge{}, err
	}
	props, err := metadataJSON[map[string]any](rec, "properties")
	if err != nil {
		return model.Edge{}, err
	}
	return model.Edge{
		ID:         metadataString(rec, "id"),
		Kind:       model.EdgeKind(metadataString(rec, "kind")),
		From:       metadataString(rec, "from"),
		To:         metadataString(rec, "to"),
		Label:      metadataString(rec, "label"),
		Predicate:  pred,
		Properties: props,
	}, nil
}

func edgeRecordID(e model.Edge) string {
	if e.ID != "" {
		return e.ID
	}
	return fmt.Sprintf("%s|%s|%s|%s", e.From, e.To, e.Kind, e.Label)
}

func sortEdges(edges []model.Edge) {
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].To != edges[j].To {
			return edges[i].To < edges[j].To
		}
		if edges[i].Kind != edges[j].Kind {
			return edges[i].Kind < edges[j].Kind
		}
		return edges[i].Label < edges[j].Label
	})
}

// ResourcesAtLSN returns all resource manifests visible at snapshotLSN.
func (s *Store) ResourcesAtLSN(ctx context.Context, lsn uint64) ([]model.Resource, error) {
	col, err := s.Collection(CollectionResources)
	if err != nil {
		return nil, err
	}
	var out []model.Resource
	var failure error
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		r, decErr := resourceFromRecord(rec)
		if decErr != nil {
			failure = decErr
			return false
		}
		out = append(out, r)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list resources at LSN %d: %w", lsn, err)
	}
	if failure != nil {
		return nil, failure
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DependenciesAtLSN returns all dependency records visible at snapshotLSN.
func (s *Store) DependenciesAtLSN(ctx context.Context, lsn uint64) ([]model.Dependency, error) {
	col, err := s.Collection(CollectionDependencies)
	if err != nil {
		return nil, err
	}
	var out []model.Dependency
	var failure error
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		d, decErr := dependencyFromRecord(rec)
		if decErr != nil {
			failure = decErr
			return false
		}
		out = append(out, d)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("list dependencies at LSN %d: %w", lsn, err)
	}
	if failure != nil {
		return nil, failure
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// SnapshotDraftAtLSN reconstructs a Draft representing the exact published
// state at snapshotLSN (used by rollback and historical export).
func (s *Store) SnapshotDraftAtLSN(ctx context.Context, lsn uint64) (*model.Draft, error) {
	skill, err := s.PublishedSkillAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	nodes, err := s.NodesAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	edges, err := s.EdgesAtLSN(ctx, lsn, nodes)
	if err != nil {
		return nil, err
	}
	resources, err := s.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	deps, err := s.DependenciesAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	collections, err := s.CollectionsAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	draftRes := make([]model.DraftResource, len(resources))
	for i, r := range resources {
		draftRes[i] = model.DraftResource{Resource: r}
	}
	return &model.Draft{
		Version:      model.DraftVersion,
		EntryNode:    skill.EntryNode,
		Skill:        *skill,
		Nodes:        nodes,
		Edges:        edges,
		Resources:    draftRes,
		Dependencies: deps,
		Collections:  collections,
	}, nil
}

// --- Metadata codecs ---

func nodeToMetadata(n model.Node) (map[string]any, error) {
	tools, err := jsonString(n.Tools)
	if err != nil {
		return nil, err
	}
	scripts, err := jsonString(n.Scripts)
	if err != nil {
		return nil, err
	}
	refs, err := jsonString(n.References)
	if err != nil {
		return nil, err
	}
	assets, err := jsonString(n.Assets)
	if err != nil {
		return nil, err
	}
	fewshot, err := jsonString(n.Fewshot)
	if err != nil {
		return nil, err
	}
	inSchema, err := jsonString(n.InputSchema)
	if err != nil {
		return nil, err
	}
	outSchema, err := jsonString(n.OutputSchema)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":            n.ID,
		"kind":          string(n.Kind),
		"title":         n.Title,
		"instructions":  n.Instructions,
		"tools":         tools,
		"scripts":       scripts,
		"references":    refs,
		"assets":        assets,
		"fewshot":       fewshot,
		"input_schema":  inSchema,
		"output_schema": outSchema,
		"mode":          string(n.Mode),
		"max_steps":     n.MaxSteps,
		"subskill_ref":  n.SubskillRef,
		"revision":      int(n.Revision),
		"created_at":    n.CreatedAt,
		"updated_at":    n.UpdatedAt,
	}, nil
}

func nodeFromRecord(rec *libravdb.Record) (model.Node, error) {
	n := model.Node{
		ID:           metadataString(rec, "id"),
		Kind:         model.NodeKind(metadataString(rec, "kind")),
		Title:        metadataString(rec, "title"),
		Instructions: metadataString(rec, "instructions"),
		Mode:         model.ExecutionMode(metadataString(rec, "mode")),
		MaxSteps:     int(metadataInt(rec, "max_steps")),
		SubskillRef:  metadataString(rec, "subskill_ref"),
		Revision:     metadataInt(rec, "revision"),
		CreatedAt:    metadataString(rec, "created_at"),
		UpdatedAt:    metadataString(rec, "updated_at"),
	}
	if err := decodeNodeJSONFields(rec, &n); err != nil {
		return model.Node{}, err
	}
	return n, nil
}

func decodeNodeJSONFields(rec *libravdb.Record, n *model.Node) error {
	var err error
	if n.Tools, err = metadataJSON[[]string](rec, "tools"); err != nil {
		return err
	}
	if n.Scripts, err = metadataJSON[[]string](rec, "scripts"); err != nil {
		return err
	}
	if n.References, err = metadataJSON[[]string](rec, "references"); err != nil {
		return err
	}
	if n.Assets, err = metadataJSON[[]string](rec, "assets"); err != nil {
		return err
	}
	if n.Fewshot, err = metadataJSON[[]model.Example](rec, "fewshot"); err != nil {
		return err
	}
	if n.InputSchema, err = metadataJSON[*model.JSONSchema](rec, "input_schema"); err != nil {
		return err
	}
	n.OutputSchema, err = metadataJSON[*model.JSONSchema](rec, "output_schema")
	return err
}

func resourceToMetadata(r model.Resource) (map[string]any, error) {
	tags, err := jsonString(r.Tags)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":          r.ID,
		"name":        r.Name,
		"kind":        string(r.Kind),
		"description": r.Description,
		"media_type":  r.MediaType,
		"size":        int(r.Size),
		"sha256":      r.SHA256,
		"tags":        tags,
		"indexed":     r.Indexed,
		"read_only":   r.ReadOnly,
		"timeout_ms":  r.TimeoutMS,
	}, nil
}

func resourceFromRecord(rec *libravdb.Record) (model.Resource, error) {
	tags, err := metadataJSON[[]string](rec, "tags")
	if err != nil {
		return model.Resource{}, err
	}
	return model.Resource{
		ID:          metadataString(rec, "id"),
		Name:        metadataString(rec, "name"),
		Kind:        model.ResourceKind(metadataString(rec, "kind")),
		Description: metadataString(rec, "description"),
		MediaType:   metadataString(rec, "media_type"),
		Size:        metadataInt(rec, "size"),
		SHA256:      metadataString(rec, "sha256"),
		Tags:        tags,
		Indexed:     metadataBool(rec, "indexed"),
		ReadOnly:    metadataBool(rec, "read_only"),
		TimeoutMS:   int(metadataInt(rec, "timeout_ms")),
	}, nil
}

func chunkToMetadata(c model.ResourceChunk) map[string]any {
	return map[string]any{
		"id":            c.ID,
		"resource_id":   c.ResourceID,
		"resource_name": c.ResourceName,
		"sha256":        c.SHA256,
		"chunk_index":   c.ChunkIndex,
		"section":       c.Section,
		"start_line":    c.StartLine,
		"end_line":      c.EndLine,
		"start_byte":    c.StartByte,
		"end_byte":      c.EndByte,
		"content":       c.Content,
	}
}

func dependencyToMetadata(d model.Dependency) (map[string]any, error) {
	inSchema, err := jsonString(d.InputSchema)
	if err != nil {
		return nil, err
	}
	outSchema, err := jsonString(d.OutputSchema)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":                 d.ID,
		"target_skill":       d.TargetSkill,
		"target_skill_id":    d.TargetSkillID,
		"kind":               string(d.Kind),
		"version_constraint": d.VersionConstraint,
		"input_schema":       inSchema,
		"output_schema":      outSchema,
	}, nil
}

func publicationToMetadata(p model.Publication) (map[string]any, error) {
	manifest, err := jsonString(p.ResourceManifest)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"publication_id":    p.PublicationID,
		"revision":          int(p.Revision),
		"lsn":               int(p.LSN),
		"version":           p.Version,
		"source_revision":   int(p.SourceRevision),
		"message":           p.Message,
		"content_hash":      p.ContentHash,
		"resource_manifest": manifest,
		"created_at":        p.CreatedAt,
	}, nil
}

func publicationFromRecord(rec *libravdb.Record) (model.Publication, error) {
	manifest, err := metadataJSON[map[string]string](rec, "resource_manifest")
	if err != nil {
		return model.Publication{}, err
	}
	if manifest == nil {
		manifest = map[string]string{}
	}
	return model.Publication{
		PublicationID:    metadataString(rec, "publication_id"),
		Revision:         metadataInt(rec, "revision"),
		LSN:              uint64(metadataInt(rec, "lsn")),
		Version:          metadataString(rec, "version"),
		SourceRevision:   metadataInt(rec, "source_revision"),
		Message:          metadataString(rec, "message"),
		ContentHash:      metadataString(rec, "content_hash"),
		ResourceManifest: manifest,
		CreatedAt:        metadataString(rec, "created_at"),
	}, nil
}

func tagToMetadata(t model.Tag) map[string]any {
	return map[string]any{
		"version":        t.Version,
		"lsn":            int(t.LSN),
		"revision":       int(t.Revision),
		"publication_id": t.PublicationID,
		"created_at":     t.CreatedAt,
	}
}

func tagFromRecord(rec *libravdb.Record) model.Tag {
	return model.Tag{
		Version:       metadataString(rec, "version"),
		LSN:           uint64(metadataInt(rec, "lsn")),
		Revision:      metadataInt(rec, "revision"),
		PublicationID: metadataString(rec, "publication_id"),
		CreatedAt:     metadataString(rec, "created_at"),
	}
}

func metadataBool(rec *libravdb.Record, field string) bool {
	if rec == nil || rec.Metadata == nil {
		return false
	}
	v, ok := rec.Metadata[field].(bool)
	return ok && v
}

func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode json field: %w", err)
	}
	return string(b), nil
}
