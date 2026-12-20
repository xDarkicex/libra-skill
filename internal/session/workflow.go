package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// DepResolver resolves one declared dependency into its pinned identity/LSN.
type DepResolver func(ctx context.Context, dep model.Dependency) (PinnedDep, error)

// StartOptions configures session initialization.
type StartOptions struct {
	ParentSessionID string
	DepResolver     DepResolver
}

// StartResult is returned when a workflow session begins.
type StartResult struct {
	Session            *Session             `json:"session"`
	Node               model.Node           `json:"node"`
	Resources          []model.Resource     `json:"resources"`
	PinnedDependencies map[string]PinnedDep `json:"pinned_dependencies"`
	UnresolvedOptional []string             `json:"unresolved_optional,omitempty"`
}

// NextRequest describes a node result submission and cursor advance.
type NextRequest struct {
	SkillName string
	SessionID string
	From      string
	Result    any
	Branch    string
	Status    string // "ok" (default) | "fail"
	RequestID string
}

// NextResult is returned after a cursor transition.
type NextResult struct {
	SessionID      string           `json:"session_id"`
	Revision       int64            `json:"revision"`
	Status         string           `json:"status"`
	Terminal       bool             `json:"terminal,omitempty"`
	Node           *model.Node      `json:"node,omitempty"`
	Nodes          []model.Node     `json:"nodes,omitempty"`
	ActiveNodes    []string         `json:"active_nodes,omitempty"`
	WaitingForJoin string           `json:"waiting_for_join,omitempty"`
	JoinedResults  map[string]any   `json:"joined_results,omitempty"`
	Resources      []model.Resource `json:"resources,omitempty"`
	StepCount      int              `json:"step_count"`
	MaxSteps       int              `json:"max_steps"`
	Replayed       bool             `json:"replayed,omitempty"`
}

// VerifyResult is returned after validating an artifact against OutputSchema.
type VerifyResult struct {
	SessionID string             `json:"session_id"`
	Revision  int64              `json:"revision"`
	Status    string             `json:"status"`
	Record    VerificationRecord `json:"record"`
}

// ResumeResult is a bounded recovery payload independent of LLM history (§9.3).
type ResumeResult struct {
	SessionID       string               `json:"session_id"`
	SkillName       string               `json:"skill_name"`
	SkillID         string               `json:"skill_id"`
	Version         string               `json:"version,omitempty"`
	Revision        int64                `json:"revision"`
	PinnedLSN       uint64               `json:"pinned_lsn"`
	Status          string               `json:"status"`
	Mode            model.ExecutionMode  `json:"mode"`
	CurrentNode     *model.Node          `json:"current_node,omitempty"`
	ActiveNodes     []model.Node         `json:"active_nodes,omitempty"`
	Resources       []model.Resource     `json:"resources,omitempty"`
	CompletedNodes  []string             `json:"completed_nodes"`
	NodeResults     map[string]any       `json:"node_results"`
	Verifications   []VerificationRecord `json:"verifications"`
	RemainingBudget int                  `json:"remaining_budget"`
	Truncated       bool                 `json:"truncated,omitempty"`
}

// FinalizeResult is returned by Finish and Abort.
type FinalizeResult struct {
	SessionID    string `json:"session_id"`
	Revision     int64  `json:"revision"`
	Status       string `json:"status"`
	Forced       bool   `json:"forced,omitempty"`
	CleanupState string `json:"cleanup_state"`
}

