package model

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var collectionNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidateOptions controls optional external checks during draft validation.
type ValidateOptions struct {
	// ExpectedName, when non-empty, requires draft.Skill.Name to match it.
	ExpectedName string
	// AllowUnreachable permits control-flow nodes unreachable from the entry node.
	AllowUnreachable bool
	// DepLookup resolves a target skill's declared dependencies for cycle checks.
	DepLookup func(skillName string) []Dependency
	// ResourceExists verifies that a declared resource's working file or object exists.
	ResourceExists func(res DraftResource) bool
}

// ValidationIssue is one rule violation reported by ValidateDraft.
type ValidationIssue struct {
	Rule     string `json:"rule"`
	EntityID string `json:"entity_id,omitempty"`
	Message  string `json:"message"`
}

// ValidationResult is the outcome of validating a skill draft (§7.3).
type ValidationResult struct {
	Valid     bool              `json:"valid"`
	EntryNode string            `json:"entry_node,omitempty"`
	Issues    []ValidationIssue `json:"issues"`
}

// ValidateDraft checks every rule of SPEC.md §7.3 against draft.
func ValidateDraft(draft *Draft, opts ValidateOptions) ValidationResult {
	res := ValidationResult{Issues: []ValidationIssue{}}
	if draft == nil {
		res.Issues = append(res.Issues, ValidationIssue{Rule: "package", Message: "draft is nil"})
		return res
	}
	validatePackageMeta(draft, opts, &res.Issues)
	nodeSet := collectNodeIDs(draft, &res.Issues)
	resByID, resByName := collectResourceKeys(draft, &res.Issues)
	invokesSet := collectDependencyIDs(draft, &res.Issues)
	collectEdgeIDs(draft, &res.Issues)
	validateNodes(draft, resByID, resByName, invokesSet, &res.Issues)
	validateEdges(draft, nodeSet, &res.Issues)
	res.EntryNode = validateControlFlow(draft, opts, nodeSet, &res.Issues)
	validateResources(draft, opts, &res.Issues)
	validateCollections(draft, &res.Issues)
	validateDependencyCycles(draft, opts, &res.Issues)
	res.Valid = len(res.Issues) == 0
	return res
}

func validatePackageMeta(d *Draft, opts ValidateOptions, issues *[]ValidationIssue) {
	s := d.Skill
	validateSkillName(s.Name, opts.ExpectedName, issues)
	if !s.Kind.Valid() {
		*issues = append(*issues, ValidationIssue{Rule: "package.kind", EntityID: s.Name, Message: fmt.Sprintf("invalid skill kind %q", s.Kind)})
	}
	if strings.TrimSpace(s.Description) == "" {
		*issues = append(*issues, ValidationIssue{Rule: "package.description", EntityID: s.Name, Message: "skill description is required"})
	}
	if s.Mode != "" && !s.Mode.Valid() {
		*issues = append(*issues, ValidationIssue{Rule: "package.mode", EntityID: s.Name, Message: fmt.Sprintf("invalid execution mode %q", s.Mode)})
	}
	if isWorkflowBearing(s.Kind) && s.MaxSteps <= 0 {
		*issues = append(*issues, ValidationIssue{Rule: "package.max_steps", EntityID: s.Name, Message: "max_steps must be positive for workflow and hybrid skills"})
	}
	validateCleanupPolicy(s.CleanupPolicy, s.Name, issues)
	validateSchema(s.OutputSchema, "package.output_schema", s.Name, issues)
}

func validateSkillName(name string, expected string, issues *[]ValidationIssue) {
	if !validDraftSkillName(name) {
		*issues = append(*issues, ValidationIssue{
			Rule:     "package.name",
			EntityID: name,
			Message:  fmt.Sprintf("invalid skill name %q: must be a safe single-segment identifier", name),
		})
		return
	}
	if expected != "" && name != expected {
		*issues = append(*issues, ValidationIssue{
			Rule:     "package.name",
			EntityID: name,
			Message:  fmt.Sprintf("draft skill name %q does not match skill directory %q", name, expected),
		})
	}
}

func validDraftSkillName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isSkillNameByte(name[i]) {
			return false
		}
	}
	return true
}

func isSkillNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.'
}

func isWorkflowBearing(k SkillKind) bool {
	return k == SkillWorkflow || k == SkillHybrid
}

