package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func bindResourceAndCollectionCommands(root *cobra.Command, opts *options) {
	bindGroup(root, "resource", map[string]func(*cobra.Command, []string) error{
		"list":   func(cmd *cobra.Command, args []string) error { return runResourceList(cmd, opts, args[0]) },
		"get":    func(cmd *cobra.Command, args []string) error { return runResourceGet(cmd, opts, args[0], args[1]) },
		"add":    func(cmd *cobra.Command, args []string) error { return runResourceAdd(cmd, opts, args[0]) },
		"update": func(cmd *cobra.Command, args []string) error { return runResourceUpdate(cmd, opts, args[0], args[1]) },
		"remove": func(cmd *cobra.Command, args []string) error { return runResourceRemove(cmd, opts, args[0], args[1]) },
		"bind": func(cmd *cobra.Command, args []string) error {
			return runResourceBind(cmd, opts, args[0], args[1], args[2])
		},
		"unbind": func(cmd *cobra.Command, args []string) error {
			return runResourceUnbind(cmd, opts, args[0], args[1], args[2])
		},
	})
	bindGroup(root, "collection", map[string]func(*cobra.Command, []string) error{
		"list":   func(cmd *cobra.Command, args []string) error { return runCollectionList(cmd, opts, args[0]) },
		"get":    func(cmd *cobra.Command, args []string) error { return runCollectionGet(cmd, opts, args[0], args[1]) },
		"add":    func(cmd *cobra.Command, args []string) error { return runCollectionAdd(cmd, opts, args[0]) },
		"update": func(cmd *cobra.Command, args []string) error { return runCollectionUpdate(cmd, opts, args[0], args[1]) },
		"remove": func(cmd *cobra.Command, args []string) error { return runCollectionRemove(cmd, opts, args[0], args[1]) },
	})
}

// --- resource CRUD & bounded hydration ---

func runResourceList(cmd *cobra.Command, opts *options, skillName string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	payload := map[string]any{"skill": skillName, "count": len(draft.Resources), "resources": draft.Resources}
	return writeOK(cmd, opts, "resource list", payload, fmt.Sprintf("%d resource(s)", len(draft.Resources)))
}

func runResourceGet(cmd *cobra.Command, opts *options, skillName string, resRef string) error {
	req := parseHydrateFlags(cmd)
	sessID, _ := cmd.Flags().GetString("session")
	dir, res, sourcePath, err := lookupResourceForGet(cmd.Context(), opts, skillName, resRef, sessID)
	if err != nil {
		return err
	}
	hydrated, err := store.HydrateResource(dir, res, sourcePath, req)
	if err != nil {
		if errors.Is(err, store.ErrPathEscape) {
			return errs.Refused("%v", err)
		}
		if errors.Is(err, store.ErrSectionNotFound) {
			return errs.NotFound("%v", err)
		}
		return errs.Config("%v", err)
	}
	text := fmt.Sprintf("%s (%s) mode=%s", res.Name, res.Kind, hydrated.Mode)
	if hydrated.Content != "" {
		text = hydrated.Content
	}
	return writeOK(cmd, opts, "resource get", hydrated, text)
}

func parseHydrateFlags(cmd *cobra.Command) store.HydrateRequest {
	mode, _ := cmd.Flags().GetString("mode")
	lines, _ := cmd.Flags().GetString("lines")
	byteRange, _ := cmd.Flags().GetString("bytes")
	section, _ := cmd.Flags().GetString("section")
	maxBytes, _ := cmd.Flags().GetInt("max-bytes")
	if !cmd.Flags().Changed("mode") && (section != "" || lines != "" || byteRange != "") {
		mode = ""
	}
	return store.HydrateRequest{
		Mode: mode, Lines: lines, Bytes: byteRange, Section: section, MaxBytes: maxBytes,
	}
}

func lookupResourceForGet(ctx context.Context, opts *options, skillName string, resRef string, sessID string) (string, model.Resource, string, error) {
	if sessID != "" {
		return lookupSessionPinnedResource(ctx, opts, skillName, resRef, sessID)
	}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return "", model.Resource{}, "", err
	}
	draft, err := store.LoadDraft(dir)
	if err != nil {
		return "", model.Resource{}, "", mapStoreError(err)
	}
	for _, r := range draft.Resources {
		if r.ID == resRef || r.Name == resRef {
			return dir, r.Resource, r.SourcePath, nil
		}
	}
	return "", model.Resource{}, "", errs.NotFound("resource %q not found in %q", resRef, skillName)
}

