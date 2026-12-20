package hub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

type Options struct {
	automatic                                         bool
	grouped                                           bool
	implicitDefault                                   bool
	Root, Action, Arg, Version, Source, From, To, URL string
	All, History, DryRun, Deps, WithTests             bool
	Cache                                             *registry.Cache
	Entry                                             func(string, model.Skill, []model.Dependency) registry.Entry
}
type hub struct {
	Options
	ctx   context.Context
	dir   string
	index map[string]Manifest
	local map[string]string
	url   string
}
type Row struct {
	Tracking    *Tracking `json:"tracking,omitempty"`
	Commit      string    `json:"git_commit,omitempty"`
	Name        string    `json:"name"`
	Local       string    `json:"local,omitempty"`
	Remote      string    `json:"remote,omitempty"`
	Status      string    `json:"status"`
	Description string    `json:"description,omitempty"`
}
type Result struct {
	Tests    string        `json:"tests,omitempty"`
	Hubs     *[]Repository `json:"hubs,omitempty"`
	Skills   []Row         `json:"skills,omitempty"`
	Manifest *Manifest     `json:"manifest,omitempty"`
}

func (c config) withCheckout(ctx context.Context, o Options, url string) (Result, error) {
	dir, err := os.MkdirTemp("", "libra-hub-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	if err = checkout(ctx, dir, url); err != nil {
		return Result{}, err
	}
	index, err := readIndex(dir)
	if err != nil {
		return Result{}, err
	}
	h := hub{Options: o, ctx: ctx, dir: dir, index: index, local: map[string]string{}, url: url}
	if o.Action == "init" || o.Action == "add" {
		return c.register(o, url)
	}
	if o.automatic && index[o.Arg].Schema == 0 {
		return Result{}, errs.Conflict("the tracked skill is missing from the hub; refusing automatic creation")
	}
	return h.dispatch()
}

func (h *hub) dispatch() (Result, error) {
	switch h.Action {
	case "log":
		return h.log()
	case "pin", "rollback":
		return h.restoreCommit()
	case "push-tests":
		return h.pushTests()
	}
	return h.execute()
}

func (h *hub) execute() (Result, error) {
	names, err := h.names()
	if err != nil {
		return Result{}, err
	}
	result := Result{Skills: []Row{}}
	if h.WithTests {
		if err = h.restoreTests(); err != nil {
			return result, err
		}
		result.Tests = "restored"
	}
	return h.processNames(result, names)
}

func (h *hub) processNames(result Result, names []string) (Result, error) {
	for _, name := range names {
		row, err := h.process(name)
		if err != nil {
			return result, err
		}
		result.Skills = append(result.Skills, row)
	}
	if h.Action == "info" || h.Action == "versions" {
		m := h.index[h.Arg]
		result.Manifest = &m
	}
	if h.Action == "push" && len(names) > 0 {
		return result, h.publishAll(names)
	}
	return result, nil
}

func (h *hub) publishAll(names []string) error {
	if err := writeIndex(h.dir, h.index, h.url); err != nil {
		return err
	}
	if err := publish(h.ctx, h.dir); err != nil {
		return err
	}
	if err := h.recordSources(names); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := h.bind(name, true); err != nil {
			return err
		}
	}
	return nil
}

// A publisher may keep the authoring tree outside its installed skill.
func (h *hub) recordSources(names []string) error {
	if h.Source == "" {
		return nil
	}
	root := filepath.Join(h.Root, "hub-published")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(root, name), []byte(h.local[name]+h.index[name].latest().SHA), 0600); err != nil {
			return err
		}
	}
	return nil
}

func (h *hub) names() ([]string, error) {
	switch h.Action {
	case "list", "skills", "search", "status":
		return h.catalog()
	case "info", "versions":
		return h.expand([]string{h.Arg})
	}
	if h.All == (h.Arg != "") || h.All && h.Version != "" {
		return nil, errs.Usage("choose one skill or --all, --version requires one skill")
	}
	return h.selectedNames()
}

func (h *hub) selectedNames() ([]string, error) {
	if h.Action == "track" && h.All {
		return sortedNames(h.index), nil
	}
	if h.Action == "push" || h.Action == "track" {
		return h.pushNames()
	}
	if !h.All {
		return h.expand([]string{h.Arg})
	}
	return h.catalog()
}

func (h *hub) pushNames() ([]string, error) {
	if !h.All {
		if !registry.ValidSkillName(h.Arg) {
			return nil, errs.Usage("invalid skill name")
		}
		return []string{h.Arg}, nil
	}
	root := registry.SkillsDirPath(h.Root)
	if h.Source != "" {
		root = h.Source
	}
	dirs, err := registry.SkillDirs(root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, dir := range dirs {
		name := filepath.Base(dir)
		_, err := os.Stat(filepath.Join(registry.SkillDirPath(h.Root, name), store.DatabaseFile(name)))
		if h.Source == "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errs.NotFound("%s: missing database", name)
		}
		names = append(names, name)
	}
	return names, nil
}

