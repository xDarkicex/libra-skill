package session

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/model"
)

type sessionEvidenceCheck struct {
	ID                           string
	When                         *model.Predicate
	Nodes                        []string
	ForbidScriptExits            []int
	ForbidUnresolvedScriptExits  []int
	ForbidNodeFields             []fieldMatchRule
	ForbidNonEmptyArrays         []string
	RequireArtifactArrayNonEmpty string
}

type fieldMatchRule struct {
	Field string
	HasEq bool
	Eq    any
	In    []any
}

// ValidateSessionEvidence evaluates optional `x-session-checks` declared in a
// skill's OutputSchema, reconciling the verified artifact against durably
// recorded session node results and script executions.
func ValidateSessionEvidence(schema *model.JSONSchema, sess *Session, artifact any) []string {
	if schema == nil || sess == nil {
		return nil
	}
	if HasBoundEvidence(schema) {
		return validateBoundEvidence(schema, sess, artifact)
	}
	return validateLegacyEvidence(schema, sess, artifact)
}

func validateLegacyEvidence(schema *model.JSONSchema, sess *Session, artifact any) []string {
	rawChecks, ok := (*schema)["x-session-checks"].([]any)
	if !ok || len(rawChecks) == 0 {
		return nil
	}
	var errs []string
	for idx, raw := range rawChecks {
		check, ok := parseSessionEvidenceCheck(raw, idx)
		if !ok {
			continue
		}
		if check.When != nil && !EvalPredicate(check.When, artifact) {
			continue
		}
		errs = append(errs, runSessionEvidenceCheck(check, sess, artifact)...)
	}
	return errs
}

func parseSessionEvidenceCheck(raw any, idx int) (sessionEvidenceCheck, bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		return sessionEvidenceCheck{}, false
	}
	id, _ := m["id"].(string)
	if strings.TrimSpace(id) == "" {
		id = fmt.Sprintf("session_check_%d", idx+1)
	}
	return sessionEvidenceCheck{
		ID:                           id,
		When:                         parsePredicateMap(m["when"]),
		Nodes:                        stringSliceField(m, "nodes"),
		ForbidScriptExits:            intSliceField(m, "forbid_script_exits"),
		ForbidUnresolvedScriptExits:  intSliceField(m, "forbid_unresolved_script_exits"),
		ForbidNodeFields:             parseFieldMatchRules(m["forbid_node_fields"]),
		ForbidNonEmptyArrays:         stringSliceField(m, "forbid_nonempty_arrays"),
		RequireArtifactArrayNonEmpty: stringField(m, "require_artifact_array_non_empty"),
	}, true
}

func parsePredicateMap(raw any) *model.Predicate {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	field, _ := m["field"].(string)
	opStr, _ := m["op"].(string)
	if field == "" || opStr == "" {
		return nil
	}
	return &model.Predicate{Field: field, Op: model.PredicateOp(opStr), Value: m["value"]}
}

func parseFieldMatchRules(raw any) []fieldMatchRule {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]fieldMatchRule, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		field, _ := m["field"].(string)
		if field == "" {
			continue
		}
		eqVal, hasEq := m["eq"]
		inVals, _ := m["in"].([]any)
		out = append(out, fieldMatchRule{Field: field, HasEq: hasEq, Eq: eqVal, In: inVals})
	}
	return out
}

func runSessionEvidenceCheck(check sessionEvidenceCheck, sess *Session, artifact any) []string {
	var errs []string
	errs = append(errs, checkScriptRunExits(check, sess.ScriptRuns)...)
	errs = append(errs, checkRecordedNodeEvidence(check, sess.NodeResults)...)
	errs = append(errs, checkRecordedScriptStdoutEvidence(check, sess.ScriptRuns)...)
	errs = append(errs, checkArtifactArrayPresence(check, sess, artifact)...)
	return errs
}

func checkScriptRunExits(check sessionEvidenceCheck, runs []ScriptRunRecord) []string {
	var errs []string
	latestByScript := make(map[string]ScriptRunRecord, len(runs))
	for _, r := range runs {
		if intInSlice(r.ExitCode, check.ForbidScriptExits) {
			errs = append(errs, fmt.Sprintf("session evidence [%s]: script %q exited with forbidden status %d", check.ID, r.ScriptName, r.ExitCode))
		}
		latestByScript[r.ScriptName] = r
	}
	for _, r := range latestByScript {
		if intInSlice(r.ExitCode, check.ForbidUnresolvedScriptExits) {
			errs = append(errs, fmt.Sprintf("session evidence [%s]: latest run of script %q exited with unresolved status %d", check.ID, r.ScriptName, r.ExitCode))
		}
	}
	return errs
}

