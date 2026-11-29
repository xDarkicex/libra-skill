package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// Journal states for the recoverable publication protocol (§5.2).
const (
	JournalObjectsStaged = "objects_staged"
	JournalDBCommitted   = "db_committed"
)

// PublishJournal is the durable intent log written during commit (§5.2).
type PublishJournal struct {
	PublicationID    string            `json:"publication_id"`
	ExpectedBase     int64             `json:"expected_base"`
	TargetRevision   int64             `json:"target_revision"`
	Version          string            `json:"version,omitempty"`
	LSN              uint64            `json:"lsn,omitempty"`
	State            string            `json:"state"`
	ResourceManifest map[string]string `json:"resource_manifest"`
	Entry            registry.Entry    `json:"entry"`
}

// PublishOptions configures one publication commit.
type PublishOptions struct {
	ExpectedBase     int64
	Version          string
	Message          string
	SourceRevision   int64
	AllowUnreachable bool
	DepLookup        func(skillName string) []model.Dependency
}

// PublishResult describes a completed publication.
type PublishResult struct {
	Publication model.Publication `json:"publication"`
	Skill       model.Skill       `json:"skill"`
	Entry       registry.Entry    `json:"entry"`
}

// ValidationError wraps a failed draft validation so callers can inspect issues.
type ValidationError struct {
	Result model.ValidationResult
}

// Error returns the first validation issue rule and message, or a generic
// fallback when [ValidationError.Result] contains no issues.
func (e *ValidationError) Error() string {
	if len(e.Result.Issues) == 0 {
		return "draft validation failed"
	}
	first := e.Result.Issues[0]
	return fmt.Sprintf("validation failed (%s): %s", first.Rule, first.Message)
}

// GCResult summarizes an object-store garbage collection pass.
type GCResult struct {
	Kept       int   `json:"kept"`
	Removed    int   `json:"removed"`
	BytesFreed int64 `json:"bytes_freed"`
}

