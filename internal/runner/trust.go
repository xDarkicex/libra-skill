package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// TrustVersion is the schema version of trust.json.
const TrustVersion = 1

// TrustEntry records an explicit user approval for one script's exact bytes (§12).
type TrustEntry struct {
	SkillID    string `json:"skill_id"`
	SkillName  string `json:"skill_name"`
	ScriptName string `json:"script_name"`
	SHA256     string `json:"sha256"`
	ApprovedAt string `json:"approved_at"`
}

// TrustFile is the persisted global trust store (~/.libra-skill/trust.json).
type TrustFile struct {
	Version int                   `json:"version"`
	Entries map[string]TrustEntry `json:"entries"`
}

// TrustStore manages explicit script trust approvals under a storage root.
type TrustStore struct {
	Path     string
	LockPath string
}

// NewTrustStore returns the global trust store under root.
func NewTrustStore(root string) *TrustStore {
	return &TrustStore{
		Path:     registry.TrustPath(root),
		LockPath: registry.TrustLockPath(root),
	}
}

// TrustKey builds the canonical key (skill_id, script_name, sha256).
func TrustKey(skillID string, scriptName string, sha256 string) string {
	return skillID + "|" + scriptName + "|" + sha256
}

// Load reads trust.json; a missing file is an empty trust store (nothing trusted).
func (t *TrustStore) Load() (*TrustFile, error) {
	raw, err := os.ReadFile(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		return newTrustFile(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read trust store: %w", err)
	}
	tf := newTrustFile()
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, tf); err != nil {
			return nil, fmt.Errorf("parse trust store: %w", err)
		}
	}
	if tf.Entries == nil {
		tf.Entries = map[string]TrustEntry{}
	}
	if tf.Version == 0 {
		tf.Version = TrustVersion
	}
	return tf, nil
}

// IsTrusted reports whether the exact (skill_id, script_name, sha256) tuple
// has been explicitly approved.
func (t *TrustStore) IsTrusted(skillID string, scriptName string, sha256 string) (bool, error) {
	if skillID == "" || scriptName == "" || !store.ValidSHA256(sha256) {
		return false, nil
	}
	tf, err := t.Load()
	if err != nil {
		return false, err
	}
	_, ok := tf.Entries[TrustKey(skillID, scriptName, sha256)]
	return ok, nil
}

// Approve records explicit trust for (skill_id, script_name, sha256) under trust.lock.
func (t *TrustStore) Approve(skillID string, skillName string, scriptName string, sha256 string) (*TrustEntry, error) {
	if skillID == "" || scriptName == "" {
		return nil, fmt.Errorf("skill_id and script_name are required for trust approval")
	}
	if !store.ValidSHA256(sha256) {
		return nil, fmt.Errorf("%w: %q", store.ErrInvalidHash, sha256)
	}
	var entry TrustEntry
	err := t.update(func(tf *TrustFile) error {
		entry = TrustEntry{
			SkillID:    skillID,
			SkillName:  skillName,
			ScriptName: scriptName,
			SHA256:     sha256,
			ApprovedAt: time.Now().UTC().Format(time.RFC3339),
		}
		tf.Entries[TrustKey(skillID, scriptName, sha256)] = entry
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// Revoke removes all trust approvals for (skill_id, script_name) under trust.lock.
func (t *TrustStore) Revoke(skillID string, scriptName string) (int, error) {
	removed := 0
	err := t.update(func(tf *TrustFile) error {
		for key, entry := range tf.Entries {
			if entry.SkillID == skillID && entry.ScriptName == scriptName {
				delete(tf.Entries, key)
				removed++
			}
		}
		return nil
	})
	return removed, err
}

func (t *TrustStore) update(fn func(*TrustFile) error) error {
	lock, err := registry.Acquire(t.LockPath, registry.LockTimeout)
	if err != nil {
		return err
	}
	defer lock.Release()

	tf, err := t.Load()
	if err != nil {
		return err
	}
	if err := fn(tf); err != nil {
		return err
	}
	return t.writeUnlocked(tf)
}

func (t *TrustStore) writeUnlocked(tf *TrustFile) error {
	tf.Version = TrustVersion
	encoded, err := json.MarshalIndent(tf, "", "  ")
	if err != nil {
		return fmt.Errorf("encode trust store: %w", err)
	}
	encoded = append(encoded, '\n')
	return writeFileAtomic(t.Path, encoded)
}

func newTrustFile() *TrustFile {
	return &TrustFile{
		Version: TrustVersion,
		Entries: map[string]TrustEntry{},
	}
}

func writeFileAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)

	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
