package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// The files and directories inside one skill directory (§3.3).
const (
	DraftFile          = "draft.json"
	DraftLockFile      = "draft.lock"
	PublishLockFile    = "publish.lock"
	PublishJournalFile = "publish.journal.json"
	ObjectsDir         = "objects"
	ObjectsSHA256Dir   = "sha256"
	ScriptsDir         = "scripts"
	ReferencesDir      = "references"
	AssetsDir          = "assets"
)

// Sentinel errors for draft and publication operations.
var (
	ErrSkillExists      = errors.New("skill already exists")
	ErrDraftMissing     = errors.New("skill draft does not exist")
	ErrRevisionConflict = errors.New("expected base revision does not match published revision")
	ErrTagExists        = errors.New("tag already exists")
	ErrRevisionNotFound = errors.New("revision or tag not found")
	ErrInvalidHash      = errors.New("invalid sha256 object hash")
)

// DraftPath returns the path to draft.json inside a skill directory.
func DraftPath(dir string) string { return filepath.Join(dir, DraftFile) }

// DraftLockPath returns the path to draft.lock inside a skill directory.
func DraftLockPath(dir string) string { return filepath.Join(dir, DraftLockFile) }

// PublishLockPath returns the path to publish.lock inside a skill directory.
func PublishLockPath(dir string) string { return filepath.Join(dir, PublishLockFile) }

// PublishJournalPath returns the path to publish.journal.json inside dir.
func PublishJournalPath(dir string) string { return filepath.Join(dir, PublishJournalFile) }

// CreateOptions configures a newly created skill draft.
type CreateOptions struct {
	Kind        model.SkillKind
	Description string
	DisplayName string
	Mode        model.ExecutionMode
	MaxSteps    int
}

// CreateDraft initializes a new skill directory and writes its initial
// draft.json under draft.lock. It fails with ErrSkillExists if the skill
// already has a draft or a database.
func CreateDraft(dir string, name string, opts CreateOptions) (*model.Draft, error) {
	if !registry.ValidSkillName(name) {
		return nil, fmt.Errorf("invalid skill name %q", name)
	}
	if err := ensureAbsent(dir, name); err != nil {
		return nil, err
	}
	if err := createSkillDirs(dir); err != nil {
		return nil, err
	}
	lock, err := registry.Acquire(DraftLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	if err := ensureAbsent(dir, name); err != nil {
		return nil, err
	}
	draft, err := newInitialDraft(name, opts)
	if err != nil {
		return nil, err
	}
	if err := writeDraftUnlocked(dir, draft); err != nil {
		return nil, err
	}
	return draft, nil
}

// LoadDraft reads draft.json from dir without modifying it.
func LoadDraft(dir string) (*model.Draft, error) {
	raw, err := os.ReadFile(DraftPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrDraftMissing, DraftPath(dir))
	}
	if err != nil {
		return nil, fmt.Errorf("read draft: %w", err)
	}
	var draft model.Draft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return nil, fmt.Errorf("parse draft: %w", err)
	}
	normalizeDraft(&draft)
	return &draft, nil
}