// Start opens the published skill, resolves required dependencies, pins
// identity and LSN, and creates a durable session at the entry node (§9, §11).
func Start(ctx context.Context, sStore *Store, skillDir string, skillName string, opts StartOptions) (*StartResult, error) {
	snap, err := loadPublishedSnapshot(ctx, skillDir, skillName)
	if err != nil {
		return nil, err
	}
	if snap.skill.Kind != model.SkillWorkflow && snap.skill.Kind != model.SkillHybrid {
		return nil, fmt.Errorf("%w: skill %q has kind %q", ErrNotWorkflow, skillName, snap.skill.Kind)
	}
	pinnedDeps, unresolvedOpt, err := resolveDependencies(ctx, snap.deps, opts.DepResolver)
	if err != nil {
		return nil, err
	}
	entry, err := findEntryNode(snap.skill.EntryNode, snap.nodes, snap.edges)
	if err != nil {
		return nil, err
	}
	sess, err := buildNewSession(skillDir, snap, entry.ID, pinnedDeps, opts.ParentSessionID)
	if err != nil {
		return nil, err
	}
	if err := linkParentSession(sStore, opts.ParentSessionID, sess.SessionID); err != nil {
		return nil, err
	}
	if err := sStore.Create(sess); err != nil {
		return nil, err
	}
	return &StartResult{
		Session:            sess,
		Node:               entry,
		Resources:          boundNodeResources(entry, snap.resources),
		PinnedDependencies: pinnedDeps,
		UnresolvedOptional: unresolvedOpt,
	}, nil
}

type publishedSnapshot struct {
	skill     model.Skill
	lsn       uint64
	nodes     []model.Node
	edges     []model.Edge
	resources []model.Resource
	deps      []model.Dependency
}

func loadPublishedSnapshot(ctx context.Context, dir string, name string) (*publishedSnapshot, error) {
	st, err := store.OpenExisting(ctx, dir, name)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	skill, err := st.PublishedSkill(ctx)
	if err != nil {
		return nil, err
	}
	lsn := skill.PublishedLSN
	if lsn == 0 {
		lsn, err = st.LatestLSN(ctx)
		if err != nil {
			return nil, err
		}
	}
	return loadSnapshotAtLSN(ctx, st, lsn)
}

func loadPinnedSnapshot(ctx context.Context, sess *Session) (*publishedSnapshot, error) {
	st, err := store.OpenExisting(ctx, sess.SkillDir, sess.SkillName)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	current, err := st.PublishedSkill(ctx)
	if err != nil {
		return nil, err
	}
	if current.SkillID != sess.SkillID || current.DBID != sess.DBID {
		return nil, fmt.Errorf("%w: session pinned (%s, %s), skill on disk is (%s, %s)",
			ErrIdentityMismatch, sess.SkillID, sess.DBID, current.SkillID, current.DBID)
	}
	return loadSnapshotAtLSN(ctx, st, sess.PinnedLSN)
}

func loadSnapshotAtLSN(ctx context.Context, st *store.Store, lsn uint64) (*publishedSnapshot, error) {
	skill, err := st.PublishedSkillAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	nodes, err := st.NodesAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	edges, err := st.EdgesAtLSN(ctx, lsn, nodes)
	if err != nil {
		return nil, err
	}
	resources, err := st.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	deps, err := st.DependenciesAtLSN(ctx, lsn)
	if err != nil {
		return nil, err
	}
	return &publishedSnapshot{
		skill:     *skill,
		lsn:       lsn,
		nodes:     nodes,
		edges:     edges,
		resources: resources,
		deps:      deps,
	}, nil
}

func resolveDependencies(ctx context.Context, deps []model.Dependency, resolver DepResolver) (map[string]PinnedDep, []string, error) {
	pinned := map[string]PinnedDep{}
	var unresolvedOpt []string
	for _, dep := range deps {
		if dep.Kind != model.DepDependsOn && dep.Kind != model.DepOptional {
			continue
		}
		if resolver == nil {
			if dep.Kind == model.DepDependsOn {
				return nil, nil, fmt.Errorf("%w: %s", ErrDependencyUnresolved, dep.TargetSkill)
			}
			unresolvedOpt = append(unresolvedOpt, dep.TargetSkill)
			continue
		}
		p, err := resolver(ctx, dep)
		if err != nil {
			if dep.Kind == model.DepDependsOn {
				return nil, nil, fmt.Errorf("%w: %s: %w", ErrDependencyUnresolved, dep.TargetSkill, err)
			}
			unresolvedOpt = append(unresolvedOpt, dep.TargetSkill)
			continue
		}
		pinned[dep.TargetSkill] = p
	}
	return pinned, unresolvedOpt, nil
}

