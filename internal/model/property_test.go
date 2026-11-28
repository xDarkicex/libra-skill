package model

import (
	"testing"
	"testing/quick"
)

// TestPropertyEdgeKindCursorMovement checks that exactly the three
// control-flow edges move a workflow cursor.
//
// The cursor is what a session advances along, so an edge that moves it
// when it should not, or fails to move it when it should, is a workflow
// that takes the wrong turn.
func TestPropertyEdgeKindCursorMovement(t *testing.T) {
	property := func(name string) bool {
		kind := EdgeKind(name)
		controlFlow := kind == EdgeNext || kind == EdgeBranch || kind == EdgeOnFailure
		return kind.AdvancesCursor() == controlFlow
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyEdgeKindValidity checks that an edge kind is valid exactly
// when it is one of the eight the specification names.
func TestPropertyEdgeKindValidity(t *testing.T) {
	known := map[EdgeKind]bool{
		EdgeNext: true, EdgeBranch: true, EdgeOnFailure: true,
		EdgeReference: true, EdgeUsesScript: true, EdgeUsesAsset: true,
		EdgeRequires: true, EdgeRelatedTo: true,
	}
	property := func(name string) bool {
		return EdgeKind(name).Valid() == known[EdgeKind(name)]
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyKindValidity checks that the other kinds are valid exactly
// when they are one of their defined values.
func TestPropertyKindValidity(t *testing.T) {
	property := func(skillKind string, state string, mode string, nodeKind string, dependency string) bool {
		skills := map[SkillKind]bool{SkillWorkflow: true, SkillKnowledge: true, SkillHybrid: true}
		states := map[SkillState]bool{StateDraft: true, StatePublished: true, StateArchived: true}
		modes := map[ExecutionMode]bool{
			ModeReadOnly: true, ModePlanFirst: true,
			ModeAutonomous: true, ModeRequiresHumanApproval: true,
		}
		nodes := map[NodeKind]bool{
			NodeStep: true, NodeKnowledge: true, NodeBranch: true,
			NodeCheckpoint: true, NodeSubskill: true, NodeFork: true, NodeJoin: true,
		}
		dependencies := map[DependencyKind]bool{
			DepDependsOn: true, DepOptional: true, DepExtends: true,
			DepInvokes: true, DepConflictsWith: true, DepSupersedes: true,
		}
		return SkillKind(skillKind).Valid() == skills[SkillKind(skillKind)] &&
			SkillState(state).Valid() == states[SkillState(state)] &&
			ExecutionMode(mode).Valid() == modes[ExecutionMode(mode)] &&
			NodeKind(nodeKind).Valid() == nodes[NodeKind(nodeKind)] &&
			DependencyKind(dependency).Valid() == dependencies[DependencyKind(dependency)]
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyStringRoundTrips checks that a kind's string form is the value
// it was built from.
func TestPropertyStringRoundTrips(t *testing.T) {
	property := func(name string) bool {
		return EdgeKind(name).String() == name &&
			SkillKind(name).String() == name &&
			SkillState(name).String() == name &&
			ExecutionMode(name).String() == name &&
			NodeKind(name).String() == name &&
			DependencyKind(name).String() == name &&
			ResourceKind(name).String() == name &&
			CleanupActionType(name).String() == name
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyPredicateOperatorValidity checks that the branch predicate set
// stays closed.
func TestPropertyPredicateOperatorValidity(t *testing.T) {
	allowed := map[PredicateOp]bool{
		PredicateEq: true, PredicateNe: true, PredicateGt: true, PredicateGte: true,
		PredicateLt: true, PredicateLte: true, PredicateIn: true, PredicateExists: true,
	}
	property := func(name string) bool {
		return PredicateOp(name).Valid() == allowed[PredicateOp(name)]
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}
