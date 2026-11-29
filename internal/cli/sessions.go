package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/output"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// bindSessionCommands attaches real handlers to the P0.2 workflow & session
// commands already declared in commandSurface.
func bindSessionCommands(root *cobra.Command, opts *options) {
	bindSurface(root, "start", func(cmd *cobra.Command, args []string) error { return runStart(cmd, opts, args[0]) })
	bindSurface(root, "next", func(cmd *cobra.Command, args []string) error { return runNext(cmd, opts, args[0]) })
	bindSurface(root, "verify", func(cmd *cobra.Command, _ []string) error { return runVerify(cmd, opts) })
	bindSurface(root, "resume", func(cmd *cobra.Command, args []string) error { return runResume(cmd, opts, args[0]) })
	bindSurface(root, "finish", func(cmd *cobra.Command, _ []string) error { return runFinish(cmd, opts) })
	bindSurface(root, "abort", func(cmd *cobra.Command, _ []string) error { return runAbort(cmd, opts) })
	bindSessionsSubcommands(root, opts)
}

func bindSessionsSubcommands(root *cobra.Command, opts *options) {
	var group *cobra.Command
	for _, sub := range root.Commands() {
		if sub.Name() == "sessions" {
			group = sub
			break
		}
	}
	if group == nil {
		return
	}
	markImplemented(group)
	bindSurface(group, "list", func(cmd *cobra.Command, _ []string) error { return runSessionsList(cmd, opts) })
	bindSurface(group, "show", func(cmd *cobra.Command, args []string) error { return runSessionsShow(cmd, opts, args[0]) })
	bindSurface(group, "abandon", func(cmd *cobra.Command, args []string) error { return runSessionsAbandon(cmd, opts, args[0]) })
	bindSurface(group, "prune", func(cmd *cobra.Command, _ []string) error { return runSessionsPrune(cmd, opts) })
}

func runStart(cmd *cobra.Command, opts *options, skillName string) error {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	parentID, _ := cmd.Flags().GetString("parent-session")
	sStore := session.NewStore(opts.paths.root)
	res, err := session.Start(cmd.Context(), sStore, dir, skillName, session.StartOptions{
		ParentSessionID: parentID,
		DepResolver:     buildDepPinResolver(opts),
	})
	if err != nil {
		return mapSessionError(err)
	}
	text := fmt.Sprintf("started session %s for %s at node %s (lsn %d)",
		res.Session.SessionID, skillName, res.Node.ID, res.Session.PinnedLSN)
	return writeSessionOK(cmd, opts, "start", res.Session.SessionID, res.Session.Revision, res, text)
}

func buildDepPinResolver(opts *options) session.DepResolver {
	return func(ctx context.Context, dep model.Dependency) (session.PinnedDep, error) {
		dir, _, err := resolveSkillDir(opts, dep.TargetSkill)
		if err != nil {
			return session.PinnedDep{}, err
		}
		st, err := store.OpenExisting(ctx, dir, dep.TargetSkill)
		if err != nil {
			return session.PinnedDep{}, err
		}
		defer st.Close()
		sk, err := st.PublishedSkill(ctx)
		if err != nil {
			return session.PinnedDep{}, err
		}
		if dep.VersionConstraint != "" {
			ok, matchErr := session.MatchConstraint(sk.Version, dep.VersionConstraint)
			if matchErr != nil {
				return session.PinnedDep{}, fmt.Errorf("version check for %s: %w", dep.TargetSkill, matchErr)
			}
			if !ok {
				return session.PinnedDep{}, fmt.Errorf("%s version %q does not satisfy %q", dep.TargetSkill, sk.Version, dep.VersionConstraint)
			}
		}
		return session.PinnedDep{
			SkillID:  sk.SkillID,
			DBID:     sk.DBID,
			Revision: sk.Revision,
			LSN:      sk.PublishedLSN,
		}, nil
	}
}

func runNext(cmd *cobra.Command, opts *options, skillName string) error {
	req, err := parseNextRequest(cmd, skillName)
	if err != nil {
		return err
	}
	sStore := session.NewStore(opts.paths.root)
	res, err := session.Next(cmd.Context(), sStore, req)
	if err != nil {
		return mapSessionError(err)
	}
	text := renderNextText(res)
	return writeSessionOK(cmd, opts, "next", res.SessionID, res.Revision, res, text)
}

