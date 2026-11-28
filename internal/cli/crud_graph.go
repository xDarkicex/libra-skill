package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// bindCRUDCommands attaches real handlers to P1.1 authoring CRUD and graph
// inspection commands already declared in commandSurface.
func bindCRUDCommands(root *cobra.Command, opts *options) {
	bindGroup(root, "node", map[string]func(*cobra.Command, []string) error{
		"list":   func(cmd *cobra.Command, args []string) error { return runNodeList(cmd, opts, args[0]) },
		"get":    func(cmd *cobra.Command, args []string) error { return runNodeGet(cmd, opts, args[0], args[1]) },
		"add":    func(cmd *cobra.Command, args []string) error { return runNodeAdd(cmd, opts, args[0]) },
		"update": func(cmd *cobra.Command, args []string) error { return runNodeUpdate(cmd, opts, args[0], args[1]) },
		"remove": func(cmd *cobra.Command, args []string) error { return runNodeRemove(cmd, opts, args[0], args[1]) },
	})
	bindGroup(root, "edge", map[string]func(*cobra.Command, []string) error{
		"list":   func(cmd *cobra.Command, args []string) error { return runEdgeList(cmd, opts, args[0]) },
		"add":    func(cmd *cobra.Command, args []string) error { return runEdgeAdd(cmd, opts, args[0]) },
		"remove": func(cmd *cobra.Command, args []string) error { return runEdgeRemove(cmd, opts, args[0], args[1]) },
	})
	bindGroup(root, "dep", map[string]func(*cobra.Command, []string) error{
		"list":   func(cmd *cobra.Command, args []string) error { return runDepList(cmd, opts, args[0]) },
		"add":    func(cmd *cobra.Command, args []string) error { return runDepAdd(cmd, opts, args[0]) },
		"remove": func(cmd *cobra.Command, args []string) error { return runDepRemove(cmd, opts, args[0], args[1]) },
	})
	bindResourceAndCollectionCommands(root, opts)
	bindSurface(root, "graph", func(cmd *cobra.Command, args []string) error { return runGraph(cmd, opts, args[0]) })
}

func bindGroup(root *cobra.Command, groupName string, handlers map[string]func(*cobra.Command, []string) error) {
	var group *cobra.Command
	for _, sub := range root.Commands() {
		if sub.Name() == groupName {
			group = sub
			break
		}
	}
	if group == nil {
		return
	}
	markImplemented(group)
	for name, fn := range handlers {
		bindSurface(group, name, fn)
	}
}

// --- node CRUD ---

func runNodeList(cmd *cobra.Command, opts *options, skillName string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	payload := map[string]any{"skill": skillName, "count": len(draft.Nodes), "nodes": draft.Nodes}
	return writeOK(cmd, opts, "node list", payload, fmt.Sprintf("%d node(s)", len(draft.Nodes)))
}

func runNodeGet(cmd *cobra.Command, opts *options, skillName string, nodeID string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	for _, n := range draft.Nodes {
		if n.ID == nodeID {
			return writeOK(cmd, opts, "node get", n, fmt.Sprintf("%s (%s): %s", n.ID, n.Kind, n.Title))
		}
	}
	return errs.NotFound("node %q not found in %q", nodeID, skillName)
}

func runNodeAdd(cmd *cobra.Command, opts *options, skillName string) error {
	node, err := parseNodeAddFlags(cmd)
	if err != nil {
		return err
	}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for _, existing := range d.Nodes {
			if existing.ID == node.ID {
				return errs.Conflict("node %q already exists", node.ID)
			}
		}
		d.Nodes = append(d.Nodes, node)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "node add", node, fmt.Sprintf("added node %s to %s", node.ID, skillName))
}