func findEntryNode(designated string, nodes []model.Node, edges []model.Edge) (model.Node, error) {
	byID := workflowNodesByID(nodes)
	if designated != "" {
		node, ok := byID[designated]
		if !ok {
			return model.Node{}, fmt.Errorf("%w: designated entry_node %q not found", ErrNotWorkflow, designated)
		}
		return node, nil
	}
	return inferEntryNode(byID, edges)
}

func workflowNodesByID(nodes []model.Node) map[string]model.Node {
	byID := map[string]model.Node{}
	for _, n := range nodes {
		if n.Kind != model.NodeKnowledge {
			byID[n.ID] = n
		}
	}
	return byID
}

func inferEntryNode(byID map[string]model.Node, edges []model.Edge) (model.Node, error) {
	inDeg := make(map[string]int, len(byID))
	for id := range byID {
		inDeg[id] = 0
	}
	for _, e := range edges {
		if e.Kind.AdvancesCursor() {
			if _, ok := inDeg[e.To]; ok {
				inDeg[e.To]++
			}
		}
	}
	var roots []string
	for id, deg := range inDeg {
		if deg == 0 {
			roots = append(roots, id)
		}
	}
	if len(roots) != 1 {
		return model.Node{}, fmt.Errorf("%w: expected 1 entry node, found %d", ErrNotWorkflow, len(roots))
	}
	return byID[roots[0]], nil
}

func buildNewSession(dir string, snap *publishedSnapshot, entryID string, deps map[string]PinnedDep, parentID string) (*Session, error) {
	id, err := newSessionID()
	if err != nil {
		return nil, err
	}
	now := nowRFC3339()
	return &Session{
		SessionID:          id,
		SkillID:            snap.skill.SkillID,
		DBID:               snap.skill.DBID,
		SkillName:          snap.skill.Name,
		SkillDir:           dir,
		PublishedRevision:  snap.skill.Revision,
		Version:            snap.skill.Version,
		PinnedLSN:          snap.lsn,
		PinnedDependencies: deps,
		ParentSessionID:    parentID,
		ChildSessionIDs:    []string{},
		Revision:           1,
		CurrentNode:        entryID,
		ActiveNodes:        []string{entryID},
		Status:             StatusActive,
		Mode:               snap.skill.Mode,
		MaxSteps:           snap.skill.MaxSteps,
		StepCount:          1,
		Visited:            []string{entryID},
		CompletedNodes:     []string{},
		NodeResults:        map[string]any{},
		BranchHistory:      []BranchStep{},
		Verifications:      []VerificationRecord{},
		CleanupPolicy:      snap.skill.CleanupPolicy,
		CleanupState:       CleanupPending,
		StartedAt:          now,
		UpdatedAt:          now,
	}, nil
}

func linkParentSession(sStore *Store, parentID string, childID string) error {
	if parentID == "" {
		return nil
	}
	_, err := sStore.Mutate(parentID, func(parent *Session) (bool, error) {
		parent.ChildSessionIDs = append(parent.ChildSessionIDs, childID)
		return true, nil
	})
	return err
}

