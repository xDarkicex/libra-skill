package model

import "testing"

func TestSkillKindValid(t *testing.T) {
	cases := []struct {
		kind SkillKind
		want bool
	}{
		{kind: SkillWorkflow, want: true},
		{kind: SkillKnowledge, want: true},
		{kind: SkillHybrid, want: true},
		{kind: SkillKind(""), want: false},
		{kind: SkillKind("Workflow"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSkillStateValid(t *testing.T) {
	cases := []struct {
		state SkillState
		want  bool
	}{
		{state: StateDraft, want: true},
		{state: StatePublished, want: true},
		{state: StateArchived, want: true},
		{state: SkillState("retired"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.state), func(t *testing.T) {
			if got := tc.state.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExecutionModeValid(t *testing.T) {
	cases := []struct {
		mode ExecutionMode
		want bool
	}{
		{mode: ModeReadOnly, want: true},
		{mode: ModePlanFirst, want: true},
		{mode: ModeAutonomous, want: true},
		{mode: ModeRequiresHumanApproval, want: true},
		{mode: ExecutionMode("yolo"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.mode), func(t *testing.T) {
			if got := tc.mode.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNodeKindValid(t *testing.T) {
	cases := []struct {
		kind NodeKind
		want bool
	}{
		{kind: NodeStep, want: true},
		{kind: NodeKnowledge, want: true},
		{kind: NodeBranch, want: true},
		{kind: NodeCheckpoint, want: true},
		{kind: NodeSubskill, want: true},
		{kind: NodeFork, want: true},
		{kind: NodeJoin, want: true},
		{kind: NodeKind("terminal"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEdgeKindValid(t *testing.T) {
	cases := []struct {
		kind EdgeKind
		want bool
	}{
		{kind: EdgeNext, want: true},
		{kind: EdgeBranch, want: true},
		{kind: EdgeOnFailure, want: true},
		{kind: EdgeReference, want: true},
		{kind: EdgeUsesScript, want: true},
		{kind: EdgeUsesAsset, want: true},
		{kind: EdgeRequires, want: true},
		{kind: EdgeRelatedTo, want: true},
		{kind: EdgeKind("subskill"), want: false},
		{kind: EdgeKind("checkpoint"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEdgeKindAdvancesCursor(t *testing.T) {
	controlFlow := []EdgeKind{EdgeNext, EdgeBranch, EdgeOnFailure}
	for _, kind := range controlFlow {
		if !kind.AdvancesCursor() {
			t.Fatalf("%q must advance the cursor", kind)
		}
	}
	knowledge := []EdgeKind{EdgeReference, EdgeUsesScript, EdgeUsesAsset, EdgeRequires, EdgeRelatedTo}
	for _, kind := range knowledge {
		if kind.AdvancesCursor() {
			t.Fatalf("%q must not advance the cursor", kind)
		}
	}
}

func TestDependencyKindValid(t *testing.T) {
	cases := []struct {
		kind DependencyKind
		want bool
	}{
		{kind: DepDependsOn, want: true},
		{kind: DepOptional, want: true},
		{kind: DepExtends, want: true},
		{kind: DepInvokes, want: true},
		{kind: DepConflictsWith, want: true},
		{kind: DepSupersedes, want: true},
		{kind: DependencyKind("requires"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCleanupActionTypeValid(t *testing.T) {
	cases := []struct {
		action CleanupActionType
		want   bool
	}{
		{action: CleanupRemoveSessionScratch, want: true},
		{action: CleanupReleaseSessionResource, want: true},
		{action: CleanupActionType("rm -rf"), want: false},
	}
	for _, tc := range cases {
		t.Run(string(tc.action), func(t *testing.T) {
			if got := tc.action.Valid(); got != tc.want {
				t.Fatalf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}
