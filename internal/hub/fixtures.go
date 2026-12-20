package hub

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/xDarkicex/libra-skill/internal/errs"
)

// Private tests have their own Git path. No ordinary skill push stages them.
const fixturesDir = "private-tests"

func (h *hub) pushTests() (Result, error) {
	if h.To == "" || len(h.index) == 0 {
		return Result{}, errs.Usage("push-tests requires --to and a populated hub")
	}
	base := filepath.Join(h.dir, fixturesDir)
	if err := os.RemoveAll(base); err != nil {
		return Result{}, err
	}
	tree := filepath.Join(base, "workspace")
	if err := copySource(".private-tests", filepath.Join(tree, ".private-tests")); err != nil {
		return Result{}, err
	}
	for _, name := range sortedNames(h.index) {
		if err := copySource(filepath.Join("skills", name), filepath.Join(tree, "skills", name)); err != nil {
			return Result{}, err
		}
	}
	return h.saveTests(tree, base)
}
func (h *hub) saveTests(tree, base string) (Result, error) {
	files, err := scan(tree, false)
	if err != nil {
		return Result{}, err
	}
	if err = writeJSON(filepath.Join(base, "files.json"), files); err != nil {
		return Result{}, err
	}
	if err = writeIndex(h.dir, h.index, h.url); err != nil {
		return Result{}, err
	}
	return Result{Tests: "published"}, publishPaths(h.ctx, h.dir, fixturesDir, "README.md", ".gitattributes")
}

func (h *hub) restoreTests() error {
	if !h.All || h.Action != "download" {
		return errs.Usage("--with-tests requires download --all")
	}
	base := filepath.Join(h.dir, fixturesDir)
	raw, err := os.ReadFile(filepath.Join(base, "files.json"))
	if errors.Is(err, os.ErrNotExist) {
		return errs.NotFound("the hub has no private test bundle")
	}
	var files Inventory
	if err != nil || json.Unmarshal(raw, &files) != nil || len(files) == 0 {
		return errs.Config("invalid private test inventory")
	}
	return restoreWorkspace(base, files)
}
func restoreWorkspace(base string, files Inventory) error {
	stage, err := os.MkdirTemp(".", ".hub-tests-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = files.copy(filepath.Join(base, "workspace"), stage); err != nil {
		return err
	}
	if err = verifyCopy(stage, digest(files)); err != nil {
		return err
	}
	return installWorkspace(stage)
}

func installWorkspace(stage string) error {
	var pending []string
	for _, name := range []string{"skills", ".private-tests"} {
		source := filepath.Join(stage, name)
		files, err := scan(source, false)
		if err != nil || len(files) == 0 {
			return errs.Config("incomplete private test bundle: %s", name)
		}
		if _, err = os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			pending = append(pending, name)
		} else if verifyCopy(name, digest(files)) != nil {
			return errs.Conflict("local %s differs from the test bundle, restore in a clean checkout", name)
		}
	}
	for _, name := range pending {
		if err := os.Rename(filepath.Join(stage, name), name); err != nil {
			return err
		}
	}
	return nil
}