// Next submits a node result and advances the session cursor under the
// per-session lock (§9.3). Supports --request-id idempotency.
func Next(ctx context.Context, sStore *Store, req NextRequest) (*NextResult, error) {
	if req.Status == "" {
		req.Status = "ok"
	}
	if req.Status != "ok" && req.Status != "fail" {
		return nil, fmt.Errorf("%w: invalid status %q", ErrSessionConflict, req.Status)
	}
	var outcome *NextResult
	_, err := sStore.Mutate(req.SessionID, func(sess *Session) (bool, error) {
		if replayed, ok := replayRequest(sess, req.RequestID); ok {
			outcome = replayed
			return false, nil
		}
		res, err := applyNextLocked(ctx, sess, req)
		if err != nil {
			return false, err
		}
		outcome = res
		recordRequestResult(sess, req.RequestID, res)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func replayRequest(sess *Session, reqID string) (*NextResult, bool) {
	if reqID == "" || sess.Requests == nil {
		return nil, false
	}
	raw, ok := sess.Requests[reqID]
	if !ok {
		return nil, false
	}
	var res NextResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, false
	}
	res.Replayed = true
	return &res, true
}

const maxRequestHistory = 128

func recordRequestResult(sess *Session, reqID string, res *NextResult) {
	if reqID == "" {
		return
	}
	if sess.Requests == nil {
		sess.Requests = map[string]json.RawMessage{}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return
	}
	if _, exists := sess.Requests[reqID]; !exists {
		sess.RequestOrder = append(sess.RequestOrder, reqID)
	}
	sess.Requests[reqID] = raw
	pruneOldRequestHistory(sess)
}

func pruneOldRequestHistory(sess *Session) {
	for len(sess.RequestOrder) > maxRequestHistory {
		oldest := sess.RequestOrder[0]
		sess.RequestOrder = sess.RequestOrder[1:]
		delete(sess.Requests, oldest)
	}
}

func applyNextLocked(ctx context.Context, sess *Session, req NextRequest) (*NextResult, error) {
	if req.SkillName != "" && sess.SkillName != req.SkillName {
		return nil, fmt.Errorf("%w: session belongs to %q, not %q", ErrSessionConflict, sess.SkillName, req.SkillName)
	}
	if sess.Status != StatusActive {
		return nil, fmt.Errorf("%w: session %s is %s", ErrSessionConflict, sess.SessionID, sess.Status)
	}
	if !sess.isActiveNode(req.From) {
		return nil, fmt.Errorf("%w: node %q is not in active frontier %v", ErrCursorConflict, req.From, sess.activeFrontier())
	}
	snap, err := loadPinnedSnapshot(ctx, sess)
	if err != nil {
		return nil, err
	}
	curNode, ok := findNode(snap.nodes, req.From)
	if !ok {
		return nil, fmt.Errorf("%w: node %q missing at pinned LSN %d", ErrSessionConflict, req.From, sess.PinnedLSN)
	}
	if req.Status == "fail" {
		return applyFailureTransition(sess, snap, req)
	}
	return applySuccessTransition(sess, snap, curNode, req)
}

func applyFailureTransition(sess *Session, snap *publishedSnapshot, req NextRequest) (*NextResult, error) {
	edges := outgoingByKind(snap.edges, req.From, model.EdgeOnFailure)
	if len(edges) == 0 {
		sess.markNext(false, true)
		sess.BranchHistory = append(sess.BranchHistory, BranchStep{
			From: req.From, Status: "fail", Timestamp: nowRFC3339(),
		})
		return &NextResult{
			SessionID: sess.SessionID,
			Revision:  sess.Revision + 1,
			Status:    sess.Status,
			StepCount: sess.StepCount,
			MaxSteps:  sess.MaxSteps,
		}, nil
	}
	if sess.MaxSteps > 0 && sess.StepCount >= sess.MaxSteps {
		return nil, fmt.Errorf("%w: reached max_steps=%d", ErrBudgetExceeded, sess.MaxSteps)
	}
	return advanceToEdge(sess, snap, edges[0], req)
}

func applySuccessTransition(sess *Session, snap *publishedSnapshot, curNode model.Node, req NextRequest) (*NextResult, error) {
	if errs := ValidateJSONSchema(curNode.OutputSchema, req.Result); len(errs) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrSchemaValidation, strings.Join(errs, "; "))
	}
	if curNode.Kind == model.NodeFork {
		return applyForkFanout(sess, snap, req)
	}
	outgoing := outgoingForwardEdges(snap.edges, req.From)
	if len(outgoing) == 0 {
		return completeTerminalNode(sess, req), nil
	}
	chosen, err := selectOutgoingEdge(outgoing, req.Branch, req.Result)
	if err != nil {
		return nil, err
	}
	return advanceToEdge(sess, snap, chosen, req)
}

