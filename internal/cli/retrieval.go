package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// bindRetrievalCommands attaches real handlers to query, context, search, and
// verify-integrity.
func bindRetrievalCommands(root *cobra.Command, opts *options) {
	bindSurface(root, "query", func(cmd *cobra.Command, args []string) error { return runQuery(cmd, opts, args[0]) })
	bindSurface(root, "context", func(cmd *cobra.Command, _ []string) error { return runContext(cmd, opts) })
	bindSurface(root, "search", func(cmd *cobra.Command, args []string) error { return runSearch(cmd, opts, args[0]) })
	bindSurface(root, "verify-integrity", func(cmd *cobra.Command, _ []string) error { return runVerifyIntegrity(cmd, opts) })
}

// --- query ---

func runQuery(cmd *cobra.Command, opts *options, skillName string) error {
	colName, _ := cmd.Flags().GetString("collection")
	whereRaw, _ := cmd.Flags().GetString("where")
	sqlRaw, _ := cmd.Flags().GetString("sql")
	limit, _ := cmd.Flags().GetInt("limit")
	maxBytes, _ := cmd.Flags().GetInt("max-bytes")
	sessID, _ := cmd.Flags().GetString("session")
	asOf, _ := cmd.Flags().GetString("as-of")

	if (colName == "" && sqlRaw == "") || (colName != "" && sqlRaw != "") {
		return errs.Usage("specify exactly one of --collection or --sql")
	}
	st, lsn, err := openStoreAtTargetLSN(cmd.Context(), opts, skillName, sessID, asOf)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := executeQueryMode(cmd.Context(), st, colName, whereRaw, sqlRaw, lsn, limit, maxBytes)
	if err != nil {
		return mapQueryError(err)
	}
	text := fmt.Sprintf("%d row(s) at lsn %d", res.Count, res.LSN)
	return writeOK(cmd, opts, "query", res, text)
}

func executeQueryMode(ctx context.Context, st *store.Store, colName, whereRaw, sqlRaw string, lsn uint64, limit, maxBytes int) (*store.QueryResult, error) {
	if sqlRaw != "" {
		return st.QuerySQL(ctx, sqlRaw, lsn, limit, maxBytes)
	}
	where, err := parseWhereJSON(whereRaw)
	if err != nil {
		return nil, err
	}
	return st.QueryStructured(ctx, colName, where, lsn, limit, maxBytes)
}

func parseWhereJSON(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, errs.Usage("invalid --where JSON: %v", err)
	}
	return m, nil
}

func openStoreAtTargetLSN(ctx context.Context, opts *options, skillName, sessID, asOf string) (*store.Store, uint64, error) {
	if sessID != "" {
		sess, st, err := openVerifiedSessionStore(ctx, opts, skillName, sessID)
		if err != nil {
			return nil, 0, err
		}
		return st, sess.PinnedLSN, nil
	}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return nil, 0, err
	}
	st, err := store.OpenExisting(ctx, dir, skillName)
	if err != nil {
		return nil, 0, mapStoreError(err)
	}
	lsn, err := resolveTargetLSN(ctx, st, asOf)
	if err != nil {
		st.Close()
		return nil, 0, err
	}
	return st, lsn, nil
}

func resolveTargetLSN(ctx context.Context, st *store.Store, asOf string) (uint64, error) {
	if strings.TrimSpace(asOf) == "" {
		_, lsn, err := latestSkillAndLSN(ctx, st)
		if err != nil {
			return 0, mapStoreError(err)
		}
		return lsn, nil
	}
	if pub, err := st.ResolveRevision(ctx, asOf); err == nil && pub.LSN > 0 {
		return pub.LSN, nil
	}
	if rawLSN, err := strconv.ParseUint(strings.TrimSpace(asOf), 10, 64); err == nil && rawLSN > 0 {
		return rawLSN, nil
	}
	return 0, errs.NotFound("revision, tag, or LSN %q not found", asOf)
}

func mapQueryError(err error) error {
	if err == nil {
		return nil
	}
	var coded *errs.Error
	if errors.As(err, &coded) {
		return err
	}
	switch {
	case errors.Is(err, store.ErrSQLRefused):
		return errs.Refused("%v", err)
	case errors.Is(err, store.ErrCollectionNotFound):
		return errs.NotFound("%v", err)
	default:
		return mapStoreError(err)
	}
}

// --- search ---

