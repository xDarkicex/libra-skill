package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func buildSkillOptBinary(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "skillopt")
	cmd := exec.Command("go", "build", "-o", binPath, filepath.Join("..", "..", "skills", "skill-opt", "tools", "skillopt"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build skillopt binary: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func publishSkillOptPackage(t *testing.T, root string) {
	t.Helper()
	src := filepath.Join("..", "..", "skills", "skill-opt", "skill.yaml")
	mustRunOK(t, "ingest", "skill-opt", src, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "skill-opt", "--root", root, "--json")
	mustRunOK(t, "commit", "skill-opt", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	for _, script := range []string{
		"init_run_state.sh",
		"prepare_eval_store.sh",
		"clip_and_apply_patch.sh",
		"score_rollouts.sh",
		"record_step.sh",
		"mine_sessions.sh",
	} {
		mustRunOK(t, "trust", "skill-opt", script, "--root", root, "--json")
	}
}

func publishDemoTargetSkill(t *testing.T, root string) {
	t.Helper()
	tmpDir := t.TempDir()
	refDir := filepath.Join(tmpDir, "references")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "guide.md"), []byte("# Demo Guide\nBaseline guidance.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	yamlBody := `version: 1
entry_node: work
skill:
  name: demo-target
  display_name: Demo Target Skill
  kind: workflow
  mode: read_only
  max_steps: 5
  description: Demo workflow skill used to verify skill-opt end-to-end.
nodes:
  - id: work
    kind: step
    title: Perform task
    references: [guide]
    instructions: |
      Baseline instruction text.
      <!-- PROTECTED_START -->
      Never break output contract.
      <!-- PROTECTED_END -->
    output_schema:
      type: object
      required: [status]
      properties:
        status: {type: string}
edges: []
resources:
  - id: guide
    name: guide.md
    kind: reference
    source_path: references/guide.md
    media_type: text/markdown
    indexed: true
`
	yamlPath := filepath.Join(tmpDir, "skill.yaml")
	if err := os.WriteFile(yamlPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "ingest", "demo-target", yamlPath, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "demo-target", "--root", root, "--json")
	mustRunOK(t, "commit", "demo-target", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
}

func writeDemoManifest(t *testing.T, dir string, stepsPerEpoch int) string {
	t.Helper()
	manifest := map[string]any{
		"version":      1,
		"target_skill": "demo-target",
		"budget": map[string]any{
			"max_edits":         2,
			"max_chars_changed": 300,
			"steps_per_epoch":   stepsPerEpoch,
			"trials":            1,
		},
		"mutable_surfaces": []string{"node_instructions", "node_fewshot", "reference"},
		"gate": map[string]any{
			"min_delta":       0.1,
			"max_regressions": 0,
			"max_step_ratio":  1.5,
		},
		"train_tasks": []any{
			map[string]any{
				"id":     "train-1",
				"prompt": "Complete train task 1",
				"oracle_checks": []any{
					map[string]any{"name": "status_ok", "op": "json_path_eq", "path": "status", "value": "ok"},
				},
			},
		},
		"val_tasks": []any{
			map[string]any{
				"id":       "val-1",
				"prompt":   "Complete required val task 1",
				"required": true,
				"oracle_checks": []any{
					map[string]any{"name": "status_ok", "op": "json_path_eq", "path": "status", "value": "ok"},
				},
			},
		},
	}
	path := filepath.Join(dir, "manifest.json")
	writeSkillOptJSON(t, path, manifest)
	return path
}

func TestSkillOptOptimizePromoteAndRollback(t *testing.T) {
	buildSkillOptBinary(t)
	root := t.TempDir()
	publishSkillOptPackage(t, root)
	publishDemoTargetSkill(t, root)

	// Verify knowledge-only search works without a session.
	search := mustRunJSONData(t, "search", "rollback", "--skill", "skill-opt", "--root", root, "--json")
	if hits, ok := search["hits"].([]any); !ok || len(hits) == 0 {
		t.Fatalf("expected search hits for rollback in skill-opt, got %v", search)
	}

	workDir := t.TempDir()
	runDir := filepath.Join(workDir, "run")
	evalRoot := filepath.Join(workDir, "eval-root")
	manifestPath := writeDemoManifest(t, workDir, 2)

	started := mustRunJSONData(t, "start", "skill-opt", "--root", root, "--json")
	assertSkillOptNode(t, started, "scope")
	sid := started["session"].(map[string]any)["session_id"].(string)

	assertSkillOptNode(t, skillOptNext(t, root, sid, "scope", map[string]any{
		"mode": "optimize", "target_skill": "demo-target", "source_root": root,
		"run_dir": runDir, "manifest_path": manifestPath, "eval_root": evalRoot, "promotion_mode": "auto_commit",
	}), "init-run")

	showTarget := mustRunJSONData(t, "show", "demo-target", "--root", root, "--json")
	baseRev := int(showTarget["revision"].(float64))
	baseHash := showTarget["content_hash"].(string)

	initRes := skillOptScript(t, root, sid, "init_run_state.sh", map[string]any{
		"run_dir": runDir, "manifest_path": manifestPath, "base_revision": baseRev, "base_content_hash": baseHash,
	})
	snapPath := filepath.Join(runDir, "surface_snapshot.json")
	prepRes := skillOptScript(t, root, sid, "prepare_eval_store.sh", map[string]any{
		"source_root": root, "eval_root": evalRoot, "target_skill": "demo-target", "snapshot_path": snapPath, "manifest_path": manifestPath,
	})
	mustRunOK(t, "reindex", "--root", evalRoot, "--json")

	assertSkillOptNode(t, skillOptNext(t, root, sid, "init-run", map[string]any{
		"step": int(initRes["step"].(float64)), "epoch": int(initRes["epoch"].(float64)),
		"slow_update_due": initRes["slow_update_due"], "base_revision": baseRev, "base_content_hash": baseHash,
		"eval_root": prepRes["eval_root"], "surface_snapshot_path": snapPath,
		"train_task_ids": initRes["train_task_ids"], "val_task_ids": initRes["val_task_ids"],
	}), "train-rollout")

	trainScore := skillOptScript(t, root, sid, "score_rollouts.sh", map[string]any{
		"mode": "train", "manifest_path": manifestPath,
		"rollouts": []any{map[string]any{"task_id": "train-1", "output_json": map[string]any{"status": "fail"}, "step_count": 2, "verify_passed": true}},
	})
	trainReportPath := filepath.Join(runDir, "train_report.json")
	writeSkillOptJSON(t, trainReportPath, trainScore)

	forkRes := skillOptNext(t, root, sid, "train-rollout", map[string]any{
		"mean_oracle_score": trainScore["mean_oracle_score"], "verify_pass_rate": trainScore["verify_pass_rate"],
		"avg_steps": trainScore["avg_steps"], "train_report_path": trainReportPath, "failing_task_ids": []string{"train-1"},
	})
	if len(forkRes["active_nodes"].([]any)) != 3 {
		t.Fatalf("expected 3 parallel reflection nodes, got %v", forkRes["active_nodes"])
	}
	skillOptNext(t, root, sid, "diagnose-nodes", map[string]any{
		"status": "applicable", "findings": []string{"work node omitted ok status"}, "target_nodes": []string{"work"}, "limitations": []string{},
	})
	skillOptNext(t, root, sid, "diagnose-scripts", map[string]any{
		"status": "not_applicable", "findings": []string{}, "target_nodes": []string{}, "limitations": []string{},
	})
	agg := skillOptNext(t, root, sid, "propose-patches", map[string]any{
		"proposed_edits": []any{map[string]any{"target_kind": "node_instructions", "target_id": "work", "op": "replace"}},
		"rationale":      "clarify required ok status", "limitations": []string{},
	})
	assertSkillOptNode(t, agg, "aggregate-and-clip")

	clippedPath := filepath.Join(runDir, "clipped_patch.json")
	patchRes := skillOptScript(t, root, sid, "clip_and_apply_patch.sh", map[string]any{
		"skill_dir": prepRes["eval_skill_dir"], "max_edits": 2, "max_chars": 300, "mode": "fast", "clipped_patch_out": clippedPath,
		"edits": []any{map[string]any{
			"target_kind": "node_instructions", "target_id": "work", "op": "replace",
			"old_text": "Baseline instruction text.", "new_text": "Always emit status=ok when task checks pass.",
		}},
	})
	mustRunOK(t, "validate", "demo-target", "--root", evalRoot, "--json")
	candCommit := mustRunJSONData(t, "commit", "demo-target", "--base", fmt.Sprint(baseRev), "--root", evalRoot, "--json")
	candRev := int(candCommit["publication"].(map[string]any)["revision"].(float64))

	assertSkillOptNode(t, skillOptNext(t, root, sid, "aggregate-and-clip", map[string]any{
		"patch_valid": true, "applied_edits": int(patchRes["applied_edits"].(float64)),
		"char_delta": int(patchRes["char_delta"].(float64)), "candidate_revision": candRev,
		"candidate_hash": patchRes["candidate_hash"], "clipped_patch_path": clippedPath,
	}), "val-rollout")

	// val-rollout has mode: read_only — mutating scripts must be refused with exit 5.
	refused, _, _ := run(t, "script", "skill-opt", "clip_and_apply_patch.sh", "--root", root, "--session", sid, "--", "{}")
	if refused != 5 {
		t.Fatalf("expected mutating script to be refused in read_only val-rollout node (exit 5), got %d", refused)
	}

	gateScore := skillOptScript(t, root, sid, "score_rollouts.sh", map[string]any{
		"mode": "gate", "manifest_path": manifestPath,
		"baseline":  []any{map[string]any{"task_id": "val-1", "output_json": map[string]any{"status": "fail"}, "step_count": 2, "verify_passed": true}},
		"candidate": []any{map[string]any{"task_id": "val-1", "output_json": map[string]any{"status": "ok"}, "step_count": 2, "verify_passed": true}},
	})
	assertSkillOptNode(t, skillOptNext(t, root, sid, "val-rollout", map[string]any{
		"gate_passed": gateScore["gate_passed"], "baseline_score": gateScore["baseline_score"],
		"candidate_score": gateScore["candidate_score"], "oracle_delta": gateScore["oracle_delta"],
		"regressions": gateScore["regressions"], "verdict_digest": gateScore["verdict_digest"],
	}), "promote")

	// Promote clipped patch onto real source_root and auto-commit.
	skillOptScript(t, root, sid, "clip_and_apply_patch.sh", map[string]any{
		"skill_dir": filepath.Join(root, "skills", "demo-target"), "patch_path": clippedPath,
		"max_edits": 2, "max_chars": 300, "mode": "fast",
	})
	mustRunOK(t, "validate", "demo-target", "--root", root, "--json")
	promoCommit := mustRunJSONData(t, "commit", "demo-target", "--base", fmt.Sprint(baseRev),
		"--message", "skill-opt: step 1 (val 0.0 -> 1.0, base rev 1)", "--root", root, "--json")
	promoRev := int(promoCommit["publication"].(map[string]any)["revision"].(float64))
	rollbackCmd := fmt.Sprintf("libra-skill rollback demo-target %d", baseRev)

	recRes := skillOptScript(t, root, sid, "record_step.sh", map[string]any{
		"run_dir": runDir, "decision": "promoted", "promoted_revision": promoRev,
		"baseline_score": gateScore["baseline_score"], "candidate_score": gateScore["candidate_score"],
		"oracle_delta": gateScore["oracle_delta"], "verdict_digest": gateScore["verdict_digest"],
		"rollback_command": rollbackCmd, "patch_summary": "clarify ok status",
	})
	assertSkillOptNode(t, skillOptNext(t, root, sid, "promote", map[string]any{
		"decision": "promoted", "promoted_revision": promoRev,
		"rollback_command": rollbackCmd, "slow_update_due": recRes["slow_update_due"],
	}), "deliver")

	delivery := map[string]any{
		"mode": "optimize", "target_skill": "demo-target", "decision": "promoted",
		"step": 1, "epoch": 1, "base_revision": baseRev, "promoted_revision": promoRev,
		"baseline_score": gateScore["baseline_score"], "candidate_score": gateScore["candidate_score"],
		"oracle_delta": gateScore["oracle_delta"], "verdict_digest": gateScore["verdict_digest"],
		"rollback_command": rollbackCmd, "slow_update_applied": false,
		"summary": "Promoted rev 2 after held-out oracle improved from 0.0 to 1.0.", "limitations": []string{},
	}
	finishSkillOpt(t, root, sid, delivery)

	// Verify target skill got the updated instruction and instant rollback restores revision 1.
	afterPromo := mustRunJSONData(t, "export", "demo-target", "--root", root, "--json")
	if !strings.Contains(afterPromo["yaml"].(string), "Always emit status=ok") {
		t.Fatalf("expected promoted instruction in demo-target, got %v", afterPromo["yaml"])
	}
	mustRunOK(t, "rollback", "demo-target", "1", "--root", root, "--json")
	afterRollback := mustRunJSONData(t, "export", "demo-target", "--root", root, "--json")
	if !strings.Contains(afterRollback["yaml"].(string), "Baseline instruction text.") {
		t.Fatalf("expected rollback to restore baseline instruction, got %v", afterRollback["yaml"])
	}
}

func TestSkillOptRejectGateBlocksDishonestPromotion(t *testing.T) {
	buildSkillOptBinary(t)
	root := t.TempDir()
	publishSkillOptPackage(t, root)
	publishDemoTargetSkill(t, root)

	workDir := t.TempDir()
	runDir := filepath.Join(workDir, "run")
	evalRoot := filepath.Join(workDir, "eval-root")
	manifestPath := writeDemoManifest(t, workDir, 1) // slow_update_due=true on step 1

	started := mustRunJSONData(t, "start", "skill-opt", "--root", root, "--json")
	sid := started["session"].(map[string]any)["session_id"].(string)

	skillOptNext(t, root, sid, "scope", map[string]any{
		"mode": "optimize", "target_skill": "demo-target", "source_root": root,
		"run_dir": runDir, "manifest_path": manifestPath, "eval_root": evalRoot, "promotion_mode": "draft_only",
	})
	initRes := skillOptScript(t, root, sid, "init_run_state.sh", map[string]any{
		"run_dir": runDir, "manifest_path": manifestPath, "base_revision": 1, "base_content_hash": "sha256:base1",
	})
	snapPath := filepath.Join(runDir, "surface_snapshot.json")
	prepRes := skillOptScript(t, root, sid, "prepare_eval_store.sh", map[string]any{
		"source_root": root, "eval_root": evalRoot, "target_skill": "demo-target", "snapshot_path": snapPath,
	})
	skillOptNext(t, root, sid, "init-run", map[string]any{
		"step": 1, "epoch": 1, "slow_update_due": initRes["slow_update_due"],
		"base_revision": 1, "base_content_hash": "sha256:base1",
		"eval_root": prepRes["eval_root"], "surface_snapshot_path": snapPath,
		"train_task_ids": initRes["train_task_ids"], "val_task_ids": initRes["val_task_ids"],
	})
	skillOptNext(t, root, sid, "train-rollout", map[string]any{
		"mean_oracle_score": 0.0, "verify_pass_rate": 1.0, "avg_steps": 2.0, "train_report_path": filepath.Join(runDir, "t.json"),
	})
	skillOptNext(t, root, sid, "diagnose-nodes", map[string]any{"status": "applicable", "findings": []string{"x"}, "target_nodes": []string{"work"}, "limitations": []string{}})
	skillOptNext(t, root, sid, "diagnose-scripts", map[string]any{"status": "not_applicable", "findings": []string{}, "target_nodes": []string{}, "limitations": []string{}})
	skillOptNext(t, root, sid, "propose-patches", map[string]any{"proposed_edits": []any{}, "rationale": "x", "limitations": []string{}})
	skillOptNext(t, root, sid, "aggregate-and-clip", map[string]any{
		"patch_valid": true, "applied_edits": 1, "char_delta": 10, "candidate_revision": 2,
		"candidate_hash": "sha256:cand", "clipped_patch_path": filepath.Join(runDir, "c.json"),
	})

	// Held-out gate fails with a regression on required val-1.
	gateFail := skillOptScript(t, root, sid, "score_rollouts.sh", map[string]any{
		"mode": "gate", "manifest_path": manifestPath,
		"baseline":  []any{map[string]any{"task_id": "val-1", "output_json": map[string]any{"status": "ok"}, "step_count": 2, "verify_passed": true}},
		"candidate": []any{map[string]any{"task_id": "val-1", "output_json": map[string]any{"status": "fail"}, "step_count": 2, "verify_passed": true}},
	})
	assertSkillOptNode(t, skillOptNext(t, root, sid, "val-rollout", map[string]any{
		"gate_passed": gateFail["gate_passed"], "baseline_score": gateFail["baseline_score"],
		"candidate_score": gateFail["candidate_score"], "oracle_delta": gateFail["oracle_delta"],
		"regressions": gateFail["regressions"], "verdict_digest": gateFail["verdict_digest"],
	}), "record-reject")

	recRes := skillOptScript(t, root, sid, "record_step.sh", map[string]any{
		"run_dir": runDir, "decision": "rejected", "oracle_delta": gateFail["oracle_delta"],
		"gate_reasons": gateFail["gate_reasons"], "patch_summary": "regressed",
	})
	assertSkillOptNode(t, skillOptNext(t, root, sid, "record-reject", map[string]any{
		"decision": "rejected", "slow_update_due": recRes["slow_update_due"],
	}), "consolidate")

	skillOptScript(t, root, sid, "record_step.sh", map[string]any{
		"run_dir": runDir, "decision": "slow_updated", "summary": "epoch 1 complete with no promotion",
	})
	assertSkillOptNode(t, skillOptNext(t, root, sid, "consolidate", map[string]any{
		"slow_update_applied": false, "summary": "epoch 1 complete with no promotion",
	}), "deliver")

	// A dishonest artifact claiming decision="promoted" must fail verify via x-session-checks.
	dishonest := map[string]any{
		"mode": "optimize", "target_skill": "demo-target", "decision": "promoted",
		"summary": "Claimed promotion despite failed gate.", "limitations": []string{},
	}
	dishonestPath := filepath.Join(t.TempDir(), "dishonest.json")
	writeSkillOptJSON(t, dishonestPath, dishonest)
	badVerify := mustRunJSONData(t, "verify", "--session", sid, "--artifact", dishonestPath, "--root", root, "--json")
	badRec := badVerify["record"].(map[string]any)
	if badRec["passed"] != false || len(badRec["errors"].([]any)) == 0 {
		t.Fatalf("expected x-session-checks to fail verify for dishonest promotion, got %v", badRec)
	}
	if code, _, _ := run(t, "finish", "--session", sid, "--root", root, "--json"); code != 4 {
		t.Fatalf("expected finish to reject unverified session with exit 4, got %d", code)
	}

	// Honest rejected artifact verifies and finishes cleanly.
	honest := map[string]any{
		"mode": "optimize", "target_skill": "demo-target", "decision": "rejected",
		"step": 1, "epoch": 1, "base_revision": 1,
		"baseline_score": gateFail["baseline_score"], "candidate_score": gateFail["candidate_score"],
		"oracle_delta": gateFail["oracle_delta"], "verdict_digest": gateFail["verdict_digest"],
		"slow_update_applied": false,
		"summary":             "Candidate rejected due to required-task regression.", "limitations": []string{},
	}
	finishSkillOpt(t, root, sid, honest)
}

func TestSkillOptSleepMineWorkflow(t *testing.T) {
	buildSkillOptBinary(t)
	root := t.TempDir()
	publishSkillOptPackage(t, root)
	publishDemoTargetSkill(t, root)

	// Create a failed session for demo-target so mine_sessions.sh finds it.
	targetStart := mustRunJSONData(t, "start", "demo-target", "--root", root, "--json")
	targetSID := targetStart["session"].(map[string]any)["session_id"].(string)
	mustRunOK(t, "next", "demo-target", "--session", targetSID, "--from", "work", "--status", "fail", "--root", root, "--json")

	started := mustRunJSONData(t, "start", "skill-opt", "--root", root, "--json")
	sid := started["session"].(map[string]any)["session_id"].(string)
	sessionsDir := filepath.Join(root, "sessions")

	assertSkillOptNode(t, skillOptNext(t, root, sid, "scope", map[string]any{
		"mode": "sleep_mine", "target_skill": "demo-target", "source_root": root, "sessions_dir": sessionsDir,
	}), "mine-sessions")

	mined := skillOptScript(t, root, sid, "mine_sessions.sh", map[string]any{
		"sessions_dir": sessionsDir, "target_skill": "demo-target", "step_threshold": 5,
	})
	if int(mined["flagged_count"].(float64)) != 1 {
		t.Fatalf("expected 1 flagged failed session, got %v", mined)
	}
	assertSkillOptNode(t, skillOptNext(t, root, sid, "mine-sessions", map[string]any{
		"sessions_scanned": int(mined["sessions_scanned"].(float64)),
		"target_sessions":  int(mined["target_sessions"].(float64)),
		"flagged_count":    int(mined["flagged_count"].(float64)),
		"node_hotspots":    mined["node_hotspots"],
		"script_hotspots":  mined["script_hotspots"],
		"regression_seeds": mined["regression_seeds"],
	}), "deliver")

	finishSkillOpt(t, root, sid, map[string]any{
		"mode": "sleep_mine", "target_skill": "demo-target", "decision": "mined",
		"regression_seeds_count": 1,
		"summary":                "Mined 1 failed demo-target session into regression seeds.", "limitations": []string{},
	})
}

func finishSkillOpt(t *testing.T, root, sid string, delivery map[string]any) {
	t.Helper()
	term := skillOptNext(t, root, sid, "deliver", delivery)
	if term["terminal"] != true || term["status"] != "ready_to_finish" {
		t.Fatalf("unexpected terminal state: %v", term)
	}
	artPath := filepath.Join(t.TempDir(), "delivery.json")
	writeSkillOptJSON(t, artPath, delivery)
	ver := mustRunJSONData(t, "verify", "--session", sid, "--artifact", artPath, "--root", root, "--json")
	if ver["record"].(map[string]any)["passed"] != true {
		t.Fatalf("expected verify to pass, got %v", ver)
	}
	fin := mustRunJSONData(t, "finish", "--session", sid, "--root", root, "--json")
	if fin["status"] != "finished" {
		t.Fatalf("unexpected final status: %v", fin)
	}
}

func skillOptNext(t *testing.T, root, sid, from string, result any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return mustRunJSONData(t, "next", "skill-opt", "--root", root, "--session", sid, "--from", from, "--result", string(raw), "--json")
}

func skillOptScript(t *testing.T, root, sid, scriptName string, payload any) map[string]any {
	t.Helper()
	reqPath := filepath.Join(t.TempDir(), "req.json")
	writeSkillOptJSON(t, reqPath, payload)
	data := mustRunJSONData(t, "script", "skill-opt", scriptName, "--root", root, "--session", sid, "--json", "--", "--input", reqPath)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(data["stdout"].(string)), &parsed); err != nil {
		t.Fatalf("decode %s stdout: %v\nstdout=%s", scriptName, err, data["stdout"])
	}
	return parsed
}

func assertSkillOptNode(t *testing.T, data map[string]any, want string) {
	t.Helper()
	node, _ := data["node"].(map[string]any)
	if node["id"] != want {
		t.Fatalf("want node %q, got %v", want, node)
	}
}

func writeSkillOptJSON(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
