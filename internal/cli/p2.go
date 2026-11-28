package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// bindP2Commands attaches the P2 discovery, interchange, shim, and schema
// handlers to the declared CLI surface.
func bindP2Commands(root *cobra.Command, opts *options) {
	bindSurface(root, "match", func(cmd *cobra.Command, _ []string) error { return runMatch(cmd, opts) })
	bindSurface(root, "ingest", func(cmd *cobra.Command, args []string) error { return runIngest(cmd, opts, args[0], args[1]) })
	bindSurface(root, "export", func(cmd *cobra.Command, args []string) error { return runExport(cmd, opts, args[0]) })
	bindSurface(root, "shim", func(cmd *cobra.Command, _ []string) error { return runShim(cmd, opts) })
	bindSurface(root, "schema", func(cmd *cobra.Command, args []string) error { return runSchema(cmd, opts, args[0]) })
}

// MatchResponse is the JSON payload returned by `match`.
type MatchResponse struct {
	Count      int              `json:"count"`
	Candidates []model.MatchHit `json:"candidates"`
}

func runMatch(cmd *cobra.Command, opts *options) error {
	query, err := parseMatchFlags(cmd)
	if err != nil {
		return err
	}
	loaded, err := opts.cache().Load()
	if err != nil {
		return errs.New(errs.CodeConfig, "read registry: %v", err)
	}
	entries := loaded.VisibleEntries(opts.roots().Project)
	candidates := entriesToMatchCandidates(entries)
	results := model.MatchSkills(candidates, query)
	if results == nil {
		results = []model.MatchHit{}
	}
	resp := MatchResponse{Count: len(results), Candidates: results}
	return writeOK(cmd, opts, "match", resp, renderMatchResults(resp))
}

func parseMatchFlags(cmd *cobra.Command) (model.MatchQuery, error) {
	intent, _ := cmd.Flags().GetString("intent")
	file, _ := cmd.Flags().GetString("file")
	kindStr, _ := cmd.Flags().GetString("kind")
	limit, _ := cmd.Flags().GetInt("limit")
	if kindStr != "" && !model.SkillKind(kindStr).Valid() {
		return model.MatchQuery{}, errs.Usage("invalid --kind %q (want workflow, knowledge, or hybrid)", kindStr)
	}
	if limit <= 0 {
		limit = 10
	}
	return model.MatchQuery{
		Intent: intent,
		File:   file,
		Kind:   kindStr,
		Limit:  limit,
	}, nil
}

func entriesToMatchCandidates(entries []registry.Entry) []model.MatchCandidate {
	out := make([]model.MatchCandidate, len(entries))
	for i, e := range entries {
		out[i] = model.MatchCandidate{
			SkillID:     e.SkillID,
			Name:        e.Name,
			DisplayName: e.DisplayName,
			Kind:        string(e.Kind),
			Description: e.Description,
			Version:     e.Version,
			Triggers:    e.Triggers,
		}
	}
	return out
}

func renderMatchResults(resp MatchResponse) string {
	if len(resp.Candidates) == 0 {
		return "no matching skills"
	}
	lines := make([]string, 0, len(resp.Candidates))
	for _, c := range resp.Candidates {
		lines = append(lines, fmt.Sprintf("%s\t%s\t%.3f\t%s\t%s", c.Name, c.Reason, c.Score, c.Kind, c.Description))
	}
	return strings.Join(lines, "\n")
}

// IngestResponse is the JSON payload returned by `ingest`.
type IngestResponse struct {
	Skill       string          `json:"skill"`
	Format      string          `json:"format"`
	Kind        model.SkillKind `json:"kind"`
	DraftRev    int64           `json:"draft_rev"`
	Nodes       int             `json:"nodes"`
	Edges       int             `json:"edges"`
	Resources   int             `json:"resources"`
	Collections int             `json:"collections"`
}