// UpdateDraft loads draft.json, applies change, increments DraftRev, and
// writes it atomically under draft.lock.
func UpdateDraft(dir string, change func(*model.Draft) error) (*model.Draft, error) {
	lock, err := registry.Acquire(DraftLockPath(dir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	draft, err := LoadDraft(dir)
	if err != nil {
		return nil, err
	}
	if err := change(draft); err != nil {
		return nil, err
	}
	draft.DraftRev++
	if err := writeDraftUnlocked(dir, draft); err != nil {
		return nil, err
	}
	return draft, nil
}

// CloneDraft copies an existing skill draft into a new skill directory with
// fresh package and database identities and BaseRevision reset to 0.
func CloneDraft(srcDir string, dstDir string, dstName string) (*model.Draft, error) {
	if !registry.ValidSkillName(dstName) {
		return nil, fmt.Errorf("invalid skill name %q", dstName)
	}
	if err := ensureAbsent(dstDir, dstName); err != nil {
		return nil, err
	}
	src, err := LoadDraft(srcDir)
	if err != nil {
		return nil, err
	}
	if err := createSkillDirs(dstDir); err != nil {
		return nil, err
	}
	if err := copyWorkingDirs(srcDir, dstDir); err != nil {
		return nil, err
	}
	cloned, err := reidentifyDraft(src, dstName)
	if err != nil {
		return nil, err
	}
	lock, err := registry.Acquire(DraftLockPath(dstDir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	if err := writeDraftUnlocked(dstDir, cloned); err != nil {
		return nil, err
	}
	return cloned, nil
}

// writeDraftUnlocked atomically writes draft.json. Caller holds draft.lock.
func writeDraftUnlocked(dir string, draft *model.Draft) error {
	normalizeDraft(draft)
	encoded, err := json.MarshalIndent(draft, "", "  ")
	if err != nil {
		return fmt.Errorf("encode draft: %w", err)
	}
	encoded = append(encoded, '\n')
	return writeFileAtomic(DraftPath(dir), encoded)
}

func newInitialDraft(name string, opts CreateOptions) (*model.Draft, error) {
	skillID, err := newUUID()
	if err != nil {
		return nil, err
	}
	dbID, err := newUUID()
	if err != nil {
		return nil, err
	}
	kind := opts.Kind
	if kind == "" {
		kind = model.SkillKnowledge
	}
	mode := opts.Mode
	if mode == "" {
		mode = model.ModeReadOnly
	}
	display := opts.DisplayName
	if display == "" {
		display = name
	}
	return &model.Draft{
		Version:      model.DraftVersion,
		DraftRev:     1,
		BaseRevision: 0,
		Skill: model.Skill{
			SkillID:     skillID,
			DBID:        dbID,
			Name:        name,
			DisplayName: display,
			Kind:        kind,
			State:       model.StateDraft,
			Description: opts.Description,
			Mode:        mode,
			MaxSteps:    opts.MaxSteps,
		},
		Nodes:        []model.Node{},
		Edges:        []model.Edge{},
		Resources:    []model.DraftResource{},
		Dependencies: []model.Dependency{},
		Collections:  []model.Collection{},
	}, nil
}

func reidentifyDraft(src *model.Draft, dstName string) (*model.Draft, error) {
	skillID, err := newUUID()
	if err != nil {
		return nil, err
	}
	dbID, err := newUUID()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, fmt.Errorf("clone draft: %w", err)
	}
	var dst model.Draft
	if err := json.Unmarshal(raw, &dst); err != nil {
		return nil, fmt.Errorf("clone draft: %w", err)
	}
	dst.DraftRev = 1
	dst.BaseRevision = 0
	dst.Skill.SkillID = skillID
	dst.Skill.DBID = dbID
	dst.Skill.Name = dstName
	dst.Skill.DisplayName = dstName
	dst.Skill.State = model.StateDraft
	dst.Skill.Revision = 0
	dst.Skill.PublishedLSN = 0
	dst.Skill.ContentHash = ""
	dst.Skill.PublishedAt = ""
	dst.Skill.Version = ""
	normalizeDraft(&dst)
	return &dst, nil
}

func normalizeDraft(d *model.Draft) {
	if d.Version == 0 {
		d.Version = model.DraftVersion
	}
	if d.Nodes == nil {
		d.Nodes = []model.Node{}
	}
	if d.Edges == nil {
		d.Edges = []model.Edge{}
	}
	if d.Resources == nil {
		d.Resources = []model.DraftResource{}
	}
	if d.Dependencies == nil {
		d.Dependencies = []model.Dependency{}
	}
	if d.Collections == nil {
		d.Collections = []model.Collection{}
	}
}

func ensureAbsent(dir string, name string) error {
	if fileExists(DraftPath(dir)) || fileExists(filepath.Join(dir, DatabaseFile(name))) {
		return fmt.Errorf("%w: %s", ErrSkillExists, name)
	}
	return nil
}

func createSkillDirs(dir string) error {
	for _, sub := range []string{"", ScriptsDir, ReferencesDir, AssetsDir, filepath.Join(ObjectsDir, ObjectsSHA256Dir)} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return fmt.Errorf("create skill directory: %w", err)
		}
	}
	return nil
}

func copyWorkingDirs(srcDir string, dstDir string) error {
	for _, sub := range []string{ScriptsDir, ReferencesDir, AssetsDir, filepath.Join(ObjectsDir, ObjectsSHA256Dir)} {
		srcSub := filepath.Join(srcDir, sub)
		if _, err := os.Stat(srcSub); os.IsNotExist(err) {
			continue
		}
		if err := copyDirContents(srcSub, filepath.Join(dstDir, sub)); err != nil {
			return err
		}
	}
	return nil
}

func copyDirContents(src string, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:]), nil
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// writeFileAtomic writes content to path via temp file + fsync + rename + dir fsync.
func writeFileAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)

	if err := writeAndSync(tmp, content); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return syncDir(dir)
}

func writeAndSync(f *os.File, content []byte) error {
	if _, err := f.Write(content); err != nil {
		f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open dir %s: %w", dir, err)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync dir %s: %w", dir, err)
	}
	return nil
}
