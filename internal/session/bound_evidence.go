package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// ScriptOutcome retains the top-level verdict separately from bounded logs.
// Model assignments and other nested details are never treated as verdicts.
type ScriptOutcome struct {
	Fields       map[string]any    `json:"fields"`
	ArraySizes   map[string]int    `json:"array_sizes,omitempty"`
	ObjectSHA256 map[string]string `json:"object_sha256,omitempty"`
}

func ReadScriptOutcome(stdout string) *ScriptOutcome {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc == nil {
		return nil
	}
	out := &ScriptOutcome{
		Fields: make(map[string]any), ArraySizes: make(map[string]int), ObjectSHA256: make(map[string]string),
	}
	for key, raw := range doc {
		if err := out.retainField(key, raw); err != nil {
			return nil
		}
	}
	return out
}

func (out *ScriptOutcome) retainField(key string, raw json.RawMessage) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	switch v := value.(type) {
	case bool, float64:
		out.Fields[key] = v
	case string:
		if len(v) <= 256 {
			out.Fields[key] = v
		}
	case []any:
		out.ArraySizes[key] = len(v)
	case map[string]any:
		var object map[string]any
		if err := DecodeJSON(raw, &object); err != nil {
			return err
		}
		out.ObjectSHA256[key] = evidenceDigest(object)
	}
	return nil
}

type fieldMatch struct {
	Field     string `json:"field"`
	NodeField string `json:"node_field"`
	Optional  bool   `json:"optional,omitempty"`
}

type reportFieldMatch struct {
	Field       string `json:"field"`
	ReportField string `json:"report_field"`
}

type evidenceBinding struct {
	Node                     string             `json:"node"`
	List                     string             `json:"list"`
	Payload                  string             `json:"payload"`
	Optional                 bool               `json:"optional,omitempty"`
	RequireReport            bool               `json:"require_report,omitempty"`
	RequireReportEntry       bool               `json:"require_report_entry,omitempty"`
	MaxInputBytes            int64              `json:"max_input_bytes,omitempty"`
	Target                   string             `json:"target"`
	TargetKey                string             `json:"target_key"`
	Script                   string             `json:"script"`
	Fields                   []string           `json:"fields"`
	InputKeys                []string           `json:"input_keys"`
	Require                  []model.Predicate  `json:"require"`
	Empty                    []string           `json:"empty"`
	MatchOutcome             []fieldMatch       `json:"match_outcome,omitempty"`
	MatchOutcomeDigest       []fieldMatch       `json:"match_outcome_digest,omitempty"`
	MatchInput               []fieldMatch       `json:"match_input,omitempty"`
	MatchReportOutcomeDigest []reportFieldMatch `json:"match_report_outcome_digest,omitempty"`
}

type evidencePlan struct {
	ReportNode string            `json:"report_node"`
	Bindings   []evidenceBinding `json:"bindings"`
	Checks     []evidenceCheck   `json:"checks,omitempty"`
}

type evidenceCheck struct {
	ID           string            `json:"id"`
	When         []model.Predicate `json:"when,omitempty"`
	Require      []model.Predicate `json:"require,omitempty"`
	Match        []fieldMatch      `json:"match,omitempty"`
	CurrentFile  *evidenceFile     `json:"current_file,omitempty"`
	CurrentFiles *evidenceFileList `json:"current_files,omitempty"`
}

type evidenceFile struct {
	PathField   string `json:"path_field"`
	DigestField string `json:"digest_field"`
}

type evidenceFileList struct {
	ListField      string `json:"list_field"`
	PathField      string `json:"path_field"`
	DigestField    string `json:"digest_field"`
	DirectoryField string `json:"directory_field,omitempty"`
	TreeField      string `json:"tree_field,omitempty"`
}

type plannedProof struct {
	target  string
	input   map[string]any
	node    any
	binding evidenceBinding
}

type reportProof struct {
	Script string `json:"script"`
	Target string `json:"target"`
	Passed bool   `json:"passed"`
	Model  string `json:"model_digest"`
	Solver string `json:"solver_binary_sha256"`
	raw    json.RawMessage
}