func validateCleanupPolicy(actions []CleanupAction, skillName string, issues *[]ValidationIssue) {
	for _, a := range actions {
		if !a.Type.Valid() {
			*issues = append(*issues, ValidationIssue{
				Rule:     "package.cleanup_policy",
				EntityID: skillName,
				Message:  fmt.Sprintf("invalid cleanup action type %q", a.Type),
			})
		}
	}
}

func validateSchema(schema *JSONSchema, rule string, entityID string, issues *[]ValidationIssue) {
	if schema == nil {
		return
	}
	if t, ok := (*schema)["type"]; ok {
		if _, isStr := t.(string); !isStr {
			*issues = append(*issues, ValidationIssue{Rule: rule, EntityID: entityID, Message: "schema type must be a string"})
		}
	}
}

func collectNodeIDs(d *Draft, issues *[]ValidationIssue) map[string]Node {
	seen := make(map[string]Node, len(d.Nodes))
	for _, n := range d.Nodes {
		if strings.TrimSpace(n.ID) == "" {
			*issues = append(*issues, ValidationIssue{Rule: "node.id", Message: "node id is required"})
			continue
		}
		if _, dup := seen[n.ID]; dup {
			*issues = append(*issues, ValidationIssue{Rule: "node.unique", EntityID: n.ID, Message: "duplicate node id"})
			continue
		}
		seen[n.ID] = n
	}
	return seen
}

func collectResourceKeys(d *Draft, issues *[]ValidationIssue) (map[string]DraftResource, map[string]DraftResource) {
	byID := make(map[string]DraftResource, len(d.Resources))
	byName := make(map[string]DraftResource, len(d.Resources))
	for _, r := range d.Resources {
		if strings.TrimSpace(r.ID) == "" {
			*issues = append(*issues, ValidationIssue{Rule: "resource.id", Message: "resource id is required"})
			continue
		}
		if _, dup := byID[r.ID]; dup {
			*issues = append(*issues, ValidationIssue{Rule: "resource.unique", EntityID: r.ID, Message: "duplicate resource id"})
			continue
		}
		byID[r.ID] = r
		if r.Name != "" {
			byName[r.Name] = r
		}
	}
	return byID, byName
}

func collectDependencyIDs(d *Draft, issues *[]ValidationIssue) map[string]Dependency {
	seen := make(map[string]Dependency, len(d.Dependencies))
	for _, dep := range d.Dependencies {
		if strings.TrimSpace(dep.ID) == "" {
			*issues = append(*issues, ValidationIssue{Rule: "dependency.id", Message: "dependency id is required"})
			continue
		}
		if _, dup := seen[dep.ID]; dup {
			*issues = append(*issues, ValidationIssue{Rule: "dependency.unique", EntityID: dep.ID, Message: "duplicate dependency id"})
			continue
		}
		if !dep.Kind.Valid() {
			*issues = append(*issues, ValidationIssue{Rule: "dependency.kind", EntityID: dep.ID, Message: fmt.Sprintf("invalid dependency kind %q", dep.Kind)})
		}
		if strings.TrimSpace(dep.TargetSkill) == "" {
			*issues = append(*issues, ValidationIssue{Rule: "dependency.target", EntityID: dep.ID, Message: "dependency target_skill is required"})
		}
		seen[dep.ID] = dep
	}
	return seen
}

func collectEdgeIDs(d *Draft, issues *[]ValidationIssue) {
	seen := make(map[string]bool, len(d.Edges))
	for _, e := range d.Edges {
		if e.ID == "" {
			continue
		}
		if seen[e.ID] {
			*issues = append(*issues, ValidationIssue{Rule: "edge.unique", EntityID: e.ID, Message: "duplicate edge id"})
		}
		seen[e.ID] = true
	}
}