// Publish executes the lock-ordered, crash-safe publication protocol (§5.2).
//
// Lock hierarchy: publish.lock -> draft.lock -> registry.lock.
func Publish(ctx context.Context, dir string, cache *registry.Cache, projectOverlay string, opts PublishOptions) (*PublishResult, error) {
	pubLock, err := registry.Acquire(PublishLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer pubLock.Release()

	if _, err := recoverUnlocked(ctx, dir, cache, projectOverlay); err != nil {
		return nil, fmt.Errorf("recover prior publication: %w", err)
	}

	draftLock, err := registry.Acquire(DraftLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer draftLock.Release()

	return publishLocked(ctx, dir, cache, projectOverlay, opts)
}

func publishLocked(ctx context.Context, dir string, cache *registry.Cache, projectOverlay string, opts PublishOptions) (*PublishResult, error) {
	draft, err := LoadDraft(dir)
	if err != nil {
		return nil, err
	}
	if err := validateForPublish(dir, draft, opts); err != nil {
		return nil, err
	}
	if err := checkExpectedBase(ctx, dir, filepath.Base(dir), opts.ExpectedBase); err != nil {
		return nil, err
	}
	staged, err := stageResourcesAndChunks(dir, draft)
	if err != nil {
		return nil, err
	}
	pubID, err := newUUID()
	if err != nil {
		return nil, err
	}
	return executePublishCommit(ctx, dir, cache, projectOverlay, draft, staged, pubID, opts)
}

type stagedPayload struct {
	resources []model.Resource
	chunks    []model.ResourceChunk
	manifest  map[string]string
}

func executePublishCommit(
	ctx context.Context,
	dir string,
	cache *registry.Cache,
	projectOverlay string,
	draft *model.Draft,
	staged stagedPayload,
	pubID string,
	opts PublishOptions,
) (*PublishResult, error) {
	now := nowRFC3339()
	targetRev := opts.ExpectedBase + 1
	contentHash, err := computeContentHash(draft, staged.resources)
	if err != nil {
		return nil, err
	}
	skill := buildPublishedSkill(draft.Skill, draft.EntryNode, targetRev, opts.Version, contentHash, now)
	pub := model.Publication{
		PublicationID:    pubID,
		Revision:         targetRev,
		Version:          opts.Version,
		SourceRevision:   opts.SourceRevision,
		Message:          opts.Message,
		ContentHash:      contentHash,
		ResourceManifest: staged.manifest,
		CreatedAt:        now,
	}
	entry := buildRegistryEntry(dir, skill, draft.Dependencies)
	journal := PublishJournal{
		PublicationID:    pubID,
		ExpectedBase:     opts.ExpectedBase,
		TargetRevision:   targetRev,
		Version:          opts.Version,
		State:            JournalObjectsStaged,
		ResourceManifest: staged.manifest,
		Entry:            entry,
	}
	if err := writeJournal(dir, journal); err != nil {
		return nil, err
	}
	commitLSN, err := commitToDatabase(ctx, dir, skill, draft, staged, pub)
	if err != nil {
		return nil, err
	}
	skill.PublishedLSN = commitLSN
	pub.LSN = commitLSN
	entry.PublishedLSN = commitLSN
	journal.LSN = commitLSN
	journal.Entry = entry
	journal.State = JournalDBCommitted
	if err := writeJournal(dir, journal); err != nil {
		return nil, err
	}
	if err := updateRegistryCAS(cache, projectOverlay, entry, opts.ExpectedBase); err != nil {
		return nil, err
	}
	if err := finalizeDraftAfterPublish(dir, draft, skill, staged.resources); err != nil {
		return nil, err
	}
	if err := removeJournalIfExists(dir); err != nil {
		return nil, err
	}
	return &PublishResult{Publication: pub, Skill: skill, Entry: entry}, nil
}

func removeJournalIfExists(dir string) error {
	if err := os.Remove(PublishJournalPath(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove publish journal: %w", err)
	}
	return nil
}

// RecoverPublication reconciles an interrupted publication journal (§5.2).
//
// If state is objects_staged, recovery checks whether publications[publication_id]
// already exists in .libravdb before discarding the journal, closing the crash
// window between EpochTx.Commit and the journal update.
func RecoverPublication(ctx context.Context, dir string, cache *registry.Cache, projectOverlay string) (bool, error) {
	pubLock, err := registry.Acquire(PublishLockPath(dir), registry.LockTimeout)
	if err != nil {
		return false, err
	}
	defer pubLock.Release()
	return recoverUnlocked(ctx, dir, cache, projectOverlay)
}

func recoverUnlocked(ctx context.Context, dir string, cache *registry.Cache, projectOverlay string) (bool, error) {
	journal, err := readJournal(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if journal.State == JournalObjectsStaged {
		return recoverObjectsStaged(ctx, dir, cache, projectOverlay, journal)
	}
	if err := updateRegistryIdempotent(cache, projectOverlay, journal.Entry, journal.ExpectedBase); err != nil {
		return false, err
	}
	if err := removeJournalIfExists(dir); err != nil {
		return false, err
	}
	return true, nil
}

func recoverObjectsStaged(ctx context.Context, dir string, cache *registry.Cache, projectOverlay string, journal *PublishJournal) (bool, error) {
	committed, lsn, err := checkCommittedPublication(ctx, dir, journal.Entry.Name, journal.PublicationID)
	if err != nil {
		return false, err
	}
	if !committed {
		if err := removeJournalIfExists(dir); err != nil {
			return false, err
		}
		return true, nil
	}
	journal.LSN = lsn
	journal.Entry.PublishedLSN = lsn
	journal.State = JournalDBCommitted
	if err := writeJournal(dir, *journal); err != nil {
		return false, err
	}
	if err := updateRegistryIdempotent(cache, projectOverlay, journal.Entry, journal.ExpectedBase); err != nil {
		return false, err
	}
	if err := removeJournalIfExists(dir); err != nil {
		return false, err
	}
	return true, nil
}

func checkCommittedPublication(ctx context.Context, dir string, name string, pubID string) (bool, uint64, error) {
	st, err := OpenExisting(ctx, dir, name)
	if errors.Is(err, ErrDatabaseMissing) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	defer st.Close()
	pub, err := st.PublicationByID(ctx, pubID)
	if err != nil {
		return false, 0, err
	}
	if pub == nil {
		return false, 0, nil
	}
	if pub.LSN != 0 {
		return true, pub.LSN, nil
	}
	lsn, err := repairUnstampedPublicationLSN(ctx, st, *pub)
	if err != nil {
		return false, 0, err
	}
	return true, lsn, nil
}

// repairUnstampedPublicationLSN repairs skill, publication, and tag records
// when a crash occurred after EpochTx.Commit and before stampCommitLSN.
func repairUnstampedPublicationLSN(ctx context.Context, st *Store, pub model.Publication) (uint64, error) {
	lsn, err := st.LatestLSN(ctx)
	if err != nil {
		return 0, err
	}
	skill, err := st.PublishedSkillAtLSN(ctx, lsn)
	if err != nil {
		return 0, err
	}
	if err := stampCommitLSN(ctx, st, *skill, pub, lsn); err != nil {
		return 0, err
	}
	return lsn, nil
}

// BindTag creates an immutable SemVer tag pointing at the current published
// revision's LSN. Re-tagging an existing SemVer fails with ErrTagExists.
func BindTag(ctx context.Context, dir string, name string, semver string) (*model.Tag, error) {
	pubLock, err := registry.Acquire(PublishLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer pubLock.Release()

	st, err := OpenExisting(ctx, dir, name)
	if err != nil {
		return nil, err
	}
	defer st.Close()

	return bindTagInStore(ctx, st, semver)
}

func bindTagInStore(ctx context.Context, st *Store, semver string) (*model.Tag, error) {
	if err := ensureTagUnused(ctx, st, semver); err != nil {
		return nil, err
	}
	latest, lsn, err := latestPublishedRef(ctx, st)
	if err != nil {
		return nil, err
	}
	tag := model.Tag{
		Version:       semver,
		LSN:           lsn,
		Revision:      latest.Revision,
		PublicationID: latest.PublicationID,
		CreatedAt:     nowRFC3339(),
	}
	if err := writeTagRecord(ctx, st, tag); err != nil {
		return nil, err
	}
	return &tag, nil
}

func latestPublishedRef(ctx context.Context, st *Store) (model.Publication, uint64, error) {
	pubs, err := st.Publications(ctx)
	if err != nil {
		return model.Publication{}, 0, err
	}
	if len(pubs) == 0 {
		return model.Publication{}, 0, ErrSkillNotPublished
	}
	latest := pubs[len(pubs)-1]
	lsn := latest.LSN
	if lsn == 0 {
		lsn, err = st.LatestLSN(ctx)
		if err != nil {
			return model.Publication{}, 0, err
		}
	}
	return latest, lsn, nil
}

func writeTagRecord(ctx context.Context, st *Store, tag model.Tag) error {
	tx, err := st.db.BeginEpochTx(ctx)
	if err != nil {
		return fmt.Errorf("begin tag tx: %w", err)
	}
	if err := tx.Upsert(ctx, CollectionTags, tag.Version, nil, tagToMetadata(tag)); err != nil {
		return joinRollbackErr(ctx, tx, fmt.Errorf("write tag: %w", err))
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tag: %w", err)
	}
	return nil
}

// Rollback publishes a new immutable revision whose content is reconstructed
// from an earlier revision or SemVer tag (§5.3). It never rewrites history or
// repoints existing tags.
func Rollback(ctx context.Context, dir string, name string, cache *registry.Cache, projectOverlay string, ref string) (*PublishResult, error) {
	pubLock, err := registry.Acquire(PublishLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer pubLock.Release()

	draftLock, err := registry.Acquire(DraftLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer draftLock.Release()

	snapshot, currentBase, targetRev, err := loadRollbackSnapshot(ctx, dir, name, ref)
	if err != nil {
		return nil, err
	}
	nextDraftRev, err := nextMonotonicDraftRev(dir, currentBase)
	if err != nil {
		return nil, err
	}
	snapshot.BaseRevision = currentBase
	snapshot.DraftRev = nextDraftRev
	if err := writeDraftUnlocked(dir, snapshot); err != nil {
		return nil, err
	}
	return publishLocked(ctx, dir, cache, projectOverlay, PublishOptions{
		ExpectedBase:     currentBase,
		SourceRevision:   targetRev,
		Message:          fmt.Sprintf("rollback to revision %d", targetRev),
		AllowUnreachable: true,
	})
}

func loadRollbackSnapshot(ctx context.Context, dir string, name string, ref string) (*model.Draft, int64, int64, error) {
	st, err := OpenExisting(ctx, dir, name)
	if err != nil {
		return nil, 0, 0, err
	}
	defer st.Close()

	current, err := st.PublishedSkill(ctx)
	if err != nil {
		return nil, 0, 0, err
	}
	targetPub, err := st.ResolveRevision(ctx, ref)
	if err != nil {
		return nil, 0, 0, err
	}
	lsn := targetPub.LSN
	if lsn == 0 {
		lsn, err = st.LatestLSN(ctx)
		if err != nil {
			return nil, 0, 0, err
		}
	}
	snapshot, err := st.SnapshotDraftAtLSN(ctx, lsn)
	if err != nil {
		return nil, 0, 0, err
	}
	return snapshot, current.Revision, targetPub.Revision, nil
}

// GC deletes unreferenced objects under objects/sha256/ after checking all
// retained publications in .libravdb and draft.json (§5.2).
func GC(ctx context.Context, dir string, name string) (*GCResult, error) {
	pubLock, err := registry.Acquire(PublishLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer pubLock.Release()

	draftLock, err := registry.Acquire(DraftLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer draftLock.Release()

	referenced, err := collectReferencedHashes(ctx, dir, name)
	if err != nil {
		return nil, err
	}
	return sweepObjects(dir, referenced)
}

func collectReferencedHashes(ctx context.Context, dir string, name string) (map[string]bool, error) {
	refs := map[string]bool{}
	if err := collectDraftHashes(dir, refs); err != nil {
		return nil, err
	}
	if err := collectPublishedHashes(ctx, dir, name, refs); err != nil {
		return nil, err
	}
	return refs, nil
}

func collectDraftHashes(dir string, refs map[string]bool) error {
	draft, err := LoadDraft(dir)
	if errors.Is(err, ErrDraftMissing) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read draft for gc: %w", err)
	}
	for _, r := range draft.Resources {
		if r.SHA256 != "" {
			refs[r.SHA256] = true
		}
	}
	return nil
}

func nextMonotonicDraftRev(dir string, currentBase int64) (int64, error) {
	existing, err := LoadDraft(dir)
	if errors.Is(err, ErrDraftMissing) {
		return currentBase + 1, nil
	}
	if err != nil {
		return 0, err
	}
	if existing.DraftRev >= currentBase {
		return existing.DraftRev + 1, nil
	}
	return currentBase + 1, nil
}

func collectPublishedHashes(ctx context.Context, dir string, name string, refs map[string]bool) error {
	st, err := OpenExisting(ctx, dir, name)
	if errors.Is(err, ErrDatabaseMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer st.Close()
	pubs, err := st.Publications(ctx)
	if err != nil {
		return err
	}
	for _, p := range pubs {
		for _, hash := range p.ResourceManifest {
			if hash != "" {
				refs[hash] = true
			}
		}
	}
	return nil
}

func sweepObjects(dir string, referenced map[string]bool) (*GCResult, error) {
	root := filepath.Join(dir, ObjectsDir, ObjectsSHA256Dir)
	res := &GCResult{}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return res, nil
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		hash := entry.Name()
		if referenced[hash] {
			res.Kept++
			return nil
		}
		info, statErr := entry.Info()
		if statErr == nil {
			res.BytesFreed += info.Size()
		}
		if rmErr := os.Remove(path); rmErr != nil {
			return rmErr
		}
		res.Removed++
		return nil
	})
	return res, err
}

// --- Internal publication helpers ---

func checkExpectedBase(ctx context.Context, dir string, name string, expected int64) error {
	st, err := OpenExisting(ctx, dir, name)
	if errors.Is(err, ErrDatabaseMissing) {
		if expected != 0 {
			return fmt.Errorf("%w: expected %d, actual 0", ErrRevisionConflict, expected)
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer st.Close()
	skill, err := st.PublishedSkill(ctx)
	if errors.Is(err, ErrSkillNotPublished) {
		if expected != 0 {
			return fmt.Errorf("%w: expected %d, actual 0", ErrRevisionConflict, expected)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if skill.Revision != expected {
		return fmt.Errorf("%w: expected %d, actual %d", ErrRevisionConflict, expected, skill.Revision)
	}
	return nil
}

func validateForPublish(dir string, draft *model.Draft, opts PublishOptions) error {
	valOpts := model.ValidateOptions{
		ExpectedName:     filepath.Base(dir),
		AllowUnreachable: opts.AllowUnreachable,
		DepLookup:        opts.DepLookup,
		ResourceExists: func(r model.DraftResource) bool {
			return resourceBytesAvailable(dir, r)
		},
	}
	result := model.ValidateDraft(draft, valOpts)
	if !result.Valid {
		return &ValidationError{Result: result}
	}
	return nil
}

func resourceBytesAvailable(dir string, r model.DraftResource) bool {
	if r.SourcePath != "" {
		p, err := SafeResourceSource(dir, r.SourcePath)
		return err == nil && fileExists(p)
	}
	if ValidSHA256(r.SHA256) {
		p, err := ObjectPath(dir, r.SHA256)
		return err == nil && fileExists(p)
	}
	return false
}

func stageResourcesAndChunks(dir string, draft *model.Draft) (stagedPayload, error) {
	out := stagedPayload{
		resources: make([]model.Resource, 0, len(draft.Resources)),
		manifest:  make(map[string]string, len(draft.Resources)),
	}
	for _, dr := range draft.Resources {
		res, data, err := stageOneResource(dir, dr)
		if err != nil {
			return stagedPayload{}, err
		}
		out.resources = append(out.resources, res)
		out.manifest[res.ID] = res.SHA256
		out.chunks = append(out.chunks, ChunkResource(res, data)...)
	}
	return out, nil
}

func stageOneResource(dir string, dr model.DraftResource) (model.Resource, []byte, error) {
	res := dr.Resource
	if dr.SourcePath != "" {
		safePath, err := SafeResourceSource(dir, dr.SourcePath)
		if err != nil {
			return model.Resource{}, nil, fmt.Errorf("resource %q: %w", dr.ID, err)
		}
		data, err := os.ReadFile(safePath)
		if err != nil {
			return model.Resource{}, nil, fmt.Errorf("read resource %q: %w", dr.ID, err)
		}
		hash, err := PutObject(dir, data)
		if err != nil {
			return model.Resource{}, nil, err
		}
		res.SHA256 = hash
		res.Size = int64(len(data))
		return res, data, nil
	}
	data, err := GetObject(dir, res.SHA256)
	if err != nil {
		return model.Resource{}, nil, fmt.Errorf("load resource object %q: %w", dr.ID, err)
	}
	res.Size = int64(len(data))
	return res, data, nil
}

// ComputePublishedContentHash recomputes the canonical package content hash
// directly from the database records visible at lsn so integrity verification
// detects tampering of nodes, edges, resources, dependencies, or collections.
func (s *Store) ComputePublishedContentHash(ctx context.Context, lsn uint64) (string, error) {
	snap, err := s.SnapshotDraftAtLSN(ctx, lsn)
	if err != nil {
		return "", err
	}
	resources := make([]model.Resource, len(snap.Resources))
	for i, dr := range snap.Resources {
		resources[i] = dr.Resource
	}
	return computeContentHash(snap, resources)
}

func computeContentHash(draft *model.Draft, resources []model.Resource) (string, error) {
	canonical := struct {
		Name          string                `json:"name"`
		DisplayName   string                `json:"display_name"`
		Kind          model.SkillKind       `json:"kind"`
		Description   string                `json:"description"`
		Triggers      model.TriggerSpec     `json:"triggers"`
		Mode          model.ExecutionMode   `json:"mode"`
		MaxSteps      int                   `json:"max_steps"`
		RequiredTools []string              `json:"required_tools"`
		OutputSchema  *model.JSONSchema     `json:"output_schema"`
		CleanupPolicy []model.CleanupAction `json:"cleanup_policy"`
		Nodes         []model.Node          `json:"nodes"`
		Edges         []model.Edge          `json:"edges"`
		Resources     []model.Resource      `json:"resources"`
		Dependencies  []model.Dependency    `json:"dependencies"`
		Collections   []model.Collection    `json:"collections"`
	}{
		Name:          draft.Skill.Name,
		DisplayName:   draft.Skill.DisplayName,
		Kind:          draft.Skill.Kind,
		Description:   draft.Skill.Description,
		Triggers:      draft.Skill.Triggers,
		Mode:          draft.Skill.Mode,
		MaxSteps:      draft.Skill.MaxSteps,
		RequiredTools: nonNilStrings(draft.Skill.RequiredTools),
		OutputSchema:  draft.Skill.OutputSchema,
		CleanupPolicy: nonNilCleanup(draft.Skill.CleanupPolicy),
		Nodes:         canonicalNodes(draft.Nodes),
		Edges:         sortedEdgesCopy(draft.Edges),
		Resources:     canonicalResources(resources),
		Dependencies:  sortedDeps(draft.Dependencies),
		Collections:   canonicalCollections(draft.Collections),
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("hash content: %w", err)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func canonicalNodes(in []model.Node) []model.Node {
	out := make([]model.Node, len(in))
	for i, n := range in {
		n.Revision = 0
		n.Tools = nonNilStrings(n.Tools)
		n.Scripts = nonNilStrings(n.Scripts)
		n.References = nonNilStrings(n.References)
		n.Assets = nonNilStrings(n.Assets)
		if n.Fewshot == nil {
			n.Fewshot = []model.Example{}
		}
		out[i] = n
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func canonicalResources(in []model.Resource) []model.Resource {
	out := make([]model.Resource, len(in))
	for i, r := range in {
		r.Tags = nonNilStrings(r.Tags)
		out[i] = r
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func canonicalCollections(in []model.Collection) []model.Collection {
	out := make([]model.Collection, 0, len(in))
	for _, c := range in {
		if len(c.Records) == 0 {
			continue
		}
		recs := append([]map[string]any(nil), c.Records...)
		sort.Slice(recs, func(i, j int) bool {
			a, _ := recs[i]["id"].(string)
			b, _ := recs[j]["id"].(string)
			return a < b
		})
		out = append(out, model.Collection{Name: c.Name, Schema: c.Schema, Records: recs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilCleanup(in []model.CleanupAction) []model.CleanupAction {
	if in == nil {
		return []model.CleanupAction{}
	}
	return in
}

func sortedEdgesCopy(in []model.Edge) []model.Edge {
	out := append([]model.Edge(nil), in...)
	sortEdges(out)
	return out
}

func sortedDeps(in []model.Dependency) []model.Dependency {
	out := append([]model.Dependency(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func buildPublishedSkill(base model.Skill, entryNode string, rev int64, version string, contentHash string, now string) model.Skill {
	skill := base
	if entryNode != "" {
		skill.EntryNode = entryNode
	}
	skill.State = model.StatePublished
	skill.Revision = rev
	if version != "" {
		skill.Version = version
	}
	skill.ContentHash = contentHash
	skill.PublishedAt = now
	return skill
}

func buildRegistryEntry(dir string, skill model.Skill, deps []model.Dependency) registry.Entry {
	regDeps := make([]registry.Dependency, 0, len(deps))
	for _, d := range deps {
		regDeps = append(regDeps, registry.Dependency{
			Target:     d.TargetSkill,
			Kind:       string(d.Kind),
			Constraint: d.VersionConstraint,
		})
	}
	return registry.Entry{
		SkillID:           skill.SkillID,
		DBID:              skill.DBID,
		Name:              skill.Name,
		DisplayName:       skill.DisplayName,
		Kind:              string(skill.Kind),
		Path:              dir,
		Version:           skill.Version,
		PublishedRevision: skill.Revision,
		PublishedLSN:      skill.PublishedLSN,
		Description:       skill.Description,
		Triggers:          skill.Triggers,
		Mode:              string(skill.Mode),
		MaxSteps:          skill.MaxSteps,
		Dependencies:      regDeps,
		ContentHash:       skill.ContentHash,
		PublishedAt:       skill.PublishedAt,
	}
}

func commitToDatabase(
	ctx context.Context,
	dir string,
	skill model.Skill,
	draft *model.Draft,
	staged stagedPayload,
	pub model.Publication,
) (uint64, error) {
	st, err := Open(ctx, dir, skill.Name)
	if err != nil {
		return 0, err
	}
	defer st.Close()

	unchangedTuples, err := prepareDatabaseForPublish(ctx, st, draft, pub.Version)
	if err != nil {
		return 0, err
	}
	commitLSN, err := commitEpochTx(ctx, st, skill, draft, staged, pub, unchangedTuples)
	if err != nil {
		return 0, err
	}
	if err := stampCommitLSN(ctx, st, skill, pub, commitLSN); err != nil {
		return 0, err
	}
	return commitLSN, nil
}

func prepareDatabaseForPublish(ctx context.Context, st *Store, draft *model.Draft, version string) (map[string]bool, error) {
	if version != "" {
		if err := ensureTagUnused(ctx, st, version); err != nil {
			return nil, err
		}
	}
	if err := ensureUserCollections(ctx, st, draft.Collections); err != nil {
		return nil, err
	}
	return clearChangedEdgesBeforeCommit(ctx, st, draft.Nodes, draft.Edges)
}

func commitEpochTx(
	ctx context.Context,
	st *Store,
	skill model.Skill,
	draft *model.Draft,
	staged stagedPayload,
	pub model.Publication,
	unchangedTuples map[string]bool,
) (uint64, error) {
	tx, err := st.db.BeginEpochTx(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin publish epoch tx: %w", err)
	}
	if err := stagePublishTx(ctx, st, tx, skill, draft, staged, pub, unchangedTuples); err != nil {
		return 0, joinRollbackErr(ctx, tx, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit publish epoch tx: %w", err)
	}
	return st.LatestLSN(ctx)
}

// stampCommitLSN records the exact durable EpochTx commit LSN onto the skill,
// publication ledger, and optional SemVer tag so historical AS OF LSN reads
// and rollbacks always resolve to the exact snapshot LSN.
func stampCommitLSN(ctx context.Context, st *Store, skill model.Skill, pub model.Publication, lsn uint64) error {
	skill.PublishedLSN = lsn
	pub.LSN = lsn
	skillMeta, err := skillToMetadata(skill)
	if err != nil {
		return err
	}
	return st.db.WithTx(ctx, func(tx libravdb.Tx) error {
		if err := tx.Upsert(ctx, CollectionSkill, skill.SkillID, nil, skillMeta); err != nil {
			return fmt.Errorf("stamp skill lsn: %w", err)
		}
		pubMeta, err := publicationToMetadata(pub)
		if err != nil {
			return err
		}
		if err := tx.Upsert(ctx, CollectionPublications, pub.PublicationID, nil, pubMeta); err != nil {
			return fmt.Errorf("stamp publication lsn: %w", err)
		}
		if pub.Version == "" {
			return nil
		}
		tag := model.Tag{
			Version:       pub.Version,
			LSN:           lsn,
			Revision:      pub.Revision,
			PublicationID: pub.PublicationID,
			CreatedAt:     pub.CreatedAt,
		}
		return tx.Upsert(ctx, CollectionTags, tag.Version, nil, tagToMetadata(tag))
	})
}

func ensureTagUnused(ctx context.Context, st *Store, version string) error {
	tags, err := st.Tags(ctx)
	if err != nil {
		return err
	}
	for _, t := range tags {
		if t.Version == version {
			return fmt.Errorf("%w: %s", ErrTagExists, version)
		}
	}
	return nil
}

func stagePublishTx(
	ctx context.Context,
	st *Store,
	tx *libravdb.EpochTx,
	skill model.Skill,
	draft *model.Draft,
	staged stagedPayload,
	pub model.Publication,
	unchangedTuples map[string]bool,
) error {
	skillMeta, err := skillToMetadata(skill)
	if err != nil {
		return err
	}
	if err := tx.Upsert(ctx, CollectionSkill, skill.SkillID, nil, skillMeta); err != nil {
		return fmt.Errorf("upsert skill: %w", err)
	}
	if err := syncNodesAndEdgesTx(ctx, st, tx, draft.Nodes, draft.Edges, skill.Revision, unchangedTuples); err != nil {
		return err
	}
	if err := syncEdgeRecordsTx(ctx, st, tx, draft.Edges); err != nil {
		return err
	}
	if err := syncResourcesTx(ctx, st, tx, staged.resources); err != nil {
		return err
	}
	if err := syncChunksTx(ctx, st, tx, staged.chunks); err != nil {
		return err
	}
	if err := syncDepsTx(ctx, st, tx, draft.Dependencies); err != nil {
		return err
	}
	if err := syncUserCollectionsTx(ctx, st, tx, draft.Collections); err != nil {
		return err
	}
	return writePublicationAndTagTx(ctx, tx, pub)
}

func syncNodesAndEdgesTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, nodes []model.Node, edges []model.Edge, rev int64, unchangedTuples map[string]bool) error {
	existing, err := existingRecordIDs(ctx, st, CollectionNodes)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		keep[n.ID] = true
		n.Revision = rev
		meta, err := nodeToMetadata(n)
		if err != nil {
			return err
		}
		if err := tx.Upsert(ctx, CollectionNodes, n.ID, nil, meta); err != nil {
			return fmt.Errorf("upsert node %q: %w", n.ID, err)
		}
	}
	if err := deleteRemovedIDs(ctx, tx, CollectionNodes, existing, keep); err != nil {
		return err
	}
	for _, e := range edges {
		if unchangedTuples[edgeKey(e.From, e.To, e.Kind)] {
			continue
		}
		if err := addEdgeTx(ctx, tx, e); err != nil {
			return err
		}
	}
	return nil
}

type edgeTuple struct {
	src  uint64
	tgt  uint64
	kind uint8
}

// clearChangedEdgesBeforeCommit compares existing edges (including properties)
// against desired edges per (from, to, kind) tuple. Any tuple whose property
// set changed or was removed is cleared in its own pre-commit graph transaction
// so libraVDB's EpochTx adds-before-removes ordering never deletes newly added
// edges. Historical AS OF LSN reads at earlier LSNs remain unaffected.
func clearChangedEdgesBeforeCommit(ctx context.Context, st *Store, nodes []model.Node, desired []model.Edge) (map[string]bool, error) {
	col, err := st.Collection(CollectionNodes)
	if err != nil {
		return nil, err
	}
	gr := col.GetGraph()
	if gr == nil {
		return map[string]bool{}, nil
	}
	desiredProps, err := groupDesiredEdgeProps(desired)
	if err != nil {
		return nil, err
	}
	existingProps, existingTuples, err := collectExistingEdgeProps(ctx, st, gr, nodes)
	if err != nil {
		return nil, err
	}
	unchanged, toRemove := diffEdgeTuples(existingProps, desiredProps, existingTuples)
	if err := removeGraphTuples(ctx, st, toRemove); err != nil {
		return nil, err
	}
	return unchanged, nil
}

func groupDesiredEdgeProps(desired []model.Edge) (map[string][]string, error) {
	grouped := map[string][]string{}
	for _, e := range desired {
		props, err := encodeEdgeProperties(e)
		if err != nil {
			return nil, err
		}
		key := edgeKey(e.From, e.To, e.Kind)
		grouped[key] = append(grouped[key], string(props))
	}
	for k := range grouped {
		sort.Strings(grouped[k])
	}
	return grouped, nil
}

func collectExistingEdgeProps(ctx context.Context, st *Store, gr libravdb.Graph, nodes []model.Node) (map[string][]string, map[string]edgeTuple, error) {
	grouped := map[string][]string{}
	tuples := map[string]edgeTuple{}
	for _, n := range nodes {
		if err := collectNodeEdgeProps(ctx, st, gr, n.ID, grouped, tuples); err != nil {
			return nil, nil, err
		}
	}
	for k := range grouped {
		sort.Strings(grouped[k])
	}
	return grouped, tuples, nil
}

func collectNodeEdgeProps(ctx context.Context, st *Store, gr libravdb.Graph, srcID string, grouped map[string][]string, tuples map[string]edgeTuple) error {
	srcNodeID, err := st.db.GetNodeID(ctx, CollectionNodes, srcID)
	if err != nil {
		return nil
	}
	views, err := gr.NeighborsWithProperties(srcNodeID)
	if err != nil {
		return nil
	}
	for _, v := range views {
		_, tgtID, err := st.db.ResolveNodeID(ctx, v.Edge.Target)
		if err != nil {
			continue
		}
		kind, ok := EdgeKindFromNumber(v.Edge.GetKind())
		if !ok {
			continue
		}
		key := edgeKey(srcID, tgtID, kind)
		grouped[key] = append(grouped[key], normalizeStoredEdgeProps(v.Properties))
		tuples[key] = edgeTuple{src: srcNodeID, tgt: v.Edge.Target, kind: v.Edge.GetKind()}
	}
	return nil
}

func normalizeStoredEdgeProps(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) > 1 && raw[0] != '{' {
		raw = raw[1:]
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return string(raw)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

func diffEdgeTuples(existing map[string][]string, desired map[string][]string, tuples map[string]edgeTuple) (map[string]bool, []edgeTuple) {
	unchanged := map[string]bool{}
	var toRemove []edgeTuple
	for key, existList := range existing {
		wantList := desired[key]
		if equalStringSlices(existList, wantList) {
			unchanged[key] = true
			continue
		}
		// libraVDB's RemoveEdge removes one matching edge per call, so emit
		// one removal per existing edge in the multigraph tuple.
		for range existList {
			toRemove = append(toRemove, tuples[key])
		}
	}
	return unchanged, toRemove
}

func equalStringSlices(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func removeGraphTuples(ctx context.Context, st *Store, tuples []edgeTuple) error {
	if len(tuples) == 0 {
		return nil
	}
	tx, err := st.db.BeginEpochTx(ctx)
	if err != nil {
		return fmt.Errorf("begin edge cleanup tx: %w", err)
	}
	for _, t := range tuples {
		if err := tx.RemoveGraphEdge(CollectionNodes, t.src, t.tgt, t.kind); err != nil {
			return joinRollbackErr(ctx, tx, fmt.Errorf("remove changed edge: %w", err))
		}
	}
	return tx.Commit(ctx)
}

func joinRollbackErr(ctx context.Context, tx interface{ Rollback(context.Context) error }, orig error) error {
	if rbErr := tx.Rollback(ctx); rbErr != nil {
		return errors.Join(orig, fmt.Errorf("rollback tx: %w", rbErr))
	}
	return orig
}

func edgeKey(from string, to string, kind model.EdgeKind) string {
	return from + "\x00" + to + "\x00" + string(kind)
}

func addEdgeTx(ctx context.Context, tx *libravdb.EpochTx, e model.Edge) error {
	src, err := tx.LookupNodeID(ctx, CollectionNodes, e.From)
	if err != nil {
		return fmt.Errorf("lookup edge source %q: %w", e.From, err)
	}
	tgt, err := tx.LookupNodeID(ctx, CollectionNodes, e.To)
	if err != nil {
		return fmt.Errorf("lookup edge target %q: %w", e.To, err)
	}
	kindNum, ok := EdgeKindNumber(e.Kind)
	if !ok {
		return fmt.Errorf("unknown edge kind %q", e.Kind)
	}
	props, err := encodeEdgeProperties(e)
	if err != nil {
		return err
	}
	if len(props) == 0 {
		return tx.AddGraphEdge(CollectionNodes, src, tgt, 1, kindNum)
	}
	return tx.AddGraphEdgeWithPropertiesJSON(CollectionNodes, src, tgt, 1, kindNum, props)
}

func encodeEdgeProperties(e model.Edge) ([]byte, error) {
	props := map[string]any{}
	if e.ID != "" {
		props["id"] = e.ID
	}
	if e.Label != "" {
		props["label"] = e.Label
	}
	if e.Predicate != nil {
		props["predicate"] = e.Predicate
	}
	if len(props) == 0 {
		return nil, nil
	}
	return json.Marshal(props)
}

func syncEdgeRecordsTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, edges []model.Edge) error {
	existing, err := existingRecordIDs(ctx, st, CollectionEdges)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(edges))
	for _, e := range edges {
		id := edgeRecordID(e)
		keep[id] = true
		meta, err := edgeToMetadata(e)
		if err != nil {
			return err
		}
		if err := tx.Upsert(ctx, CollectionEdges, id, nil, meta); err != nil {
			return fmt.Errorf("upsert edge %q: %w", id, err)
		}
	}
	return deleteRemovedIDs(ctx, tx, CollectionEdges, existing, keep)
}

func syncResourcesTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, resources []model.Resource) error {
	existing, err := existingRecordIDs(ctx, st, CollectionResources)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(resources))
	for _, r := range resources {
		keep[r.ID] = true
		meta, err := resourceToMetadata(r)
		if err != nil {
			return err
		}
		if err := tx.Upsert(ctx, CollectionResources, r.ID, nil, meta); err != nil {
			return fmt.Errorf("upsert resource %q: %w", r.ID, err)
		}
	}
	return deleteRemovedIDs(ctx, tx, CollectionResources, existing, keep)
}

func syncChunksTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, chunks []model.ResourceChunk) error {
	existing, err := existingRecordIDs(ctx, st, CollectionResourceChunks)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(chunks))
	for _, c := range chunks {
		keep[c.ID] = true
		if err := tx.Upsert(ctx, CollectionResourceChunks, c.ID, nil, chunkToMetadata(c)); err != nil {
			return fmt.Errorf("upsert chunk %q: %w", c.ID, err)
		}
	}
	return deleteRemovedIDs(ctx, tx, CollectionResourceChunks, existing, keep)
}

func syncDepsTx(ctx context.Context, st *Store, tx *libravdb.EpochTx, deps []model.Dependency) error {
	existing, err := existingRecordIDs(ctx, st, CollectionDependencies)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(deps))
	for _, d := range deps {
		keep[d.ID] = true
		meta, err := dependencyToMetadata(d)
		if err != nil {
			return err
		}
		if err := tx.Upsert(ctx, CollectionDependencies, d.ID, nil, meta); err != nil {
			return fmt.Errorf("upsert dependency %q: %w", d.ID, err)
		}
	}
	return deleteRemovedIDs(ctx, tx, CollectionDependencies, existing, keep)
}

func writePublicationAndTagTx(ctx context.Context, tx *libravdb.EpochTx, pub model.Publication) error {
	pubMeta, err := publicationToMetadata(pub)
	if err != nil {
		return err
	}
	if err := tx.Upsert(ctx, CollectionPublications, pub.PublicationID, nil, pubMeta); err != nil {
		return fmt.Errorf("write publication: %w", err)
	}
	if pub.Version == "" {
		return nil
	}
	tag := model.Tag{
		Version:       pub.Version,
		LSN:           pub.LSN,
		Revision:      pub.Revision,
		PublicationID: pub.PublicationID,
		CreatedAt:     pub.CreatedAt,
	}
	return tx.Upsert(ctx, CollectionTags, tag.Version, nil, tagToMetadata(tag))
}

func existingRecordIDs(ctx context.Context, st *Store, colName string) ([]string, error) {
	col, err := st.Collection(colName)
	if err != nil {
		return nil, err
	}
	lsn, err := st.LatestLSN(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		ids = append(ids, rec.ID)
		return true
	})
	return ids, err
}

func deleteRemovedIDs(ctx context.Context, tx *libravdb.EpochTx, colName string, existing []string, keep map[string]bool) error {
	for _, id := range existing {
		if keep[id] {
			continue
		}
		if err := tx.Delete(ctx, colName, id); err != nil {
			return fmt.Errorf("delete %s/%s: %w", colName, id, err)
		}
	}
	return nil
}

func writeJournal(dir string, j PublishJournal) error {
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return fmt.Errorf("encode publish journal: %w", err)
	}
	return writeFileAtomic(PublishJournalPath(dir), append(raw, '\n'))
}

func readJournal(dir string) (*PublishJournal, error) {
	raw, err := os.ReadFile(PublishJournalPath(dir))
	if err != nil {
		return nil, err
	}
	var j PublishJournal
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("parse publish journal: %w", err)
	}
	return &j, nil
}

func updateRegistryCAS(cache *registry.Cache, projectOverlay string, entry registry.Entry, expectedBase int64) error {
	if cache == nil {
		return nil
	}
	return cache.Update(func(reg *registry.Registry) error {
		target := registryTargetMap(reg, projectOverlay)
		existing, ok := target[entry.Name]
		if ok && existing.PublishedRevision != expectedBase {
			return fmt.Errorf("%w: registry at revision %d, expected %d", ErrRevisionConflict, existing.PublishedRevision, expectedBase)
		}
		if !ok && expectedBase != 0 {
			return fmt.Errorf("%w: registry missing %q, expected revision %d", ErrRevisionConflict, entry.Name, expectedBase)
		}
		target[entry.Name] = entry
		return nil
	})
}

func updateRegistryIdempotent(cache *registry.Cache, projectOverlay string, entry registry.Entry, expectedBase int64) error {
	if cache == nil {
		return nil
	}
	return cache.Update(func(reg *registry.Registry) error {
		target := registryTargetMap(reg, projectOverlay)
		existing, ok := target[entry.Name]
		if ok && existing.PublishedRevision >= entry.PublishedRevision {
			return nil
		}
		if ok && existing.PublishedRevision != expectedBase {
			return fmt.Errorf("%w: registry at revision %d, expected %d", ErrRevisionConflict, existing.PublishedRevision, expectedBase)
		}
		target[entry.Name] = entry
		return nil
	})
}

func registryTargetMap(reg *registry.Registry, projectOverlay string) map[string]registry.Entry {
	if strings.TrimSpace(projectOverlay) == "" {
		if reg.Skills == nil {
			reg.Skills = map[string]registry.Entry{}
		}
		return reg.Skills
	}
	if reg.Projects == nil {
		reg.Projects = map[string]map[string]registry.Entry{}
	}
	if reg.Projects[projectOverlay] == nil {
		reg.Projects[projectOverlay] = map[string]registry.Entry{}
	}
	return reg.Projects[projectOverlay]
}

func finalizeDraftAfterPublish(dir string, draft *model.Draft, skill model.Skill, staged []model.Resource) error {
	draft.BaseRevision = skill.Revision
	draft.Skill = skill
	byID := make(map[string]model.Resource, len(staged))
	for _, r := range staged {
		byID[r.ID] = r
	}
	for i, dr := range draft.Resources {
		if r, ok := byID[dr.ID]; ok {
			draft.Resources[i].Resource = r
		}
	}
	return writeDraftUnlocked(dir, draft)
}
