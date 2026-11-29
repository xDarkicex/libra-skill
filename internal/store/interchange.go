package store

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// YAMLResource is one resource entry in skill.yaml, carrying either a relative
// SourcePath or self-contained base64-encoded pinned bytes (SPEC.md §7.4).
type YAMLResource struct {
	model.DraftResource
	ContentBase64 string `json:"content_base64,omitempty"`
}

// SkillYAMLDoc is the canonical lossless interchange representation of a skill
// package (SPEC.md §7.4).
type SkillYAMLDoc struct {
	Version      int                `json:"version"`
	EntryNode    string             `json:"entry_node,omitempty"`
	Skill        model.Skill        `json:"skill"`
	Nodes        []model.Node       `json:"nodes"`
	Edges        []model.Edge       `json:"edges"`
	Resources    []YAMLResource     `json:"resources"`
	Dependencies []model.Dependency `json:"dependencies"`
	Collections  []model.Collection `json:"collections"`
}

// ExportResult holds the canonical YAML export of a published skill revision.
type ExportResult struct {
	Skill    string `json:"skill"`
	Revision int64  `json:"revision"`
	Version  string `json:"version,omitempty"`
	LSN      uint64 `json:"lsn"`
	YAML     string `json:"yaml"`
}

type pendingResource struct {
	resID   string
	destRel string
	data    []byte
}

// ExportSkillYAML exports a published skill revision (or latest published
// revision when revRef is empty) as canonical, deterministically sorted YAML
// including pinned immutable resource bytes.
func ExportSkillYAML(ctx context.Context, dir string, name string, revRef string) (*ExportResult, error) {
	st, err := OpenExisting(ctx, dir, name)
	if err != nil {
		return nil, err
	}
	defer st.Close()

	lsn, err := resolveExportLSN(ctx, st, revRef)
	if err != nil {
		return nil, err
	}
	snap, err := st.SnapshotDraftAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	doc, err := canonicalYAMLDoc(dir, snap)
	if err != nil {
		return nil, err
	}
	yamlBytes, err := marshalCanonicalYAML(doc)
	if err != nil {
		return nil, err
	}
	return &ExportResult{
		Skill:    name,
		Revision: snap.Skill.Revision,
		Version:  snap.Skill.Version,
		LSN:      lsn,
		YAML:     string(yamlBytes),
	}, nil
}

func resolveExportLSN(ctx context.Context, st *Store, revRef string) (uint64, error) {
	if revRef != "" {
		pub, err := st.ResolveRevision(ctx, revRef)
		if err != nil {
			return 0, err
		}
		return pub.LSN, nil
	}
	skill, err := st.PublishedSkill(ctx)
	if err != nil {
		return 0, err
	}
	if skill.PublishedLSN > 0 {
		return skill.PublishedLSN, nil
	}
	return st.LatestLSN(ctx)
}

func canonicalYAMLDoc(dir string, snap *model.Draft) (SkillYAMLDoc, error) {
	resources, err := buildExportResources(dir, snap.Resources)
	if err != nil {
		return SkillYAMLDoc{}, err
	}
	doc := SkillYAMLDoc{
		Version:      model.DraftVersion,
		EntryNode:    snap.EntryNode,
		Skill:        snap.Skill,
		Nodes:        append([]model.Node(nil), snap.Nodes...),
		Edges:        append([]model.Edge(nil), snap.Edges...),
		Resources:    resources,
		Dependencies: append([]model.Dependency(nil), snap.Dependencies...),
		Collections:  cloneAndSortCollections(snap.Collections),
	}
	sort.Slice(doc.Nodes, func(i, j int) bool { return doc.Nodes[i].ID < doc.Nodes[j].ID })
	sortEdges(doc.Edges)
	sort.Slice(doc.Resources, func(i, j int) bool { return doc.Resources[i].ID < doc.Resources[j].ID })
	sort.Slice(doc.Dependencies, func(i, j int) bool { return doc.Dependencies[i].ID < doc.Dependencies[j].ID })
	return doc, nil
}