func validateNodes(d *Draft, resByID map[string]DraftResource, resByName map[string]DraftResource, deps map[string]Dependency, issues *[]ValidationIssue) {
	for _, n := range d.Nodes {
		if !n.Kind.Valid() {
			*issues = append(*issues, ValidationIssue{Rule: "node.kind", EntityID: n.ID, Message: fmt.Sprintf("invalid node kind %q", n.Kind)})
		}
		if n.Mode != "" && !n.Mode.Valid() {
			*issues = append(*issues, ValidationIssue{Rule: "node.mode", EntityID: n.ID, Message: fmt.Sprintf("invalid node mode %q", n.Mode)})
		}
		validateSubskillRef(n, deps, issues)
		validateNodeResourceRefs(n.ID, "script", n.Scripts, resByID, resByName, issues)
		validateNodeResourceRefs(n.ID, "reference", n.References, resByID, resByName, issues)
		validateNodeResourceRefs(n.ID, "asset", n.Assets, resByID, resByName, issues)
		validateSchema(n.InputSchema, "node.input_schema", n.ID, issues)
		validateSchema(n.OutputSchema, "node.output_schema", n.ID, issues)
	}
}

func validateSubskillRef(n Node, deps map[string]Dependency, issues *[]ValidationIssue) {
	if n.Kind != NodeSubskill {
		return
	}
	dep, ok := deps[n.SubskillRef]
	if !ok || dep.Kind != DepInvokes {
		*issues = append(*issues, ValidationIssue{
			Rule:     "node.subskill_ref",
			EntityID: n.ID,
			Message:  fmt.Sprintf("subskill node %q must reference a declared invokes dependency", n.ID),
		})
	}
}

func validateNodeResourceRefs(nodeID string, kind string, refs []string, byID map[string]DraftResource, byName map[string]DraftResource, issues *[]ValidationIssue) {
	for _, ref := range refs {
		if _, ok := byID[ref]; ok {
			continue
		}
		if _, ok := byName[ref]; ok {
			continue
		}
		*issues = append(*issues, ValidationIssue{
			Rule:     "node.resource_ref",
			EntityID: nodeID,
			Message:  fmt.Sprintf("undeclared %s resource %q", kind, ref),
		})
	}
}

func validateEdges(d *Draft, nodes map[string]Node, issues *[]ValidationIssue) {
	branchLabels := map[string]map[string]bool{}
	for _, e := range d.Edges {
		if !e.Kind.Valid() {
			*issues = append(*issues, ValidationIssue{Rule: "edge.kind", EntityID: e.ID, Message: fmt.Sprintf("invalid edge kind %q", e.Kind)})
		}
		if _, ok := nodes[e.From]; !ok {
			*issues = append(*issues, ValidationIssue{Rule: "edge.from", EntityID: e.ID, Message: fmt.Sprintf("unknown source node %q", e.From)})
		}
		if _, ok := nodes[e.To]; !ok {
			*issues = append(*issues, ValidationIssue{Rule: "edge.to", EntityID: e.ID, Message: fmt.Sprintf("unknown target node %q", e.To)})
		}
		validateBranchEdge(e, branchLabels, issues)
	}
}

func validateBranchEdge(e Edge, seen map[string]map[string]bool, issues *[]ValidationIssue) {
	if e.Kind != EdgeBranch {
		return
	}
	if strings.TrimSpace(e.Label) == "" {
		*issues = append(*issues, ValidationIssue{Rule: "edge.branch_label", EntityID: e.ID, Message: "branch edge requires a non-empty label"})
		return
	}
	if seen[e.From] == nil {
		seen[e.From] = map[string]bool{}
	}
	if seen[e.From][e.Label] {
		*issues = append(*issues, ValidationIssue{Rule: "edge.branch_unique", EntityID: e.ID, Message: fmt.Sprintf("duplicate branch label %q on node %q", e.Label, e.From)})
	}
	seen[e.From][e.Label] = true
	if e.Predicate != nil {
		validatePredicate(e.ID, e.Predicate, issues)
	}
}

func validatePredicate(edgeID string, p *Predicate, issues *[]ValidationIssue) {
	if strings.TrimSpace(p.Field) == "" {
		*issues = append(*issues, ValidationIssue{Rule: "edge.predicate", EntityID: edgeID, Message: "branch predicate field is required"})
	}
	if !p.Op.Valid() {
		*issues = append(*issues, ValidationIssue{Rule: "edge.predicate", EntityID: edgeID, Message: fmt.Sprintf("invalid predicate operator %q", p.Op)})
	}
}

