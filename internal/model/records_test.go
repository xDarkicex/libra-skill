package model

import (
	"encoding/json"
	"testing"
)

func TestPredicateOpValid(t *testing.T) {
	allowed := []PredicateOp{
		PredicateEq, PredicateNe, PredicateGt, PredicateGte,
		PredicateLt, PredicateLte, PredicateIn, PredicateExists,
	}
	for _, op := range allowed {
		if !op.Valid() {
			t.Fatalf("%q must be an allowed operator", op)
		}
	}
	if PredicateOp("matches").Valid() {
		t.Fatal("an unknown operator must not be allowed")
	}
}

func TestResourceKindValid(t *testing.T) {
	cases := []struct {
		kind ResourceKind
		want bool
	}{
		{kind: ResourceScript, want: true},
		{kind: ResourceReference, want: true},
		{kind: ResourceAsset, want: true},
		{kind: ResourceKind("binary"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNodeFieldNamesMatchTheMetadataSchema(t *testing.T) {
	// The `nodes` collection's metadata fields (SPEC.md §3.4).
	want := []string{
		"id", "kind", "title", "instructions", "tools", "scripts", "references",
		"assets", "fewshot", "input_schema", "output_schema", "mode", "max_steps",
		"subskill_ref", "revision", "created_at", "updated_at",
	}
	node := Node{
		ID:           "scan",
		Kind:         NodeStep,
		Title:        "Scan",
		Instructions: "Scan the migrations.",
		Tools:        []string{"read_file"},
		Scripts:      []string{"parse-log"},
		References:   []string{"lock-rules"},
		Assets:       []string{"report-template"},
		Fewshot:      []Example{{Input: "a", Output: "b"}},
		Mode:         ModeReadOnly,
		MaxSteps:     3,
		SubskillRef:  "postgres-locks",
		Revision:     2,
		CreatedAt:    "2026-11-27T10:00:00Z",
		UpdatedAt:    "2026-11-27T10:03:00Z",
	}
	assertFieldNames(t, node, want)
	if node.ID != "scan" || node.Kind != NodeStep || node.Mode != ModeReadOnly {
		t.Fatalf("node = %+v, want the values it was built with", node)
	}
}

func TestDependencyFieldNamesMatchTheMetadataSchema(t *testing.T) {
	// The `dependencies` collection's metadata fields (SPEC.md §3.4).
	want := []string{
		"id", "target_skill", "target_skill_id", "kind",
		"version_constraint", "input_schema", "output_schema",
	}
	dependency := Dependency{
		ID:                "dep-1",
		TargetSkill:       "postgres-locks",
		TargetSkillID:     "01JQ8A",
		Kind:              DepDependsOn,
		VersionConstraint: "^1.0.0",
	}
	assertFieldNames(t, dependency, want)
	if dependency.ID != "dep-1" || dependency.Kind != DepDependsOn {
		t.Fatalf("dependency = %+v, want the values it was built with", dependency)
	}
}

func TestResourceFieldNamesMatchTheMetadataSchema(t *testing.T) {
	// The `resources` collection's metadata fields (SPEC.md §3.4).
	want := []string{
		"id", "name", "kind", "description", "media_type", "size", "sha256",
		"tags", "indexed", "read_only", "timeout_ms",
	}
	resource := Resource{
		ID:          "parse-log",
		Name:        "parse-log",
		Kind:        ResourceScript,
		Description: "Parses a migration log.",
		MediaType:   "text/x-shellscript",
		Size:        128,
		SHA256:      "sha256:abc",
		Tags:        []string{"postgres"},
		Indexed:     false,
		ReadOnly:    true,
		TimeoutMS:   5000,
	}
	assertFieldNames(t, resource, want)
	if resource.ID != "parse-log" || resource.Kind != ResourceScript {
		t.Fatalf("resource = %+v, want the values it was built with", resource)
	}
}

func TestEdgeCarriesItsBranchMetadata(t *testing.T) {
	edge := Edge{
		ID:    "edge-1",
		Kind:  EdgeBranch,
		From:  "scan",
		To:    "report",
		Label: "risky",
		Predicate: &Predicate{
			Field: "lock_count",
			Op:    PredicateGt,
			Value: 0,
		},
	}
	if edge.Kind.AdvancesCursor() != true {
		t.Fatal("a branch edge advances the cursor")
	}
	if edge.ID != "edge-1" || edge.From != "scan" || edge.To != "report" || edge.Label != "risky" {
		t.Fatalf("edge = %+v, want the values it was built with", edge)
	}
	if edge.Predicate == nil || !edge.Predicate.Op.Valid() {
		t.Fatalf("predicate = %v, want a valid operator", edge.Predicate)
	}
}

func TestCollectionCarriesItsSchemaAndRecords(t *testing.T) {
	collection := Collection{
		Name: "lock_rules",
		Schema: CollectionSchema{
			Fields: map[string]CollectionField{
				"operation": {Type: "string", Indexed: true},
				"risk":      {Type: "string", Indexed: true},
			},
		},
		Records: []map[string]any{
			{"id": "drop-table", "operation": "DROP TABLE", "risk": "critical"},
		},
	}
	if collection.Schema.Fields["risk"].Indexed != true {
		t.Fatal("the risk field must be indexed")
	}
	if collection.Name != "lock_rules" {
		t.Fatalf("name = %q, want %q", collection.Name, "lock_rules")
	}
	if len(collection.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(collection.Records))
	}
}

// assertFieldNames checks that a record marshals to exactly the given field
// names.
func assertFieldNames(t *testing.T, record any, want []string) {
	t.Helper()
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(fields) != len(want) {
		t.Fatalf("fields = %v, want %v", fields, want)
	}
	for _, name := range want {
		if _, present := fields[name]; !present {
			t.Fatalf("fields = %v, want a %q field", fields, name)
		}
	}
}