func buildExportResources(dir string, resources []model.DraftResource) ([]YAMLResource, error) {
	out := make([]YAMLResource, 0, len(resources))
	for _, r := range resources {
		yr := YAMLResource{DraftResource: r}
		if r.SHA256 != "" {
			data, err := GetObject(dir, r.SHA256)
			if err != nil {
				return nil, fmt.Errorf("export resource %q (%s): %w", r.ID, r.SHA256, err)
			}
			yr.ContentBase64 = base64.StdEncoding.EncodeToString(data)
		}
		out = append(out, yr)
	}
	return out, nil
}

func cloneAndSortCollections(cols []model.Collection) []model.Collection {
	out := make([]model.Collection, len(cols))
	for i, c := range cols {
		recs := append([]map[string]any(nil), c.Records...)
		sort.Slice(recs, func(a, b int) bool { return fmt.Sprint(recs[a]["id"]) < fmt.Sprint(recs[b]["id"]) })
		c.Records = recs
		out[i] = c
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func marshalCanonicalYAML(doc SkillYAMLDoc) ([]byte, error) {
	rawJSON, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode export json: %w", err)
	}
	var generic any
	if err := json.Unmarshal(rawJSON, &generic); err != nil {
		return nil, fmt.Errorf("decode export json: %w", err)
	}
	out, err := yaml.Marshal(generic)
	if err != nil {
		return nil, fmt.Errorf("encode export yaml: %w", err)
	}
	return out, nil
}

// IngestSkillYAML parses a canonical skill.yaml file, validates its format
// version and package invariants (§7.3), stages any referenced or embedded
// resource bytes into collision-free paths, and writes draft.json under draft.lock.
func IngestSkillYAML(skillDir string, skillName string, srcPath string) (*model.Draft, error) {
	if !registry.ValidSkillName(skillName) {
		return nil, fmt.Errorf("invalid skill name %q", skillName)
	}
	doc, err := readSkillYAMLFile(srcPath)
	if err != nil {
		return nil, err
	}
	if err := checkYAMLFormatVersion(doc.Version); err != nil {
		return nil, err
	}
	draftResources, pending, err := prepareYAMLResources(filepath.Dir(srcPath), doc.Resources)
	if err != nil {
		return nil, err
	}
	draft := &model.Draft{
		Version:      model.DraftVersion,
		EntryNode:    doc.EntryNode,
		Skill:        doc.Skill,
		Nodes:        doc.Nodes,
		Edges:        doc.Edges,
		Resources:    draftResources,
		Dependencies: doc.Dependencies,
		Collections:  doc.Collections,
	}
	return validateAndCommitIngest(skillDir, skillName, draft, pending)
}

func checkYAMLFormatVersion(version int) error {
	if version == 0 {
		return fmt.Errorf("skill.yaml missing required version field (want %d)", model.DraftVersion)
	}
	if version != model.DraftVersion {
		return fmt.Errorf("unsupported skill.yaml version %d (want %d)", version, model.DraftVersion)
	}
	return nil
}

func readSkillYAMLFile(srcPath string) (*SkillYAMLDoc, error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, fmt.Errorf("read skill yaml: %w", err)
	}
	var generic any
	if err := yaml.Unmarshal(raw, &generic); err != nil {
		return nil, fmt.Errorf("parse skill yaml: %w", err)
	}
	normalized, err := normalizeYAMLValue(generic)
	if err != nil {
		return nil, fmt.Errorf("normalize skill yaml: %w", err)
	}
	jsonBytes, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("convert skill yaml: %w", err)
	}
	var doc SkillYAMLDoc
	if err := json.Unmarshal(jsonBytes, &doc); err != nil {
		return nil, fmt.Errorf("decode skill yaml: %w", err)
	}
	return &doc, nil
}

func normalizeYAMLValue(v any) (any, error) {
	switch val := v.(type) {
	case map[string]any:
		return normalizeStringMap(val)
	case map[any]any:
		return normalizeAnyMap(val)
	case []any:
		return normalizeSlice(val)
	default:
		return v, nil
	}
}

func normalizeStringMap(m map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(m))
	for k, v := range m {
		nv, err := normalizeYAMLValue(v)
		if err != nil {
			return nil, err
		}
		out[k] = nv
	}
	return out, nil
}