func lookupSessionPinnedResource(ctx context.Context, opts *options, skillName string, resRef string, sessID string) (string, model.Resource, string, error) {
	sess, st, err := openVerifiedSessionStore(ctx, opts, skillName, sessID)
	if err != nil {
		return "", model.Resource{}, "", err
	}
	defer st.Close()
	resources, err := st.ResourcesAtLSN(ctx, sess.PinnedLSN)
	if err != nil {
		return "", model.Resource{}, "", mapStoreError(err)
	}
	for _, r := range resources {
		if r.ID == resRef || r.Name == resRef {
			return sess.SkillDir, r, "", nil
		}
	}
	return "", model.Resource{}, "", errs.NotFound("resource %q not found at session pinned LSN", resRef)
}

func openVerifiedSessionStore(ctx context.Context, opts *options, skillName string, sessID string) (*session.Session, *store.Store, error) {
	sess, err := session.NewStore(opts.paths.root).Load(sessID)
	if err != nil {
		return nil, nil, mapSessionError(err)
	}
	if sess.SkillName != skillName {
		return nil, nil, errs.Conflict("session %s belongs to %q, not %q", sessID, sess.SkillName, skillName)
	}
	st, err := store.OpenExisting(ctx, sess.SkillDir, sess.SkillName)
	if err != nil {
		return nil, nil, mapStoreError(err)
	}
	cur, err := st.PublishedSkill(ctx)
	if err != nil {
		st.Close()
		return nil, nil, mapStoreError(err)
	}
	if cur.SkillID != sess.SkillID || cur.DBID != sess.DBID {
		st.Close()
		return nil, nil, errs.Conflict("skill identity changed since session start")
	}
	return sess, st, nil
}

func runResourceAdd(cmd *cobra.Command, opts *options, skillName string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	dr, srcPath, err := parseResourceAddMeta(cmd)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for _, existing := range d.Resources {
			if existing.ID == dr.ID {
				return errs.Conflict("resource %q already exists", dr.ID)
			}
		}
		relPath, size, stageErr := stageWorkingResourceFile(dir, dr.Kind, dr.Name, srcPath)
		if stageErr != nil {
			return stageErr
		}
		dr.SourcePath = relPath
		dr.Size = size
		d.Resources = append(d.Resources, dr)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "resource add", dr, fmt.Sprintf("added resource %s (%s)", dr.ID, dr.Name))
}

func parseResourceAddMeta(cmd *cobra.Command) (model.DraftResource, string, error) {
	id, _ := cmd.Flags().GetString("id")
	name, _ := cmd.Flags().GetString("name")
	kindStr, _ := cmd.Flags().GetString("kind")
	srcPath, _ := cmd.Flags().GetString("path")
	desc, _ := cmd.Flags().GetString("description")
	indexed, _ := cmd.Flags().GetBool("indexed")
	readOnly, _ := cmd.Flags().GetBool("read-only")

	kind := model.ResourceKind(kindStr)
	if !kind.Valid() {
		return model.DraftResource{}, "", errs.Usage("invalid resource --kind %q", kindStr)
	}
	if !validResourceFileName(name) {
		return model.DraftResource{}, "", errs.Usage("invalid resource --name %q: must be a plain file name without path separators", name)
	}
	return model.DraftResource{
		Resource: model.Resource{
			ID: id, Name: name, Kind: kind, Description: desc,
			MediaType: detectMediaType(name), Indexed: indexed, ReadOnly: readOnly,
		},
	}, srcPath, nil
}