func runIngest(cmd *cobra.Command, opts *options, skillName string, srcPath string) error {
	if !registry.ValidSkillName(skillName) {
		return errs.Usage("invalid skill name %q", skillName)
	}
	format, _ := cmd.Flags().GetString("format")
	dir := registry.SkillDirPath(opts.paths.root, skillName)

	var (
		draft *model.Draft
		err   error
	)
	switch format {
	case "skill-yaml":
		draft, err = store.IngestSkillYAML(dir, skillName, srcPath)
	case "agent-skill":
		draft, err = store.IngestAgentSkill(dir, skillName, srcPath)
	default:
		return errs.Usage("invalid --format %q (want skill-yaml or agent-skill)", format)
	}
	if err != nil {
		return mapIngestError(err)
	}
	resp := IngestResponse{
		Skill:       draft.Skill.Name,
		Format:      format,
		Kind:        draft.Skill.Kind,
		DraftRev:    draft.DraftRev,
		Nodes:       len(draft.Nodes),
		Edges:       len(draft.Edges),
		Resources:   len(draft.Resources),
		Collections: len(draft.Collections),
	}
	return writeOK(cmd, opts, "ingest", resp, fmt.Sprintf("ingested %s (%s, draft_rev=%d)", resp.Skill, format, resp.DraftRev))
}

func mapIngestError(err error) error {
	if errors.Is(err, store.ErrPathEscape) {
		return errs.Refused("%v", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		return errs.New(errs.CodeNotFound, "%v", err)
	}
	if errors.Is(err, registry.ErrLockTimeout) {
		return errs.New(errs.CodeUnreachable, "%v", err)
	}
	return errs.New(errs.CodeConfig, "%v", err)
}

func runExport(cmd *cobra.Command, opts *options, skillName string) error {
	if !registry.ValidSkillName(skillName) {
		return errs.Usage("invalid skill name %q", skillName)
	}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	revision, _ := cmd.Flags().GetString("revision")
	res, err := store.ExportSkillYAML(cmd.Context(), dir, skillName, revision)
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "export", res, strings.TrimRight(res.YAML, "\n"))
}

// ShimResponse is the JSON payload returned by `shim`.
type ShimResponse struct {
	Target  string   `json:"target"`
	Skill   string   `json:"skill"`
	Version string   `json:"version,omitempty"`
	Files   []string `json:"files"`
}

func runShim(cmd *cobra.Command, opts *options) error {
	target, _ := cmd.Flags().GetString("target")
	skillName, _ := cmd.Flags().GetString("skill")
	outDir, _ := cmd.Flags().GetString("out")
	if target != "claude" && target != "codex" {
		return errs.Usage("invalid --target %q (want claude or codex)", target)
	}
	if !registry.ValidSkillName(skillName) {
		return errs.Usage("invalid skill name %q", skillName)
	}
	skill, err := loadPublishedSkillForShim(cmd, opts, skillName)
	if err != nil {
		return err
	}
	files, err := writeShimFiles(target, outDir, skill)
	if err != nil {
		return errs.New(errs.CodeFailed, "write shim: %v", err)
	}
	resp := ShimResponse{
		Target:  target,
		Skill:   skill.Name,
		Version: skill.Version,
		Files:   files,
	}
	return writeOK(cmd, opts, "shim", resp, fmt.Sprintf("wrote %s shim for %s: %s", target, skill.Name, strings.Join(files, ", ")))
}

func loadPublishedSkillForShim(cmd *cobra.Command, opts *options, skillName string) (*model.Skill, error) {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return nil, err
	}
	st, err := store.OpenExisting(cmd.Context(), dir, skillName)
	if err != nil {
		return nil, mapStoreError(err)
	}
	defer st.Close()
	skill, err := st.PublishedSkill(cmd.Context())
	if err != nil {
		return nil, mapStoreError(err)
	}
	return skill, nil
}