func HasBoundEvidence(schema *model.JSONSchema) bool {
	if schema == nil {
		return false
	}
	_, enabled := (*schema)["x-evidence-bindings"]
	return enabled
}

// BoundScriptInputLimit returns the tightest explicitly configured cap for the
// script. Zero means the bindings do not limit its input snapshot.
func BoundScriptInputLimit(schema *model.JSONSchema, script string) int64 {
	if !HasBoundEvidence(schema) {
		return 0
	}
	plan, err := decodeEvidencePlan(schema)
	if err != nil {
		return 0
	}
	var limit int64
	for _, b := range plan.Bindings {
		if b.Script != script || b.MaxInputBytes <= 0 {
			continue
		}
		if limit == 0 || b.MaxInputBytes < limit {
			limit = b.MaxInputBytes
		}
	}
	return min(limit, math.MaxInt64-1)
}

// FingerprintScriptInput uses the same canonical JSON representation as a
// workflow's saved payload. Field hashes also support inputs such as a
// certificate check that adds evidence to a previously saved game.
func FingerprintScriptInput(raw []byte) (string, map[string]string) {
	var input map[string]any
	if err := DecodeJSON(raw, &input); err != nil || input == nil {
		return "", nil
	}
	fields := make(map[string]string, len(input))
	for key, val := range input {
		fields[key] = evidenceDigest(val)
	}
	return evidenceDigest(input), fields
}