func runSearch(cmd *cobra.Command, opts *options, query string) error {
	skillName, _ := cmd.Flags().GetString("skill")
	sessID, _ := cmd.Flags().GetString("session")
	st, lsn, err := openStoreAtTargetLSN(cmd.Context(), opts, skillName, sessID, "")
	if err != nil {
		return err
	}
	defer st.Close()
	hits, err := st.Search(cmd.Context(), query, lsn, 20)
	if err != nil {
		return mapStoreError(err)
	}
	stripHitContent(hits)
	payload := map[string]any{"skill": skillName, "lsn": lsn, "count": len(hits), "hits": hits}
	return writeOK(cmd, opts, "search", payload, fmt.Sprintf("%d search hit(s)", len(hits)))
}

func stripHitContent(hits []store.SearchHit) {
	for i := range hits {
		hits[i].Content = ""
	}
}

// --- context ---

// ContextResult is the bounded read-only projection returned by context.
type ContextResult struct {
	Skill       string            `json:"skill"`
	LSN         uint64            `json:"lsn"`
	Nodes       []model.Node      `json:"nodes,omitempty"`
	Resources   []model.Resource  `json:"resources,omitempty"`
	Collections []string          `json:"collections,omitempty"`
	Hits        []store.SearchHit `json:"hits,omitempty"`
	Hint        string            `json:"hint,omitempty"`
	Truncated   bool              `json:"truncated,omitempty"`
}

func runContext(cmd *cobra.Command, opts *options) error {
	skillName, _ := cmd.Flags().GetString("skill")
	query, _ := cmd.Flags().GetString("query")
	maxBytes, _ := cmd.Flags().GetInt("max-bytes")
	sessID, _ := cmd.Flags().GetString("session")

	skillName, err := resolveContextSkill(opts, skillName, sessID)
	if err != nil {
		return err
	}
	st, lsn, err := openStoreAtTargetLSN(cmd.Context(), opts, skillName, sessID, "")
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := buildContextResult(cmd.Context(), st, skillName, query, lsn, maxBytes)
	if err != nil {
		return mapStoreError(err)
	}
	text := fmt.Sprintf("context for %s at lsn %d (%d nodes, %d resources, %d hits)",
		res.Skill, res.LSN, len(res.Nodes), len(res.Resources), len(res.Hits))
	return writeOK(cmd, opts, "context", res, text)
}

func resolveContextSkill(opts *options, skillName, sessID string) (string, error) {
	if strings.TrimSpace(skillName) != "" {
		return skillName, nil
	}
	if strings.TrimSpace(sessID) == "" {
		return "", errs.Usage("context requires --skill or --session")
	}
	sess, err := session.NewStore(opts.paths.root).Load(sessID)
	if err != nil {
		return "", mapSessionError(err)
	}
	return sess.SkillName, nil
}

func buildContextResult(ctx context.Context, st *store.Store, skillName, query string, lsn uint64, maxBytes int) (*ContextResult, error) {
	res := &ContextResult{Skill: skillName, LSN: lsn}
	if strings.TrimSpace(query) != "" {
		if err := populateContextQuery(ctx, st, res, query, lsn); err != nil {
			return nil, err
		}
	} else {
		if err := populateContextOverview(ctx, st, res, lsn); err != nil {
			return nil, err
		}
	}
	if maxBytes <= 0 {
		maxBytes = store.DefaultHydrateMaxBytes
	}
	capContextResult(res, maxBytes)
	return res, nil
}

func populateContextQuery(ctx context.Context, st *store.Store, res *ContextResult, query string, lsn uint64) error {
	hits, err := st.Search(ctx, query, lsn, 20)
	if err != nil {
		return err
	}
	res.Hits = hits
	if len(hits) > 0 {
		return nil
	}
	return populateEmptyQueryGuidance(ctx, st, res, lsn)
}

func populateEmptyQueryGuidance(ctx context.Context, st *store.Store, res *ContextResult, lsn uint64) error {
	cols, err := st.UserCollectionNames(ctx)
	if err != nil {
		return err
	}
	resources, err := st.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		return err
	}
	res.Collections = cols
	res.Resources = resources
	res.Hint = "no hits matched query; use 'libra-skill query <skill> --collection <name>' for collections or 'libra-skill resource get <skill> <id> --mode content' for references"
	return nil
}

func populateContextOverview(ctx context.Context, st *store.Store, res *ContextResult, lsn uint64) error {
	nodes, err := st.NodesAtLSN(ctx, lsn)
	if err != nil {
		return err
	}
	resources, err := st.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		return err
	}
	cols, err := st.UserCollectionNames(ctx)
	if err != nil {
		return err
	}
	res.Nodes = nodes
	res.Resources = resources
	res.Collections = cols
	return nil
}

func capContextResult(res *ContextResult, maxBytes int) {
	raw, err := json.Marshal(res)
	if err != nil || len(raw) <= maxBytes {
		return
	}
	res.Truncated = true
	trimContextSlices(res, maxBytes)
}