func parseNextRequest(cmd *cobra.Command, skillName string) (session.NextRequest, error) {
	sessID, _ := cmd.Flags().GetString("session")
	from, _ := cmd.Flags().GetString("from")
	resultRaw, _ := cmd.Flags().GetString("result")
	branch, _ := cmd.Flags().GetString("branch")
	statusVal, _ := cmd.Flags().GetString("status")
	reqID, _ := cmd.Flags().GetString("request-id")

	resultVal, err := parseResultPayload(resultRaw)
	if err != nil {
		return session.NextRequest{}, err
	}
	return session.NextRequest{
		SkillName: skillName,
		SessionID: sessID,
		From:      from,
		Result:    resultVal,
		Branch:    branch,
		Status:    statusVal,
		RequestID: reqID,
	}, nil
}

func parseResultPayload(raw string) (any, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var bytes []byte
	if strings.HasPrefix(raw, "@") {
		b, err := os.ReadFile(strings.TrimPrefix(raw, "@"))
		if err != nil {
			return nil, errs.Usage("read --result file: %v", err)
		}
		bytes = b
	} else {
		bytes = []byte(raw)
	}
	var val any
	if err := json.Unmarshal(bytes, &val); err != nil {
		return nil, errs.Usage("parse --result JSON: %v", err)
	}
	return val, nil
}

func renderNextText(res *session.NextResult) string {
	if res.Terminal {
		return fmt.Sprintf("session %s reached terminal node (status=%s)", res.SessionID, res.Status)
	}
	if res.Node != nil {
		return fmt.Sprintf("session %s advanced to node %s (step %d/%d)", res.SessionID, res.Node.ID, res.StepCount, res.MaxSteps)
	}
	return fmt.Sprintf("session %s status=%s", res.SessionID, res.Status)
}

func runVerify(cmd *cobra.Command, opts *options) error {
	sessID, _ := cmd.Flags().GetString("session")
	artifact, _ := cmd.Flags().GetString("artifact")
	sStore := session.NewStore(opts.paths.root)
	res, err := session.Verify(cmd.Context(), sStore, sessID, artifact)
	if err != nil {
		return mapSessionError(err)
	}
	state := "passed"
	if !res.Record.Passed {
		state = "failed"
	}
	text := fmt.Sprintf("verify %s for session %s (%s)", state, res.SessionID, res.Record.ArtifactSHA256)
	return writeSessionOK(cmd, opts, "verify", res.SessionID, res.Revision, res, text)
}

func runResume(cmd *cobra.Command, opts *options, sessID string) error {
	maxBytes, _ := cmd.Flags().GetInt("max-bytes")
	sStore := session.NewStore(opts.paths.root)
	res, err := session.Resume(cmd.Context(), sStore, sessID, maxBytes)
	if err != nil {
		return mapSessionError(err)
	}
	nodeID := "<none>"
	if res.CurrentNode != nil {
		nodeID = res.CurrentNode.ID
	}
	text := fmt.Sprintf("resumed session %s (%s) status=%s node=%s", res.SessionID, res.SkillName, res.Status, nodeID)
	return writeSessionOK(cmd, opts, "resume", res.SessionID, res.Revision, res, text)
}

func runFinish(cmd *cobra.Command, opts *options) error {
	sessID, _ := cmd.Flags().GetString("session")
	force, _ := cmd.Flags().GetBool("force")
	sStore := session.NewStore(opts.paths.root)
	res, err := session.Finish(cmd.Context(), sStore, sessID, force)
	if err != nil {
		return mapSessionError(err)
	}
	text := fmt.Sprintf("finished session %s (cleanup=%s)", res.SessionID, res.CleanupState)
	return writeSessionOK(cmd, opts, "finish", res.SessionID, res.Revision, res, text)
}

func runAbort(cmd *cobra.Command, opts *options) error {
	sessID, _ := cmd.Flags().GetString("session")
	sStore := session.NewStore(opts.paths.root)
	res, err := session.Abort(cmd.Context(), sStore, sessID)
	if err != nil {
		return mapSessionError(err)
	}
	text := fmt.Sprintf("aborted session %s (cleanup=%s)", res.SessionID, res.CleanupState)
	return writeSessionOK(cmd, opts, "abort", res.SessionID, res.Revision, res, text)
}

