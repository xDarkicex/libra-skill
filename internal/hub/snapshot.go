package hub

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

type Release struct {
	Source       bool                  `json:"source,omitempty"`
	Dependencies []registry.Dependency `json:"dependencies,omitempty"`
	Label        string                `json:"version"`
	Revision     int64                 `json:"revision"`
	SHA          string                `json:"sha256"`
}
type Manifest struct {
	Schema   int                 `json:"schema_version"`
	Entry    registry.Entry      `json:"skill"`
	Releases []Release           `json:"snapshots"`
	History  []model.Publication `json:"publications"`
	Tags     []model.Tag         `json:"tags"`
}

func sortedNames[T any](m map[string]T) []string { return slices.Sorted(maps.Keys(m)) }
func (m Manifest) latest() Release               { return m.Releases[len(m.Releases)-1] }
func (m Manifest) selectVersion(version string) (Release, error) {
	if version == "" {
		return m.latest(), nil
	}
	for _, r := range m.Releases {
		if r.Label == version || strconv.FormatInt(r.Revision, 10) == version {
			return r, nil
		}
	}
	return Release{}, errs.NotFound("%s: no full snapshot for %s", m.Entry.Name, version)
}

func validManifest(name string, m Manifest) bool {
	if !registry.ValidSkillName(name) || name != m.Entry.Name || m.Schema != 1 || len(m.Releases) == 0 {
		return false
	}
	var prev int64
	for _, r := range m.Releases {
		if r.Revision <= prev || !store.ValidSHA256(r.SHA) {
			return false
		}
		prev = r.Revision
	}
	return prev == m.Entry.PublishedRevision
}

func (r Release) dir(base string) string {
	return filepath.Join(base, "versions", fmt.Sprintf("r%d", r.Revision))
}
func digest(files Inventory) string {
	b, _ := json.Marshal(files)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func (r Release) inventory(base string) (Inventory, error) {
	raw, err := os.ReadFile(filepath.Join(r.dir(base), "files.json"))
	var files Inventory
	if err != nil || json.Unmarshal(raw, &files) != nil || digest(files) != r.SHA {
		return nil, errs.Config("invalid file inventory for %s", r.Label)
	}
	return files, nil
}

func (h *hub) inspect(dir, name string) (Manifest, error) {
	st, err := store.OpenExisting(h.ctx, dir, name)
	if err != nil {
		return Manifest{}, err
	}
	defer st.Close()
	skill, err := st.PublishedSkill(h.ctx)
	if err != nil {
		return Manifest{}, err
	}
	if skill.Name != name {
		return Manifest{}, errs.Config("unexpected skill identity for %s", name)
	}
	deps, err := st.Dependencies(h.ctx)
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{Schema: 1, Entry: h.Entry("", *skill, deps)}
	m.History, err = st.Publications(h.ctx)
	if err != nil {
		return m, err
	}
	m.Tags, err = st.Tags(h.ctx)
	if err != nil {
		return m, err
	}
	return m, h.verifyDatabase(st, m)
}

func (h *hub) verifyDatabase(st *store.Store, m Manifest) error {
	lsn, err := st.LatestLSN(h.ctx)
	if err != nil {
		return err
	}
	hash, err := st.ComputePublishedContentHash(h.ctx, lsn)
	if err != nil {
		return err
	}
	if hash != m.Entry.ContentHash {
		return errs.Config("%s: invalid published content hash", m.Entry.Name)
	}
	return verifyObjects(st.Dir(), m.History)
}

func verifyObjects(dir string, pubs []model.Publication) error {
	seen := map[string]bool{}
	for _, p := range pubs {
		for _, hash := range p.ResourceManifest {
			if seen[hash] {
				continue
			}
			if _, err := store.GetObject(dir, hash); err != nil {
				return errs.Config("invalid resource: %v", err)
			}
			seen[hash] = true
		}
	}
	return nil
}

func extends(old, next Manifest) bool {
	if old.Schema == 0 {
		return true
	}
	if old.Entry.SkillID != next.Entry.SkillID || old.Entry.DBID != next.Entry.DBID {
		return false
	}
	return containsHistory(old, next)
}

func containsHistory(old, next Manifest) bool {
	for _, p := range old.History {
		if !slices.ContainsFunc(next.History, func(q model.Publication) bool {
			return q.PublicationID == p.PublicationID && q.ContentHash == p.ContentHash && q.LSN == p.LSN
		}) {
			return false
		}
	}
	for _, tag := range old.Tags {
		if !slices.Contains(next.Tags, tag) {
			return false
		}
	}
	return true
}

func (h *hub) capture(name, stage string) (Inventory, error) {
	dir := registry.SkillDirPath(h.Root, name)
	files, err := scan(dir, true)
	if err != nil {
		return nil, err
	}
	if _, ok := files["hub-source"]; !ok && h.Source == "" && h.index[name].Schema != 0 {
		if h.index[name].latest().Source {
			return nil, errs.Conflict("%s: provide --source-root to preserve the original source", name)
		}
	}
	if err = files.copy(dir, stage); err != nil {
		return nil, err
	}
	h.local[name] = digest(files)
	if h.Source != "" {
		if err = copySource(filepath.Join(h.Source, name), filepath.Join(stage, "hub-source")); err != nil {
			return nil, err
		}
	}
	return scan(stage, true)
}

func copySource(src, dest string) error {
	source, err := scan(src, false)
	if err != nil {
		return err
	}
	if err = os.RemoveAll(dest); err != nil {
		return err
	}
	if err = source.copy(src, dest); err != nil {
		return err
	}
	final, err := scan(src, false)
	if err != nil {
		return err
	}
	if !maps.Equal(source, final) {
		return errs.Conflict("authoring tree changed during capture: %s", src)
	}
	return nil

}

func (h *hub) push(name string) (Row, error) {
	temp, err := os.MkdirTemp("", "libra-capture-")
	if err != nil {
		return Row{}, err
	}
	defer os.RemoveAll(temp)
	files, err := h.capture(name, temp)
	if err != nil {
		return Row{}, err
	}
	if err = h.prepareModes(name, files); err != nil {
		return Row{}, err
	}
	m, err := h.inspect(temp, name)
	if err != nil {
		return Row{}, err
	}
	r, err := h.release(m, files)
	if err != nil {
		return Row{}, err
	}
	return h.saveSnapshot(name, temp, files, m, r)
}

func (h *hub) saveSnapshot(name, temp string, files Inventory, m Manifest, r Release) (Row, error) {
	var err error
	base := filepath.Join(h.dir, "skills", name)
	m.Releases = h.index[name].Releases
	if len(m.Releases) == 0 || m.latest().Revision != r.Revision {
		if err = files.copy(temp, filepath.Join(r.dir(base), "installed")); err != nil {
			return Row{}, err
		}
		if err = writeJSON(filepath.Join(r.dir(base), "files.json"), files); err != nil {
			return Row{}, err
		}
		m.Releases = append(m.Releases, r)
	}
	if err = exports(h.ctx, temp, base, m, h.History); err != nil {
		return Row{}, err
	}
	h.index[name] = m
	return Row{Name: name, Remote: r.Label, Status: "published"}, writeManifest(base, m)
}

func (h *hub) release(m Manifest, files Inventory) (Release, error) {
	e := m.Entry
	r := Release{Dependencies: e.Dependencies, Revision: e.PublishedRevision, SHA: digest(files)}
	_, r.Source = files["hub-source"]
	r.Label = m.label(r.Revision)
	if h.Version != "" && h.Version != r.Label {
		return r, errs.Conflict("only the current working tree (%s) can be captured", r.Label)
	}
	old := h.index[e.Name]
	if !extends(old, m) {
		return r, errs.Conflict("%s: divergent publication history", e.Name)
	}
	return r, old.checkRelease(r)
}

func (m Manifest) label(rev int64) string {
	for _, p := range m.History {
		if p.Revision == rev && p.Version != "" {
			return p.Version
		}
	}
	return fmt.Sprintf("r%d", rev)
}

func (old Manifest) checkRelease(r Release) error {
	for _, prev := range old.Releases {
		if (prev.Label == r.Label || prev.Revision >= r.Revision) && (prev.Revision != r.Revision || prev.SHA != r.SHA) {
			return errs.Conflict("%s: immutable snapshot, commit a new revision first", old.Entry.Name)
		}
	}
	return nil
}

func exports(ctx context.Context, dir, base string, m Manifest, history bool) error {
	for _, p := range m.History {
		if !history && p.Revision != m.Entry.PublishedRevision {
			continue
		}
		ref := strconv.FormatInt(p.Revision, 10)
		result, err := store.ExportSkillYAML(ctx, dir, m.Entry.Name, ref)
		if err != nil {
			return fmt.Errorf("export %s revision %s: %w", m.Entry.Name, ref, err)
		}
		target := filepath.Join(base, "versions", "r"+ref)
		if err = os.MkdirAll(target, 0700); err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(target, "skill.yaml"), []byte(result.YAML), 0600); err != nil {
			return err
		}
	}
	return nil
}

