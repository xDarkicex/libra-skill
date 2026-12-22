package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/runner"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// reportedError wraps a coded error whose failure envelope has already been
// written (with structured payload data) so Run does not emit a duplicate error.
type reportedError struct {
	err error
}

// Error returns the wrapped error message without re-emitting an envelope.
func (e *reportedError) Error() string { return e.err.Error() }

// Unwrap returns the underlying coded error so [errors.As] and [errors.Is] inspect its exit code.
func (e *reportedError) Unwrap() error { return e.err }

// bindRunnerCommands attaches real handlers to trust, untrust, and script.
func bindRunnerCommands(root *cobra.Command, opts *options) {
	bindSurface(root, "trust", func(cmd *cobra.Command, args []string) error { return runTrust(cmd, opts, args[0], args[1]) })
	bindSurface(root, "untrust", func(cmd *cobra.Command, args []string) error { return runUntrust(cmd, opts, args[0], args[1]) })
	bindSurface(root, "script", func(cmd *cobra.Command, args []string) error { return runScript(cmd, opts, args) })
}

func runTrust(cmd *cobra.Command, opts *options, skillName string, scriptName string) error {
	skill, res, err := resolvePublishedScript(cmd.Context(), opts, skillName, scriptName)
	if err != nil {
		return err
	}
	entry, err := runner.NewTrustStore(opts.paths.root).Approve(skill.SkillID, skill.Name, res.Name, res.SHA256)
	if err != nil {
		return mapRunnerError(err)
	}
	text := fmt.Sprintf("trusted %s/%s (sha256:%s)", skill.Name, res.Name, res.SHA256[:12])
	return writeOK(cmd, opts, "trust", entry, text)
}

func runUntrust(cmd *cobra.Command, opts *options, skillName string, scriptName string) error {
	skill, canonicalName, err := resolveUntrustTarget(cmd.Context(), opts, skillName, scriptName)
	if err != nil {
		return err
	}
	removed, err := runner.NewTrustStore(opts.paths.root).Revoke(skill.SkillID, canonicalName)
	if err != nil {
		return mapRunnerError(err)
	}
	payload := map[string]any{"skill": skill.Name, "script": canonicalName, "revoked": removed}
	return writeOK(cmd, opts, "untrust", payload, fmt.Sprintf("revoked %d approval(s) for %s/%s", removed, skill.Name, canonicalName))
}

func resolveUntrustTarget(ctx context.Context, opts *options, skillName string, scriptRef string) (*model.Skill, string, error) {
	skill, res, err := resolvePublishedScript(ctx, opts, skillName, scriptRef)
	if err == nil {
		return skill, res.Name, nil
	}
	if errs.CodeOf(err) != errs.CodeNotFound {
		return nil, "", err
	}
	dir, _, dirErr := resolveSkillDir(opts, skillName)
	if dirErr != nil {
		return nil, "", dirErr
	}
	st, openErr := store.OpenExisting(ctx, dir, skillName)
	if openErr != nil {
		return nil, "", mapStoreError(openErr)
	}
	defer st.Close()
	sk, skErr := st.PublishedSkill(ctx)
	if skErr != nil {
		return nil, "", mapStoreError(skErr)
	}
	return sk, scriptRef, nil
}

func runScript(cmd *cobra.Command, opts *options, args []string) error {
	skillName := args[0]
	scriptName := args[1]
	scriptArgs := args[2:]

	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return err
	}
	sessID, _ := cmd.Flags().GetString("session")
	res, err := runner.Run(cmd.Context(), runner.ExecRequest{
		Observe:    opts.observe,
		Root:       opts.paths.root,
		SkillDir:   dir,
		SkillName:  skillName,
		ScriptName: scriptName,
		Args:       scriptArgs,
		SessionID:  sessID,
	})
	if err != nil {
		return handleScriptError(cmd, opts, res, err)
	}
	return writeOK(cmd, opts, "script", res, res.Stdout)
}

func handleScriptError(cmd *cobra.Command, opts *options, res *runner.ExecResult, err error) error {
	mapped := mapRunnerError(err)
	if res == nil {
		return mapped
	}
	code := errs.CodeOf(mapped)
	printer := opts.printer(cmd)
	if writeErr := printer.FailWithData("script", code, errs.Kind(code), mapped.Error(), res); writeErr != nil {
		return errs.New(errs.CodeFailed, "write output: %v", writeErr)
	}
	return &reportedError{err: mapped}
}

func resolvePublishedScript(ctx context.Context, opts *options, skillName string, scriptName string) (*model.Skill, model.Resource, error) {
	dir, _, err := resolveSkillDir(opts, skillName)
	if err != nil {
		return nil, model.Resource{}, err
	}
	st, err := store.OpenExisting(ctx, dir, skillName)
	if err != nil {
		return nil, model.Resource{}, mapStoreError(err)
	}
	defer st.Close()
	skill, lsn, err := latestSkillAndLSN(ctx, st)
	if err != nil {
		return nil, model.Resource{}, mapStoreError(err)
	}
	res, err := findScriptResource(ctx, st, lsn, skillName, scriptName)
	if err != nil {
		return nil, model.Resource{}, err
	}
	return skill, res, nil
}

func latestSkillAndLSN(ctx context.Context, st *store.Store) (*model.Skill, uint64, error) {
	skill, err := st.PublishedSkill(ctx)
	if err != nil {
		return nil, 0, err
	}
	lsn := skill.PublishedLSN
	if lsn == 0 {
		lsn, err = st.LatestLSN(ctx)
		if err != nil {
			return nil, 0, err
		}
	}
	return skill, lsn, nil
}

func findScriptResource(ctx context.Context, st *store.Store, lsn uint64, skillName string, scriptName string) (model.Resource, error) {
	resources, err := st.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		return model.Resource{}, mapStoreError(err)
	}
	for _, r := range resources {
		if r.Kind == model.ResourceScript && (r.Name == scriptName || r.ID == scriptName) {
			return r, nil
		}
	}
	return model.Resource{}, errs.NotFound("script %q not declared in %q", scriptName, skillName)
}

func mapRunnerError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, runner.ErrUntrustedScript),
		errors.Is(err, runner.ErrScriptNotDeclared),
		errors.Is(err, runner.ErrPathContainment),
		errors.Is(err, runner.ErrModeRefused):
		return errs.Refused("%v", err)
	case errors.Is(err, runner.ErrScriptTimeout),
		errors.Is(err, runner.ErrInputCapExceeded),
		errors.Is(err, runner.ErrOutputCapExceeded):
		return errs.Indeterminate("%v", err)
	case errors.Is(err, runner.ErrScriptFailed):
		return errs.New(errs.CodeFailed, "%v", err)
	default:
		return mapSessionError(err)
	}
}