func runSessionsList(cmd *cobra.Command, opts *options) error {
	skillFilter, _ := cmd.Flags().GetString("skill")
	sStore := session.NewStore(opts.paths.root)
	items, err := sStore.List(skillFilter)
	if err != nil {
		return mapSessionError(err)
	}
	payload := map[string]any{"count": len(items), "sessions": items}
	return writeOK(cmd, opts, "sessions list", payload, renderSessionsList(items))
}

func renderSessionsList(items []*session.Session) string {
	if len(items) == 0 {
		return "no sessions"
	}
	lines := make([]string, 0, len(items))
	for _, s := range items {
		nodes := s.CurrentNode
		if len(s.ActiveNodes) > 0 {
			nodes = strings.Join(s.ActiveNodes, ",")
		}
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s\tactive=%s\tsteps=%d/%d", s.SessionID, s.SkillName, s.Status, nodes, s.StepCount, s.MaxSteps))
	}
	return strings.Join(lines, "\n")
}

func runSessionsShow(cmd *cobra.Command, opts *options, sessID string) error {
	sStore := session.NewStore(opts.paths.root)
	sess, err := sStore.Load(sessID)
	if err != nil {
		return mapSessionError(err)
	}
	text := fmt.Sprintf("%s\t%s\t%s\tnode=%s", sess.SessionID, sess.SkillName, sess.Status, sess.CurrentNode)
	return writeSessionOK(cmd, opts, "sessions show", sess.SessionID, sess.Revision, sess, text)
}

func runSessionsAbandon(cmd *cobra.Command, opts *options, sessID string) error {
	sStore := session.NewStore(opts.paths.root)
	sess, err := sStore.Abandon(sessID)
	if err != nil {
		return mapSessionError(err)
	}
	text := fmt.Sprintf("abandoned session %s", sess.SessionID)
	return writeSessionOK(cmd, opts, "sessions abandon", sess.SessionID, sess.Revision, sess, text)
}

func runSessionsPrune(cmd *cobra.Command, opts *options) error {
	olderStr, _ := cmd.Flags().GetString("older-than")
	var olderThan time.Duration
	if olderStr != "" {
		d, err := time.ParseDuration(olderStr)
		if err != nil {
			return errs.Usage("invalid --older-than %q: %v", olderStr, err)
		}
		olderThan = d
	}
	sStore := session.NewStore(opts.paths.root)
	pruned, err := sStore.Prune(olderThan)
	if err != nil {
		return mapSessionError(err)
	}
	payload := map[string]any{"count": len(pruned), "pruned": pruned}
	return writeOK(cmd, opts, "sessions prune", payload, fmt.Sprintf("pruned %d session(s)", len(pruned)))
}

func writeSessionOK(cmd *cobra.Command, opts *options, name string, sessID string, rev int64, data any, text string) error {
	printer := opts.printer(cmd)
	err := printer.OK(name, output.Result{
		SessionID:       sessID,
		SessionRevision: rev,
		Data:            data,
		Text:            text,
	})
	if err != nil {
		return errs.New(errs.CodeFailed, "write output: %v", err)
	}
	return nil
}

func mapSessionError(err error) error {
	if err == nil {
		return nil
	}
	var coded *errs.Error
	if errors.As(err, &coded) {
		return err
	}
	switch {
	case errors.Is(err, session.ErrInvalidSessionID):
		return errs.Usage("%v", err)
	case errors.Is(err, session.ErrSessionNotFound),
		errors.Is(err, store.ErrDatabaseMissing),
		errors.Is(err, store.ErrSkillNotPublished),
		errors.Is(err, os.ErrNotExist):
		return errs.NotFound("%v", err)
	case errors.Is(err, session.ErrSessionConflict),
		errors.Is(err, session.ErrCursorConflict),
		errors.Is(err, session.ErrBranchConflict),
		errors.Is(err, session.ErrIdentityMismatch),
		errors.Is(err, session.ErrVerificationRequired):
		return errs.Conflict("%v", err)
	case errors.Is(err, session.ErrNotWorkflow),
		errors.Is(err, session.ErrBudgetExceeded):
		return errs.Refused("%v", err)
	case errors.Is(err, session.ErrSchemaValidation),
		errors.Is(err, session.ErrDependencyUnresolved):
		return errs.Config("%v", err)
	case errors.Is(err, registry.ErrLockTimeout):
		return errs.Unreachable("%v", err)
	default:
		return errs.New(errs.CodeFailed, "%v", err)
	}
}