func trimContextSlices(res *ContextResult, maxBytes int) {
	stripContextHitContent(res, maxBytes)
	for len(res.Hits) > 0 && !contextFits(res, maxBytes) {
		res.Hits = res.Hits[:len(res.Hits)-1]
	}
	for len(res.Resources) > 0 && !contextFits(res, maxBytes) {
		res.Resources = res.Resources[:len(res.Resources)-1]
	}
	for len(res.Nodes) > 0 && !contextFits(res, maxBytes) {
		res.Nodes = res.Nodes[:len(res.Nodes)-1]
	}
}

func stripContextHitContent(res *ContextResult, maxBytes int) {
	for i := len(res.Hits) - 1; i >= 0 && !contextFits(res, maxBytes); i-- {
		res.Hits[i].Content = ""
	}
}

func contextFits(res *ContextResult, maxBytes int) bool {
	raw, err := json.Marshal(res)
	return err == nil && len(raw) <= maxBytes
}

// --- verify-integrity ---

// IntegrityReport summarizes full content-hash and object-store verification.
type IntegrityReport struct {
	OK             bool     `json:"ok"`
	SkillsChecked  int      `json:"skills_checked"`
	ObjectsChecked int      `json:"objects_checked"`
	Failures       []string `json:"failures"`
}

func runVerifyIntegrity(cmd *cobra.Command, opts *options) error {
	roots := opts.roots()
	cache := opts.cache()
	if err := recoverAllJournals(cmd.Context(), roots, cache); err != nil {
		return mapStoreError(err)
	}
	loaded, err := cache.Load()
	if err != nil {
		return errs.Config("read registry: %v", err)
	}
	report := checkAllIntegrity(cmd.Context(), loaded.VisibleEntries(roots.Project))
	if !report.OK {
		printer := opts.printer(cmd)
		msg := fmt.Sprintf("integrity verification failed with %d issue(s)", len(report.Failures))
		if writeErr := printer.FailWithData("verify-integrity", errs.CodeConfig, errs.Kind(errs.CodeConfig), msg, report); writeErr != nil {
			return errs.New(errs.CodeFailed, "write output: %v", writeErr)
		}
		return &reportedError{err: errs.Config("%s", msg)}
	}
	text := fmt.Sprintf("integrity ok: %d skill(s), %d object(s) verified", report.SkillsChecked, report.ObjectsChecked)
	return writeOK(cmd, opts, "verify-integrity", report, text)
}

func checkAllIntegrity(ctx context.Context, entries []registry.Entry) IntegrityReport {
	report := IntegrityReport{OK: true, Failures: []string{}}
	for _, entry := range entries {
		report.SkillsChecked++
		checkOneSkillIntegrity(ctx, entry, &report)
	}
	report.OK = len(report.Failures) == 0
	return report
}

func checkOneSkillIntegrity(ctx context.Context, entry registry.Entry, report *IntegrityReport) {
	st, err := store.OpenExisting(ctx, entry.Path, entry.Name)
	if err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", entry.Name, err))
		return
	}
	defer st.Close()
	skill, lsn, err := latestSkillAndLSN(ctx, st)
	if err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", entry.Name, err))
		return
	}
	verifySkillHashes(ctx, st, entry, skill, lsn, report)
	verifySkillObjects(ctx, st, entry, lsn, report)
}

func verifySkillHashes(ctx context.Context, st *store.Store, entry registry.Entry, skill *model.Skill, lsn uint64, report *IntegrityReport) {
	recomputed, err := st.ComputePublishedContentHash(ctx, lsn)
	if err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("%s: recompute content hash: %v", entry.Name, err))
		return
	}
	if recomputed != skill.ContentHash {
		report.Failures = append(report.Failures, fmt.Sprintf("%s: database content tampered (stored=%s actual=%s)", entry.Name, skill.ContentHash, recomputed))
	}
	if skill.ContentHash != entry.ContentHash {
		report.Failures = append(report.Failures, fmt.Sprintf("%s: registry hash drift (cache=%s db=%s)", entry.Name, entry.ContentHash, skill.ContentHash))
	}
}

func verifySkillObjects(ctx context.Context, st *store.Store, entry registry.Entry, lsn uint64, report *IntegrityReport) {
	resources, err := st.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("%s: read resources: %v", entry.Name, err))
		return
	}
	for _, r := range resources {
		report.ObjectsChecked++
		if r.SHA256 == "" {
			report.Failures = append(report.Failures, fmt.Sprintf("%s/%s: resource has empty sha256 hash", entry.Name, r.Name))
			continue
		}
		if _, err := store.GetObject(entry.Path, r.SHA256); err != nil {
			report.Failures = append(report.Failures, fmt.Sprintf("%s/%s: object %s: %v", entry.Name, r.Name, r.SHA256, err))
		}
	}
}