func validateControlFlow(d *Draft, opts ValidateOptions, nodes map[string]Node, issues *[]ValidationIssue) string {
	if !isWorkflowBearing(d.Skill.Kind) {
		return ""
	}
	cfNodes := controlFlowNodeSet(d.Nodes)
	if len(cfNodes) == 0 {
		*issues = append(*issues, ValidationIssue{Rule: "workflow.entry", EntityID: d.Skill.Name, Message: "workflow skill requires at least one control-flow node"})
		return ""
	}
	adj, inDeg := buildControlFlowGraph(d.Edges, cfNodes)
	entry := resolveEntryNode(d.EntryNode, cfNodes, inDeg, issues)
	if cycle := findControlFlowCycle(cfNodes, adj); len(cycle) > 0 {
		*issues = append(*issues, ValidationIssue{
			Rule:     "workflow.acyclic",
			EntityID: cycle[0],
			Message:  fmt.Sprintf("control-flow cycle detected: %s", strings.Join(cycle, " -> ")),
		})
	}
	if entry != "" && !opts.AllowUnreachable {
		checkReachability(entry, cfNodes, adj, issues)
	}
	validateForkJoinNodes(d.Nodes, d.Edges, issues)
	return entry
}

func validateForkJoinNodes(nodes []Node, edges []Edge, issues *[]ValidationIssue) {
	for _, n := range nodes {
		if n.Kind == NodeFork {
			validateForkNode(n.ID, edges, issues)
		}
		if n.Kind == NodeJoin {
			validateJoinNode(n.ID, nodes, edges, issues)
		}
	}
}

func validateForkNode(nodeID string, edges []Edge, issues *[]ValidationIssue) {
	nextTargets := map[string]bool{}
	for _, e := range edges {
		if e.From != nodeID {
			continue
		}
		if e.Kind == EdgeBranch {
			*issues = append(*issues, ValidationIssue{
				Rule:     "node.fork_edges",
				EntityID: nodeID,
				Message:  "fork node must use next edges for parallel fan-out, not branch edges",
			})
		}
		if e.Kind == EdgeNext {
			nextTargets[e.To] = true
		}
	}
	if len(nextTargets) < 2 {
		*issues = append(*issues, ValidationIssue{
			Rule:     "node.fork_fanout",
			EntityID: nodeID,
			Message:  fmt.Sprintf("fork node requires at least 2 distinct outgoing next edges, found %d", len(nextTargets)),
		})
	}
}

func validateJoinNode(nodeID string, nodes []Node, edges []Edge, issues *[]ValidationIssue) {
	if hasIncomingBranchEdge(nodeID, edges) {
		*issues = append(*issues, ValidationIssue{
			Rule:     "node.join_edge_kind",
			EntityID: nodeID,
			Message:  "join node requires unconditional next incoming edges, not conditional branch edges",
		})
		return
	}
	preds := joinIncomingPredecessors(nodeID, edges)
	if len(preds) < 2 {
		*issues = append(*issues, ValidationIssue{
			Rule:     "node.join_fanin",
			EntityID: nodeID,
			Message:  fmt.Sprintf("join node requires at least 2 distinct incoming next edges, found %d", len(preds)),
		})
		return
	}
	if !joinHasMatchingFork(nodeID, preds, nodes, edges) {
		*issues = append(*issues, ValidationIssue{
			Rule:     "node.join_fork_match",
			EntityID: nodeID,
			Message:  "join predecessors must be unconditionally reachable from distinct legs of a common fork node",
		})
	}
}

func hasIncomingBranchEdge(joinID string, edges []Edge) bool {
	for _, e := range edges {
		if e.To == joinID && e.Kind == EdgeBranch {
			return true
		}
	}
	return false
}

