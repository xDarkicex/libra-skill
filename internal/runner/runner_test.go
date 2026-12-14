package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func publishScriptSkill(t *testing.T, root string, name string, mode model.ExecutionMode, scriptBody string, readOnly bool) (string, *store.PublishResult) {
	t.Helper()
	dir := registry.SkillDirPath(root, name)
	cache := registry.NewCache(root)
	if _, err := store.CreateDraft(dir, name, store.CreateOptions{
		Kind: model.SkillWorkflow, Description: "Script skill", Mode: mode, MaxSteps: 5,
	}); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}
	scriptFile := filepath.Join(dir, store.ScriptsDir, "helper.sh")
	if err := os.WriteFile(scriptFile, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Nodes = []model.Node{{ID: "n1", Kind: model.NodeStep, Scripts: []string{"helper.sh"}}}
		d.Resources = []model.DraftResource{{
			Resource: model.Resource{
				ID: "helper", Name: "helper.sh", Kind: model.ResourceScript,
				MediaType: "text/x-shellscript", ReadOnly: readOnly,
			},
			SourcePath: filepath.Join(store.ScriptsDir, "helper.sh"),
		}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	pub, err := store.Publish(context.Background(), dir, cache, "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	return dir, pub
}

func TestUntrustedAndModifiedScriptRefused(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, pub := publishScriptSkill(t, root, "s1", model.ModeAutonomous, "#!/bin/sh\necho v1\n", true)

	// Untrusted script is refused.
	if _, err := Run(ctx, ExecRequest{Root: root, SkillDir: dir, SkillName: "s1", ScriptName: "helper.sh"}); !errors.Is(err, ErrUntrustedScript) {
		t.Fatalf("untrusted Run err = %v, want ErrUntrustedScript", err)
	}

	// Approve v1 hash and execute.
	hash1 := pub.Publication.ResourceManifest["helper"]
	if _, err := NewTrustStore(root).Approve(pub.Skill.SkillID, "s1", "helper.sh", hash1); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	res, err := Run(ctx, ExecRequest{Root: root, SkillDir: dir, SkillName: "s1", ScriptName: "helper.sh"})
	if err != nil || strings.TrimSpace(res.Stdout) != "v1" {
		t.Fatalf("trusted Run = %+v, err=%v", res, err)
	}

	// Modify script and publish rev 2 -> old trust must NOT authorize changed content!
	scriptFile := filepath.Join(dir, store.ScriptsDir, "helper.sh")
	_ = os.WriteFile(scriptFile, []byte("#!/bin/sh\necho v2-changed\n"), 0o755)
	if _, err := store.Publish(ctx, dir, registry.NewCache(root), "", store.PublishOptions{ExpectedBase: 1, Version: "2.0.0"}); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	if _, err := Run(ctx, ExecRequest{Root: root, SkillDir: dir, SkillName: "s1", ScriptName: "helper.sh"}); !errors.Is(err, ErrUntrustedScript) {
		t.Fatalf("changed script Run err = %v, want ErrUntrustedScript", err)
	}
}

func TestModeGatePathContainmentAndEnvAllowlist(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	body := "#!/bin/sh\necho SECRET=${TEST_SECRET_TOKEN:-unset} SCRATCH=${LIBRA_SKILL_SCRATCH}\n"
	dir, pub := publishScriptSkill(t, root, "s2", model.ModeReadOnly, body, false)
	hash := pub.Publication.ResourceManifest["helper"]
	_, _ = NewTrustStore(root).Approve(pub.Skill.SkillID, "s2", "helper.sh", hash)

	// Non-read-only script refused under ModeReadOnly.
	if _, err := Run(ctx, ExecRequest{Root: root, SkillDir: dir, SkillName: "s2", ScriptName: "helper.sh"}); !errors.Is(err, ErrModeRefused) {
		t.Fatalf("read_only gate err = %v, want ErrModeRefused", err)
	}
	// Path traversal refused.
	if _, err := Run(ctx, ExecRequest{Root: root, SkillDir: dir, SkillName: "s2", ScriptName: "../etc/passwd"}); !errors.Is(err, ErrPathContainment) {
		t.Fatalf("traversal err = %v, want ErrPathContainment", err)
	}

	// Symlink escape refused by VerifyContainedPath.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	_ = os.WriteFile(outside, []byte("x"), 0o644)
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "escape")
	_ = os.Symlink(outside, link)
	if err := VerifyContainedPath(linkDir, link); !errors.Is(err, ErrPathContainment) {
		t.Fatalf("symlink escape err = %v, want ErrPathContainment", err)
	}

	// Env allowlist strips parent secrets.
	t.Setenv("TEST_SECRET_TOKEN", "top-secret")
	dirRO, pubRO := publishScriptSkill(t, root, "s2ro", model.ModeReadOnly, body, true)
	_, _ = NewTrustStore(root).Approve(pubRO.Skill.SkillID, "s2ro", "helper.sh", pubRO.Publication.ResourceManifest["helper"])
	res, err := Run(ctx, ExecRequest{Root: root, SkillDir: dirRO, SkillName: "s2ro", ScriptName: "helper.sh"})
	if err != nil || !strings.Contains(res.Stdout, "SECRET=unset") {
		t.Fatalf("env allowlist failed: res=%+v, err=%v", res, err)
	}
}

func TestTimeoutProcessGroupKillOutputCapAndExitCodeAsData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// 1. Timeout kills process group promptly.
	dirT, pubT := publishScriptSkill(t, root, "slow", model.ModeAutonomous, "#!/bin/sh\nsleep 10 &\nwait\n", true)
	_, _ = NewTrustStore(root).Approve(pubT.Skill.SkillID, "slow", "helper.sh", pubT.Publication.ResourceManifest["helper"])
	start := time.Now()
	_, err := Run(ctx, ExecRequest{
		Root: root, SkillDir: dirT, SkillName: "slow", ScriptName: "helper.sh",
		TimeoutOverride: 150 * time.Millisecond,
	})
	if !errors.Is(err, ErrScriptTimeout) || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout err = %v (took %v), want ErrScriptTimeout quickly", err, time.Since(start))
	}

	// 2. Output cap kills noisy script.
	dirC, pubC := publishScriptSkill(t, root, "noisy", model.ModeAutonomous, "#!/bin/sh\nhead -c 2048 /dev/zero | tr '\\0' 'A'\n", true)
	_, _ = NewTrustStore(root).Approve(pubC.Skill.SkillID, "noisy", "helper.sh", pubC.Publication.ResourceManifest["helper"])
	if _, err := Run(ctx, ExecRequest{
		Root: root, SkillDir: dirC, SkillName: "noisy", ScriptName: "helper.sh", MaxOutputBytes: 256,
	}); !errors.Is(err, ErrOutputCapExceeded) {
		t.Fatalf("output cap err = %v, want ErrOutputCapExceeded", err)
	}

	// 3. Nonzero child exit code 2 is returned in ExecResult.ExitCode with ErrScriptFailed.
	dirE, pubE := publishScriptSkill(t, root, "exit2", model.ModeAutonomous, "#!/bin/sh\necho fail >&2\nexit 2\n", true)
	_, _ = NewTrustStore(root).Approve(pubE.Skill.SkillID, "exit2", "helper.sh", pubE.Publication.ResourceManifest["helper"])
	res, err := Run(ctx, ExecRequest{Root: root, SkillDir: dirE, SkillName: "exit2", ScriptName: "helper.sh"})
	if !errors.Is(err, ErrScriptFailed) || res == nil || res.ExitCode != 2 {
		t.Fatalf("exit2 = %+v, err=%v; want ExitCode=2 and ErrScriptFailed", res, err)
	}
}

