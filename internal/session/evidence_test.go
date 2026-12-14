package session

import (
	"slices"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
)

func TestJSONSchemaAdditionalProperties(t *testing.T) {
	fields := map[string]any{"known": map[string]any{"type": "string"}}
	for _, tc := range []struct {
		name   string
		schema model.JSONSchema
		value  map[string]any
		want   []string
	}{
		{"default stays open", model.JSONSchema{"properties": fields}, map[string]any{"other": true}, nil},
		{"explicitly open", model.JSONSchema{"additionalProperties": true}, map[string]any{"other": true}, nil},
		{"declared field", model.JSONSchema{"properties": fields, "additionalProperties": false},
			map[string]any{"known": "value"}, nil},
		{"unknown fields in order", model.JSONSchema{"properties": fields, "additionalProperties": false},
			map[string]any{"z": 1, "known": "value", "a": 2},
			[]string{"$.a: additional property is not allowed", "$.z: additional property is not allowed"}},
		{"closed without properties", model.JSONSchema{"additionalProperties": false},
			map[string]any{"other": true}, []string{"$.other: additional property is not allowed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if errs := ValidateJSONSchema(&tc.schema, tc.value); !slices.Equal(errs, tc.want) {
				t.Fatalf("validation = %v, want %v", errs, tc.want)
			}
		})
	}
}

func TestValidateJSONSchemaExtendedKeywords(t *testing.T) {
	schema := &model.JSONSchema{
		"type": "object",
		"if": map[string]any{
			"properties": map[string]any{
				"verdict": map[string]any{"const": "sound"},
			},
		},
		"then": map[string]any{
			"properties": map[string]any{
				"checks": map[string]any{
					"type":     "array",
					"minItems": 1,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"passed": map[string]any{"const": true},
							"status": map[string]any{
								"not": map[string]any{"enum": []any{"indeterminate", "invalid_input"}},
							},
						},
					},
				},
			},
		},
	}

	cases := []struct {
		name     string
		val      map[string]any
		wantPass bool
	}{
		{
			name:     "sound with empty checks fails",
			val:      map[string]any{"verdict": "sound", "checks": []any{}},
			wantPass: false,
		},
		{
			name: "sound with indeterminate check fails",
			val: map[string]any{
				"verdict": "sound",
				"checks":  []any{map[string]any{"passed": true, "status": "indeterminate"}},
			},
			wantPass: false,
		},
		{
			name: "sound with passing completed check passes",
			val: map[string]any{
				"verdict": "sound",
				"checks":  []any{map[string]any{"passed": true, "status": "completed"}},
			},
			wantPass: true,
		},
		{
			name:     "caveats with empty checks passes",
			val:      map[string]any{"verdict": "valid_with_caveats", "checks": []any{}},
			wantPass: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateJSONSchema(schema, tc.val)
			if (len(errs) == 0) != tc.wantPass {
				t.Fatalf("errs=%v, wantPass=%v", errs, tc.wantPass)
			}
		})
	}
}

func TestJSONSchemaStringConstraints(t *testing.T) {
	for _, tc := range []struct {
		name    string
		schema  model.JSONSchema
		value   string
		wantErr bool
	}{
		{"empty", model.JSONSchema{"minLength": 1}, "", true},
		{"unicode meets minimum", model.JSONSchema{"minLength": 1}, "界", false},
		{"minimum counts characters", model.JSONSchema{"minLength": 2}, "界", true},
		{"pattern match", model.JSONSchema{"pattern": "^a[0-9]+$"}, "a42", false},
		{"pattern mismatch", model.JSONSchema{"pattern": "^a[0-9]+$"}, "bad", true},
		{"invalid pattern", model.JSONSchema{"pattern": "("}, "a", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if errs := ValidateJSONSchema(&tc.schema, tc.value); (len(errs) != 0) != tc.wantErr {
				t.Fatalf("validation = %v, want error=%v", errs, tc.wantErr)
			}
		})
	}
}

func TestValidateSessionEvidenceReconciliation(t *testing.T) {
	schema := sampleEvidenceSchema()

	t.Run("rejects sound when node_results recorded indeterminate", func(t *testing.T) {
		sess := &Session{
			NodeResults: map[string]any{
				"check-architecture": map[string]any{
					"equivalence_results": []any{map[string]any{"status": "indeterminate"}},
				},
			},
		}
		art := map[string]any{"overall_logical_status": "sound", "formal_checks": []any{map[string]any{"passed": true}}}
		if errs := ValidateSessionEvidence(schema, sess, art); len(errs) == 0 {
			t.Fatalf("expected error on indeterminate node result")
		}
	})

	t.Run("rejects sound when script_runs recorded exit 3 indeterminate", func(t *testing.T) {
		sess := &Session{
			ScriptRuns: []ScriptRunRecord{
				{ScriptName: "check_equivalence.sh", ExitCode: 3, Stdout: `{"status":"indeterminate","ok":false}`},
			},
		}
		art := map[string]any{"overall_logical_status": "sound", "formal_checks": []any{map[string]any{"passed": true}}}
		if errs := ValidateSessionEvidence(schema, sess, art); len(errs) == 0 {
			t.Fatalf("expected error on exit 3 script run")
		}
	})

	t.Run("allows sound after repaired exit 2 followed by clean exit 0", func(t *testing.T) {
		sess := &Session{
			ScriptRuns: []ScriptRunRecord{
				{ScriptName: "check_equivalence.sh", ExitCode: 2, Stdout: `{"status":"invalid_input","ok":false}`},
				{ScriptName: "check_equivalence.sh", ExitCode: 0, Stdout: `{"status":"completed","ok":true,"equivalent":true}`},
			},
		}
		art := map[string]any{"overall_logical_status": "sound", "formal_checks": []any{map[string]any{"passed": true}}}
		if errs := ValidateSessionEvidence(schema, sess, art); len(errs) != 0 {
			t.Fatalf("expected repaired run to pass, got %v", errs)
		}
	})

	t.Run("allows valid_with_caveats when indeterminate was recorded", func(t *testing.T) {
		sess := &Session{
			ScriptRuns: []ScriptRunRecord{{ScriptName: "check_equivalence.sh", ExitCode: 3}},
		}
		art := map[string]any{"overall_logical_status": "valid_with_caveats", "formal_checks": []any{}}
		if errs := ValidateSessionEvidence(schema, sess, art); len(errs) != 0 {
			t.Fatalf("expected caveats verdict to pass, got %v", errs)
		}
	})
}

func sampleEvidenceSchema() *model.JSONSchema {
	return &model.JSONSchema{
		"x-session-checks": []any{
			map[string]any{
				"id":                             "sound-clean",
				"when":                           map[string]any{"field": "overall_logical_status", "op": "eq", "value": "sound"},
				"forbid_script_exits":            []any{3},
				"forbid_unresolved_script_exits": []any{1, 2, -1},
				"nodes":                          []any{"check-architecture"},
				"forbid_node_fields": []any{
					map[string]any{"field": "status", "in": []any{"indeterminate", "invalid_input"}},
					map[string]any{"field": "ok", "eq": false},
				},
				"forbid_nonempty_arrays":           []any{"unsatisfiable_classes", "orphans"},
				"require_artifact_array_non_empty": "formal_checks",
			},
		},
	}
}
