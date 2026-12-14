package session

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/xDarkicex/libra-skill/internal/gosource"
	"github.com/xDarkicex/libra-skill/internal/model"
)

const maxEvidenceFileBytes = 1 << 20
const maxEvidenceFileEntries = 4096

func evidenceCheckState(sess *Session, report any) map[string]any {
	return map[string]any{"nodes": sess.NodeResults, "report": report}
}

func validateEvidenceChecks(checks []evidenceCheck, state map[string]any) []string {
	for _, check := range checks {
		if !allEvidencePredicatesMatch(check.When, state) {
			continue
		}
		if err := validateEvidenceCheck(check, state); err != nil {
			return []string{fmt.Sprintf("session evidence [%s]: %v", check.ID, err)}
		}
	}
	return nil
}

func validateEvidenceCheck(check evidenceCheck, state map[string]any) error {
	if !allEvidencePredicatesMatch(check.Require, state) {
		return fmt.Errorf("saved results and report do not meet the verdict requirements")
	}
	for _, m := range check.Match {
		if !matchesSavedEvidence(m, state) {
			return fmt.Errorf("%s must match %s", m.Field, m.NodeField)
		}
	}
	return validateConfiguredEvidenceFiles(check, state)
}

func allEvidencePredicatesMatch(predicates []model.Predicate, state map[string]any) bool {
	for _, p := range predicates {
		if !EvalPredicate(&p, state) {
			return false
		}
	}
	return true
}

func matchesSavedEvidence(m fieldMatch, state map[string]any) bool {
	left, hasLeft := lookupField(state, m.Field)
	right, hasRight := lookupField(state, m.NodeField)
	if m.Optional && !hasLeft && !hasRight {
		return true
	}
	return hasLeft && hasRight && evidenceDigest(left) == evidenceDigest(right)
}

func validateEvidenceFile(check evidenceFile, state map[string]any) error {
	field, _ := lookupField(state, check.PathField)
	path, _ := field.(string)
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s must name an absolute file path", check.PathField)
	}
	got, err := currentEvidenceFileDigest(path)
	if err != nil {
		return err
	}
	want, _ := lookupField(state, check.DigestField)
	if got != want {
		return fmt.Errorf("source file %q has changed since extraction", path)
	}
	return nil
}

func validateConfiguredEvidenceFiles(check evidenceCheck, state map[string]any) error {
	if check.CurrentFile != nil {
		if err := validateEvidenceFile(*check.CurrentFile, state); err != nil {
			return err
		}
	}
	if check.CurrentFiles != nil {
		return validateEvidenceFileList(*check.CurrentFiles, state)
	}
	return nil
}

func validateEvidenceFileList(check evidenceFileList, state map[string]any) error {
	raw, _ := lookupField(state, check.ListField)
	entries, ok := raw.([]any)
	if !ok || len(entries) == 0 || len(entries) > maxEvidenceFileEntries {
		return fmt.Errorf("%s must contain between 1 and %d source entries", check.ListField, maxEvidenceFileEntries)
	}
	for i, entry := range entries {
		if err := validateEvidenceFileEntry(check, entry); err != nil {
			return fmt.Errorf("%s[%d]: %w", check.ListField, i, err)
		}
	}
	return nil
}

func validateEvidenceFileEntry(check evidenceFileList, entry any) error {
	obj, ok := entry.(map[string]any)
	if !ok {
		return fmt.Errorf("source entry must be an object")
	}
	directory, _ := lookupField(obj, check.DirectoryField)
	tree, _ := lookupField(obj, check.TreeField)
	if (check.DirectoryField == "" || directory != true) && (check.TreeField == "" || tree != true) {
		return validateEvidenceFile(evidenceFile{PathField: check.PathField, DigestField: check.DigestField}, obj)
	}
	return validateEvidenceDirectory(check, obj, check.TreeField != "" && tree == true)
}

func validateEvidenceDirectory(check evidenceFileList, obj map[string]any, tree bool) error {
	value, _ := lookupField(obj, check.PathField)
	path, _ := value.(string)
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s must name an absolute directory path", check.PathField)
	}
	got, err := sourceMembershipDigest(path, tree)
	if err != nil {
		return err
	}
	want, _ := lookupField(obj, check.DigestField)
	if got != want {
		return fmt.Errorf("Go source directory %q has changed since extraction", path)
	}
	return nil
}

func sourceMembershipDigest(path string, tree bool) (string, error) {
	if tree {
		_, digest, err := gosource.TreeSnapshot(path)
		return digest, err
	}
	return currentGoDirectoryDigest(path)
}

func currentGoDirectoryDigest(path string) (string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", fmt.Errorf("read Go source directory: %w", err)
	}
	names := []string{}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
			names = append(names, entry.Name())
		}
	}
	return evidenceDigest(names), nil
}

func currentEvidenceFileDigest(path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("read evidence file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("stat evidence file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("evidence file %q must be a regular file", path)
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, maxEvidenceFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("hash evidence file: %w", err)
	}
	if size > maxEvidenceFileBytes {
		return "", fmt.Errorf("evidence file %q exceeds %d bytes", path, maxEvidenceFileBytes)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func recheckEvidenceFiles(schema *model.JSONSchema, sess *Session) error {
	plan, err := decodeEvidencePlan(schema)
	if err != nil {
		return err
	}
	state := evidenceCheckState(sess, sess.NodeResults[plan.ReportNode])
	for _, check := range plan.Checks {
		if (check.CurrentFile == nil && check.CurrentFiles == nil) || !allEvidencePredicatesMatch(check.When, state) {
			continue
		}
		if err := validateConfiguredEvidenceFiles(check, state); err != nil {
			return fmt.Errorf("%w: %v", ErrVerificationRequired, err)
		}
	}
	return nil
}
