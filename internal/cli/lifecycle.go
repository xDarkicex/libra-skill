package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/hub"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// bindLifecycleCommands attaches real handlers to the P0.1 lifecycle commands
// already declared in commandSurface, preserving their specs, args, and flags.
func bindLifecycleCommands(root *cobra.Command, opts *options) {
	bindSurface(root, "create", func(cmd *cobra.Command, args []string) error { return runCreate(cmd, opts, args[0]) })
	bindSurface(root, "update", func(cmd *cobra.Command, args []string) error { return runUpdate(cmd, opts, args[0]) })
	bindSurface(root, "delete", func(cmd *cobra.Command, args []string) error { return runDelete(cmd, opts, args[0]) })
	bindSurface(root, "clone", func(cmd *cobra.Command, args []string) error { return runClone(cmd, opts, args[0], args[1]) })
	bindSurface(root, "validate", func(cmd *cobra.Command, args []string) error { return runValidate(cmd, opts, args[0]) })
	bindSurface(root, "commit", func(cmd *cobra.Command, args []string) error { return runCommit(cmd, opts, args[0]) })
	bindSurface(root, "show", func(cmd *cobra.Command, args []string) error { return runShow(cmd, opts, args[0]) })
	bindSurface(root, "tag", func(cmd *cobra.Command, args []string) error { return runTag(cmd, opts, args[0], args[1]) })
	bindSurface(root, "history", func(cmd *cobra.Command, args []string) error { return runHistory(cmd, opts, args[0]) })
	bindSurface(root, "rollback", func(cmd *cobra.Command, args []string) error { return runRollback(cmd, opts, args[0], args[1]) })
	bindSurface(root, "gc", func(cmd *cobra.Command, _ []string) error { return runGC(cmd, opts) })
}

func bindSurface(root *cobra.Command, name string, handler func(*cobra.Command, []string) error) {
	for _, sub := range root.Commands() {
		if sub.Name() == name {
			sub.RunE = handler
			markImplemented(sub)
			return
		}
	}
}

func runCreate(cmd *cobra.Command, opts *options, name string) error {
	if !registry.ValidSkillName(name) {
		return errs.Usage("invalid skill name %q", name)
	}
	createOpts, err := parseCreateFlags(cmd)
	if err != nil {
		return err
	}
	dir := registry.SkillDirPath(opts.paths.root, name)
	draft, err := store.CreateDraft(dir, name, createOpts)
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "create", draft, fmt.Sprintf("created draft %s (%s)", name, draft.Skill.SkillID))
}

func parseCreateFlags(cmd *cobra.Command) (store.CreateOptions, error) {
	kindStr, _ := cmd.Flags().GetString("kind")
	desc, _ := cmd.Flags().GetString("description")
	modeStr, _ := cmd.Flags().GetString("mode")
	maxSteps, _ := cmd.Flags().GetInt("max-steps")

	kind := model.SkillKind(kindStr)
	if kind != "" && !kind.Valid() {
		return store.CreateOptions{}, errs.Usage("invalid --kind %q", kindStr)
	}
	mode := model.ExecutionMode(modeStr)
	if mode != "" && !mode.Valid() {
		return store.CreateOptions{}, errs.Usage("invalid --mode %q", modeStr)
	}
	return store.CreateOptions{
		Kind:        kind,
		Description: desc,
		Mode:        mode,
		MaxSteps:    maxSteps,
	}, nil
}

func runUpdate(cmd *cobra.Command, opts *options, name string) error {
	dir, projectOverlay, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	if _, err := store.RecoverPublication(cmd.Context(), dir, opts.cache(), projectOverlay); err != nil {
		return mapStoreError(err)
	}
	draft, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		return applyUpdateFlags(cmd, d)
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "update", draft, fmt.Sprintf("updated draft %s (draft_rev=%d)", name, draft.DraftRev))
}