func normalizeAnyMap(m map[any]any) (map[string]any, error) {
	out := make(map[string]any, len(m))
	for k, v := range m {
		nv, err := normalizeYAMLValue(v)
		if err != nil {
			return nil, err
		}
		out[fmt.Sprint(k)] = nv
	}
	return out, nil
}

func normalizeSlice(s []any) ([]any, error) {
	out := make([]any, len(s))
	for i, v := range s {
		nv, err := normalizeYAMLValue(v)
		if err != nil {
			return nil, err
		}
		out[i] = nv
	}
	return out, nil
}

func prepareYAMLResources(srcDir string, resources []YAMLResource) ([]model.DraftResource, []pendingResource, error) {
	draftRes := make([]model.DraftResource, len(resources))
	var pending []pendingResource
	usedDests := map[string]bool{}

	for i, yr := range resources {
		dr, pr, err := prepareOneYAMLResource(srcDir, yr, usedDests)
		if err != nil {
			return nil, nil, err
		}
		draftRes[i] = dr
		if pr != nil {
			pending = append(pending, *pr)
		}
	}
	return draftRes, pending, nil
}

func prepareOneYAMLResource(srcDir string, yr YAMLResource, usedDests map[string]bool) (model.DraftResource, *pendingResource, error) {
	dr := yr.DraftResource
	if yr.SourcePath != "" {
		return prepareYAMLSourceFile(srcDir, dr, usedDests)
	}
	if yr.ContentBase64 != "" {
		return prepareYAMLInlineBytes(dr, yr.ContentBase64, usedDests)
	}
	return dr, nil, nil
}

func prepareYAMLSourceFile(srcDir string, dr model.DraftResource, usedDests map[string]bool) (model.DraftResource, *pendingResource, error) {
	srcFile, err := SafeResourceSource(srcDir, dr.SourcePath)
	if err != nil {
		return model.DraftResource{}, nil, fmt.Errorf("resource %q source path: %w", dr.ID, err)
	}
	data, err := os.ReadFile(srcFile)
	if err != nil {
		return model.DraftResource{}, nil, fmt.Errorf("read resource %q: %w", dr.ID, err)
	}
	destRel := allocateDestRel(dr.Kind, dr.ID, dr.SourcePath, usedDests)
	dr.SourcePath = destRel
	return dr, &pendingResource{resID: dr.ID, destRel: destRel, data: data}, nil
}

func prepareYAMLInlineBytes(dr model.DraftResource, encoded string, usedDests map[string]bool) (model.DraftResource, *pendingResource, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return model.DraftResource{}, nil, fmt.Errorf("decode resource %q content_base64: %w", dr.ID, err)
	}
	if dr.SHA256 != "" {
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if actual != dr.SHA256 {
			return model.DraftResource{}, nil, fmt.Errorf("resource %q content_base64 sha256 mismatch: got %s, want %s", dr.ID, actual, dr.SHA256)
		}
	}
	destRel := allocateDestRel(dr.Kind, dr.ID, dr.Name, usedDests)
	dr.SourcePath = destRel
	return dr, &pendingResource{resID: dr.ID, destRel: destRel, data: data}, nil
}

// allocateDestRel produces a collision-free, contained relative destination path
// inside the skill directory for an ingested resource.
func allocateDestRel(kind model.ResourceKind, resID string, hint string, used map[string]bool) string {
	kindDir := resourceKindDir(kind)
	rel := sanitizeRelHint(kindDir, hint, resID)
	cand := filepath.ToSlash(filepath.Join(kindDir, filepath.FromSlash(rel)))
	if !used[cand] {
		used[cand] = true
		return cand
	}
	base := filepath.Base(rel)
	idSlug := slugifyID(resID)
	cand = filepath.ToSlash(filepath.Join(kindDir, idSlug, base))
	for i := 2; used[cand]; i++ {
		cand = filepath.ToSlash(filepath.Join(kindDir, fmt.Sprintf("%s-%d", idSlug, i), base))
	}
	used[cand] = true
	return cand
}

