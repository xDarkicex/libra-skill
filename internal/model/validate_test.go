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

func TestValidateDraftForkAndJoin(t *testing.T) {
	valid := &Draft{
		Version:   DraftVersion,
		EntryNode: "fanout",
		Skill: Skill{
			Name:        "parallel-skill",
			Kind:        SkillWorkflow,
			Description: "Parallel fan-out and join",
			Mode:        ModeReadOnly,
			MaxSteps:    10,
		},
		Nodes: []Node{
			{ID: "fanout", Kind: NodeFork, Title: "Fork"},
			{ID: "a", Kind: NodeStep, Title: "Branch A"},
			{ID: "b", Kind: NodeStep, Title: "Branch B"},
			{ID: "sync", Kind: NodeJoin, Title: "Join"},
		},
		Edges: []Edge{
			{ID: "e1", From: "fanout", To: "a", Kind: EdgeNext},
			{ID: "e2", From: "fanout", To: "b", Kind: EdgeNext},
			{ID: "e3", From: "a", To: "sync", Kind: EdgeNext},
			{ID: "e4", From: "b", To: "sync", Kind: EdgeNext},
		},
	}
	if res := ValidateDraft(valid, ValidateOptions{ExpectedName: "parallel-skill"}); !res.Valid {
		t.Fatalf("expected valid fork/join draft, got issues: %+v", res.Issues)
	}

	// Fork with only 1 outgoing next edge and join with only 1 incoming edge must fail.
	bad := &Draft{
		Version:   DraftVersion,
		EntryNode: "fanout",
		Skill: Skill{
			Name:        "bad-parallel",
			Kind:        SkillWorkflow,
			Description: "Invalid fork/join",
			Mode:        ModeReadOnly,
			MaxSteps:    10,
		},
		Nodes: []Node{
			{ID: "fanout", Kind: NodeFork, Title: "Fork"},
			{ID: "sync", Kind: NodeJoin, Title: "Join"},
		},
		Edges: []Edge{
			{ID: "e1", From: "fanout", To: "sync", Kind: EdgeNext},
		},
	}
	res := ValidateDraft(bad, ValidateOptions{ExpectedName: "bad-parallel"})
	if res.Valid {
		t.Fatal("expected invalid fork/join draft to fail validation")
	}
}

func TestValidateDraftRejectsMutuallyExclusiveJoin(t *testing.T) {
	// Conditional branch splitting into a and b that converge on a join would
	// deadlock because only one branch executes at runtime.
	exclusive := &Draft{
		Version:   DraftVersion,
		EntryNode: "decide",
		Skill: Skill{
			Name:        "bad-branch-join",
			Kind:        SkillWorkflow,
			Description: "Mutually exclusive branch into join",
			Mode:        ModeReadOnly,
			MaxSteps:    10,
		},
		Nodes: []Node{
			{ID: "decide", Kind: NodeBranch, Title: "Decide"},
			{ID: "a", Kind: NodeStep, Title: "A"},
			{ID: "b", Kind: NodeStep, Title: "B"},
			{ID: "sync", Kind: NodeJoin, Title: "Join"},
		},
		Edges: []Edge{
			{ID: "e1", From: "decide", To: "a", Kind: EdgeBranch, Label: "left"},
			{ID: "e2", From: "decide", To: "b", Kind: EdgeBranch, Label: "right"},
			{ID: "e3", From: "a", To: "sync", Kind: EdgeNext},
			{ID: "e4", From: "b", To: "sync", Kind: EdgeNext},
		},
	}
	res := ValidateDraft(exclusive, ValidateOptions{ExpectedName: "bad-branch-join"})
	if res.Valid {
		t.Fatal("expected mutually exclusive branch -> join to fail validation")
	}
	foundRule := false
	for _, iss := range res.Issues {
		if iss.Rule == "node.join_fork_match" {
			foundRule = true
		}
	}
	if !foundRule {
		t.Fatalf("expected node.join_fork_match issue, got %+v", res.Issues)
	}
}

func TestValidateDraftRejectsConditionalBranchIntoJoin(t *testing.T) {
	// Even with a common fork, a conditional branch edge directly into a join
	// can skip the join and deadlock the barrier.
	d := &Draft{
		Version:   DraftVersion,
		EntryNode: "fanout",
		Skill: Skill{
			Name:        "cond-join",
			Kind:        SkillWorkflow,
			Description: "Fork leg with conditional branch into join",
			Mode:        ModeReadOnly,
			MaxSteps:    10,
		},
		Nodes: []Node{
			{ID: "fanout", Kind: NodeFork, Title: "Fork"},
			{ID: "a", Kind: NodeBranch, Title: "Branch A"},
			{ID: "b", Kind: NodeStep, Title: "Step B"},
			{ID: "alt", Kind: NodeStep, Title: "Alt Exit"},
			{ID: "sync", Kind: NodeJoin, Title: "Join"},
		},
		Edges: []Edge{
			{ID: "e1", From: "fanout", To: "a", Kind: EdgeNext},
			{ID: "e2", From: "fanout", To: "b", Kind: EdgeNext},
			{ID: "e3", From: "a", To: "sync", Kind: EdgeBranch, Label: "go"},
			{ID: "e4", From: "a", To: "alt", Kind: EdgeBranch, Label: "skip"},
			{ID: "e5", From: "b", To: "sync", Kind: EdgeNext},
		},
	}
	res := ValidateDraft(d, ValidateOptions{ExpectedName: "cond-join"})
	if res.Valid {
		t.Fatal("expected conditional branch edge into join to fail validation")
	}
}

func TestValidateDraftCollectionNameAndDeterministicOrder(t *testing.T) {
	for _, bad := range []string{"", "Tasks", "p; delete from skills", "bad name", "1starts_digit"} {
		if ValidCollectionName(bad) {
			t.Fatalf("ValidCollectionName(%q) = true, want false", bad)
		}
	}
	if !ValidCollectionName("lock_rules_v2") {
		t.Fatal("ValidCollectionName(lock_rules_v2) = false, want true")
	}

	d := &Draft{
		Version:   DraftVersion,
		EntryNode: "n1",
		Skill: Skill{
			Name:        "det-order",
			Kind:        SkillWorkflow,
			Description: "Deterministic issue ordering",
			Mode:        ModeReadOnly,
			MaxSteps:    5,
		},
		Nodes: []Node{
			{ID: "n1", Kind: NodeStep, Title: "Entry"},
			{ID: "z_orphan", Kind: NodeStep, Title: "Z"},
			{ID: "a_orphan", Kind: NodeStep, Title: "A"},
		},
		Collections: []Collection{{
			Name: "p; drop table",
		}},
	}
	first := ValidateDraft(d, ValidateOptions{ExpectedName: "det-order"})
	for i := 0; i < 10; i++ {
		again := ValidateDraft(d, ValidateOptions{ExpectedName: "det-order"})
		if len(again.Issues) != len(first.Issues) {
			t.Fatalf("run %d issue count mismatch", i)
		}
		for j := range first.Issues {
			if again.Issues[j] != first.Issues[j] {
				t.Fatalf("nondeterministic validation issue order at %d: %+v vs %+v", j, again.Issues[j], first.Issues[j])
			}
		}
	}
}