func writeManifest(base string, m Manifest) error {
	if err := writeJSON(filepath.Join(base, "manifest.json"), m); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n`libra-skill hub download %s`\n\n[Installed files](versions/r%d/installed/) · [Workflow and resources](versions/r%d/skill.yaml) · [Manifest](manifest.json)\n\n", m.Entry.Name, m.Entry.Description, m.Entry.Name, m.latest().Revision, m.latest().Revision)
	if m.latest().Source {
		fmt.Fprintf(&b, "[Original authoring files](versions/r%d/installed/hub-source/)\n\n", m.latest().Revision)
	}
	b.WriteString("## Snapshots\n\n")
	for _, r := range m.Releases {
		fmt.Fprintf(&b, "- [%s](versions/r%d/) · `libra-skill hub download %s --version %s`\n", r.Label, r.Revision, m.Entry.Name, r.Label)
	}
	if len(m.Entry.Dependencies) > 0 {
		b.WriteString("\n## Dependencies\n\n")
	}
	for _, d := range m.Entry.Dependencies {
		fmt.Fprintf(&b, "- %s %s %s\n", d.Kind, d.Target, d.Constraint)
	}
	b.WriteString("\n## Publication history\n\n| Revision | Version | Published | Message |\n|---|---|---|---|\n")
	for _, p := range m.History {
		fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", p.Revision, p.Version, p.CreatedAt, cell(p.Message))
	}
	return os.WriteFile(filepath.Join(base, "README.md"), []byte(b.String()), 0600)
}

// Preserve executable and group bits from Unix when publishing on Windows.
func (h *hub) prepareModes(name string, files Inventory) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	var previous Inventory
	if m := h.index[name]; len(m.Releases) > 0 {
		var err error
		previous, err = m.latest().inventory(filepath.Join(h.dir, "skills", name))
		if err != nil {
			return err
		}
	}
	for path, f := range files {
		f.Mode = portableMode(f, previous[path])
		files[path] = f
	}
	return nil
}

func portableMode(f, prior File) os.FileMode {
	mode := f.Mode & 0700
	if prior.Mode != 0 && (prior.SHA == "") == (f.SHA == "") {
		mode = prior.Mode&^0200 | f.Mode&0200
	}
	return mode
}