func sanitizeRelHint(kindDir string, hint string, resID string) string {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(hint)))
	cleaned = strings.TrimPrefix(cleaned, kindDir+"/")
	cleaned = strings.TrimLeft(cleaned, "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return slugifyID(resID)
	}
	return cleaned
}

// IngestAgentSkill deterministically imports an Agent Skills directory
// (SKILL.md + scripts/ + references/ + assets/) into draft.json without
// inferring a DAG from prose, enforcing source containment and §7.3 validation.
func IngestAgentSkill(skillDir string, skillName string, srcPath string) (*model.Draft, error) {
	if !registry.ValidSkillName(skillName) {
		return nil, fmt.Errorf("invalid skill name %q", skillName)
	}
	srcDir, skillMDPath, err := resolveAgentSkillSource(srcPath)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(skillMDPath)
	if err != nil {
		return nil, fmt.Errorf("read SKILL.md: %w", err)
	}
	meta, body, err := parseAgentSkillMarkdown(string(raw))
	if err != nil {
		return nil, err
	}
	draft := buildAgentSkillDraft(skillName, meta, body)
	pending, err := collectAgentSkillResources(srcDir, draft)
	if err != nil {
		return nil, err
	}
	return validateAndCommitIngest(skillDir, skillName, draft, pending)
}

func resolveAgentSkillSource(srcPath string) (string, string, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", "", fmt.Errorf("stat agent-skill source: %w", err)
	}
	srcDir := srcPath
	mdRel := "SKILL.md"
	if !info.IsDir() {
		srcDir = filepath.Dir(srcPath)
		mdRel = filepath.Base(srcPath)
	}
	safeMD, err := SafeResourceSource(srcDir, mdRel)
	if err != nil {
		return "", "", fmt.Errorf("SKILL.md source path: %w", err)
	}
	return srcDir, safeMD, nil
}

type agentSkillFrontmatter struct {
	Name          string              `json:"name"`
	Description   string              `json:"description"`
	Kind          model.SkillKind     `json:"kind"`
	Mode          model.ExecutionMode `json:"mode"`
	MaxSteps      int                 `json:"max_steps"`
	Triggers      model.TriggerSpec   `json:"triggers"`
	AllowedTools  any                 `json:"allowed-tools"`
	RequiredTools []string            `json:"required_tools"`
}

func parseAgentSkillMarkdown(content string) (agentSkillFrontmatter, string, error) {
	trimmed := strings.TrimPrefix(content, "\xef\xbb\xbf")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return agentSkillFrontmatter{}, strings.TrimSpace(trimmed), nil
	}
	rest := trimmed[4:]
	if strings.HasPrefix(trimmed, "---\r\n") {
		rest = trimmed[5:]
	}
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return agentSkillFrontmatter{}, "", errors.New("unterminated YAML frontmatter in SKILL.md")
	}
	fmText := rest[:endIdx]
	body := strings.TrimSpace(strings.TrimPrefix(rest[endIdx+4:], "\r"))
	body = strings.TrimSpace(strings.TrimPrefix(body, "\n"))

	meta, err := decodeFrontmatter(fmText)
	if err != nil {
		return agentSkillFrontmatter{}, "", err
	}
	return meta, body, nil
}

func decodeFrontmatter(fmText string) (agentSkillFrontmatter, error) {
	var generic any
	if err := yaml.Unmarshal([]byte(fmText), &generic); err != nil {
		return agentSkillFrontmatter{}, fmt.Errorf("parse SKILL.md frontmatter: %w", err)
	}
	if generic == nil {
		return agentSkillFrontmatter{}, nil
	}
	normalized, err := normalizeYAMLValue(generic)
	if err != nil {
		return agentSkillFrontmatter{}, err
	}
	jsonBytes, err := json.Marshal(normalized)
	if err != nil {
		return agentSkillFrontmatter{}, err
	}
	var meta agentSkillFrontmatter
	if err := json.Unmarshal(jsonBytes, &meta); err != nil {
		return agentSkillFrontmatter{}, fmt.Errorf("decode SKILL.md frontmatter: %w", err)
	}
	return meta, nil
}

