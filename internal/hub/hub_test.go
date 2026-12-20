package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func TestRepositoryAndFileBoundaries(t *testing.T) {
	root := t.TempDir()
	for _, url := range []string{"https://github.com/org/hub.git", "git@github.com:org/hub.git", "ssh://git@github.com/org/hub", root} {
		if _, err := validateURL(url); err != nil {
			t.Fatal(err)
		}
	}
	for _, url := range []string{"", "--upload-pack=foo", "https://user:token@github.com/a/b", "file:///tmp/git", "ext::command"} {
		if _, err := validateURL(url); err == nil {
			t.Fatal(url)
		}
	}
}

func TestUnsafeFilePaths(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"../escape", "a/../../out", "a/../b", "/absolute", "."} {
		if err := (Inventory{path: File{Mode: 0700}}).copy(root, t.TempDir()); err == nil {
			t.Fatal(path)
		}
	}
	if err := os.WriteFile(filepath.Join(root, store.PublishJournalFile), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := scan(root, true); err == nil {
		t.Fatal("captured pending journal")
	}
	if _, err := readIndex(root); err == nil {
		t.Fatal("accepted unrelated repository")
	}
	if err := verifyObjects(root, []model.Publication{{ResourceManifest: map[string]string{"ref": "bad"}}}); err == nil {
		t.Fatal("bad object hash")
	}
	if !gitOverride("GIT_DIR=/tmp/repo") || gitOverride("HOME=/tmp") {
		t.Fatal("unsafe git environment")
	}
}

func TestManifestHistoryAndDependencies(t *testing.T) {
	r := Release{Label: "1.0.0", Revision: 1, SHA: strings.Repeat("a", 64)}
	m := Manifest{Schema: 1, Entry: registry.Entry{Name: "wf", PublishedRevision: 1, SkillID: "id", DBID: "db"}, History: []model.Publication{{PublicationID: "pub"}}, Releases: []Release{r}}
	if !validManifest("wf", m) || validManifest("../wf", m) || validManifest("wf", Manifest{}) {
		t.Fatal("validation")
	}
	if !extends(m, m) {
		t.Fatal("identity")
	}
	for _, bad := range []Manifest{{Schema: 1}, {Schema: 1, Entry: m.Entry}, {Schema: 1, Entry: m.Entry, History: []model.Publication{{PublicationID: "other"}}}} {
		if extends(m, bad) {
			t.Fatal("accepted divergence")
		}
	}
	if err := m.checkRelease(Release{Label: "1.0.0", Revision: 2, SHA: "other"}); err == nil {
		t.Fatal("mutable version")
	}
	checkDependencyErrors(t, m)
}
func checkDependencyErrors(t *testing.T, m Manifest) {
	t.Helper()
	h := hub{Options: Options{Deps: true, Arg: "wf", Version: "1.0.0"}, index: map[string]Manifest{"wf": m}}
	m.Releases[0].Dependencies = []registry.Dependency{{Target: "wf"}}
	if _, err := h.expand([]string{"wf"}); err == nil {
		t.Fatal("accepted cycle")
	}
	m.Releases[0].Dependencies = []registry.Dependency{{Target: "lib", Constraint: ">=2.0.0"}}
	h.index["lib"] = Manifest{Entry: registry.Entry{Name: "lib", Version: "1.0.0"}}
	if _, err := h.expand([]string{"wf"}); err == nil {
		t.Fatal("accepted incompatible dependency")
	}
}

func TestConfigValidation(t *testing.T) {
	for _, data := range []string{`null`, `{}`, `{"version":2,"hubs":{}}`, `{"version":1,"hubs":{"../bad":"/repo"}}`, `{"version":1,"hubs":{"mine":"ext::command"}}`} {
		if _, err := parseConfig([]byte(data)); err == nil {
			t.Fatal(data)
		}
	}
	if _, err := (config{}).destination(Options{Action: "push", From: "other"}); err == nil {
		t.Fatal("unexpected read override")
	}
	if _, err := (config{}).destination(Options{Action: "init", Arg: "mine"}); err == nil {
		t.Fatal("invalid init URL")
	}
}

func TestTrackingIdentityAndSessionDependencies(t *testing.T) {
	root := t.TempDir()
	binding := Tracking{SkillID: "s", DBID: "d", URL: root, Hub: "team", Publish: true}
	if err := binding.save(root, "sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := AfterCommit(t.Context(), Options{Root: root}, model.Skill{Name: "sample", SkillID: "different", DBID: "d"}); err == nil {
		t.Fatal("accepted wrong identity")
	}
	for range 2 {
		if err := Forget(root, "sample"); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := tracking(root, "sample"); err != nil || b.Publish {
		t.Fatal(b, err)
	}
	s := &session.Session{PinnedDependencies: map[string]session.PinnedDep{"sample": {SkillID: "s", DBID: "d", Revision: 2}}}
	entry := registry.Entry{SkillID: "s", DBID: "d"}
	if !needsNewer(s, entry, 1) || needsNewer(s, entry, 2) {
		t.Fatal("dependency pin check")
	}
}
