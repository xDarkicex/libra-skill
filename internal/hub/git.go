// Package hub exchanges complete skill snapshots through a dedicated Git repository.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/errs"
)

var github = regexp.MustCompile(`^(https://github\.com/|git@github\.com:|ssh://git@github\.com/)[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`)

func gitOverride(pair string) bool {
	key, _, _ := strings.Cut(pair, "=")
	switch key {
	case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX":
		return true
	}
	return false
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-c", "core.autocrlf=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	c.Dir = dir
	c.Env = append(c.Environ(), "GIT_TERMINAL_PROMPT=0")
	c.Env = slices.DeleteFunc(c.Env, gitOverride)
	out, err := c.CombinedOutput()
	if err != nil {
		return "", errs.Unreachable("git %s: %s (%v)", args[0], strings.TrimSpace(string(out)), err)
	}
	return string(out), nil
}

func validURL(url string) bool { return github.MatchString(url) || filepath.IsAbs(url) }
func validateURL(url string) (string, error) {
	if !validURL(url) {
		return "", errs.Usage("expected a GitHub SSH/HTTPS URL or absolute local repository path")
	}
	return url, nil
}

func checkout(ctx context.Context, dir, url string) error {
	refs, err := git(ctx, dir, "ls-remote", "--heads", "--", url)
	if err != nil {
		return err
	}
	args := []string{"clone", "--no-local", "--single-branch"}
	if refs != "" {
		args = append(args, "--branch", "main")
	}
	if _, err = git(ctx, dir, append(args, "--", url, ".")...); err != nil {
		return err
	}
	if refs == "" {
		_, err = git(ctx, dir, "symbolic-ref", "HEAD", "refs/heads/main")
		return err
	}
	return filepath.WalkDir(dir, checkTree)
}

func publish(ctx context.Context, dir string) error {
	return publishPaths(ctx, dir, "skills", "index.json", "README.md", ".gitattributes")
}

func publishPaths(ctx context.Context, dir string, paths ...string) error {
	if _, err := git(ctx, dir, append([]string{"add", "-f", "--"}, paths...)...); err != nil {
		return err
	}
	diff, err := git(ctx, dir, "diff", "--cached", "--name-only")
	if err != nil || diff == "" {
		return err
	}
	if _, err = git(ctx, dir, "commit", "-qm", "Publish libra-skill snapshots"); err != nil {
		return err
	}
	_, err = git(ctx, dir, "push", "origin", "HEAD:refs/heads/main")
	if err != nil && strings.Contains(err.Error(), "[rejected]") {
		return errs.Conflict("hub changed during push, retry after checking hub status")
	}
	return err
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0600)
}

func emptyRepo(dir string) bool {
	files, e := os.ReadDir(dir)
	return e == nil && len(files) == 1 && files[0].Name() == ".git"
}

func readIndex(dir string) (map[string]Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		if emptyRepo(dir) {
			return map[string]Manifest{}, nil
		}
	}
	var index map[string]Manifest
	if err != nil || json.Unmarshal(raw, &index) != nil || index == nil {
		return nil, errs.Config("expected an empty repository or a skill hub index")
	}
	for name, m := range index {
		if !validManifest(name, m) {
			return nil, errs.Config("invalid hub manifest for %q", name)
		}
	}
	return index, nil
}

func writeIndex(dir string, index map[string]Manifest, url string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Skill hub\n\n%d skills\n\n| Skill | Version | Kind | Description |\n|---|---|---|---|\n", len(index))
	for _, name := range sortedNames(index) {
		m := index[name]
		fmt.Fprintf(&b, "| [%s](skills/%s/) | %s | %s | %s |\n", name, name, m.latest().Label, m.Entry.Kind, cell(m.Entry.Description))
	}
	b.WriteString("\n## Restore on a workstation\n\nUse a hub-enabled build of `libra-skill` and Git access to this repository.\n\n```sh\n")
	if github.MatchString(url) {
		fmt.Fprintf(&b, "libra-skill hub init %s\n", url)
	}
	b.WriteString("libra-skill hub download --all\nlibra-skill verify-integrity\n```\n\nEach snapshot includes the skill database, published history, draft and working files. Review changes with `libra-skill hub update --all --dry-run`. Script approvals stay local.\n")
	if _, err := os.Stat(filepath.Join(dir, fixturesDir, "files.json")); err == nil {
		b.WriteString("\n## Private integration tests\n\nFrom a clean, compatible CLI checkout, review the [test bundle](private-tests/) before running it.\n\n```sh\nlibra-skill hub download --all --with-tests\nmake test-private\n```\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(b.String()), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("skills/** -text -filter -ident -working-tree-encoding\nprivate-tests/** -text -filter -ident -working-tree-encoding\n"), 0600); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "index.json"), index)
}

func cell(s string) string {
	return strings.NewReplacer("|", "&#124;", "\n", " ", "\r", " ").Replace(s)
}