func applyUpdateFlags(cmd *cobra.Command, d *model.Draft) error {
	if cmd.Flags().Changed("description") {
		d.Skill.Description, _ = cmd.Flags().GetString("description")
	}
	if cmd.Flags().Changed("mode") {
		m, _ := cmd.Flags().GetString("mode")
		if !model.ExecutionMode(m).Valid() {
			return errs.Usage("invalid --mode %q", m)
		}
		d.Skill.Mode = model.ExecutionMode(m)
	}
	if cmd.Flags().Changed("max-steps") {
		d.Skill.MaxSteps, _ = cmd.Flags().GetInt("max-steps")
	}
	if cmd.Flags().Changed("kind") {
		k, _ := cmd.Flags().GetString("kind")
		if !model.SkillKind(k).Valid() {
			return errs.Usage("invalid --kind %q", k)
		}
		d.Skill.Kind = model.SkillKind(k)
	}
	return nil
}

func runDelete(cmd *cobra.Command, opts *options, name string) error {
	dir, projectOverlay, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	if projectOverlay == "" {
		if err := hub.Forget(opts.paths.root, name); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return errs.New(errs.CodeFailed, "delete skill %q: %v", name, err)
	}
	if err := opts.cache().Update(func(reg *registry.Registry) error {
		if projectOverlay == "" {
			delete(reg.Skills, name)
			return nil
		}
		if entries := reg.Projects[projectOverlay]; entries != nil {
			delete(entries, name)
			if len(entries) == 0 {
				delete(reg.Projects, projectOverlay)
			}
		}
		return nil
	}); err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"name": name, "deleted": true}
	return writeOK(cmd, opts, "delete", payload, fmt.Sprintf("deleted %s", name))
}

func runClone(cmd *cobra.Command, opts *options, srcName string, dstName string) error {
	if !registry.ValidSkillName(dstName) {
		return errs.Usage("invalid target skill name %q", dstName)
	}
	srcDir, _, err := resolveSkillDir(opts, srcName)
	if err != nil {
		return err
	}
	dstDir := registry.SkillDirPath(opts.paths.root, dstName)
	cloned, err := store.CloneDraft(srcDir, dstDir, dstName)
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "clone", cloned, fmt.Sprintf("cloned %s -> %s", srcName, dstName))
}

func runValidate(cmd *cobra.Command, opts *options, name string) error {
	dir, _, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	draft, err := store.LoadDraft(dir)
	if err != nil {
		return mapStoreError(err)
	}
	allowUnreachable, _ := cmd.Flags().GetBool("allow-unreachable")
	result := model.ValidateDraft(draft, model.ValidateOptions{
		ExpectedName:     name,
		AllowUnreachable: allowUnreachable,
		DepLookup:        buildDepLookup(opts),
		ResourceExists: func(r model.DraftResource) bool {
			return draftResourceExists(dir, r)
		},
	})
	if !result.Valid {
		return mapStoreError(&store.ValidationError{Result: result})
	}
	return writeOK(cmd, opts, "validate", result, fmt.Sprintf("valid draft %s", name))
}

func draftResourceExists(dir string, r model.DraftResource) bool {
	if r.SourcePath != "" {
		p := r.SourcePath
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		return fileExists(p)
	}
	if store.ValidSHA256(r.SHA256) {
		p, err := store.ObjectPath(dir, r.SHA256)
		return err == nil && fileExists(p)
	}
	return false
}

func buildDepLookup(opts *options) func(string) []model.Dependency {
	loaded, err := opts.cache().Load()
	if err != nil {
		return nil
	}
	project := opts.roots().Project
	byName := map[string][]model.Dependency{}
	for _, entry := range loaded.VisibleEntries(project) {
		deps := make([]model.Dependency, 0, len(entry.Dependencies))
		for _, d := range entry.Dependencies {
			deps = append(deps, model.Dependency{
				TargetSkill:       d.Target,
				Kind:              model.DependencyKind(d.Kind),
				VersionConstraint: d.Constraint,
			})
		}
		byName[entry.Name] = deps
	}
	return func(skill string) []model.Dependency { return byName[skill] }
}

func runCommit(cmd *cobra.Command, opts *options, name string) error {
	baseStr, _ := cmd.Flags().GetString("base")
	baseRev, err := strconv.ParseInt(baseStr, 10, 64)
	if err != nil || baseRev < 0 {
		return errs.Usage("invalid --base %q: must be a non-negative integer revision", baseStr)
	}
	version, _ := cmd.Flags().GetString("version")
	message, _ := cmd.Flags().GetString("message")

	dir, projectOverlay, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	if err = checkHubPin(opts, name, projectOverlay); err != nil {
		return err
	}
	res, err := store.Publish(cmd.Context(), dir, opts.cache(), projectOverlay, store.PublishOptions{
		ExpectedBase: baseRev,
		Version:      version,
		Message:      message,
		DepLookup:    buildDepLookup(opts),
	})
	if err != nil {
		return mapStoreError(err)
	}
	return finishCommit(cmd, opts, res, projectOverlay)
}