// DecodeJSON preserves numeric tokens in saved inputs and artifacts.
func DecodeJSON(raw []byte, dst any) error {
	if !json.Valid(raw) {
		return errors.New("invalid JSON document")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(dst)
}

func evidenceDigest(input any) string {
	raw, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validateBoundEvidence(schema *model.JSONSchema, sess *Session, artifact any) []string {
	plan, err := decodeEvidencePlan(schema)
	if err != nil {
		return []string{err.Error()}
	}
	if sess.PendingScriptRuns != 0 {
		return []string{"script evidence is still pending"}
	}
	report, ok := artifact.(map[string]any)
	if !ok || !matchesTerminalReport(plan, sess, report) {
		return []string{"artifact must match the submitted terminal report and intake mode"}
	}
	proofs, err := collectPlannedProofs(plan, sess.NodeResults)
	if err != nil {
		return []string{err.Error()}
	}
	if errs := verifyReportProofs(report, proofs, sess.ScriptRuns); len(errs) != 0 {
		return errs
	}
	return validateEvidenceChecks(plan.Checks, evidenceCheckState(sess, report))
}

func decodeEvidencePlan(schema *model.JSONSchema) (evidencePlan, error) {
	var plan evidencePlan
	if err := decodeEvidenceValue((*schema)["x-evidence-bindings"], &plan); err != nil || plan.ReportNode == "" || len(plan.Bindings) == 0 {
		return evidencePlan{}, errors.New("invalid script evidence binding configuration")
	}
	return plan, nil
}

func matchesTerminalReport(plan evidencePlan, sess *Session, report map[string]any) bool {
	final, exists := sess.NodeResults[plan.ReportNode]
	mode, hasMode := lookupField(sess.NodeResults["intake"], "mode")
	return exists && hasMode && valuesEqual(mode, report["mode"]) && evidenceDigest(final) == evidenceDigest(report)
}

func decodeEvidenceValue(value any, dst any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func collectPlannedProofs(plan evidencePlan, results map[string]any) (map[[2]string]plannedProof, error) {
	proofs := make(map[[2]string]plannedProof)
	for _, binding := range plan.Bindings {
		if err := addBindingProofs(proofs, binding, results[binding.Node]); err != nil {
			return nil, err
		}
	}
	return proofs, nil
}

func addBindingProofs(proofs map[[2]string]plannedProof, b evidenceBinding, node any) error {
	if node == nil {
		return nil
	}
	if b.List != "" {
		return addListBindingProofs(proofs, b, node)
	}
	if b.Optional && !hasBindingPayload(b, node) {
		return nil
	}
	return addPlannedProof(proofs, b, node, node)
}

func addListBindingProofs(proofs map[[2]string]plannedProof, b evidenceBinding, node any) error {
	value, exists := lookupField(node, b.List)
	if b.Optional && (!exists || value == nil) {
		return nil
	}
	list, ok := value.([]any)
	if !ok {
		return fmt.Errorf("missing planned proof list %s.%s", b.Node, b.List)
	}
	for _, item := range list {
		if err := addPlannedProof(proofs, b, node, item); err != nil {
			return err
		}
	}
	return nil
}

func hasBindingPayload(b evidenceBinding, node any) bool {
	if b.Payload == "" {
		return node != nil
	}
	val, exists := lookupField(node, b.Payload)
	return exists && val != nil
}

func addPlannedProof(proofs map[[2]string]plannedProof, b evidenceBinding, node, item any) error {
	target := b.Target
	if b.TargetKey != "" {
		value, _ := lookupField(item, b.TargetKey)
		target, _ = value.(string)
	}
	input, ok := bindingInput(b, item)
	if !ok || strings.TrimSpace(target) == "" || b.Script == "" || len(b.Require) == 0 {
		return fmt.Errorf("invalid planned %q proof for %q", b.Script, target)
	}
	key := [2]string{b.Script, target}
	if _, exists := proofs[key]; exists {
		return fmt.Errorf("duplicate planned proof %q for %q", b.Script, target)
	}
	proofs[key] = plannedProof{target: target, input: input, node: node, binding: b}
	return nil
}

func bindingInput(b evidenceBinding, item any) (map[string]any, bool) {
	raw := item
	if b.Payload != "" {
		raw, _ = lookupField(item, b.Payload)
	}
	input, ok := raw.(map[string]any)
	if !ok || len(b.Fields) == 0 {
		return input, ok
	}
	projected := make(map[string]any, len(b.Fields))
	for _, key := range b.Fields {
		if value, exists := input[key]; exists {
			projected[key] = value
		}
	}
	return projected, true
}

func verifyReportProofs(report map[string]any, planned map[[2]string]plannedProof, runs []ScriptRunRecord) []string {
	claims, err := decodeReportProofs(report["formal_checks"])
	if err != nil {
		return []string{"invalid formal check evidence"}
	}
	sound := report["overall_logical_status"] == "sound"
	passing := make(map[[2]string]bool, len(claims))
	entries := make(map[[2]string]int, len(claims))
	var errs []string
	for _, claim := range claims {
		entries[[2]string{claim.Script, claim.Target}]++
		errs = append(errs, verifyReportClaim(claim, planned, runs, passing)...)
	}
	errs = append(errs, reportBindingErrors(planned, passing, entries)...)
	if sound && (len(planned) == 0 || len(passing) != len(planned)) {
		errs = append(errs, "sound verdict requires a passing recorded run for every planned check")
	}
	slices.Sort(errs)
	return errs
}

func reportBindingErrors(planned map[[2]string]plannedProof, passing map[[2]string]bool, entries map[[2]string]int) []string {
	var errs []string
	for key, proof := range planned {
		if proof.binding.RequireReport && !passing[key] {
			errs = append(errs, fmt.Sprintf("report requires a passing recorded %q for %q", key[0], key[1]))
		}
		if proof.binding.RequireReportEntry && entries[key] != 1 {
			errs = append(errs, fmt.Sprintf("report requires exactly one entry for planned %q targeting %q", key[0], key[1]))
		}
	}
	return errs
}

func decodeReportProofs(value any) ([]reportProof, error) {
	var entries []json.RawMessage
	if err := decodeEvidenceValue(value, &entries); err != nil {
		return nil, err
	}
	claims := make([]reportProof, len(entries))
	for i, raw := range entries {
		if err := json.Unmarshal(raw, &claims[i]); err != nil {
			return nil, err
		}
		claims[i].raw = raw
	}
	return claims, nil
}

func verifyReportClaim(claim reportProof, planned map[[2]string]plannedProof, runs []ScriptRunRecord, seen map[[2]string]bool) []string {
	if !claim.Passed {
		return nil
	}
	key := [2]string{claim.Script, claim.Target}
	proof, ok := planned[key]
	if !ok || seen[key] {
		return []string{fmt.Sprintf("unmatched or duplicate report proof %q for %q", claim.Script, claim.Target)}
	}
	seen[key] = true
	if err := validateBoundProof(proof, claim, runs); err != nil {
		return []string{err.Error()}
	}
	return nil
}

func validateBoundProof(proof plannedProof, claim reportProof, runs []ScriptRunRecord) error {
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		if run.ScriptName != proof.binding.Script || !matchesBoundInput(proof, run) {
			continue
		}
		if !passesBoundProof(proof, claim, run) {
			return fmt.Errorf("recorded %q for %q did not establish its reported claim", claim.Script, claim.Target)
		}
		return nil
	}
	return fmt.Errorf("missing recorded %q for exact planned input %q", claim.Script, claim.Target)
}

func matchesBoundInput(proof plannedProof, run ScriptRunRecord) bool {
	if len(proof.binding.InputKeys) == 0 {
		return run.InputSHA256 != "" && run.InputSHA256 == evidenceDigest(proof.input)
	}
	for _, key := range proof.binding.InputKeys {
		val, exists := proof.input[key]
		if !exists || run.InputFields[key] != evidenceDigest(val) {
			return false
		}
	}
	return true
}

func passesBoundProof(proof plannedProof, claim reportProof, run ScriptRunRecord) bool {
	if run.ExitCode != 0 || run.Outcome == nil {
		return false
	}
	return meetsOutcomeRequirements(proof.binding, run.Outcome) &&
		matchesBoundFields(proof, run) &&
		matchesReportOutcomeDigests(proof.binding.MatchReportOutcomeDigest, claim.raw, run.Outcome.ObjectSHA256) &&
		matchesClaimedDigest(claim.Model, run.Outcome.Fields["model_digest"]) &&
		matchesClaimedDigest(claim.Solver, run.Outcome.Fields["solver_binary_sha256"])
}

func meetsOutcomeRequirements(binding evidenceBinding, outcome *ScriptOutcome) bool {
	for _, predicate := range binding.Require {
		if !EvalPredicate(&predicate, outcome.Fields) {
			return false
		}
	}
	for _, name := range binding.Empty {
		if outcome.ArraySizes[name] != 0 {
			return false
		}
	}
	return true
}

func matchesReportOutcomeDigests(matches []reportFieldMatch, raw json.RawMessage, digests map[string]string) bool {
	if len(matches) == 0 {
		return true
	}
	var entry map[string]any
	if err := DecodeJSON(raw, &entry); err != nil {
		return false
	}
	for _, match := range matches {
		value, _ := lookupField(entry, match.ReportField)
		if obj, ok := value.(map[string]any); !ok || evidenceDigest(obj) != digests[match.Field] {
			return false
		}
	}
	return true
}

func matchesBoundFields(proof plannedProof, run ScriptRunRecord) bool {
	b := proof.binding
	for _, m := range b.MatchOutcome {
		if !matchesOutcomeField(m, proof.node, run.Outcome.Fields, false) {
			return false
		}
	}
	for _, m := range b.MatchOutcomeDigest {
		if !matchesOutcomeField(m, proof.node, run.Outcome.Fields, true) {
			return false
		}
	}
	for _, m := range b.MatchInput {
		if !matchesInputField(m, proof.node, run.InputFields) {
			return false
		}
	}
	return true
}

func lookupNodeMatchValue(m fieldMatch, node any) (any, bool, bool) {
	val, exists := lookupField(node, m.NodeField)
	if !exists && m.Optional {
		return nil, true, true
	}
	return val, false, exists
}

func matchesOutcomeField(m fieldMatch, node any, fields map[string]any, hashNodeVal bool) bool {
	val, skip, ok := lookupNodeMatchValue(m, node)
	if !ok {
		return false
	}
	if skip {
		return true
	}
	want := val
	if hashNodeVal {
		want = evidenceDigest(val)
	}
	got, exists := fields[m.Field]
	return exists && valuesEqual(got, want)
}

func matchesInputField(m fieldMatch, node any, inputFields map[string]string) bool {
	val, skip, ok := lookupNodeMatchValue(m, node)
	if !ok {
		return false
	}
	if skip {
		return true
	}
	got, exists := inputFields[m.Field]
	return exists && got == evidenceDigest(val)
}

func matchesClaimedDigest(claimed string, recorded any) bool {
	return claimed == "" || claimed == recorded
}
