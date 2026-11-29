package session

import (
	"fmt"
	"sort"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// activeFrontier returns the sorted list of currently runnable node IDs,
// falling back to CurrentNode for sessions created before multi-cursor support.
func (s *Session) activeFrontier() []string {
	if len(s.ActiveNodes) > 0 {
		out := make([]string, len(s.ActiveNodes))
		copy(out, s.ActiveNodes)
		return out
	}
	if s.CurrentNode != "" {
		return []string{s.CurrentNode}
	}
	return nil
}

func (s *Session) isActiveNode(nodeID string) bool {
	for _, id := range s.activeFrontier() {
		if id == nodeID {
			return true
		}
	}
	return false
}

func (s *Session) removeActiveNode(nodeID string) {
	frontier := s.activeFrontier()
	next := make([]string, 0, len(frontier))
	for _, id := range frontier {
		if id != nodeID {
			next = append(next, id)
		}
	}
	sort.Strings(next)
	s.ActiveNodes = next
	s.CurrentNode = firstActive(next)
}

func (s *Session) addActiveNodes(nodeIDs ...string) {
	seen := map[string]bool{}
	for _, id := range s.activeFrontier() {
		seen[id] = true
	}
	for _, id := range nodeIDs {
		if id != "" {
			seen[id] = true
		}
	}
	next := make([]string, 0, len(seen))
	for id := range seen {
		next = append(next, id)
	}
	sort.Strings(next)
	s.ActiveNodes = next
	s.CurrentNode = firstActive(next)
}

func firstActive(nodes []string) string {
	if len(nodes) == 0 {
		return ""
	}
	return nodes[0]
}

func (s *Session) recordJoinArrival(joinID string, fromID string) []string {
	if s.JoinArrivals == nil {
		s.JoinArrivals = map[string][]string{}
	}
	seen := map[string]bool{fromID: true}
	for _, id := range s.JoinArrivals[joinID] {
		seen[id] = true
	}
	arrived := make([]string, 0, len(seen))
	for id := range seen {
		arrived = append(arrived, id)
	}
	sort.Strings(arrived)
	s.JoinArrivals[joinID] = arrived
	return arrived
}

func applyForkFanout(sess *Session, snap *publishedSnapshot, req NextRequest) (*NextResult, error) {
	edges := outgoingByKind(snap.edges, req.From, model.EdgeNext)
	if len(edges) < 2 {
		return nil, fmt.Errorf("%w: fork node %q requires at least 2 outgoing next edges", ErrBranchConflict, req.From)
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].To < edges[j].To })
	targets, err := resolveForkTargets(snap.nodes, edges)
	if err != nil {
		return nil, err
	}
	if sess.MaxSteps > 0 && sess.StepCount+len(targets) > sess.MaxSteps {
		return nil, fmt.Errorf("%w: fan-out of %d exceeds max_steps=%d", ErrBudgetExceeded, len(targets), sess.MaxSteps)
	}
	return commitForkFanout(sess, snap, req, edges, targets), nil
}

func resolveForkTargets(nodes []model.Node, edges []model.Edge) ([]model.Node, error) {
	seen := map[string]bool{}
	targets := make([]model.Node, 0, len(edges))
	for _, e := range edges {
		if seen[e.To] {
			continue
		}
		seen[e.To] = true
		n, ok := findNode(nodes, e.To)
		if !ok {
			return nil, fmt.Errorf("%w: fork target node %q not found", ErrSessionConflict, e.To)
		}
		targets = append(targets, n)
	}
	return targets, nil
}

func commitForkFanout(sess *Session, snap *publishedSnapshot, req NextRequest, edges []model.Edge, targets []model.Node) *NextResult {
	if req.Result != nil {
		sess.NodeResults[req.From] = req.Result
	}
	sess.CompletedNodes = append(sess.CompletedNodes, req.From)
	sess.removeActiveNode(req.From)

	targetIDs := make([]string, len(targets))
	now := nowRFC3339()
	for i, n := range targets {
		targetIDs[i] = n.ID
		sess.Visited = append(sess.Visited, n.ID)
	}
	for _, e := range edges {
		sess.BranchHistory = append(sess.BranchHistory, BranchStep{
			From: req.From, To: e.To, EdgeKind: string(e.Kind), Status: req.Status, Timestamp: now,
		})
	}
	sess.addActiveNodes(targetIDs...)
	sess.StepCount += len(targets)

	first := targets[0]
	return &NextResult{
		SessionID:   sess.SessionID,
		Revision:    sess.Revision + 1,
		Status:      sess.Status,
		Node:        &first,
		Nodes:       targets,
		ActiveNodes: sess.activeFrontier(),
		Resources:   boundNodesResources(targets, snap.resources),
		StepCount:   sess.StepCount,
		MaxSteps:    sess.MaxSteps,
	}
}