func writeShimFiles(target string, outDir string, skill *model.Skill) ([]string, error) {
	if target == "claude" {
		return writeClaudeShim(outDir, skill)
	}
	return writeCodexShim(outDir, skill)
}

func writeClaudeShim(outDir string, skill *model.Skill) ([]string, error) {
	skillOut := filepath.Join(outDir, skill.Name)
	if err := os.MkdirAll(skillOut, 0o755); err != nil {
		return nil, err
	}
	skillMD := filepath.Join(skillOut, "SKILL.md")
	readmeMD := filepath.Join(skillOut, "README.md")
	if err := os.WriteFile(skillMD, []byte(renderClaudeSkillMD(skill)), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(readmeMD, []byte(renderShimReadme(skill)), 0o644); err != nil {
		return nil, err
	}
	return []string{skillMD, readmeMD}, nil
}

func writeCodexShim(outDir string, skill *model.Skill) ([]string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	agentsMD := filepath.Join(outDir, "AGENTS.md")
	if err := os.WriteFile(agentsMD, []byte(renderCodexAgentsMD(skill)), 0o644); err != nil {
		return nil, err
	}
	return []string{agentsMD}, nil
}

func renderClaudeSkillMD(skill *model.Skill) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", skill.Name)
	fmt.Fprintf(&b, "description: %q\n", skill.Description)
	b.WriteString("allowed-tools: Bash(libra-skill:*)\n")
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# %s\n\n", skill.DisplayName)
	fmt.Fprintf(&b, "This is a thin shim generated by `libra-skill`. Drive this %s skill through the CLI:\n\n", skill.Kind)
	fmt.Fprintf(&b, "- Hydrate context: `libra-skill context --skill %s --json`\n", skill.Name)
	if skill.Kind == model.SkillWorkflow || skill.Kind == model.SkillHybrid {
		fmt.Fprintf(&b, "- Start workflow session: `libra-skill start %s --json`\n", skill.Name)
		fmt.Fprintf(&b, "- Advance workflow: `libra-skill next %s --session <id> --from <node> --result '<json>' --json`\n", skill.Name)
	}
	fmt.Fprintf(&b, "- Query knowledge: `libra-skill query %s --collection <name> --json`\n", skill.Name)
	return b.String()
}

func renderShimReadme(skill *model.Skill) string {
	return fmt.Sprintf("# %s (libra-skill shim)\n\nGenerated shim pointing to published skill `%s` (revision %d).\n", skill.Name, skill.Name, skill.Revision)
}

func renderCodexAgentsMD(skill *model.Skill) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Skill: %s\n\n", skill.Name)
	if skill.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", skill.Description)
	}
	b.WriteString("Use `libra-skill` CLI commands with `--json` to interact with this skill:\n\n")
	fmt.Fprintf(&b, "- `libra-skill show %s --json`\n", skill.Name)
	fmt.Fprintf(&b, "- `libra-skill context --skill %s --json`\n", skill.Name)
	if skill.Kind == model.SkillWorkflow || skill.Kind == model.SkillHybrid {
		fmt.Fprintf(&b, "- `libra-skill start %s --json`\n", skill.Name)
	}
	return b.String()
}

// CommandSchemaResponse is the protocol v1 schema description for one command.
type CommandSchemaResponse struct {
	ProtocolVersion string         `json:"protocol_version"`
	Command         string         `json:"command"`
	Description     string         `json:"description"`
	Implemented     bool           `json:"implemented"`
	InputSchema     map[string]any `json:"input_schema"`
	OutputSchema    map[string]any `json:"output_schema"`
}

func runSchema(cmd *cobra.Command, opts *options, query string) error {
	target := findCommandByQuery(cmd.Root(), query)
	if target == nil {
		return errs.New(errs.CodeNotFound, "unknown command %q", query)
	}
	resp := buildCommandSchema(target, opts)
	return writeOK(cmd, opts, "schema", resp, renderCommandSchema(resp))
}