func completeTerminalNode(sess *Session, req NextRequest) *NextResult {
	if req.Result != nil {
		sess.NodeResults[req.From] = req.Result
	}
	sess.CompletedNodes = append(sess.CompletedNodes, req.From)
	sess.removeActiveNode(req.From)
	sess.BranchHistory = append(sess.BranchHistory, BranchStep{
		From: req.From, Status: "ok", Timestamp: nowRFC3339(),
	})
	terminal := len(sess.ActiveNodes) == 0
	sess.markNext(terminal, false)
	return &NextResult{
		SessionID:   sess.SessionID,
		Revision:    sess.Revision + 1,
		Status:      sess.Status,
		Terminal:    terminal,
		ActiveNodes: sess.activeFrontier(),
		StepCount:   sess.StepCount,
		MaxSteps:    sess.MaxSteps,
	}
}

func advanceToEdge(sess *Session, snap *publishedSnapshot, edge model.Edge, req NextRequest) (*NextResult, error) {
	nextNode, ok := findNode(snap.nodes, edge.To)
	if !ok {
		return nil, fmt.Errorf("%w: target node %q not found", ErrSessionConflict, edge.To)
	}
	if nextNode.Kind == model.NodeJoin {
		return advanceIntoJoin(sess, snap, edge, nextNode, req)
	}
	if sess.MaxSteps > 0 && sess.StepCount >= sess.MaxSteps {
		return nil, fmt.Errorf("%w: reached max_steps=%d", ErrBudgetExceeded, sess.MaxSteps)
	}
	if req.Result != nil {
		sess.NodeResults[req.From] = req.Result
	}
	sess.CompletedNodes = append(sess.CompletedNodes, req.From)
	sess.removeActiveNode(req.From)
	sess.addActiveNodes(nextNode.ID)
	sess.Visited = append(sess.Visited, nextNode.ID)
	sess.StepCount++
	if nextNode.Mode != "" {
		sess.Mode = nextNode.Mode
	}
	sess.BranchHistory = append(sess.BranchHistory, BranchStep{
		From:      req.From,
		To:        nextNode.ID,
		EdgeKind:  string(edge.Kind),
		Label:     edge.Label,
		Status:    req.Status,
		Timestamp: nowRFC3339(),
	})
	return &NextResult{
		SessionID:   sess.SessionID,
		Revision:    sess.Revision + 1,
		Status:      sess.Status,
		Node:        &nextNode,
		ActiveNodes: sess.activeFrontier(),
		Resources:   boundNodeResources(nextNode, snap.resources),
		StepCount:   sess.StepCount,
		MaxSteps:    sess.MaxSteps,
	}, nil
}

func selectOutgoingEdge(outgoing []model.Edge, branchLabel string, result any) (model.Edge, error) {
	if branchLabel != "" {
		for _, e := range outgoing {
			if e.Kind == model.EdgeBranch && e.Label == branchLabel {
				return e, nil
			}
		}
		return model.Edge{}, fmt.Errorf("%w: no branch labelled %q", ErrBranchConflict, branchLabel)
	}
	if matched, ok, err := matchPredicateEdges(outgoing, result); err != nil {
		return model.Edge{}, err
	} else if ok {
		return matched, nil
	}
	if len(outgoing) == 1 && outgoing[0].Kind == model.EdgeNext {
		return outgoing[0], nil
	}
	return model.Edge{}, fmt.Errorf("%w: %d eligible edges; pass --branch to select one", ErrBranchConflict, len(outgoing))
}

func matchPredicateEdges(outgoing []model.Edge, result any) (model.Edge, bool, error) {
	var matched []model.Edge
	for _, e := range outgoing {
		if e.Kind == model.EdgeBranch && e.Predicate != nil && EvalPredicate(e.Predicate, result) {
			matched = append(matched, e)
		}
	}
	if len(matched) == 1 {
		return matched[0], true, nil
	}
	if len(matched) > 1 {
		return model.Edge{}, false, fmt.Errorf("%w: %d branch predicates matched", ErrBranchConflict, len(matched))
	}
	return model.Edge{}, false, nil
}