func boundNodesResources(nodes []model.Node, all []model.Resource) []model.Resource {
	seen := map[string]bool{}
	var out []model.Resource
	for _, n := range nodes {
		for _, r := range boundNodeResources(n, all) {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func advanceIntoJoin(sess *Session, snap *publishedSnapshot, edge model.Edge, joinNode model.Node, req NextRequest) (*NextResult, error) {
	required := joinRequiredPredecessors(snap.edges, joinNode.ID)
	arrived := previewJoinArrivals(sess.JoinArrivals[joinNode.ID], req.From)
	ready := allPredecessorsArrived(required, arrived)
	if ready && sess.MaxSteps > 0 && sess.StepCount >= sess.MaxSteps {
		return nil, fmt.Errorf("%w: reached max_steps=%d", ErrBudgetExceeded, sess.MaxSteps)
	}
	if req.Result != nil {
		sess.NodeResults[req.From] = req.Result
	}
	sess.CompletedNodes = append(sess.CompletedNodes, req.From)
	sess.removeActiveNode(req.From)
	sess.BranchHistory = append(sess.BranchHistory, BranchStep{
		From: req.From, To: joinNode.ID, EdgeKind: string(edge.Kind), Label: edge.Label, Status: req.Status, Timestamp: nowRFC3339(),
	})
	if !ready {
		return waitAtJoinBarrier(sess, joinNode.ID, req.From), nil
	}
	delete(sess.JoinArrivals, joinNode.ID)
	sess.addActiveNodes(joinNode.ID)
	sess.Visited = append(sess.Visited, joinNode.ID)
	sess.StepCount++
	if joinNode.Mode != "" {
		sess.Mode = joinNode.Mode
	}
	return &NextResult{
		SessionID:     sess.SessionID,
		Revision:      sess.Revision + 1,
		Status:        sess.Status,
		Node:          &joinNode,
		ActiveNodes:   sess.activeFrontier(),
		JoinedResults: collectJoinedResults(sess.NodeResults, required),
		Resources:     boundNodeResources(joinNode, snap.resources),
		StepCount:     sess.StepCount,
		MaxSteps:      sess.MaxSteps,
	}, nil
}

func collectJoinedResults(nodeResults map[string]any, required []string) map[string]any {
	out := make(map[string]any, len(required))
	for _, predID := range required {
		if val, ok := nodeResults[predID]; ok {
			out[predID] = val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func waitAtJoinBarrier(sess *Session, joinID string, fromID string) *NextResult {
	sess.recordJoinArrival(joinID, fromID)
	if len(sess.ActiveNodes) == 0 {
		sess.Status = StatusFailed
	}
	return &NextResult{
		SessionID:      sess.SessionID,
		Revision:       sess.Revision + 1,
		Status:         sess.Status,
		ActiveNodes:    sess.activeFrontier(),
		WaitingForJoin: joinID,
		StepCount:      sess.StepCount,
		MaxSteps:       sess.MaxSteps,
	}
}

func joinRequiredPredecessors(edges []model.Edge, joinID string) []string {
	seen := map[string]bool{}
	for _, e := range edges {
		if e.To == joinID && (e.Kind == model.EdgeNext || e.Kind == model.EdgeBranch) {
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

func previewJoinArrivals(existing []string, fromID string) map[string]bool {
	seen := map[string]bool{fromID: true}
	for _, id := range existing {
		seen[id] = true
	}
	return seen
}

func allPredecessorsArrived(required []string, arrived map[string]bool) bool {
	if len(required) == 0 {
		return false
	}
	for _, id := range required {
		if !arrived[id] {
			return false
		}
	}
	return true
}
