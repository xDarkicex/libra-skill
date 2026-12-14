// Package gosource defines the source membership fingerprint used for recursive Go scopes.
package gosource

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// TreeFiles returns slash-separated Go filenames relative to root in walk order.
func treeFiles(root string) ([]string, error) {
	names := []string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && path != root && ignoredDir(entry.Name()) {
			return filepath.SkipDir
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	return names, err
}

func ignoredDir(name string) bool {
	return name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// TreeSnapshot returns a tree's Go filenames and hashes their canonical JSON array.
func TreeSnapshot(root string) ([]string, string, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", fmt.Errorf("%q must be a directory", root)
	}
	names, err := treeFiles(root)
	if err != nil {
		return nil, "", err
	}
	raw, err := json.Marshal(names)
	if err != nil {
		return nil, "", err
	}
	return names, fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}
