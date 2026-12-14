package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentEvidenceFileDigest(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "source.go")
	raw := "package p\n"
	if err := os.WriteFile(small, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	const expected = "sha256:0ad6261536f6380b14ade1a508ac911b8c48230731746e0c76abd26bf3e3a15d"
	if got, err := currentEvidenceFileDigest(small); got != expected || err != nil {
		t.Fatalf("digest = %q, want %q: %v", got, expected, err)
	}
}

func TestCurrentEvidenceFileLimits(t *testing.T) {
	dir := t.TempDir()
	large := filepath.Join(dir, "large.go")
	if err := os.WriteFile(large, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, maxEvidenceFileBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := currentEvidenceFileDigest(large); err != nil {
		t.Fatalf("file at size limit should pass: %v", err)
	}
	if err := os.Truncate(large, maxEvidenceFileBytes+1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, want string }{
		{dir, "must be a regular file"},
		{filepath.Join(dir, "missing"), "read evidence file"},
		{large, "exceeds"},
	} {
		if _, err := currentEvidenceFileDigest(tc.path); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("digest for %q: want error containing %q, got %v", tc.path, tc.want, err)
		}
	}
}

func TestCurrentEvidenceFileList(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.go")
	if err := os.WriteFile(src, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileDigest, err := currentEvidenceFileDigest(src)
	if err != nil {
		t.Fatal(err)
	}
	directory := map[string]any{"path": dir, "sha256": evidenceDigest([]string{"source.go"}), "directory": true}
	file := map[string]any{"path": src, "sha256": fileDigest}
	check := evidenceFileList{ListField: "sources", PathField: "path", DigestField: "sha256", DirectoryField: "directory"}
	for _, tc := range []struct {
		name string
		list any
		want string
	}{
		{"complete", []any{directory, file}, ""},
		{"missing", nil, "must contain"},
		{"too many", make([]any, maxEvidenceFileEntries+1), "must contain"},
		{"non-object entry", []any{"source.go"}, "must be an object"},
		{"relative directory", []any{map[string]any{"path": ".", "directory": true}}, "absolute directory"},
		{"bad inventory", []any{map[string]any{"path": dir, "sha256": evidenceDigest([]string{}), "directory": true}}, "has changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateEvidenceFileList(check, map[string]any{"sources": tc.list})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("validation = %v, want %q", err, tc.want)
			}
		})
	}
}
