package hub

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/session"
)

var hashPattern = regexp.MustCompile(`^[a-fA-F0-9]{7,64}$`)

// Resolve only commit hashes reachable from main. Never accept revision syntax.
func (h *hub) resolveHash(ref string) (string, error) {
	if !hashPattern.MatchString(ref) {
		return "", errs.Usage("expected at least seven hexadecimal commit digits")
	}
	raw, err := git(h.ctx, h.dir, "rev-list", "HEAD")
	if err != nil {
		return "", err
	}
	var found string
	for _, hash := range strings.Fields(raw) {
		if !strings.HasPrefix(hash, strings.ToLower(ref)) {
			continue
		}
		if found != "" {
			return "", errs.Conflict("ambiguous Git hash")
		}
		found = hash
	}
	if found == "" {
		return "", errs.NotFound("Git commit not found on main")
	}
	return found, nil
}

func (h *hub) atCommit(hash string) (Release, error) {
	raw, err := git(h.ctx, h.dir, "show", hash+":index.json")
	if err != nil {
		return Release{}, errs.NotFound("no hub at %s", hash)
	}
	var index map[string]Manifest
	if json.Unmarshal([]byte(raw), &index) != nil {
		return Release{}, errs.Config("invalid historical index")
	}
	m := index[h.Arg]
	if !validManifest(h.Arg, m) {
		return Release{}, errs.NotFound("%s missing at %s", h.Arg, hash)
	}
	current := h.index[h.Arg]
	if !extends(m, current) {
		return Release{}, errs.Conflict("history diverged for %s", h.Arg)
	}
	for _, r := range current.Releases {
		if r.Revision == m.latest().Revision && r.SHA == m.latest().SHA {
			return r, nil
		}
	}
	return Release{}, errs.Conflict("historical snapshot no longer matches the immutable release")
}

func (h *hub) log() (Result, error) {
	if _, ok := h.index[h.Arg]; !ok {
		return Result{}, errs.NotFound("unknown skill %q", h.Arg)
	}
	raw, err := git(h.ctx, h.dir, "rev-list", "HEAD", "--", filepath.Join("skills", h.Arg, "manifest.json"))
	if err != nil {
		return Result{}, err
	}
	var result Result
	for _, hash := range strings.Fields(raw) {
		r, err := h.atCommit(hash)
		if err != nil {
			return Result{}, err
		}
		result.Skills = append(result.Skills, Row{Name: h.Arg, Remote: r.Label, Commit: hash, Status: "snapshot"})
	}
	return result, nil
}

func (h *hub) restoreCommit() (Result, error) {
	hash, err := h.resolveHash(h.URL)
	if err != nil {
		return Result{}, err
	}
	release, err := h.atCommit(hash)
	if err != nil {
		return Result{}, err
	}
	t, err := tracking(h.Root, h.Arg)
	if err != nil {
		return Result{}, err
	}
	if err = h.canRestore(t, release); err != nil {
		return Result{}, err
	}
	if t.URL == "" {
		t = Tracking{Hub: defaultName, URL: h.url, SkillID: h.index[h.Arg].Entry.SkillID, DBID: h.index[h.Arg].Entry.DBID}
	}
	status := "rolled back"
	if h.Action == "pin" {
		t.Pin = hash
		status = "pinned"
	}
	row := Row{Name: h.Arg, Status: status, Commit: hash, Local: release.Label, Tracking: &t}
	return Result{Skills: []Row{row}}, t.save(h.Root, h.Arg)
}

func (h *hub) canRestore(t Tracking, r Release) error {
	if t.Pin != "" && h.Action != "pin" {
		return errs.Conflict("unpin %s before rollback", h.Arg)
	}
	if t.URL != "" && t.URL != h.url {
		return errs.Conflict("tracked repository changed")
	}
	return h.installRevision(r)
}

func (h *hub) installRevision(r Release) error {
	dir := registry.SkillDirPath(h.Root, h.Arg)
	local, status, err := h.compare(dir, h.Arg, h.index[h.Arg].latest())
	if err != nil {
		return err
	}
	if status != "current" && status != "update available" {
		return errs.Conflict("%s: %s, need a clean installation", h.Arg, status)
	}
	if local == r.Label {
		return nil
	}
	if err = h.checkSessions(r); err != nil {
		return err
	}
	return h.install(dir, h.Arg, r)
}

func (h *hub) checkSessions(r Release) error {
	sessions, err := session.NewStore(h.Root).List("")
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if needsNewer(s, h.index[h.Arg].Entry, r.Revision) {
			return errs.Conflict("session %s needs a newer revision of %s", s.SessionID, h.Arg)
		}
	}
	return nil
}

func needsNewer(s *session.Session, e registry.Entry, rev int64) bool {
	if s.SkillID == e.SkillID && s.DBID == e.DBID && s.PublishedRevision > rev {
		return true
	}
	for _, dep := range s.PinnedDependencies {
		if dep.SkillID == e.SkillID && dep.DBID == e.DBID && dep.Revision > rev {
			return true
		}
	}
	return false
}