func parseNodeAddFlags(cmd *cobra.Command) (model.Node, error) {
	id, _ := cmd.Flags().GetString("id")
	kindStr, _ := cmd.Flags().GetString("kind")
	title, _ := cmd.Flags().GetString("title")
	instructions, _ := cmd.Flags().GetString("instructions")
	modeStr, _ := cmd.Flags().GetString("mode")
	maxSteps, _ := cmd.Flags().GetInt("max-steps")

	kind := model.NodeKind(kindStr)
	if !kind.Valid() {
		return model.Node{}, errs.Usage("invalid node --kind %q", kindStr)
	}
	mode := model.ExecutionMode(modeStr)
	if mode != "" && !mode.Valid() {
		return model.Node{}, errs.Usage("invalid node --mode %q", modeStr)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return model.Node{
		ID: id, Kind: kind, Title: title, Instructions: instructions,
		Mode: mode, MaxSteps: maxSteps, CreatedAt: now, UpdatedAt: now,
	}, nil
}

func runNodeUpdate(cmd *cobra.Command, opts *options, skillName string, nodeID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	var updated model.Node
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i := range d.Nodes {
			if d.Nodes[i].ID == nodeID {
				if err := applyNodeUpdateFlags(cmd, &d.Nodes[i]); err != nil {
					return err
				}
				d.Nodes[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				updated = d.Nodes[i]
				return nil
			}
		}
		return errs.NotFound("node %q not found in %q", nodeID, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "node update", updated, fmt.Sprintf("updated node %s", nodeID))
}

func applyNodeUpdateFlags(cmd *cobra.Command, n *model.Node) error {
	if cmd.Flags().Changed("title") {
		n.Title, _ = cmd.Flags().GetString("title")
	}
	if cmd.Flags().Changed("instructions") {
		n.Instructions, _ = cmd.Flags().GetString("instructions")
	}
	if cmd.Flags().Changed("mode") {
		m, _ := cmd.Flags().GetString("mode")
		if m != "" && !model.ExecutionMode(m).Valid() {
			return errs.Usage("invalid node --mode %q", m)
		}
		n.Mode = model.ExecutionMode(m)
	}
	if cmd.Flags().Changed("max-steps") {
		n.MaxSteps, _ = cmd.Flags().GetInt("max-steps")
	}
	return nil
}

func runNodeRemove(cmd *cobra.Command, opts *options, skillName string, nodeID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		idx := findNodeIndex(d.Nodes, nodeID)
		if idx < 0 {
			return errs.NotFound("node %q not found in %q", nodeID, skillName)
		}
		d.Nodes = append(d.Nodes[:idx], d.Nodes[idx+1:]...)
		d.Edges = filterEdgesWithoutNode(d.Edges, nodeID)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "id": nodeID, "removed": true}
	return writeOK(cmd, opts, "node remove", payload, fmt.Sprintf("removed node %s", nodeID))
}

func findNodeIndex(nodes []model.Node, id string) int {
	for i, n := range nodes {
		if n.ID == id {
			return i
		}
	}
	return -1
}

func filterEdgesWithoutNode(edges []model.Edge, nodeID string) []model.Edge {
	out := make([]model.Edge, 0, len(edges))
	for _, e := range edges {
		if e.From != nodeID && e.To != nodeID {
			out = append(out, e)
		}
	}
	return out
}

// --- edge CRUD ---

func runEdgeList(cmd *cobra.Command, opts *options, skillName string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	payload := map[string]any{"skill": skillName, "count": len(draft.Edges), "edges": draft.Edges}
	return writeOK(cmd, opts, "edge list", payload, fmt.Sprintf("%d edge(s)", len(draft.Edges)))
}

func runEdgeAdd(cmd *cobra.Command, opts *options, skillName string) error {
	edge, err := parseEdgeAddFlags(cmd)
	if err != nil {
		return err
	}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for _, existing := range d.Edges {
			if existing.ID == edge.ID {
				return errs.Conflict("edge %q already exists", edge.ID)
			}
		}
		d.Edges = append(d.Edges, edge)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "edge add", edge, fmt.Sprintf("added edge %s (%s -> %s)", edge.ID, edge.From, edge.To))
}

func parseEdgeAddFlags(cmd *cobra.Command) (model.Edge, error) {
	from, _ := cmd.Flags().GetString("from")
	to, _ := cmd.Flags().GetString("to")
	kindStr, _ := cmd.Flags().GetString("kind")
	label, _ := cmd.Flags().GetString("label")
	predRaw, _ := cmd.Flags().GetString("predicate")

	kind := model.EdgeKind(kindStr)
	if !kind.Valid() {
		return model.Edge{}, errs.Usage("invalid edge --kind %q", kindStr)
	}
	pred, err := parsePredicateJSON(predRaw)
	if err != nil {
		return model.Edge{}, err
	}
	id := fmt.Sprintf("%s:%s->%s", kind, from, to)
	if label != "" {
		id += ":" + label
	}
	return model.Edge{ID: id, Kind: kind, From: from, To: to, Label: label, Predicate: pred}, nil
}

func parsePredicateJSON(raw string) (*model.Predicate, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var p model.Predicate
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, errs.Usage("invalid --predicate JSON: %v", err)
	}
	if !p.Op.Valid() || strings.TrimSpace(p.Field) == "" {
		return nil, errs.Usage("predicate requires non-empty field and valid op")
	}
	return &p, nil
}

func runEdgeRemove(cmd *cobra.Command, opts *options, skillName string, edgeID string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i, e := range d.Edges {
			if e.ID == edgeID {
				d.Edges = append(d.Edges[:i], d.Edges[i+1:]...)
				return nil
			}
		}
		return errs.NotFound("edge %q not found in %q", edgeID, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "id": edgeID, "removed": true}
	return writeOK(cmd, opts, "edge remove", payload, fmt.Sprintf("removed edge %s", edgeID))
}