func TestSessionPinnedScriptSurvivesRepublish(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, pub1 := publishScriptSkill(t, root, "pinned-s", model.ModeAutonomous, "#!/bin/sh\necho pinned-v1\n", true)
	_, _ = NewTrustStore(root).Approve(pub1.Skill.SkillID, "pinned-s", "helper.sh", pub1.Publication.ResourceManifest["helper"])

	sStore := session.NewStore(root)
	started, err := session.Start(ctx, sStore, dir, "pinned-s", session.StartOptions{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Publish v2 with different script content.
	_ = os.WriteFile(filepath.Join(dir, store.ScriptsDir, "helper.sh"), []byte("#!/bin/sh\necho newer-v2\n"), 0o755)
	if _, err := store.Publish(ctx, dir, registry.NewCache(root), "", store.PublishOptions{ExpectedBase: 1, Version: "2.0.0"}); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}

	// Running with --session still executes pinned-v1 bytes and logs ScriptRuns!
	res, err := Run(ctx, ExecRequest{
		Root: root, SkillDir: dir, SkillName: "pinned-s", ScriptName: "helper.sh",
		SessionID: started.Session.SessionID,
	})
	if err != nil || strings.TrimSpace(res.Stdout) != "pinned-v1" {
		t.Fatalf("session-pinned script = %+v, err=%v; want pinned-v1", res, err)
	}
	sessAfter, err := sStore.Load(started.Session.SessionID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	assertRecordedScriptExit(t, sessAfter, 0)

	// Verify session scratch dir has owner-only 0700 permissions.
	scratch, _ := sStore.ScratchDir(started.Session.SessionID)
	info, err := os.Stat(scratch)
	if err != nil {
		t.Fatalf("stat scratch: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("scratch permissions = %04o, want 0700", perm)
	}
}

func TestMalformedShortHashDoesNotPanic(t *testing.T) {
	resolved := &resolvedScript{
		skill:    model.Skill{SkillID: "id-1", Name: "s"},
		resource: model.Resource{Name: "bad.sh", SHA256: "short", ReadOnly: true},
		mode:     model.ModeReadOnly,
	}
	err := enforcePolicyAndTrust(t.TempDir(), resolved)
	if !errors.Is(err, ErrPathContainment) {
		t.Fatalf("enforcePolicyAndTrust(short hash) = %v, want ErrPathContainment", err)
	}
}

func TestKillProcessGroupHandlesNilAndExitedProcess(t *testing.T) {
	if err := killProcessGroup(nil); err != nil {
		t.Fatalf("killProcessGroup(nil) = %v, want nil", err)
	}
	if err := killProcessGroup(&exec.Cmd{}); err != nil {
		t.Fatalf("killProcessGroup(empty cmd) = %v, want nil", err)
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	if err := killProcessGroup(cmd); err != nil {
		t.Fatalf("killProcessGroup(exited) = %v, want nil (ESRCH ignored)", err)
	}
}

func TestRunnerRecordsNonZeroSessionScriptExit(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, pub := publishScriptSkill(t, root, "nz-s", model.ModeReadOnly, "#!/bin/sh\necho '{\"status\":\"indeterminate\"}'\nexit 3\n", true)
	hash := pub.Publication.ResourceManifest["helper"]
	if _, err := NewTrustStore(root).Approve(pub.Skill.SkillID, "nz-s", "helper.sh", hash); err != nil {
		t.Fatalf("approve: %v", err)
	}
	sStore := session.NewStore(root)
	started, err := session.Start(ctx, sStore, dir, "nz-s", session.StartOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	res, err := Run(ctx, ExecRequest{
		Root: root, SkillDir: dir, SkillName: "nz-s", ScriptName: "helper.sh",
		SessionID: started.Session.SessionID,
	})
	if !errors.Is(err, ErrScriptFailed) || res == nil || res.ExitCode != 3 {
		t.Fatalf("expected ErrScriptFailed exit 3, got res=%+v err=%v", res, err)
	}
	loaded, err := sStore.Load(started.Session.SessionID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	assertRecordedScriptExit(t, loaded, 3)
}

func assertRecordedScriptExit(t *testing.T, sess *session.Session, wantExit int) {
	t.Helper()
	if len(sess.ScriptRuns) != 1 || sess.ScriptRuns[0].ExitCode != wantExit {
		t.Fatalf("expected 1 recorded script run with exit %d, got %+v", wantExit, sess.ScriptRuns)
	}
}