func buildAgentSkillDraft(skillName string, meta agentSkillFrontmatter, body string) *model.Draft {
	kind := meta.Kind
	if kind == "" {
		kind = model.SkillKnowledge
	}
	mode := meta.Mode
	if mode == "" {
		mode = model.ModeReadOnly
	}
	display := meta.Name
	if display == "" {
		display = skillName
	}
	nodeKind := model.NodeKnowledge
	entryNode := ""
	if kind == model.SkillWorkflow || kind == model.SkillHybrid {
		nodeKind = model.NodeStep
		entryNode = "instructions"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tools := extractAgentTools(meta)
	return &model.Draft{
		Version:   model.DraftVersion,
		EntryNode: entryNode,
		Skill: model.Skill{
			Name:          skillName,
			DisplayName:   display,
			Kind:          kind,
			State:         model.StateDraft,
			Description:   meta.Description,
			Triggers:      meta.Triggers,
			RequiredTools: tools,
			Mode:          mode,
			MaxSteps:      meta.MaxSteps,
			EntryNode:     entryNode,
		},
		Nodes: []model.Node{{
			ID:           "instructions",
			Kind:         nodeKind,
			Title:        display,
			Instructions: body,
			Tools:        tools,
			CreatedAt:    now,
			UpdatedAt:    now,
		}},
	}
}

func extractAgentTools(meta agentSkillFrontmatter) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, t := range meta.RequiredTools {
		add(t)
	}
	switch v := meta.AllowedTools.(type) {
	case string:
		for _, part := range strings.Split(v, ",") {
			add(part)
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	}
	return out
}

func collectAgentSkillResources(srcDir string, draft *model.Draft) ([]pendingResource, error) {
	folders := []struct {
		dir    string
		kind   model.ResourceKind
		prefix string
	}{
		{ScriptsDir, model.ResourceScript, "script"},
		{ReferencesDir, model.ResourceReference, "ref"},
		{"reference", model.ResourceReference, "ref"},
		{AssetsDir, model.ResourceAsset, "asset"},
	}
	usedDests := map[string]bool{}
	var pending []pendingResource
	for _, f := range folders {
		items, err := collectFolderPending(srcDir, f.dir, f.kind, f.prefix, usedDests, draft)
		if err != nil {
			return nil, err
		}
		pending = append(pending, items...)
	}
	return pending, nil
}

func collectFolderPending(srcDir, sub string, kind model.ResourceKind, prefix string, usedDests map[string]bool, draft *model.Draft) ([]pendingResource, error) {
	root := filepath.Join(srcDir, sub)
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	files, err := collectFolderFiles(root)
	if err != nil {
		return nil, err
	}
	var out []pendingResource
	for _, rel := range files {
		pr, err := readContainedAgentResource(srcDir, sub, rel, kind, prefix, usedDests, draft)
		if err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, nil
}

func collectFolderFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(files)
	return files, err
}

func readContainedAgentResource(srcDir, sub, rel string, kind model.ResourceKind, prefix string, usedDests map[string]bool, draft *model.Draft) (pendingResource, error) {
	relFromSrc := filepath.ToSlash(filepath.Join(sub, filepath.FromSlash(rel)))
	safeSrc, err := SafeResourceSource(srcDir, relFromSrc)
	if err != nil {
		return pendingResource{}, fmt.Errorf("agent-skill resource %q: %w", relFromSrc, err)
	}
	data, err := os.ReadFile(safeSrc)
	if err != nil {
		return pendingResource{}, fmt.Errorf("read agent-skill resource %q: %w", relFromSrc, err)
	}
	resID := uniqueResourceID(prefix+"-"+slugifyID(rel), draft.Resources)
	destRel := allocateDestRel(kind, resID, rel, usedDests)
	draft.Resources = append(draft.Resources, model.DraftResource{
		Resource: model.Resource{
			ID:      resID,
			Name:    rel,
			Kind:    kind,
			Indexed: kind == model.ResourceReference && isIndexableExt(rel),
		},
		SourcePath: destRel,
	})
	bindImportedResource(&draft.Nodes[0], kind, resID)
	return pendingResource{resID: resID, destRel: destRel, data: data}, nil
}

func bindImportedResource(node *model.Node, kind model.ResourceKind, resID string) {
	switch kind {
	case model.ResourceScript:
		node.Scripts = append(node.Scripts, resID)
	case model.ResourceReference:
		node.References = append(node.References, resID)
	case model.ResourceAsset:
		node.Assets = append(node.Assets, resID)
	}
}

func isIndexableExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".txt", ".rst", ".json", ".yaml", ".yml":
		return true
	}
	return false
}