func checkHubPin(opts *options, name, overlay string) error {
	if overlay != "" {
		return nil
	}
	return hub.CheckPin(opts.paths.root, name)
}

func finishCommit(cmd *cobra.Command, opts *options, res *store.PublishResult, overlay string) error {
	name := res.Skill.Name
	text := fmt.Sprintf("published %s revision %d (lsn %d)", name, res.Publication.Revision, res.Publication.LSN)
	skip, _ := cmd.Flags().GetBool("no-push")
	if overlay != "" || skip || res.Publication.Version == "" {
		return writeOK(cmd, opts, "commit", res, text)
	}
	o := hub.Options{Root: opts.paths.root, Cache: opts.cache(), Entry: entryFor, Version: res.Publication.Version}
	out, err := hub.AfterCommit(cmd.Context(), o, res.Skill)
	if err != nil {
		return errs.New(errs.CodeOf(err), "%s locally, hub push failed: %v. Check hub tracking %s before retrying hub push %s", text, err, name, name)
	}
	if out == nil {
		return writeOK(cmd, opts, "commit", res, text)
	}
	data := struct {
		*store.PublishResult
		Hub *hub.Result `json:"hub"`
	}{res, out}
	return writeOK(cmd, opts, "commit", data, text+" and pushed to tracked hub")
}

func runShow(cmd *cobra.Command, opts *options, name string) error {
	dir, _, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	st, err := store.OpenExisting(cmd.Context(), dir, name)
	if err != nil {
		return mapStoreError(err)
	}
	defer st.Close()
	skill, err := st.PublishedSkill(cmd.Context())
	if err != nil {
		return mapStoreError(err)
	}
	text := fmt.Sprintf("%s (%s) rev=%d version=%s", skill.Name, skill.Kind, skill.Revision, skill.Version)
	return writeOK(cmd, opts, "show", skill, text)
}

func runTag(cmd *cobra.Command, opts *options, name string, semver string) error {
	if strings.TrimSpace(semver) == "" {
		return errs.Usage("tag version cannot be empty")
	}
	dir, projectOverlay, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	if _, err := store.RecoverPublication(cmd.Context(), dir, opts.cache(), projectOverlay); err != nil {
		return mapStoreError(err)
	}
	tag, err := store.BindTag(cmd.Context(), dir, name, semver)
	if err != nil {
		return mapStoreError(err)
	}
	text := fmt.Sprintf("tagged %s %s -> revision %d (lsn %d)", name, tag.Version, tag.Revision, tag.LSN)
	return writeOK(cmd, opts, "tag", tag, text)
}

// HistoryResult is the JSON payload returned by history.
type HistoryResult struct {
	Skill        string              `json:"skill"`
	Publications []model.Publication `json:"publications"`
	Tags         []model.Tag         `json:"tags"`
}

func runHistory(cmd *cobra.Command, opts *options, name string) error {
	dir, _, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	st, err := store.OpenExisting(cmd.Context(), dir, name)
	if err != nil {
		return mapStoreError(err)
	}
	defer st.Close()
	pubs, err := st.Publications(cmd.Context())
	if err != nil {
		return mapStoreError(err)
	}
	tags, err := st.Tags(cmd.Context())
	if err != nil {
		return mapStoreError(err)
	}
	res := HistoryResult{Skill: name, Publications: pubs, Tags: tags}
	return writeOK(cmd, opts, "history", res, renderHistory(res))
}

func renderHistory(res HistoryResult) string {
	if len(res.Publications) == 0 {
		return "no published revisions"
	}
	lines := make([]string, 0, len(res.Publications))
	for _, p := range res.Publications {
		lines = append(lines, fmt.Sprintf("rev %d\tlsn %d\t%s\t%s", p.Revision, p.LSN, p.Version, p.Message))
	}
	return strings.Join(lines, "\n")
}

