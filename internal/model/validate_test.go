package model

import (
	"strings"
	"testing"
)

func validKnowledgeDraft() *Draft {
	return &Draft{
		Version: DraftVersion,
		Skill: Skill{
			Name:        "pg-locks",
			Kind:        SkillKnowledge,
			Description: "PostgreSQL lock reference",
			Mode:        ModeReadOnly,
		},
	}
}

func validWorkflowDraft() *Draft {
	return &Draft{
		Version: DraftVersion,
		Skill: Skill{
			Name:        "db-audit",
			Kind:        SkillWorkflow,
			Description: "Audit migrations",
			Mode:        ModeReadOnly,
			MaxSteps:    10,
		},
		Nodes: []Node{
			{ID: "scan", Kind: NodeStep, Title: "Scan"},
			{ID: "decide", Kind: NodeBranch, Title: "Decide"},
			{ID: "report", Kind: NodeStep, Title: "Report"},
		},
		Edges: []Edge{
			{ID: "e1", Kind: EdgeNext, From: "scan", To: "decide"},
			{ID: "e2", Kind: EdgeBranch, From: "decide", To: "report", Label: "ok", Predicate: &Predicate{Field: "clean", Op: PredicateEq, Value: true}},
		},
	}
}

func TestValidateDraftKnowledgeOnlyNeedsNoEntryNode(t *testing.T) {
	res := ValidateDraft(validKnowledgeDraft(), ValidateOptions{})
	if !res.Valid {
		t.Fatalf("expected valid knowledge draft, got issues: %+v", res.Issues)
	}
}

func TestValidateDraftWorkflowValidAndDetectsEntry(t *testing.T) {
	res := ValidateDraft(validWorkflowDraft(), ValidateOptions{})
	if !res.Valid {
		t.Fatalf("expected valid workflow draft, got issues: %+v", res.Issues)
	}
	if res.EntryNode != "scan" {
		t.Fatalf("entry_node = %q, want %q", res.EntryNode, "scan")
	}
}

func TestValidateDraftControlFlowCycleRejectedButKnowledgeCycleAllowed(t *testing.T) {
	wf := validWorkflowDraft()
	wf.Edges = append(wf.Edges, Edge{ID: "e3", Kind: EdgeNext, From: "report", To: "scan"})
	res := ValidateDraft(wf, ValidateOptions{})
	if res.Valid || !hasRule(res.Issues, "workflow.acyclic") {
		t.Fatalf("expected workflow.acyclic issue, got %+v", res.Issues)
	}

	kn := validKnowledgeDraft()
	kn.Nodes = []Node{
		{ID: "k1", Kind: NodeKnowledge},
		{ID: "k2", Kind: NodeKnowledge},
	}
	kn.Edges = []Edge{
		{ID: "r1", Kind: EdgeRelatedTo, From: "k1", To: "k2"},
		{ID: "r2", Kind: EdgeRelatedTo, From: "k2", To: "k1"},
	}
	res = ValidateDraft(kn, ValidateOptions{})
	if !res.Valid {
		t.Fatalf("knowledge cycle should be allowed, got issues: %+v", res.Issues)
	}
}

func TestValidateDraftReachabilityAndAllowUnreachable(t *testing.T) {
	wf := validWorkflowDraft()
	wf.Nodes = append(wf.Nodes, Node{ID: "orphan", Kind: NodeStep})
	wf.EntryNode = "scan"

	res := ValidateDraft(wf, ValidateOptions{})
	if res.Valid || !hasRule(res.Issues, "workflow.reachable") {
		t.Fatalf("expected workflow.reachable issue, got %+v", res.Issues)
	}
	res = ValidateDraft(wf, ValidateOptions{AllowUnreachable: true})
	if !res.Valid {
		t.Fatalf("expected AllowUnreachable to pass, got %+v", res.Issues)
	}
}

func TestValidateDraftBranchLabelsAndPredicates(t *testing.T) {
	wf := validWorkflowDraft()
	wf.Edges = append(wf.Edges,
		Edge{ID: "dup", Kind: EdgeBranch, From: "decide", To: "report", Label: "ok"},
		Edge{ID: "empty", Kind: EdgeBranch, From: "decide", To: "report", Label: ""},
		Edge{ID: "badpred", Kind: EdgeBranch, From: "decide", To: "report", Label: "bad", Predicate: &Predicate{Field: "", Op: PredicateOp("regex")}},
	)
	res := ValidateDraft(wf, ValidateOptions{})
	for _, rule := range []string{"edge.branch_unique", "edge.branch_label", "edge.predicate"} {
		if !hasRule(res.Issues, rule) {
			t.Fatalf("missing expected rule %q in %+v", rule, res.Issues)
		}
	}
}

func TestValidateDraftDependencyCycleReportsPath(t *testing.T) {
	d := validKnowledgeDraft()
	d.Dependencies = []Dependency{{ID: "d1", TargetSkill: "skill-b", Kind: DepDependsOn}}
	lookup := func(name string) []Dependency {
		if name == "skill-b" {
			return []Dependency{{ID: "d2", TargetSkill: "pg-locks", Kind: DepDependsOn}}
		}
		return nil
	}
	res := ValidateDraft(d, ValidateOptions{DepLookup: lookup})
	if res.Valid || !hasRule(res.Issues, "dependency.cycle") {
		t.Fatalf("expected dependency.cycle, got %+v", res.Issues)
	}
	if !strings.Contains(res.Issues[0].Message, "pg-locks -> skill-b -> pg-locks") {
		t.Fatalf("expected cycle path in message, got %q", res.Issues[0].Message)
	}
}

func TestValidateDraftSubskillAndResourceRefs(t *testing.T) {
	wf := validWorkflowDraft()
	wf.Nodes[0].Scripts = []string{"missing-script"}
	wf.Nodes = append(wf.Nodes, Node{ID: "sub", Kind: NodeSubskill, SubskillRef: "no-such-dep"})
	wf.Edges = append(wf.Edges, Edge{ID: "esub", Kind: EdgeNext, From: "report", To: "sub"})

	res := ValidateDraft(wf, ValidateOptions{})
	for _, rule := range []string{"node.resource_ref", "node.subskill_ref"} {
		if !hasRule(res.Issues, rule) {
			t.Fatalf("missing expected rule %q in %+v", rule, res.Issues)
		}
	}
}

func hasRule(issues []ValidationIssue, rule string) bool {
	for _, issue := range issues {
		if issue.Rule == rule {
			return true
		}
	}
	return false
}