func findCommandByQuery(root *cobra.Command, query string) *cobra.Command {
	normalized := strings.TrimSpace(query)
	normalized = strings.TrimPrefix(normalized, root.Name()+" ")
	parts := strings.Fields(normalized)
	if len(parts) == 0 {
		return nil
	}
	cur := root
	for _, part := range parts {
		next := findDirectSubcommand(cur, part)
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

func findDirectSubcommand(parent *cobra.Command, name string) *cobra.Command {
	for _, sub := range parent.Commands() {
		if sub.Name() == name {
			return sub
		}
	}
	return nil
}

func buildCommandSchema(target *cobra.Command, opts *options) CommandSchemaResponse {
	path := strings.TrimPrefix(target.CommandPath(), target.Root().Name()+" ")
	spec := opts.specs[target.CommandPath()]
	return CommandSchemaResponse{
		ProtocolVersion: output.ProtocolVersion,
		Command:         path,
		Description:     target.Short,
		Implemented:     target.Annotations[annotationImplemented] == "true",
		InputSchema:     buildInputJSONSchema(spec, target),
		OutputSchema:    buildOutputEnvelopeSchema(path),
	}
}

func buildInputJSONSchema(spec commandSpec, target *cobra.Command) map[string]any {
	argProps := map[string]any{}
	argReq := []string{}
	for _, a := range spec.args {
		argType := "string"
		if a.variadic {
			argType = "array"
		}
		argProps[a.name] = map[string]any{"type": argType, "description": a.usage}
		if a.required {
			argReq = append(argReq, a.name)
		}
	}
	flagProps, flagReq := buildFlagJSONSchema(spec, target)
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type":    "object",
		"properties": map[string]any{
			"args": map[string]any{
				"type":       "object",
				"properties": argProps,
				"required":   argReq,
			},
			"flags": map[string]any{
				"type":       "object",
				"properties": flagProps,
				"required":   flagReq,
			},
		},
	}
}

func buildFlagJSONSchema(spec commandSpec, target *cobra.Command) (map[string]any, []string) {
	props := map[string]any{}
	req := []string{}
	if len(spec.flags) > 0 {
		for _, f := range spec.flags {
			props[f.name] = flagJSONProp(string(f.kind), f.usage, f.def)
			if f.required {
				req = append(req, f.name)
			}
		}
		sort.Strings(req)
		return props, req
	}
	for _, f := range collectFlags(target) {
		props[f.Name] = flagJSONProp(f.Type, f.Usage, f.Default)
	}
	return props, req
}

func flagJSONProp(kind, usage, def string) map[string]any {
	jsonType := "string"
	switch kind {
	case "bool":
		jsonType = "boolean"
	case "int":
		jsonType = "integer"
	}
	prop := map[string]any{
		"type":        jsonType,
		"description": usage,
	}
	if def != "" {
		prop["default"] = def
	}
	return prop
}

func buildOutputEnvelopeSchema(command string) map[string]any {
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type":    "object",
		"required": []string{
			"protocol_version",
			"command",
			"ok",
		},
		"properties": map[string]any{
			"protocol_version": map[string]any{"type": "string", "const": output.ProtocolVersion},
			"command":          map[string]any{"type": "string", "const": command},
			"ok":               map[string]any{"type": "boolean"},
			"session_id":       map[string]any{"type": "string"},
			"session_revision": map[string]any{"type": "integer"},
			"data":             map[string]any{"type": "object"},
			"error": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"code":    map[string]any{"type": "integer"},
					"kind":    map[string]any{"type": "string"},
					"message": map[string]any{"type": "string"},
				},
			},
		},
	}
}

func renderCommandSchema(resp CommandSchemaResponse) string {
	return fmt.Sprintf("command: %s (protocol v%s, implemented=%t)\n%s", resp.Command, resp.ProtocolVersion, resp.Implemented, resp.Description)
}