func slugifyID(rel string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(rel) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "item"
	}
	return s
}

func uniqueResourceID(base string, existing []model.DraftResource) string {
	seen := make(map[string]bool, len(existing))
	for _, r := range existing {
		seen[r.ID] = true
	}
	if !seen[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !seen[cand] {
			return cand
		}
	}
}

func resourceKindDir(kind model.ResourceKind) string {
	switch kind {
	case model.ResourceScript:
		return ScriptsDir
	case model.ResourceAsset:
		return AssetsDir
	default:
		return ReferencesDir
	}
}

func validateAndCommitIngest(skillDir string, skillName string, draft *model.Draft, pending []pendingResource) (*model.Draft, error) {
	applyIngestDefaults(skillName, draft)
	if err := validateIngestDraft(skillDir, skillName, draft, pending); err != nil {
		return nil, err
	}
	if err := createSkillDirs(skillDir); err != nil {
		return nil, err
	}
	for _, pr := range pending {
		dst := filepath.Join(skillDir, filepath.FromSlash(pr.destRel))
		if err := writeFileAtomic(dst, pr.data); err != nil {
			return nil, fmt.Errorf("stage resource %q: %w", pr.resID, err)
		}
	}
	return saveIngestedDraft(skillDir, skillName, draft)
}

func applyIngestDefaults(skillName string, draft *model.Draft) {
	draft.Version = model.DraftVersion
	draft.Skill.Name = skillName
	draft.Skill.State = model.StateDraft
	if draft.Skill.Kind == "" {
		draft.Skill.Kind = model.SkillKnowledge
	}
	if draft.Skill.Mode == "" {
		draft.Skill.Mode = model.ModeReadOnly
	}
	if draft.Skill.DisplayName == "" {
		draft.Skill.DisplayName = skillName
	}
}

func validateIngestDraft(skillDir string, skillName string, draft *model.Draft, pending []pendingResource) error {
	pendingSet := make(map[string]bool, len(pending))
	for _, pr := range pending {
		pendingSet[pr.resID] = true
	}
	result := model.ValidateDraft(draft, model.ValidateOptions{
		ExpectedName: skillName,
		ResourceExists: func(r model.DraftResource) bool {
			return pendingSet[r.ID] || resourceBytesAvailable(skillDir, r)
		},
	})
	if !result.Valid {
		return &ValidationError{Result: result}
	}
	return nil
}

func saveIngestedDraft(skillDir string, skillName string, draft *model.Draft) (*model.Draft, error) {
	lock, err := registry.Acquire(DraftLockPath(skillDir), registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	if err := applyIngestIdentity(skillDir, skillName, draft); err != nil {
		return nil, err
	}
	normalizeDraft(draft)
	if err := writeDraftUnlocked(skillDir, draft); err != nil {
		return nil, err
	}
	return draft, nil
}

func applyIngestIdentity(skillDir string, skillName string, draft *model.Draft) error {
	applyIngestDefaults(skillName, draft)
	existing, err := LoadDraft(skillDir)
	if err == nil {
		draft.Skill.SkillID = existing.Skill.SkillID
		draft.Skill.DBID = existing.Skill.DBID
		draft.BaseRevision = existing.BaseRevision
		draft.DraftRev = existing.DraftRev + 1
		return nil
	}
	return assignFreshIdentity(draft)
}

func assignFreshIdentity(draft *model.Draft) error {
	if draft.Skill.SkillID == "" {
		id, err := newUUID()
		if err != nil {
			return err
		}
		draft.Skill.SkillID = id
	}
	if draft.Skill.DBID == "" {
		id, err := newUUID()
		if err != nil {
			return err
		}
		draft.Skill.DBID = id
	}
	draft.DraftRev = 1
	draft.BaseRevision = 0
	return nil
}