func joinIncomingPredecessors(joinID string, edges []Edge) []string {
	seen := map[string]bool{}
	for _, e := range edges {
		if e.To == joinID && e.Kind == EdgeNext {
			seen[e.From] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func joinHasMatchingFork(joinID string, preds []string, nodes []Node, edges []Edge) bool {
	nextAdj := buildNextOnlyAdj(edges, joinID)
	for _, n := range nodes {
		if n.Kind != NodeFork {
			continue
		}
		if forkCoversJoinPreds(n.ID, preds, nextAdj) {
			return true
		}
	}
	return false
}

func buildNextOnlyAdj(edges []Edge, stopNode string) map[string][]string {
	adj := map[string][]string{}
	for _, e := range edges {
		if e.Kind == EdgeNext && e.From != stopNode {
			adj[e.From] = append(adj[e.From], e.To)
		}
	}
	return adj
}

func forkCoversJoinPreds(forkID string, preds []string, nextAdj map[string][]string) bool {
	legs := nextAdj[forkID]
	if len(legs) < len(preds) {
		return false
	}
	legReach := make([]map[string]bool, len(legs))
	for i, leg := range legs {
		legReach[i] = reachableNextNodes(leg, nextAdj)
	}
	usedLegs := make([]bool, len(legs))
	return matchPredsToLegs(0, preds, legReach, usedLegs)
}

func reachableNextNodes(start string, nextAdj map[string][]string) map[string]bool {
	visited := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range nextAdj[cur] {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return visited
}

func matchPredsToLegs(idx int, preds []string, legReach []map[string]bool, usedLegs []bool) bool {
	if idx == len(preds) {
		return true
	}
	for i, reach := range legReach {
		if usedLegs[i] || !reach[preds[idx]] {
			continue
		}
		usedLegs[i] = true
		if matchPredsToLegs(idx+1, preds, legReach, usedLegs) {
			return true
		}
		usedLegs[i] = false
	}
	return false
}

func controlFlowNodeSet(nodes []Node) map[string]bool {
	set := map[string]bool{}
	for _, n := range nodes {
		if n.ID != "" && n.Kind != NodeKnowledge {
			set[n.ID] = true
		}
	}
	return set
}

func buildControlFlowGraph(edges []Edge, cfNodes map[string]bool) (map[string][]string, map[string]int) {
	adj := make(map[string][]string, len(cfNodes))
	inDeg := make(map[string]int, len(cfNodes))
	for id := range cfNodes {
		inDeg[id] = 0
	}
	for _, e := range edges {
		if !e.Kind.AdvancesCursor() {
			continue
		}
		if cfNodes[e.From] && cfNodes[e.To] {
			adj[e.From] = append(adj[e.From], e.To)
			inDeg[e.To]++
		}
	}
	return adj, inDeg
}

func resolveEntryNode(designated string, cfNodes map[string]bool, inDeg map[string]int, issues *[]ValidationIssue) string {
	if designated != "" {
		if !cfNodes[designated] {
			*issues = append(*issues, ValidationIssue{Rule: "workflow.entry", EntityID: designated, Message: fmt.Sprintf("designated entry_node %q is not a workflow node", designated)})
			return ""
		}
		return designated
	}
	var roots []string
	for id, deg := range inDeg {
		if deg == 0 {
			roots = append(roots, id)
		}
	}
	if len(roots) != 1 {
		*issues = append(*issues, ValidationIssue{Rule: "workflow.entry", Message: fmt.Sprintf("expected exactly 1 entry node, found %d", len(roots))})
		return ""
	}
	return roots[0]
}

func findControlFlowCycle(nodes map[string]bool, adj map[string][]string) []string {
	// 0 = unvisited, 1 = visiting, 2 = done
	color := make(map[string]int, len(nodes))
	ids := sortedKeys(nodes)
	var stack []string
	for _, id := range ids {
		if color[id] != 0 {
			continue
		}
		if cycle := dfsCycle(id, adj, color, stack); len(cycle) > 0 {
			return cycle
		}
	}
	return nil
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func dfsCycle(u string, adj map[string][]string, color map[string]int, stack []string) []string {
	color[u] = 1
	stack = append(stack, u)
	for _, v := range adj[u] {
		if color[v] == 1 {
			return extractCyclePath(stack, v)
		}
		if color[v] == 0 {
			if cycle := dfsCycle(v, adj, color, stack); len(cycle) > 0 {
				return cycle
			}
		}
	}
	color[u] = 2
	return nil
}

func extractCyclePath(stack []string, target string) []string {
	for i, id := range stack {
		if id == target {
			return append(append([]string{}, stack[i:]...), target)
		}
	}
	return []string{target, target}
}

func checkReachability(entry string, cfNodes map[string]bool, adj map[string][]string, issues *[]ValidationIssue) {
	visited := map[string]bool{entry: true}
	queue := []string{entry}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, v := range adj[u] {
			if !visited[v] {
				visited[v] = true
				queue = append(queue, v)
			}
		}
	}
	for _, id := range sortedKeys(cfNodes) {
		if !visited[id] {
			*issues = append(*issues, ValidationIssue{
				Rule:     "workflow.reachable",
				EntityID: id,
				Message:  fmt.Sprintf("control-flow node %q is unreachable from entry node %q", id, entry),
			})
		}
	}
}

func validateResources(d *Draft, opts ValidateOptions, issues *[]ValidationIssue) {
	for _, r := range d.Resources {
		if !r.Kind.Valid() {
			*issues = append(*issues, ValidationIssue{Rule: "resource.kind", EntityID: r.ID, Message: fmt.Sprintf("invalid resource kind %q", r.Kind)})
		}
		if strings.TrimSpace(r.Name) == "" {
			*issues = append(*issues, ValidationIssue{Rule: "resource.name", EntityID: r.ID, Message: "resource name is required"})
		}
		if opts.ResourceExists != nil && !opts.ResourceExists(r) {
			*issues = append(*issues, ValidationIssue{Rule: "resource.exists", EntityID: r.ID, Message: fmt.Sprintf("resource %q source file or object is missing", r.ID)})
		}
	}
}

// ValidCollectionName reports whether name is a safe lowercase SQL identifier
// (^[a-z][a-z0-9_]*$, at most 64 characters).
func ValidCollectionName(name string) bool {
	return collectionNameRe.MatchString(name)
}

func validateCollections(d *Draft, issues *[]ValidationIssue) {
	seen := map[string]bool{}
	for _, col := range d.Collections {
		if !ValidCollectionName(col.Name) {
			*issues = append(*issues, ValidationIssue{
				Rule:     "collection.name",
				EntityID: col.Name,
				Message:  fmt.Sprintf("invalid collection name %q (must match ^[a-z][a-z0-9_]*$)", col.Name),
			})
			continue
		}
		if seen[col.Name] {
			*issues = append(*issues, ValidationIssue{Rule: "collection.unique", EntityID: col.Name, Message: "duplicate collection name"})
			continue
		}
		seen[col.Name] = true
		validateCollectionFields(col, issues)
	}
}

func validateCollectionFields(col Collection, issues *[]ValidationIssue) {
	names := make([]string, 0, len(col.Schema.Fields))
	for name := range col.Schema.Fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		field := col.Schema.Fields[name]
		if !validCollectionFieldType(field.Type) {
			*issues = append(*issues, ValidationIssue{
				Rule:     "collection.field_type",
				EntityID: col.Name,
				Message:  fmt.Sprintf("collection %q field %q has unsupported type %q", col.Name, name, field.Type),
			})
		}
	}
}

func validCollectionFieldType(t string) bool {
	switch strings.ToLower(t) {
	case "string", "int", "bigint", "float", "bool", "boolean", "time", "json", "string_array":
		return true
	}
	return false
}

func validateDependencyCycles(d *Draft, opts ValidateOptions, issues *[]ValidationIssue) {
	if len(d.Dependencies) == 0 {
		return
	}
	visited := map[string]int{d.Skill.Name: 1}
	stack := []string{d.Skill.Name}
	for _, dep := range d.Dependencies {
		if dep.TargetSkill == "" {
			continue
		}
		if cycle := dfsDepCycle(dep.TargetSkill, opts.DepLookup, visited, stack); len(cycle) > 0 {
			*issues = append(*issues, ValidationIssue{
				Rule:     "dependency.cycle",
				EntityID: dep.ID,
				Message:  fmt.Sprintf("dependency cycle detected: %s", strings.Join(cycle, " -> ")),
			})
			return
		}
	}
}

func dfsDepCycle(skill string, lookup func(string) []Dependency, color map[string]int, stack []string) []string {
	if color[skill] == 1 {
		return extractCyclePath(stack, skill)
	}
	if color[skill] == 2 || lookup == nil {
		return nil
	}
	color[skill] = 1
	stack = append(stack, skill)
	for _, dep := range lookup(skill) {
		if dep.TargetSkill == "" {
			continue
		}
		if cycle := dfsDepCycle(dep.TargetSkill, lookup, color, stack); len(cycle) > 0 {
			return cycle
		}
	}
	color[skill] = 2
	return nil
}
