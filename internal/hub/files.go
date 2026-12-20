package hub

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/store"
)

type File struct {
	Mode fs.FileMode `json:"mode"`
	SHA  string      `json:"sha256,omitempty"`
}
type Inventory map[string]File

func checkTree(path string, d fs.DirEntry, err error) error {
	if err != nil {
		return err
	}
	if d.Name() == ".git" && d.IsDir() {
		return fs.SkipDir
	}
	if !d.IsDir() && !d.Type().IsRegular() {
		return errs.Refused("unsupported file %s", path)
	}
	return nil
}

func scan(root string, installed bool) (Inventory, error) {
	files := Inventory{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.EqualFold(d.Name(), ".git") || strings.EqualFold(d.Name(), ".gitattributes") {
			return errs.Refused("nested Git metadata %s", path)
		}
		if err := checkTree(path, d, nil); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return err
		}
		return files.record(path, rel, d, installed)
	})
	return files, err
}

func (files Inventory) record(path, rel string, d fs.DirEntry, installed bool) error {
	if installed {
		switch rel {
		case store.DraftLockFile, store.PublishLockFile:
			return nil
		case store.PublishJournalFile:
			return errs.Conflict("pending publication in %s, run reindex", filepath.Dir(path))
		}
	}
	info, err := d.Info()
	if err != nil {
		return err
	}
	f := File{Mode: info.Mode().Perm()}
	if !info.IsDir() {
		if info.Size() >= 100<<20 {
			return errs.Config("%s exceeds GitHub file limit", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f.SHA = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	files[filepath.ToSlash(rel)] = f
	return nil
}

func (files Inventory) copy(src, dst string) error {
	if err := os.MkdirAll(dst, 0700); err != nil {
		return err
	}
	for _, rel := range sortedNames(files) {
		local, err := filepath.Localize(rel)
		if err != nil || rel == "." {
			return errs.Refused("unsafe package path %q", rel)
		}
		if err := files[rel].copy(filepath.Join(src, local), filepath.Join(dst, local)); err != nil {
			return err
		}
	}
	return nil
}

func (f File) copy(src, dst string) error {
	if f.Mode != f.Mode.Perm() {
		return errs.Config("invalid mode for %s", src)
	}
	if f.SHA == "" {
		if err := os.Mkdir(dst, 0700); err != nil {
			return err
		}
		return os.Chmod(dst, f.Mode)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != f.SHA {
		return errs.Config("checksum mismatch: %s", src)
	}
	if err = os.WriteFile(dst, data, 0600); err != nil {
		return err
	}
	return os.Chmod(dst, f.Mode)
}
