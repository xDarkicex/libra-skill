package model

import "testing"

// FuzzEdgeKind checks that an edge kind behaves consistently for any name.
//
// The fuzzer spends its time on names nobody would type, which is where a
// table-driven test never goes.
func FuzzEdgeKind(f *testing.F) {
	f.Add("next")
	f.Add("branch")
	f.Add("on_failure")
	f.Add("reference")
	f.Add("nonsense")
	f.Add("")

	f.Fuzz(func(t *testing.T, name string) {
		kind := EdgeKind(name)
		controlFlow := kind == EdgeNext || kind == EdgeBranch || kind == EdgeOnFailure
		if kind.AdvancesCursor() != controlFlow {
			t.Fatalf("%q advances the cursor: %v, want %v", name, kind.AdvancesCursor(), controlFlow)
		}
		if kind.Valid() != edgeKinds[kind] {
			t.Fatalf("%q is valid: %v, want %v", name, kind.Valid(), edgeKinds[kind])
		}
		if kind.String() != name {
			t.Fatalf("string form = %q, want %q", kind.String(), name)
		}
	})
}

// FuzzKindValidity checks that the kinds stay closed sets.
func FuzzKindValidity(f *testing.F) {
	f.Add("workflow", "draft", "read_only", "step", "depends_on")
	f.Add("", "", "", "", "")
	f.Add("hybrid", "archived", "autonomous", "subskill", "invokes")

	f.Fuzz(func(t *testing.T, skillKind, state, mode, nodeKind, dependency string) {
		checkStringForm(t, SkillKind(skillKind).Valid(), SkillKind(skillKind).String(), skillKind)
		checkStringForm(t, SkillState(state).Valid(), SkillState(state).String(), state)
		checkStringForm(t, ExecutionMode(mode).Valid(), ExecutionMode(mode).String(), mode)
		checkStringForm(t, NodeKind(nodeKind).Valid(), NodeKind(nodeKind).String(), nodeKind)
		checkStringForm(t, DependencyKind(dependency).Valid(), DependencyKind(dependency).String(), dependency)
	})
}

// checkStringForm checks that a kind's string form is the value it was
// built from.
func checkStringForm(t *testing.T, valid bool, form string, want string) {
	t.Helper()
	if valid && form != want {
		t.Fatalf("string form = %q, want %q", form, want)
	}
}