func validResourceFileName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	return !strings.ContainsAny(trimmed, `/\`)
}

func stageWorkingResourceFile(skillDir string, kind model.ResourceKind, name string, srcPath string) (string, int64, error) {
	if srcPath == "" {
		return "", 0, nil
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return "", 0, errs.NotFound("read resource source %q: %v", srcPath, err)
	}
	sub := resourceSubdir(kind)
	rel := filepath.Join(sub, filepath.Base(name))
	dst := filepath.Join(skillDir, rel)
	if err := writeFileAtomicPerm(dst, data, resourceFilePerm(kind)); err != nil {
		return "", 0, errs.New(errs.CodeFailed, "write working resource: %v", err)
	}
	return rel, int64(len(data)), nil
}

func resourceFilePerm(kind model.ResourceKind) os.FileMode {
	if kind == model.ResourceScript {
		return 0o755
	}
	return 0o644
}

func writeFileAtomicPerm(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}

func resourceSubdir(kind model.ResourceKind) string {
	switch kind {
	case model.ResourceScript:
		return store.ScriptsDir
	case model.ResourceAsset:
		return store.AssetsDir
	default:
		return store.ReferencesDir
	}
}

func detectMediaType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".md", ".markdown":
		return "text/markdown"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".json":
		return "application/json"
	case ".sh":
		return "text/x-shellscript"
	}
	if mt := mime.TypeByExtension(ext); mt != "" {
		return mt
	}
	return "text/plain"
}

func runResourceUpdate(cmd *cobra.Command, opts *options, skillName string, resID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	var updated model.DraftResource
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i := range d.Resources {
			if d.Resources[i].ID == resID {
				if err := applyResourceUpdateFlags(cmd, dir, &d.Resources[i]); err != nil {
					return err
				}
				updated = d.Resources[i]
				return nil
			}
		}
		return errs.NotFound("resource %q not found in %q", resID, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "resource update", updated, fmt.Sprintf("updated resource %s", resID))
}

func applyResourceUpdateFlags(cmd *cobra.Command, dir string, dr *model.DraftResource) error {
	if cmd.Flags().Changed("description") {
		dr.Description, _ = cmd.Flags().GetString("description")
	}
	if cmd.Flags().Changed("indexed") {
		dr.Indexed, _ = cmd.Flags().GetBool("indexed")
	}
	if cmd.Flags().Changed("read-only") {
		dr.ReadOnly, _ = cmd.Flags().GetBool("read-only")
	}
	if cmd.Flags().Changed("path") {
		src, _ := cmd.Flags().GetString("path")
		rel, size, err := stageWorkingResourceFile(dir, dr.Kind, dr.Name, src)
		if err != nil {
			return err
		}
		dr.SourcePath = rel
		dr.Size = size
	}
	return nil
}

func runResourceRemove(cmd *cobra.Command, opts *options, skillName string, resID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i, r := range d.Resources {
			if r.ID == resID {
				d.Resources = append(d.Resources[:i], d.Resources[i+1:]...)
				return nil
			}
		}
		return errs.NotFound("resource %q not found in %q", resID, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "id": resID, "removed": true}
	return writeOK(cmd, opts, "resource remove", payload, fmt.Sprintf("removed resource %s", resID))
}

func runResourceBind(cmd *cobra.Command, opts *options, skillName string, resRef string, nodeID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		res, ok := findDraftResource(d.Resources, resRef)
		if !ok {
			return errs.NotFound("resource %q not found in %q", resRef, skillName)
		}
		idx := findNodeIndex(d.Nodes, nodeID)
		if idx < 0 {
			return errs.NotFound("node %q not found in %q", nodeID, skillName)
		}
		bindResourceToNode(&d.Nodes[idx], res)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "resource": resRef, "node": nodeID, "bound": true}
	return writeOK(cmd, opts, "resource bind", payload, fmt.Sprintf("bound %s to %s", resRef, nodeID))
}

func runResourceUnbind(cmd *cobra.Command, opts *options, skillName string, resRef string, nodeID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		idx := findNodeIndex(d.Nodes, nodeID)
		if idx < 0 {
			return errs.NotFound("node %q not found in %q", nodeID, skillName)
		}
		target := resRef
		if res, ok := findDraftResource(d.Resources, resRef); ok {
			target = res.ID
		}
		removed := unbindResourceFromNode(&d.Nodes[idx], target) || unbindResourceFromNode(&d.Nodes[idx], resRef)
		if !removed {
			return errs.NotFound("resource %q is not bound to node %q", resRef, nodeID)
		}
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "resource": resRef, "node": nodeID, "unbound": true}
	return writeOK(cmd, opts, "resource unbind", payload, fmt.Sprintf("unbound %s from %s", resRef, nodeID))
}

func findDraftResource(list []model.DraftResource, ref string) (model.DraftResource, bool) {
	for _, r := range list {
		if r.ID == ref || r.Name == ref {
			return r, true
		}
	}
	return model.DraftResource{}, false
}

func bindResourceToNode(n *model.Node, r model.DraftResource) {
	switch r.Kind {
	case model.ResourceScript:
		n.Scripts = appendUnique(n.Scripts, r.ID)
	case model.ResourceAsset:
		n.Assets = appendUnique(n.Assets, r.ID)
	default:
		n.References = appendUnique(n.References, r.ID)
	}
}

func unbindResourceFromNode(n *model.Node, ref string) bool {
	var r1, r2, r3 bool
	n.Scripts, r1 = removeStringFlag(n.Scripts, ref)
	n.References, r2 = removeStringFlag(n.References, ref)
	n.Assets, r3 = removeStringFlag(n.Assets, ref)
	return r1 || r2 || r3
}

func appendUnique(list []string, val string) []string {
	for _, s := range list {
		if s == val {
			return list
		}
	}
	return append(list, val)
}

func removeStringFlag(list []string, target string) ([]string, bool) {
	out := make([]string, 0, len(list))
	removed := false
	for _, s := range list {
		if s == target {
			removed = true
			continue
		}
		out = append(out, s)
	}
	return out, removed
}

// --- collection CRUD ---

func runCollectionList(cmd *cobra.Command, opts *options, skillName string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	payload := map[string]any{"skill": skillName, "count": len(draft.Collections), "collections": draft.Collections}
	return writeOK(cmd, opts, "collection list", payload, fmt.Sprintf("%d collection(s)", len(draft.Collections)))
}

func runCollectionGet(cmd *cobra.Command, opts *options, skillName string, colName string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	for _, c := range draft.Collections {
		if c.Name == colName {
			return writeOK(cmd, opts, "collection get", c, fmt.Sprintf("%s (%d record(s))", c.Name, len(c.Records)))
		}
	}
	return errs.NotFound("collection %q not found in %q", colName, skillName)
}

func runCollectionAdd(cmd *cobra.Command, opts *options, skillName string) error {
	name, _ := cmd.Flags().GetString("name")
	schemaRaw, _ := cmd.Flags().GetString("schema")
	recordsRaw, _ := cmd.Flags().GetStringArray("record")

	schema, err := parseCollectionSchemaJSON(schemaRaw)
	if err != nil {
		return err
	}
	records, err := parseOptionalRecords(recordsRaw)
	if err != nil {
		return err
	}
	if !model.ValidCollectionName(name) {
		return errs.Usage("invalid collection --name %q (must match ^[a-z][a-z0-9_]*$)", name)
	}
	col := model.Collection{Name: name, Schema: schema, Records: records}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for _, existing := range d.Collections {
			if existing.Name == name {
				return errs.Conflict("collection %q already exists", name)
			}
		}
		d.Collections = append(d.Collections, col)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "collection add", col, fmt.Sprintf("added collection %s", name))
}

func runCollectionUpdate(cmd *cobra.Command, opts *options, skillName string, colName string) error {
	schemaRaw, _ := cmd.Flags().GetString("schema")
	recordsRaw, _ := cmd.Flags().GetStringArray("record")
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	var updated model.Collection
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i := range d.Collections {
			if d.Collections[i].Name == colName {
				if err := applyCollectionUpdate(&d.Collections[i], cmd.Flags().Changed("schema"), schemaRaw, recordsRaw); err != nil {
					return err
				}
				updated = d.Collections[i]
				return nil
			}
		}
		return errs.NotFound("collection %q not found in %q", colName, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "collection update", updated, fmt.Sprintf("updated collection %s", colName))
}

func applyCollectionUpdate(col *model.Collection, hasSchema bool, schemaRaw string, recordsRaw []string) error {
	if hasSchema {
		s, err := parseCollectionSchemaJSON(schemaRaw)
		if err != nil {
			return err
		}
		col.Schema = s
	}
	recs, err := parseOptionalRecords(recordsRaw)
	if err != nil {
		return err
	}
	col.Records = append(col.Records, recs...)
	return nil
}

func runCollectionRemove(cmd *cobra.Command, opts *options, skillName string, colName string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i, c := range d.Collections {
			if c.Name == colName {
				d.Collections = append(d.Collections[:i], d.Collections[i+1:]...)
				return nil
			}
		}
		return errs.NotFound("collection %q not found in %q", colName, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "collection": colName, "removed": true}
	return writeOK(cmd, opts, "collection remove", payload, fmt.Sprintf("removed collection %s", colName))
}

func parseCollectionSchemaJSON(raw string) (model.CollectionSchema, error) {
	if strings.TrimSpace(raw) == "" {
		return model.CollectionSchema{Fields: map[string]model.CollectionField{}}, nil
	}
	var wrapped model.CollectionSchema
	if err := json.Unmarshal([]byte(raw), &wrapped); err == nil && len(wrapped.Fields) > 0 {
		return wrapped, nil
	}
	var direct map[string]model.CollectionField
	if err := json.Unmarshal([]byte(raw), &direct); err != nil {
		return model.CollectionSchema{}, errs.Usage("invalid --schema JSON: %v", err)
	}
	return model.CollectionSchema{Fields: direct}, nil
}

func parseOptionalRecords(raws []string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(raws))
	for _, raw := range raws {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, errs.Usage("invalid --record JSON: %v", err)
		}
		out = append(out, rec)
	}
	return out, nil
}