func checkRecordedNodeEvidence(check sessionEvidenceCheck, nodeResults map[string]any) []string {
	if (len(check.ForbidNodeFields) == 0 && len(check.ForbidNonEmptyArrays) == 0) || len(nodeResults) == 0 {
		return nil
	}
	var errs []string
	for _, nodeID := range check.Nodes {
		val, ok := nodeResults[nodeID]
		if !ok {
			continue
		}
		walkEvidenceValue(fmt.Sprintf("node_results.%s", nodeID), val, check, &errs)
	}
	return errs
}

func checkRecordedScriptStdoutEvidence(check sessionEvidenceCheck, runs []ScriptRunRecord) []string {
	if (len(check.ForbidNodeFields) == 0 && len(check.ForbidNonEmptyArrays) == 0) || len(runs) == 0 {
		return nil
	}
	var errs []string
	for i, r := range runs {
		if strings.TrimSpace(r.Stdout) == "" {
			continue
		}
		var parsed any
		if err := json.Unmarshal([]byte(r.Stdout), &parsed); err != nil {
			continue
		}
		if r.ExitCode == 2 && hasLaterCleanScriptRun(runs[i+1:], r.ScriptName) {
			continue
		}
		walkEvidenceValue(fmt.Sprintf("script_runs[%d](%s)", i, r.ScriptName), parsed, check, &errs)
	}
	return errs
}

func hasLaterCleanScriptRun(later []ScriptRunRecord, scriptName string) bool {
	for _, r := range later {
		if r.ScriptName == scriptName && r.ExitCode == 0 {
			return true
		}
	}
	return false
}

func walkEvidenceValue(path string, v any, check sessionEvidenceCheck, errs *[]string) {
	switch cur := v.(type) {
	case map[string]any:
		checkEvidenceObject(path, cur, check, errs)
		for k, child := range cur {
			walkEvidenceValue(path+"."+k, child, check, errs)
		}
	case []any:
		for i, child := range cur {
			walkEvidenceValue(fmt.Sprintf("%s[%d]", path, i), child, check, errs)
		}
	}
}

func checkEvidenceObject(path string, obj map[string]any, check sessionEvidenceCheck, errs *[]string) {
	for _, r := range check.ForbidNodeFields {
		val, exists := obj[r.Field]
		if !exists {
			continue
		}
		if matchesFieldRule(val, r) {
			*errs = append(*errs, fmt.Sprintf("session evidence [%s]: %s.%s=%v contradicts verdict", check.ID, path, r.Field, val))
		}
	}
	for _, arrField := range check.ForbidNonEmptyArrays {
		if arr, ok := obj[arrField].([]any); ok && len(arr) > 0 {
			*errs = append(*errs, fmt.Sprintf("session evidence [%s]: %s.%s has %d violation(s), contradicting verdict", check.ID, path, arrField, len(arr)))
		}
	}
}

func matchesFieldRule(val any, r fieldMatchRule) bool {
	if r.HasEq && valuesEqual(val, r.Eq) {
		return true
	}
	if len(r.In) > 0 && inSlice(val, r.In) {
		return true
	}
	return false
}

func checkArtifactArrayPresence(check sessionEvidenceCheck, sess *Session, artifact any) []string {
	if check.RequireArtifactArrayNonEmpty == "" {
		return nil
	}
	if len(sess.ScriptRuns) == 0 && !hasAnyNodeResult(sess.NodeResults, check.Nodes) {
		return nil
	}
	val, exists := lookupField(artifact, check.RequireArtifactArrayNonEmpty)
	arr, ok := val.([]any)
	if !exists || !ok || len(arr) == 0 {
		return []string{fmt.Sprintf("session evidence [%s]: artifact field %q must record session check evidence", check.ID, check.RequireArtifactArrayNonEmpty)}
	}
	return nil
}

func hasAnyNodeResult(nodeResults map[string]any, nodes []string) bool {
	for _, id := range nodes {
		if _, ok := nodeResults[id]; ok {
			return true
		}
	}
	return false
}

func intSliceField(m map[string]any, key string) []int {
	arr, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(arr))
	for _, item := range arr {
		if f, ok := toFloat64(item); ok {
			out = append(out, int(f))
		}
	}
	return out
}

func intInSlice(target int, list []int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}
