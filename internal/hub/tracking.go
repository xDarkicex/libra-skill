package hub

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// Bind both the name and URL. Reconfiguring an alias must never redirect a push.
type Tracking struct {
	Hub     string `json:"hub"`
	URL     string `json:"url"`
	SkillID string `json:"skill_id"`
	DBID    string `json:"db_id"`
	Source  string `json:"source_root,omitempty"`
	Publish bool   `json:"publish"`
	Pin     string `json:"pin,omitempty"`
}

func trackPath(root, name string) string { return filepath.Join(root, "hub-tracking", name+".json") }

func tracking(root, name string) (Tracking, error) {
	var t Tracking
	if !registry.ValidSkillName(name) {
		return t, errs.Usage("invalid skill name")
	}
	raw, err := os.ReadFile(trackPath(root, name))
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil || json.Unmarshal(raw, &t) != nil || !validURL(t.URL) || t.SkillID == "" || t.DBID == "" {
		return t, errs.Config("invalid tracking record for %s", name)
	}
	return t, nil
}

// Forget removes local routing metadata when an installation is deleted.
func Forget(root, name string) error {
	if !registry.ValidSkillName(name) {
		return errs.Usage("invalid skill name")
	}
	err := os.Remove(trackPath(root, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (t Tracking) save(root, name string) error {
	path := trackPath(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return saveAtomic(path, t)
}

func (t Tracking) check(c config) error {
	if t.Hub == "" && !t.Publish {
		return nil
	}
	if t.Hub == defaultName && c.Hubs[defaultName] == "" {
		return errs.Config("tracked default hub removed")
	}
	if c.Hubs[t.Hub] != t.URL {
		return errs.Conflict("tracked hub %q changed or was removed; explicitly select a new tracking target", t.Hub)
	}
	return nil
}

func (t Tracking) matches(e registry.Entry) bool { return t.SkillID == e.SkillID && t.DBID == e.DBID }

func (h *hub) bind(name string, publish bool) (Tracking, error) {
	old, err := tracking(h.Root, name)
	if err != nil {
		return old, err
	}
	entry := h.index[name].Entry
	if old.Pin != "" {
		return old, errs.Conflict("unpin %s first", name)
	}
	t := Tracking{URL: h.url, SkillID: entry.SkillID, DBID: entry.DBID, Publish: publish, Hub: h.From}
	if publish {
		t.Hub = h.To
	}
	if t.Hub == "" {
		t.Hub = defaultName
	}
	if validURL(t.Hub) {
		t.Hub = ""
	}
	return h.saveBinding(name, old, t)
}

func (h *hub) saveBinding(name string, old, t Tracking) (Tracking, error) {
	if old.URL == t.URL && old.matches(h.index[name].Entry) && !t.Publish {
		return old, nil
	}
	if old.Publish && old.URL == t.URL {
		t.Source = old.Source
	}
	if t.Publish && h.Source != "" {
		src, err := filepath.Abs(h.Source)
		if err != nil {
			return t, err
		}
		t.Source = src
	}
	return t, t.save(h.Root, name)
}

func (h *hub) track(name string) (Row, error) {
	m, ok := h.index[name]
	if !ok {
		return Row{}, errs.NotFound("%s is absent from this hub", name)
	}
	_, status, err := h.compare(registry.SkillDirPath(h.Root, name), name, m.latest())
	if err != nil {
		return Row{}, err
	}
	if status != "current" {
		return Row{}, errs.Conflict("%s must match the latest snapshot to enable publishing", name)
	}
	t, err := h.bind(name, true)
	return Row{Name: name, Status: "tracking", Tracking: &t}, err
}

func localTracking(o Options) (Result, error) {
	t, err := tracking(o.Root, o.Arg)
	if err != nil {
		return Result{}, err
	}
	if t.URL == "" {
		return Result{}, errs.NotFound("no tracking for %s", o.Arg)
	}
	row := Row{Name: o.Arg, Tracking: &t, Status: "tracked"}
	switch o.Action {
	case "untrack":
		if t.Pin != "" {
			return Result{}, errs.Conflict("unpin %s first", o.Arg)
		}
		err = os.Remove(trackPath(o.Root, o.Arg))
		row.Tracking = nil
		row.Status = "untracked"
	case "unpin":
		t.Pin = ""
		err = t.save(o.Root, o.Arg)
		row.Status = "unpinned"
	}
	return Result{Skills: []Row{row}}, err
}

// AfterCommit runs only after local publication has durably completed.
func AfterCommit(ctx context.Context, o Options, skill model.Skill) (*Result, error) {
	t, err := tracking(o.Root, skill.Name)
	if err != nil || !t.Publish {
		return nil, err
	}
	if t.SkillID != skill.SkillID || t.DBID != skill.DBID {
		return nil, errs.Conflict("skill identity changed, refusing automatic push")
	}
	c, err := loadConfig(o.Root)
	if err != nil {
		return nil, err
	}
	if err = t.check(c); err != nil {
		return nil, err
	}
	o.automatic = true
	o.Action, o.Arg, o.To, o.Source = "push", skill.Name, t.Hub, t.Source
	result, err := c.withCheckout(ctx, o, t.URL)
	return &result, err
}

func CheckPin(root, name string) error {
	t, err := tracking(root, name)
	if err != nil {
		return err
	}
	if t.Pin != "" {
		return errs.Conflict("%s pinned at %s, run hub unpin first", name, t.Pin)
	}
	return nil
}

func (c config) origin(o Options) (string, error) {
	if o.From != "" || o.All {
		return c.destination(o)
	}
	switch o.Action {
	case "update", "rollback", "pin", "log":
		t, err := tracking(o.Root, o.Arg)
		if err != nil {
			return "", err
		}
		if t.URL != "" {
			return t.URL, t.check(c)
		}
	}
	return c.destination(o)
}

func (h *hub) pushTracked(name string) (Row, error) {
	t, err := tracking(h.Root, name)
	if err != nil {
		return Row{}, err
	}
	if t.Pin != "" {
		return Row{}, errs.Conflict("unpin %s first", name)
	}
	if h.All && t.URL != "" && t.URL != h.url {
		return Row{}, errs.Conflict("%s belongs to a different hub", name)
	}
	return h.pushWithSource(name, t)
}

func (h *hub) pushWithSource(name string, t Tracking) (Row, error) {
	if t.Publish && t.URL == h.url && h.Source == "" {
		bound := *h
		bound.Source = t.Source
		return bound.push(name)
	}
	return h.push(name)
}

func (h *hub) shouldUpdate(name string) (bool, error) {
	if _, err := os.Lstat(registry.SkillDirPath(h.Root, name)); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if !h.grouped {
		return true, nil
	}
	t, err := tracking(h.Root, name)
	if err != nil {
		return false, err
	}
	if t.URL == "" {
		return h.implicitDefault, nil
	}
	return t.URL == h.url, nil
}

func (c config) updateAll(ctx context.Context, o Options) (Result, error) {
	targets, err := c.updateTargets(o.Root)
	if err != nil {
		return Result{}, err
	}
	result := Result{}
	for _, url := range sortedNames(targets) {
		o.grouped = true
		o.From = targets[url]
		o.implicitDefault = url == c.Hubs[defaultName]
		part, err := c.withCheckout(ctx, o, url)
		if err != nil {
			return result, err
		}
		result.Skills = append(result.Skills, part.Skills...)
	}
	return result, nil
}

func (c config) updateTargets(root string) (map[string]string, error) {
	dirs, err := registry.SkillDirs(registry.SkillsDirPath(root))
	if err != nil {
		return nil, err
	}
	targets := map[string]string{}
	for _, dir := range dirs {
		t, err := tracking(root, filepath.Base(dir))
		if err != nil {
			return nil, err
		}
		if t.URL == "" {
			continue
		}
		if err = t.check(c); err != nil {
			return nil, err
		}
		targets[t.URL] = t.Hub
	}
	if url := c.Hubs[defaultName]; url != "" {
		targets[url] = defaultName
	}
	if len(targets) == 0 {
		return nil, errs.Config("no hub configured")
	}
	return targets, nil
}

func (c config) routePush(o *Options) error {
	if o.Action != "push" || o.To != "" || o.Arg == "" {
		return nil
	}
	t, err := tracking(o.Root, o.Arg)
	if err != nil || !t.Publish {
		return err
	}
	if err = t.check(c); err != nil {
		return err
	}
	o.To = t.Hub
	return nil
}