// --- dep CRUD ---

func runDepList(cmd *cobra.Command, opts *options, skillName string) error {
	draft, err := loadSkillDraft(opts, skillName)
	if err != nil {
		return err
	}
	payload := map[string]any{"skill": skillName, "count": len(draft.Dependencies), "dependencies": draft.Dependencies}
	return writeOK(cmd, opts, "dep list", payload, fmt.Sprintf("%d dependency(ies)", len(draft.Dependencies)))
}

func runDepAdd(cmd *cobra.Command, opts *options, skillName string) error {
	target, _ := cmd.Flags().GetString("target")
	kindStr, _ := cmd.Flags().GetString("kind")
	constraint, _ := cmd.Flags().GetString("constraint")

	kind := model.DependencyKind(kindStr)
	if !kind.Valid() {
		return errs.Usage("invalid dependency --kind %q", kindStr)
	}
	dep := model.Dependency{
		ID: fmt.Sprintf("%s:%s", kind, target), TargetSkill: target,
		Kind: kind, VersionConstraint: constraint,
	}
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for _, existing := range d.Dependencies {
			if existing.ID == dep.ID || existing.TargetSkill == target {
				return errs.Conflict("dependency on %q already exists", target)
			}
		}
		d.Dependencies = append(d.Dependencies, dep)
		return nil
	})
	if err != nil {
		return mapStoreError(err)
	}
	return writeOK(cmd, opts, "dep add", dep, fmt.Sprintf("added %s dependency on %s", kind, target))
}

func runDepRemove(cmd *cobra.Command, opts *options, skillName string, depRef string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	_, err = store.UpdateDraft(dir, func(d *model.Draft) error {
		for i, dep := range d.Dependencies {
			if dep.ID == depRef || dep.TargetSkill == depRef {
				d.Dependencies = append(d.Dependencies[:i], d.Dependencies[i+1:]...)
				return nil
			}
		}
		return errs.NotFound("dependency %q not found in %q", depRef, skillName)
	})
	if err != nil {
		return mapStoreError(err)
	}
	payload := map[string]any{"skill": skillName, "dependency": depRef, "removed": true}
	return writeOK(cmd, opts, "dep remove", payload, fmt.Sprintf("removed dependency %s", depRef))
}

// --- graph inspection ---

// GraphResult describes the two logical graph projections of a published skill.
type GraphResult struct {
	Skill            string       `json:"skill"`
	Revision         int64        `json:"revision"`
	EntryNode        string       `json:"entry_node,omitempty"`
	Nodes            []model.Node `json:"nodes"`
	ControlFlowEdges []model.Edge `json:"control_flow_edges"`
	KnowledgeEdges   []model.Edge `json:"knowledge_edges"`
}

func runGraph(cmd *cobra.Command, opts *options, skillName string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	st, err := store.OpenExisting(cmd.Context(), dir, skillName)
	if err != nil {
		return mapStoreError(err)
	}
	defer st.Close()
	skill, lsn, err := latestSkillAndLSN(cmd.Context(), st)
	if err != nil {
		return mapStoreError(err)
	}
	nodes, err := st.NodesAtLSN(cmd.Context(), lsn)
	if err != nil {
		return mapStoreError(err)
	}
	edges, err := st.EdgesAtLSN(cmd.Context(), lsn, nodes)
	if err != nil {
		return mapStoreError(err)
	}
	cf, kn := splitEdgeProjections(edges)
	res := GraphResult{
		Skill: skill.Name, Revision: skill.Revision, EntryNode: skill.EntryNode,
		Nodes: nodes, ControlFlowEdges: cf, KnowledgeEdges: kn,
	}
	text := fmt.Sprintf("%s rev=%d: %d node(s), %d control-flow edge(s), %d knowledge edge(s)",
		skill.Name, skill.Revision, len(nodes), len(cf), len(kn))
	return writeOK(cmd, opts, "graph", res, text)
}

func splitEdgeProjections(edges []model.Edge) ([]model.Edge, []model.Edge) {
	cf := make([]model.Edge, 0)
	kn := make([]model.Edge, 0)
	for _, e := range edges {
		if e.Kind.AdvancesCursor() {
			cf = append(cf, e)
		} else {
			kn = append(kn, e)
		}
	}
	return cf, kn
}

func loadSkillDraft(opts *options, skillName string) (*model.Draft, error) {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return nil, err
	}
	draft, err := store.LoadDraft(dir)
	if err != nil {
		return nil, mapStoreError(err)
	}
	return draft, nil
}
