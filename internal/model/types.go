// Package model holds libra-skill's domain types.
//
// The types here are the vocabulary the rest of the code speaks: what a skill
// is, what a node is, what an edge means, and which edges move a workflow
// cursor. They carry no behaviour that belongs to storage or to the CLI.
package model

// SkillKind is the shape of a skill package.
type SkillKind string

// The skill kinds.
const (
	// SkillWorkflow is a package that is only a procedure.
	SkillWorkflow SkillKind = "workflow"
	// SkillKnowledge is a package that is only declarative knowledge.
	SkillKnowledge SkillKind = "knowledge"
	// SkillHybrid is a package that carries both.
	SkillHybrid SkillKind = "hybrid"
)

// Valid reports whether the kind is one of the three defined kinds.
func (k SkillKind) Valid() bool {
	switch k {
	case SkillWorkflow, SkillKnowledge, SkillHybrid:
		return true
	}
	return false
}

// String returns the kind as it is stored.
func (k SkillKind) String() string { return string(k) }

// SkillState is the lifecycle state of a skill.
type SkillState string

// The skill states.
const (
	// StateDraft is staged but never published.
	StateDraft SkillState = "draft"
	// StatePublished is committed to the skill database.
	StatePublished SkillState = "published"
	// StateArchived is published but withdrawn from the registry.
	StateArchived SkillState = "archived"
)

// Valid reports whether the state is one of the three defined states.
func (s SkillState) Valid() bool {
	switch s {
	case StateDraft, StatePublished, StateArchived:
		return true
	}
	return false
}

// String returns the state as it is stored.
func (s SkillState) String() string { return string(s) }

// ExecutionMode is the authority contract a skill declares for the host
// agent while it is active.
type ExecutionMode string

// The execution modes.
const (
	// ModeReadOnly forbids writes.
	ModeReadOnly ExecutionMode = "read_only"
	// ModePlanFirst requires a plan before any action.
	ModePlanFirst ExecutionMode = "plan_first"
	// ModeAutonomous lets the agent act without further approval.
	ModeAutonomous ExecutionMode = "autonomous"
	// ModeRequiresHumanApproval requires a human to approve each step.
	ModeRequiresHumanApproval ExecutionMode = "requires_human_approval"
)

// Valid reports whether the mode is one of the four defined modes.
func (m ExecutionMode) Valid() bool {
	switch m {
	case ModeReadOnly, ModePlanFirst, ModeAutonomous, ModeRequiresHumanApproval:
		return true
	}
	return false
}

// String returns the mode as it is stored.
func (m ExecutionMode) String() string { return string(m) }

// TriggerSpec is the routing predicate set of a skill.
type TriggerSpec struct {
	Regex     []string `json:"regex"`
	Glob      []string `json:"glob"`
	Always    bool     `json:"always"`
	Exclusive bool     `json:"exclusive"`
}

// CleanupActionType is a typed, idempotent cleanup operation.
type CleanupActionType string

// The cleanup action types.
const (
	// CleanupRemoveSessionScratch removes a session's scratch directory.
	CleanupRemoveSessionScratch CleanupActionType = "remove_session_scratch"
	// CleanupReleaseSessionResource releases a resource a session held.
	CleanupReleaseSessionResource CleanupActionType = "release_session_resource"
)

// Valid reports whether the cleanup action is one of the defined actions.
func (c CleanupActionType) Valid() bool {
	switch c {
	case CleanupRemoveSessionScratch, CleanupReleaseSessionResource:
		return true
	}
	return false
}

// String returns the cleanup action as it is stored.
func (c CleanupActionType) String() string { return string(c) }

// CleanupAction is one typed cleanup operation in a skill's cleanup policy.
type CleanupAction struct {
	Type   CleanupActionType `json:"type"`
	Target string            `json:"target,omitempty"`
}

// JSONSchema is a JSON Schema document.
//
// It is kept as an opaque document: libra-skill validates schemas, it does
// not interpret them into a type system.
type JSONSchema map[string]any

// Skill is the authoritative package record.
type Skill struct {
	// Identity and routing.
	SkillID     string      `json:"skill_id"`
	DBID        string      `json:"db_id"`
	Name        string      `json:"name"`
	DisplayName string      `json:"display_name"`
	Kind        SkillKind   `json:"kind"`
	State       SkillState  `json:"state"`
	Description string      `json:"description"`
	Triggers    TriggerSpec `json:"triggers"`
	Version     string      `json:"version"`
	Revision    int64       `json:"revision"`

	// PublishedLSN is the LSN of the publication Revision names.
	PublishedLSN uint64 `json:"published_lsn,omitempty"`
	// ContentHash is the hash of the published package's content.
	ContentHash string `json:"content_hash,omitempty"`
	// PublishedAt is when the revision was published.
	PublishedAt string `json:"published_at,omitempty"`

	// Behavioural and structural contracts.
	OutputSchema  *JSONSchema     `json:"output_schema,omitempty"`
	RequiredTools []string        `json:"required_tools,omitempty"`
	Mode          ExecutionMode   `json:"mode"`
	MaxSteps      int             `json:"max_steps"`
	EntryNode     string          `json:"entry_node,omitempty"`
	CleanupPolicy []CleanupAction `json:"cleanup_policy,omitempty"`
}