// Verify validates artifactPath against the pinned skill's OutputSchema and
// records the result in the session. It NEVER finishes the session or runs cleanup (§9.3).
func Verify(ctx context.Context, sStore *Store, sessionID string, artifactPath string) (*VerifyResult, error) {
	artifactPath, err := filepath.Abs(artifactPath)
	if err != nil {
		return nil, fmt.Errorf("resolve artifact path: %w", err)
	}
	raw, err := os.ReadFile(artifactPath)
	if err != nil {
		return nil, fmt.Errorf("read artifact %q: %w", artifactPath, err)
	}
	sum := sha256.Sum256(raw)
	artHash := "sha256:" + hex.EncodeToString(sum[:])

	var parsed any
	var parseErrs []string
	if err := DecodeJSON(raw, &parsed); err != nil {
		parseErrs = []string{fmt.Sprintf("invalid JSON artifact: %v", err)}
	}

	var rec VerificationRecord
	sess, err := sStore.Mutate(sessionID, func(s *Session) (bool, error) {
		snap, err := loadPinnedSnapshot(ctx, s)
		if err != nil {
			return false, err
		}
		errs := parseErrs
		if len(errs) == 0 {
			errs = ValidateJSONSchema(snap.skill.OutputSchema, parsed)
			errs = append(errs, ValidateSessionEvidence(snap.skill.OutputSchema, s, parsed)...)
		}
		rec = VerificationRecord{
			Passed:         len(errs) == 0,
			ArtifactPath:   artifactPath,
			ArtifactSHA256: artHash,
			Errors:         errs,
			VerifiedAt:     nowRFC3339(),
			ScriptRunCount: len(s.ScriptRuns),
		}
		s.Verifications = append(s.Verifications, rec)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return &VerifyResult{
		SessionID: sess.SessionID,
		Revision:  sess.Revision,
		Status:    sess.Status,
		Record:    rec,
	}, nil
}

// Resume reconstructs a bounded recovery payload without prior LLM history (§9.3).
func Resume(ctx context.Context, sStore *Store, sessionID string, maxBytes int) (*ResumeResult, error) {
	sess, err := sStore.Load(sessionID)
	if err != nil {
		return nil, err
	}
	snap, err := loadPinnedSnapshot(ctx, sess)
	if err != nil {
		return nil, err
	}
	res := buildResumePayload(sess, snap)
	if maxBytes > 0 {
		if err := applyResumeBudget(res, maxBytes); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func buildResumePayload(sess *Session, snap *publishedSnapshot) *ResumeResult {
	remaining := 0
	if sess.MaxSteps > sess.StepCount {
		remaining = sess.MaxSteps - sess.StepCount
	}
	res := &ResumeResult{
		SessionID:       sess.SessionID,
		SkillName:       sess.SkillName,
		SkillID:         sess.SkillID,
		Version:         sess.Version,
		Revision:        sess.Revision,
		PinnedLSN:       sess.PinnedLSN,
		Status:          sess.Status,
		Mode:            sess.Mode,
		CompletedNodes:  sess.CompletedNodes,
		NodeResults:     sess.NodeResults,
		Verifications:   sess.Verifications,
		RemainingBudget: remaining,
	}
	if sess.CurrentNode != "" {
		if n, ok := findNode(snap.nodes, sess.CurrentNode); ok {
			res.CurrentNode = &n
			res.Resources = boundNodeResources(n, snap.resources)
		}
	}
	if frontier := sess.activeFrontier(); len(frontier) > 1 {
		for _, id := range frontier {
			if n, ok := findNode(snap.nodes, id); ok {
				res.ActiveNodes = append(res.ActiveNodes, n)
			}
		}
		res.Resources = boundNodesResources(res.ActiveNodes, snap.resources)
	}
	return res
}

func applyResumeBudget(res *ResumeResult, maxBytes int) error {
	if withinBudget(res, maxBytes) {
		return nil
	}
	res.Truncated = true
	steps := []func(*ResumeResult){
		func(r *ResumeResult) { r.NodeResults = map[string]any{} },
		func(r *ResumeResult) { r.Resources = nil; r.Verifications = nil; r.ActiveNodes = nil },
		shrinkResumeNodePayload,
		func(r *ResumeResult) { r.CompletedNodes = nil; r.CurrentNode = nil },
	}
	for _, shed := range steps {
		shed(res)
		if withinBudget(res, maxBytes) {
			return nil
		}
	}
	return fmt.Errorf("%w: max_bytes=%d is smaller than minimal recovery payload", ErrBudgetExceeded, maxBytes)
}

func withinBudget(res *ResumeResult, maxBytes int) bool {
	raw, err := json.Marshal(res)
	return err == nil && len(raw) <= maxBytes
}

func shrinkResumeNodePayload(res *ResumeResult) {
	if res.CurrentNode == nil {
		return
	}
	n := *res.CurrentNode
	n.Fewshot = nil
	n.InputSchema = nil
	n.OutputSchema = nil
	n.Tools = nil
	n.Scripts = nil
	n.References = nil
	n.Assets = nil
	if len(n.Instructions) > 64 {
		n.Instructions = n.Instructions[:64]
	}
	res.CurrentNode = &n
}

// Finish finalizes a ready_to_finish session (enforcing verification if an
// OutputSchema is declared, unless force is true) and runs typed cleanup (§9.3).
func Finish(ctx context.Context, sStore *Store, sessionID string, force bool) (*FinalizeResult, error) {
	var outcome *FinalizeResult
	_, err := sStore.Mutate(sessionID, func(sess *Session) (bool, error) {
		snap, err := loadPinnedSnapshot(ctx, sess)
		if err != nil {
			return false, err
		}
		if err := finishSession(sess, snap.skill.OutputSchema, force); err != nil {
			return false, err
		}
		sess.CleanupState = runTypedCleanup(sStore, sess)
		outcome = &FinalizeResult{
			SessionID:    sess.SessionID,
			Revision:     sess.Revision + 1,
			Status:       sess.Status,
			Forced:       sess.ForcedFinish,
			CleanupState: sess.CleanupState,
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func finishSession(sess *Session, outputSchema *model.JSONSchema, force bool) error {
	var evidenceErr error
	if !force && sess.Status == StatusReadyToFinish {
		evidenceErr = finishEvidence(sess, outputSchema)
	}
	if sess.markFinished(force, evidenceErr == nil) {
		return nil
	}
	if evidenceErr != nil {
		return evidenceErr
	}
	if sess.Status == StatusFinished || sess.Status == StatusAborted {
		return fmt.Errorf("%w: session %s is already %s", ErrSessionConflict, sess.SessionID, sess.Status)
	}
	return fmt.Errorf("%w: session %s is %s, must reach a terminal node (ready_to_finish) before finish",
		ErrSessionConflict, sess.SessionID, sess.Status)
}

func finishEvidence(sess *Session, outputSchema *model.JSONSchema) error {
	if HasBoundEvidence(outputSchema) {
		return checkBoundEvidenceFinish(outputSchema, sess)
	}
	if outputSchema != nil && !hasPassingVerification(sess.Verifications) {
		return fmt.Errorf("%w: run verify before finish or pass --force", ErrVerificationRequired)
	}
	return nil
}

func checkBoundEvidenceFinish(schema *model.JSONSchema, sess *Session) error {
	if err := checkBoundFinish(sess); err != nil {
		return err
	}
	return recheckEvidenceFiles(schema, sess)
}

func checkBoundFinish(sess *Session) error {
	n := len(sess.Verifications)
	if sess.PendingScriptRuns != 0 || n == 0 {
		return fmt.Errorf("%w: verify after all script runs complete", ErrVerificationRequired)
	}
	current := sess.Verifications[n-1]
	if !current.Passed || current.ScriptRunCount != len(sess.ScriptRuns) {
		return fmt.Errorf("%w: verify against current script evidence before finish", ErrVerificationRequired)
	}
	raw, err := os.ReadFile(current.ArtifactPath)
	if err != nil {
		return fmt.Errorf("%w: read verified artifact: %v", ErrVerificationRequired, err)
	}
	sum := sha256.Sum256(raw)
	if "sha256:"+hex.EncodeToString(sum[:]) != current.ArtifactSHA256 {
		return fmt.Errorf("%w: verify the changed artifact before finish", ErrVerificationRequired)
	}
	return nil
}

func hasPassingVerification(records []VerificationRecord) bool {
	for _, r := range records {
		if r.Passed {
			return true
		}
	}
	return false
}

// Abort explicitly terminates a non-terminal session and runs typed cleanup (§9.3).
func Abort(ctx context.Context, sStore *Store, sessionID string) (*FinalizeResult, error) {
	var outcome *FinalizeResult
	_, err := sStore.Mutate(sessionID, func(sess *Session) (bool, error) {
		if !sess.markAborted() {
			return false, fmt.Errorf("%w: session %s is already %s", ErrSessionConflict, sess.SessionID, sess.Status)
		}
		sess.CleanupState = runTypedCleanup(sStore, sess)
		outcome = &FinalizeResult{
			SessionID:    sess.SessionID,
			Revision:     sess.Revision + 1,
			Status:       sess.Status,
			CleanupState: sess.CleanupState,
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// runTypedCleanup executes only the closed set of typed, idempotent cleanup
// actions (§9.3, §12). Arbitrary shell commands are never executed.
func runTypedCleanup(sStore *Store, sess *Session) string {
	scratchDir, err := sStore.ScratchDir(sess.SessionID)
	if err != nil {
		return CleanupIndeterminate
	}
	// Always remove session scratch if requested (or by default when policy is empty).
	if len(sess.CleanupPolicy) == 0 {
		if rmErr := os.RemoveAll(scratchDir); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return CleanupIndeterminate
		}
		return CleanupDone
	}
	for _, action := range sess.CleanupPolicy {
		if !applyCleanupAction(scratchDir, action) {
			return CleanupIndeterminate
		}
	}
	return CleanupDone
}

func applyCleanupAction(scratchDir string, action model.CleanupAction) bool {
	switch action.Type {
	case model.CleanupRemoveSessionScratch:
		err := os.RemoveAll(scratchDir)
		return err == nil || errors.Is(err, os.ErrNotExist)
	case model.CleanupReleaseSessionResource:
		return releaseSessionResource(scratchDir, action.Target)
	default:
		return false
	}
}

// releaseSessionResource removes a session-scoped resource inside scratchDir.
// An empty or escaping target cannot be safely released and yields indeterminate.
func releaseSessionResource(scratchDir string, target string) bool {
	cleaned := strings.TrimSpace(target)
	if cleaned == "" || filepath.IsAbs(cleaned) {
		return false
	}
	base := filepath.Clean(scratchDir)
	full := filepath.Clean(filepath.Join(base, cleaned))
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	err = os.RemoveAll(full)
	return err == nil || errors.Is(err, os.ErrNotExist)
}

func findNode(nodes []model.Node, id string) (model.Node, bool) {
	for _, n := range nodes {
		if n.ID == id {
			return n, true
		}
	}
	return model.Node{}, false
}

func outgoingForwardEdges(edges []model.Edge, from string) []model.Edge {
	var out []model.Edge
	for _, e := range edges {
		if e.From == from && (e.Kind == model.EdgeNext || e.Kind == model.EdgeBranch) {
			out = append(out, e)
		}
	}
	return out
}

func outgoingByKind(edges []model.Edge, from string, kind model.EdgeKind) []model.Edge {
	var out []model.Edge
	for _, e := range edges {
		if e.From == from && e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func boundNodeResources(node model.Node, all []model.Resource) []model.Resource {
	wanted := map[string]bool{}
	for _, id := range node.Scripts {
		wanted[id] = true
	}
	for _, id := range node.References {
		wanted[id] = true
	}
	for _, id := range node.Assets {
		wanted[id] = true
	}
	if len(wanted) == 0 {
		return []model.Resource{}
	}
	var out []model.Resource
	for _, r := range all {
		if wanted[r.ID] || wanted[r.Name] {
			out = append(out, r)
		}
	}
	return out
}