func runRollback(cmd *cobra.Command, opts *options, name string, ref string) error {
	dir, projectOverlay, err := resolveSkillDir(opts, name)
	if err != nil {
		return err
	}
	if err = checkHubPin(opts, name, projectOverlay); err != nil {
		return err
	}
	if _, err := store.RecoverPublication(cmd.Context(), dir, opts.cache(), projectOverlay); err != nil {
		return mapStoreError(err)
	}
	res, err := store.Rollback(cmd.Context(), dir, name, opts.cache(), projectOverlay, ref)
	if err != nil {
		return mapStoreError(err)
	}
	text := fmt.Sprintf("rolled back %s to %s -> revision %d (lsn %d)", name, ref, res.Publication.Revision, res.Publication.LSN)
	return writeOK(cmd, opts, "rollback", res, text)
}

// GCRunResult aggregates garbage collection across all installed skills.
type GCRunResult struct {
	Skills     int   `json:"skills"`
	Kept       int   `json:"kept"`
	Removed    int   `json:"removed"`
	BytesFreed int64 `json:"bytes_freed"`
}

func runGC(cmd *cobra.Command, opts *options) error {
	roots := opts.roots()
	if err := recoverAllJournals(cmd.Context(), roots, opts.cache()); err != nil {
		return mapStoreError(err)
	}
	dirs, err := roots.Skills()
	if err != nil {
		return errs.New(errs.CodeConfig, "list skills: %v", err)
	}
	agg, err := runGCAcrossDirs(cmd.Context(), dirs)
	if err != nil {
		return mapStoreError(err)
	}
	text := fmt.Sprintf("gc: %d skill(s), kept %d, removed %d (%d bytes freed)", agg.Skills, agg.Kept, agg.Removed, agg.BytesFreed)
	return writeOK(cmd, opts, "gc", agg, text)
}

func runGCAcrossDirs(ctx context.Context, dirs []string) (GCRunResult, error) {
	var agg GCRunResult
	for _, dir := range dirs {
		res, err := store.GC(ctx, dir, filepath.Base(dir))
		if err != nil {
			return agg, err
		}
		agg.Skills++
		agg.Kept += res.Kept
		agg.Removed += res.Removed
		agg.BytesFreed += res.BytesFreed
	}
	return agg, nil
}

func resolveSkillDir(opts *options, name string) (string, string, error) {
	if !registry.ValidSkillName(name) {
		return "", "", errs.Usage("invalid skill name %q", name)
	}
	roots := opts.roots()
	if roots.Project != "" {
		projDir := filepath.Join(roots.Project, name)
		if dirExists(projDir) {
			return projDir, roots.Project, nil
		}
	}
	globalDir := registry.SkillDirPath(opts.paths.root, name)
	if dirExists(globalDir) {
		return globalDir, "", nil
	}
	return "", "", errs.NotFound("skill %q not found", name)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func writeOK(cmd *cobra.Command, opts *options, name string, data any, text string) error {
	printer := opts.printer(cmd)
	if err := printer.OK(name, output.Result{Data: data, Text: text}); err != nil {
		return errs.New(errs.CodeFailed, "write output: %v", err)
	}
	return nil
}

func mapStoreError(err error) error {
	if err == nil {
		return nil
	}
	var coded *errs.Error
	if errors.As(err, &coded) {
		return err
	}
	var valErr *store.ValidationError
	if errors.As(err, &valErr) || errors.Is(err, store.ErrSchemaMismatch) {
		return errs.Config("%v", err)
	}
	return mapStoreSentinel(err)
}

func mapStoreSentinel(err error) error {
	switch {
	case errors.Is(err, store.ErrSkillExists),
		errors.Is(err, store.ErrRevisionConflict),
		errors.Is(err, store.ErrTagExists),
		errors.Is(err, registry.ErrRegistryConflict):
		return errs.Conflict("%v", err)
	case errors.Is(err, store.ErrDraftMissing),
		errors.Is(err, store.ErrDatabaseMissing),
		errors.Is(err, store.ErrSkillNotPublished),
		errors.Is(err, store.ErrRevisionNotFound):
		return errs.NotFound("%v", err)
	case errors.Is(err, registry.ErrLockTimeout):
		return errs.Unreachable("%v", err)
	default:
		return errs.New(errs.CodeFailed, "%v", err)
	}
}