// Node is one node of a skill's graph.
//
// The field names are the names of the `nodes` collection's metadata fields
// (SPEC.md §3.4), so a node reads the same in a draft, in the database, and
// in an export.
type Node struct {
	ID           string        `json:"id"`
	Kind         NodeKind      `json:"kind"`
	Title        string        `json:"title"`
	Instructions string        `json:"instructions"`
	Tools        []string      `json:"tools"`
	Scripts      []string      `json:"scripts"`
	References   []string      `json:"references"`
	Assets       []string      `json:"assets"`
	Fewshot      []Example     `json:"fewshot"`
	InputSchema  *JSONSchema   `json:"input_schema"`
	OutputSchema *JSONSchema   `json:"output_schema"`
	Mode         ExecutionMode `json:"mode,omitempty"`
	MaxSteps     int           `json:"max_steps,omitempty"`
	SubskillRef  string        `json:"subskill_ref,omitempty"`
	Revision     int64         `json:"revision"`
	CreatedAt    string        `json:"created_at"`
	UpdatedAt    string        `json:"updated_at"`
}

// Example is one few-shot example attached to a node.
type Example struct {
	Input  any    `json:"input"`
	Output any    `json:"output"`
	Notes  string `json:"notes,omitempty"`
}

// PredicateOp is a branch predicate operator.
type PredicateOp string

// The branch predicate operators SPEC.md allows (§7.2).
const (
	// PredicateEq tests equality.
	PredicateEq PredicateOp = "eq"
	// PredicateNe tests inequality.
	PredicateNe PredicateOp = "ne"
	// PredicateGt tests greater-than.
	PredicateGt PredicateOp = "gt"
	// PredicateGte tests greater-than-or-equal.
	PredicateGte PredicateOp = "gte"
	// PredicateLt tests less-than.
	PredicateLt PredicateOp = "lt"
	// PredicateLte tests less-than-or-equal.
	PredicateLte PredicateOp = "lte"
	// PredicateIn tests membership.
	PredicateIn PredicateOp = "in"
	// PredicateExists tests presence.
	PredicateExists PredicateOp = "exists"
)

// Valid reports whether the operator is one of the allowed ones.
func (o PredicateOp) Valid() bool {
	switch o {
	case PredicateEq, PredicateNe, PredicateGt, PredicateGte,
		PredicateLt, PredicateLte, PredicateIn, PredicateExists:
		return true
	}
	return false
}

// String returns the operator as it is stored.
func (o PredicateOp) String() string { return string(o) }

// Predicate is a bounded branch condition.
//
// The v1 predicate set is closed: a field, an operator, and a value. There is
// no expression language.
type Predicate struct {
	Field string      `json:"field"`
	Op    PredicateOp `json:"op"`
	Value any         `json:"value,omitempty"`
}