func (h *hub) catalog() ([]string, error) {
	var names []string
	for _, name := range sortedNames(h.index) {
		m := h.index[name]
		if h.Action == "search" && !strings.Contains(strings.ToLower(name+" "+m.Entry.Description), strings.ToLower(h.Arg)) {
			continue
		}
		if h.Action == "update" {
			ok, err := h.shouldUpdate(name)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		names = append(names, name)
	}
	return h.expand(names)
}

func (h *hub) expand(names []string) ([]string, error) {
	var out []string
	visited := map[string]bool{}
	for _, name := range names {
		if err := h.visit(name, visited, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (h *hub) visit(name string, seen map[string]bool, out *[]string) error {
	m, ok := h.index[name]
	if !ok {
		return errs.NotFound("%s is absent from the hub", name)
	}
	if done, found := seen[name]; found {
		if !done {
			return errs.Config("dependency cycle at %s", name)
		}
		return nil
	}
	seen[name] = false
	if h.Deps {
		if err := h.dependencies(m, seen, out); err != nil {
			return err
		}
	}
	seen[name] = true
	*out = append(*out, name)
	return nil
}

func (h *hub) dependencies(m Manifest, seen map[string]bool, out *[]string) error {
	deps := m.Entry.Dependencies
	if m.Entry.Name == h.Arg && h.Version != "" {
		r, err := m.selectVersion(h.Version)
		if err != nil {
			return err
		}
		deps = r.Dependencies
	}
	for _, dep := range deps {
		if err := h.visit(dep.Target, seen, out); err != nil {
			return err
		}
		if ok, err := session.MatchConstraint(h.index[dep.Target].Entry.Version, dep.Constraint); err != nil || !ok {
			return errs.Conflict("incompatible dependency %s %s", dep.Target, dep.Constraint)
		}
	}
	return nil
}

func (h *hub) process(name string) (Row, error) {
	if h.Action == "track" {
		return h.track(name)
	}
	if h.Action == "push" {
		return h.pushTracked(name)
	}
	m := h.index[name]
	version := ""
	if name == h.Arg {
		version = h.Version
	}
	r, err := m.selectVersion(version)
	if err != nil {
		return Row{}, err
	}
	row := Row{Name: name, Remote: r.Label, Description: m.Entry.Description, Status: "available"}
	switch h.Action {
	case "status", "download", "update":
		return h.sync(row, r)
	default:
		return row, nil
	}
}

func (h *hub) sync(row Row, r Release) (Row, error) {
	dir := registry.SkillDirPath(h.Root, row.Name)
	local, status, err := h.compare(dir, row.Name, r)
	if err != nil {
		return row, err
	}
	row.Local, row.Status = local, status
	t, err := tracking(h.Root, row.Name)
	if err != nil {
		return row, err
	}
	if t.URL != "" {
		row.Tracking = &t
	}
	if t.Pin != "" {
		row.Status = "pinned"
		if h.Action == "download" && status != "current" {
			return row, errs.Conflict("unpin %s first", row.Name)
		}
		return row, nil
	}
	if h.Action == "status" || status == "current" {
		return row, nil
	}
	return h.apply(row, dir, r)
}

func (h *hub) apply(row Row, dir string, r Release) (Row, error) {
	status := row.Status
	if status == "available" && h.Action == "update" && row.Name == h.Arg {
		return row, errs.NotFound("%s is not installed", row.Name)
	}
	if status != "available" && status != "update available" {
		return row, errs.Conflict("%s: %s, refusing to overwrite", row.Name, status)
	}
	if h.DryRun {
		return row, nil
	}
	if err := h.install(dir, row.Name, r); err != nil {
		return row, err
	}
	if _, err := h.bind(row.Name, false); err != nil {
		return row, err
	}
	row.Status = "installed"
	return row, nil
}

func (h *hub) compare(dir, name string, r Release) (string, string, error) {
	files, err := scan(dir, true)
	if errors.Is(err, os.ErrNotExist) {
		if _, check := os.Lstat(dir); !errors.Is(check, os.ErrNotExist) {
			return "", "", err
		}
		return "", "available", nil
	}
	if err != nil {
		return "", "", err
	}
	sum := digest(files)
	receipt, _ := os.ReadFile(filepath.Join(h.Root, "hub-published", name))
	return h.compareDigest(dir, name, r, sum, string(receipt))
}
func (h *hub) compareDigest(dir, name string, r Release, sum, receipt string) (string, string, error) {
	for _, old := range h.index[name].Releases {
		if !h.matchesRelease(name, old, sum, receipt) {
			continue
		}
		switch {
		case old.Revision == r.Revision:
			return old.Label, "current", nil
		case old.Revision > r.Revision:
			return old.Label, "ahead", nil
		default:
			return old.Label, "update available", nil
		}
	}
	draft, err := store.LoadDraft(dir)
	if err != nil {
		return "", "local changes", nil
	}
	if draft.BaseRevision > r.Revision {
		return draft.Skill.Version, "ahead", nil
	}
	return draft.Skill.Version, "local changes", nil
}

func (h *hub) install(dir, name string, r Release) error {
	base := filepath.Join(h.dir, "skills", name)
	files, err := r.inventory(base)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(h.Root, ".hub-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	next := filepath.Join(stage, "next")
	if err = files.copy(filepath.Join(r.dir(base), "installed"), next); err != nil {
		return err
	}
	m, err := h.inspect(next, name)
	if err != nil {
		return errs.Config("verify %s: %v", name, err)
	}
	if m.Entry.PublishedRevision != r.Revision || !extends(m, h.index[name]) {
		return errs.Config("database does not match manifest for %s", name)
	}
	if err = verifyCopy(next, files); err != nil {
		return err
	}
	m.Entry.Path = dir
	return h.replace(stage, dir, m.Entry)
}

func verifyCopy(dir string, expected Inventory) error {
	files, err := scan(dir, true)
	if err != nil {
		return err
	}
	if digest(files) != localDigest(expected) {
		return errs.Config("restored files differ from the snapshot")
	}
	return nil
}

func (h *hub) replace(stage, dir string, e registry.Entry) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	backup := stage + "-previous"
	err := os.Rename(dir, backup)
	exists := err == nil
	if !exists && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next := filepath.Join(stage, "next")
	err = h.activate(next, dir, e)
	if !exists {
		return err
	}
	if err == nil {
		if h.Action == "rollback" || h.Action == "pin" {
			return nil
		}
		return os.RemoveAll(backup)
	}
	if restore := os.Rename(backup, dir); restore != nil {
		return errs.Indeterminate("restore %s from %s: %v", dir, backup, restore)
	}
	return err
}

func (h *hub) activate(next, dir string, e registry.Entry) error {
	err := os.Rename(next, dir)
	if err == nil {
		err = h.Cache.Update(func(reg *registry.Registry) error { reg.Skills[e.Name] = e; return nil })
		if err != nil {
			err = errors.Join(err, os.Rename(dir, next))
		}
	}
	return err
}

func (r Result) Text() string {
	var b strings.Builder
	if r.Tests != "" {
		fmt.Fprintln(&b, "Private tests", r.Tests)
	}
	if r.Hubs != nil {
		if len(*r.Hubs) == 0 {
			return "No hubs configured."
		}
		for _, repo := range *r.Hubs {
			fmt.Fprintln(&b, repo.line())
		}
	}
	for _, row := range r.Skills {
		row.write(&b)
	}
	if r.Manifest != nil {
		for _, v := range r.Manifest.Releases {
			fmt.Fprintf(&b, "%s\trevision %d\t%s\n", v.Label, v.Revision, v.SHA)
		}
	}
	return strings.TrimSpace(b.String())
}

func (row Row) write(b *strings.Builder) {
	fmt.Fprintf(b, "%s\t%s\t%s\t%s\t%s", row.Name, row.Local, row.Remote, row.Status, row.Description)
	if row.Tracking != nil {
		fmt.Fprintf(b, "\thub=%s publish=%t pin=%s", row.Tracking.Hub, row.Tracking.Publish, row.Tracking.Pin)
	}
	if row.Commit != "" {
		fmt.Fprintf(b, "\t%s", row.Commit)
	}
	b.WriteByte('\n')
}

func (h *hub) matchesRelease(name string, r Release, sum, receipt string) bool {
	if sum == r.SHA || receipt == sum+r.SHA {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	files, err := r.inventory(filepath.Join(h.dir, "skills", name))
	return err == nil && localDigest(files) == sum
}

// Git inventories carry Unix permissions. Windows exposes only the read-only bit.
func localDigest(files Inventory) string {
	if runtime.GOOS != "windows" {
		return digest(files)
	}
	local := make(Inventory, len(files))
	for path, f := range files {
		mode := os.FileMode(0666)
		if f.SHA == "" {
			mode = 0777
		}
		if f.Mode&0200 == 0 {
			mode &^= 0222
		}
		f.Mode = mode
		local[path] = f
	}
	return digest(local)
}