// Edge is one edge of a skill's graph.
type Edge struct {
	ID         string         `json:"id"`
	Kind       EdgeKind       `json:"kind"`
	From       string         `json:"from"`
	To         string         `json:"to"`
	Label      string         `json:"label,omitempty"`
	Predicate  *Predicate     `json:"predicate,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

// Dependency is one cross-skill relationship.
//
// The field names are the names of the `dependencies` collection's metadata
// fields (SPEC.md §3.4).
type Dependency struct {
	ID                string         `json:"id"`
	TargetSkill       string         `json:"target_skill"`
	TargetSkillID     string         `json:"target_skill_id,omitempty"`
	Kind              DependencyKind `json:"kind"`
	VersionConstraint string         `json:"version_constraint,omitempty"`
	InputSchema       *JSONSchema    `json:"input_schema"`
	OutputSchema      *JSONSchema    `json:"output_schema"`
}

// ResourceKind is the kind of a typed resource.
type ResourceKind string

// The resource kinds.
const (
	// ResourceScript is a helper script.
	ResourceScript ResourceKind = "script"
	// ResourceReference is a reference document.
	ResourceReference ResourceKind = "reference"
	// ResourceAsset is a template or a fixture.
	ResourceAsset ResourceKind = "asset"
)

// Valid reports whether the resource kind is one of the three defined kinds.
func (k ResourceKind) Valid() bool {
	switch k {
	case ResourceScript, ResourceReference, ResourceAsset:
		return true
	}
	return false
}

// String returns the resource kind as it is stored.
func (k ResourceKind) String() string { return string(k) }

// Resource is one typed resource of a skill.
//
// The field names are the names of the `resources` collection's metadata
// fields (SPEC.md §3.4). SHA256 is the hash of the immutable bytes in the
// object store; the working file a human edits is not part of the record.
type Resource struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Kind        ResourceKind `json:"kind"`
	Description string       `json:"description"`
	MediaType   string       `json:"media_type"`
	Size        int64        `json:"size"`
	SHA256      string       `json:"sha256"`
	Tags        []string     `json:"tags"`
	Indexed     bool         `json:"indexed"`
	ReadOnly    bool         `json:"read_only"`
	TimeoutMS   int          `json:"timeout_ms"`
}

// CollectionField is one field of a user-defined collection's schema.
type CollectionField struct {
	Type    string `json:"type"`
	Indexed bool   `json:"indexed,omitempty"`
}

// CollectionSchema is the schema of a user-defined collection.
type CollectionSchema struct {
	Fields map[string]CollectionField `json:"fields"`
}

// Collection is a user-defined relational knowledge collection.
//
// A collection is metadata only: it holds rows, not vectors, and it is
// stored as the `user_<name>` collection of the skill's database.
type Collection struct {
	Name    string           `json:"name"`
	Schema  CollectionSchema `json:"schema"`
	Records []map[string]any `json:"records"`
}

// NodeKind is the kind of a node in a skill's DAG.
type NodeKind string

// The node kinds.
const (
	// NodeStep is a unit of procedural work.
	NodeStep NodeKind = "step"
	// NodeKnowledge is a declarative knowledge unit.
	NodeKnowledge NodeKind = "knowledge"
	// NodeBranch is a conditional fork.
	NodeBranch NodeKind = "branch"
	// NodeCheckpoint is a step-budget or human-escalation gate.
	NodeCheckpoint NodeKind = "checkpoint"
	// NodeSubskill delegates to a declared invokes dependency.
	NodeSubskill NodeKind = "subskill"
	// NodeFork fans out concurrently to all outgoing next edges.
	NodeFork NodeKind = "fork"
	// NodeJoin synchronizes all incoming control-flow predecessors before advancing.
	NodeJoin NodeKind = "join"
)

// Valid reports whether the node kind is one of the defined node kinds.
func (k NodeKind) Valid() bool {
	switch k {
	case NodeStep, NodeKnowledge, NodeBranch, NodeCheckpoint, NodeSubskill, NodeFork, NodeJoin:
		return true
	}
	return false
}

// String returns the node kind as it is stored.
func (k NodeKind) String() string { return string(k) }

// EdgeKind is the kind of an edge in a skill's DAG.
type EdgeKind string

// The eight edge kinds. SPEC.md fixes this set (§3.5).
const (
	// EdgeNext is an unconditional control-flow transition.
	EdgeNext EdgeKind = "next"
	// EdgeBranch is a conditional control-flow transition.
	EdgeBranch EdgeKind = "branch"
	// EdgeOnFailure is an error-recovery control-flow transition.
	EdgeOnFailure EdgeKind = "on_failure"
	// EdgeReference attaches a knowledge node or a reference.
	EdgeReference EdgeKind = "reference"
	// EdgeUsesScript binds a declared helper script.
	EdgeUsesScript EdgeKind = "uses_script"
	// EdgeUsesAsset binds a template or a fixture.
	EdgeUsesAsset EdgeKind = "uses_asset"
	// EdgeRequires is a prerequisite knowledge edge.
	EdgeRequires EdgeKind = "requires"
	// EdgeRelatedTo is a knowledge association.
	EdgeRelatedTo EdgeKind = "related_to"
)

// edgeKinds is the set of defined edge kinds.
var edgeKinds = map[EdgeKind]bool{
	EdgeNext:       true,
	EdgeBranch:     true,
	EdgeOnFailure:  true,
	EdgeReference:  true,
	EdgeUsesScript: true,
	EdgeUsesAsset:  true,
	EdgeRequires:   true,
	EdgeRelatedTo:  true,
}

// Valid reports whether the edge kind is one of the eight defined kinds.
func (k EdgeKind) Valid() bool { return edgeKinds[k] }

// AdvancesCursor reports whether an edge of this kind moves the workflow
// cursor. Only control-flow edges do.
func (k EdgeKind) AdvancesCursor() bool {
	switch k {
	case EdgeNext, EdgeBranch, EdgeOnFailure:
		return true
	}
	return false
}

// String returns the edge kind as it is stored.
func (k EdgeKind) String() string { return string(k) }

// DependencyKind is the kind of a cross-skill relationship.
type DependencyKind string

// The dependency kinds.
const (
	// DepDependsOn is a required dependency.
	DepDependsOn DependencyKind = "depends_on"
	// DepOptional is a dependency that may be unresolved.
	DepOptional DependencyKind = "optional"
	// DepExtends is a dependency that adds to this skill.
	DepExtends DependencyKind = "extends"
	// DepInvokes is a dependency this skill delegates to.
	DepInvokes DependencyKind = "invokes"
	// DepConflictsWith is a dependency this skill must not run beside.
	DepConflictsWith DependencyKind = "conflicts_with"
	// DepSupersedes is a dependency this skill replaces.
	DepSupersedes DependencyKind = "supersedes"
)

// Valid reports whether the dependency kind is one of the six defined kinds.
func (k DependencyKind) Valid() bool {
	switch k {
	case DepDependsOn, DepOptional, DepExtends, DepInvokes, DepConflictsWith, DepSupersedes:
		return true
	}
	return false
}

// String returns the dependency kind as it is stored.
func (k DependencyKind) String() string { return string(k) }
