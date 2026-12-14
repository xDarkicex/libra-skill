package cli

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func buildScrollCraftBinary(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "scrollcraft")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = filepath.Join("..", "..", "skills", "scroll-craft", "tools", "scrollcraft")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build scrollcraft binary: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func publishScrollCraftStack(t *testing.T, root string) {
	t.Helper()
	wvManifest := filepath.Join("..", "..", "skills", "web-verify", "skill.yaml")
	mustRunOK(t, "ingest", "web-verify", wvManifest, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "web-verify", "--root", root, "--json")
	mustRunOK(t, "commit", "web-verify", "--base", "0", "--version", "1.1.0", "--root", root, "--json")

	scManifest := filepath.Join("..", "..", "skills", "scroll-craft", "skill.yaml")
	mustRunOK(t, "ingest", "scroll-craft", scManifest, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "scroll-craft", "--root", root, "--json")
	mustRunOK(t, "commit", "scroll-craft", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	for _, script := range []string{
		"scrollcraft_doctor.sh",
		"scrollcraft_workspace.sh",
		"scrollcraft_check_plan.sh",
		"scrollcraft_check_assets.sh",
		"scrollcraft_encode.sh",
		"scrollcraft_lint_page.sh",
		"scrollcraft_fingerprint_record.sh",
	} {
		mustRunOK(t, "trust", "scroll-craft", script, "--root", root, "--json")
	}
}

func TestScrollCraftEndToEndWorkflowWithLinkedSubskill(t *testing.T) {
	buildScrollCraftBinary(t)
	root := t.TempDir()
	publishScrollCraftStack(t, root)
	assertScrollCraftCollections(t, root)

	started := mustRunJSONEnvelope(t, "start", "scroll-craft", "--root", root, "--json")
	sid := mustStringField(t, started, "session_id")
	wsDir := filepath.Join(t.TempDir(), "ws")
	buildDir := filepath.Join(wsDir, "builds", "alpine-studio")
	assetsSrc := filepath.Join("..", "..", "skills", "scroll-craft", "assets")

	wsRes := scrollCraftScript(t, root, sid, "scrollcraft_workspace.sh",
		"--workspace", wsDir, "--ensure", "--init-build", buildDir, "--assets-dir", assetsSrc)
	fpPath := wsRes["fingerprints"].(string)
	briefPath := filepath.Join(buildDir, "BRIEF.md")
	writeFixtureFile(t, briefPath, "# Brief\nSelf-authored under explicit creative delegation.\n")

	assertGitReadmeNode(t, scrollCraftNext(t, root, sid, "intake_and_preflight", map[string]any{
		"build_name": "alpine-studio", "build_dir": buildDir, "workspace_dir": wsDir,
		"fingerprints_path": fpPath, "brief_path": briefPath,
		"brief_authority": "explicit_delegation", "stack": "static-html",
	}), "score_and_gate")

	planPath := filepath.Join(buildDir, "score.json")
	writeFixtureFile(t, planPath, sampleScrollCraftPlanJSON())
	planRes := scrollCraftScript(t, root, sid, "scrollcraft_check_plan.sh", "--plan", planPath, "--fingerprints", fpPath)
	if planRes["plan_valid"] != true || planRes["fingerprint_passed"] != true {
		t.Fatalf("check-plan failed: %+v", planRes)
	}
	assertGitReadmeNode(t, scrollCraftNext(t, root, sid, "score_and_gate", map[string]any{
		"plan_path": planPath, "grammar": "chaptered-editorial",
		"signature_move": "window aperture opens from alpine horizon into interior room",
		"peak_summary":   "Act 3 window reveal", "plan_valid": true, "fingerprint_passed": true, "verify_profile": "scroll",
	}), "asset_route")

	assertGitReadmeNode(t, scrollCraftNext(t, root, sid, "asset_route", map[string]any{
		"asset_mode": "supplied_only",
	}), "prepare_assets")

	cutoutPath := filepath.Join(buildDir, "assets", "hero-subject.png")
	writeScrollCraftCutoutPNG(t, cutoutPath)
	assetRes := scrollCraftScript(t, root, sid, "scrollcraft_check_assets.sh", "--dir", filepath.Join(buildDir, "assets"), "--plane", cutoutPath)
	if assetRes["assets_valid"] != true {
		t.Fatalf("check-assets failed: %+v", assetRes)
	}
	assertGitReadmeNode(t, scrollCraftNext(t, root, sid, "prepare_assets", map[string]any{
		"assets_dir": filepath.Join(buildDir, "assets"), "assets_valid": true, "asset_count": 1,
	}), "build_page")

	indexPath := filepath.Join(buildDir, "index.html")
	writeFixtureFile(t, indexPath, sampleCleanScrollPage())
	lintRes := scrollCraftScript(t, root, sid, "scrollcraft_lint_page.sh", "--dir", buildDir, "--assets-dir", assetsSrc)
	if lintRes["lint_passed"] != true {
		t.Fatalf("lint-page failed: %+v", lintRes)
	}
	assertGitReadmeNode(t, scrollCraftNext(t, root, sid, "build_page", map[string]any{
		"entry_html": indexPath, "lint_passed": true, "finding_count": 0, "files_written": []string{indexPath},
	}), "verify_visual")

	childSID := runLinkedWebVerifyChild(t, root, sid, buildDir)
	assertGitReadmeNode(t, scrollCraftNext(t, root, sid, "verify_visual", map[string]any{
		"verify_session_id": childSID, "verify_verdict": "pass", "mechanical_pass": true,
		"contact_sheets": []string{"sheet-desktop.png"}, "feel_check_diff": "intended matched felt curve",
		"not_checked": []string{"real iOS video decoder"},
	}), "report_and_register")

	recRes := scrollCraftScript(t, root, sid, "scrollcraft_fingerprint_record.sh", "--fingerprints", fpPath, "--plan", planPath)
	if recRes["recorded"] != true {
		t.Fatalf("fingerprint-record failed: %+v", recRes)
	}
	delivery := map[string]any{
		"build_name": "alpine-studio", "build_dir": buildDir, "grammar": "chaptered-editorial",
		"signature_move": "window aperture opens from alpine horizon into interior room",
		"peak_summary":   "Act 3 window reveal", "fingerprint_recorded": true,
		"plan_valid": true, "lint_passed": true, "verify_verdict": "pass",
		"verify_session_id": childSID, "feel_check_diff": "intended matched felt curve",
		"not_checked": []string{"real iOS video decoder"},
	}
	terminal := scrollCraftNext(t, root, sid, "report_and_register", delivery)
	if terminal["status"] != "ready_to_finish" {
		t.Fatalf("terminal status = %v, want ready_to_finish", terminal["status"])
	}
	deliveryPath := filepath.Join(t.TempDir(), "delivery.json")
	writeJSONFile(t, deliveryPath, delivery)
	mustRunOK(t, "verify", "--session", sid, "--artifact", deliveryPath, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")

	fpRaw, err := os.ReadFile(fpPath)
	if err != nil || !strings.Contains(string(fpRaw), "| alpine-studio |") {
		t.Fatalf("expected alpine-studio row in FINGERPRINTS.md, err=%v", err)
	}
}

func TestScrollCraftRejectsFalsePassWhenLintFailed(t *testing.T) {
	root := t.TempDir()
	publishScrollCraftStack(t, root)
	started := mustRunJSONEnvelope(t, "start", "scroll-craft", "--root", root, "--json")
	sid := mustStringField(t, started, "session_id")
	scrollCraftNext(t, root, sid, "intake_and_preflight", map[string]any{
		"build_name": "demo", "build_dir": t.TempDir(), "workspace_dir": t.TempDir(),
		"fingerprints_path": "FINGERPRINTS.md", "brief_path": "BRIEF.md",
		"brief_authority": "autonomous", "stack": "static-html",
	})
	scrollCraftNext(t, root, sid, "score_and_gate", map[string]any{
		"plan_path": "score.json", "grammar": "typographic-poster",
		"signature_move": "scale-driven letterform mask", "peak_summary": "Act 2",
		"plan_valid": true, "fingerprint_passed": true, "verify_profile": "scroll",
	})
	scrollCraftNext(t, root, sid, "asset_route", map[string]any{"asset_mode": "typographic_or_3d"})
	scrollCraftNext(t, root, sid, "build_page", map[string]any{
		"entry_html": "index.html", "lint_passed": false, "finding_count": 2, "files_written": []string{"index.html"},
	})
	scrollCraftNext(t, root, sid, "verify_visual", map[string]any{
		"verify_session_id": "child-1", "verify_verdict": "pass", "mechanical_pass": true,
		"contact_sheets": []string{"sheet.png"}, "feel_check_diff": "none", "not_checked": []string{},
	})
	dishonest := map[string]any{
		"build_name": "demo", "build_dir": t.TempDir(), "grammar": "typographic-poster",
		"signature_move": "scale-driven letterform mask", "peak_summary": "Act 2",
		"fingerprint_recorded": true, "plan_valid": true, "lint_passed": true,
		"verify_verdict": "pass", "verify_session_id": "child-1",
		"feel_check_diff": "none", "not_checked": []string{},
	}
	scrollCraftNext(t, root, sid, "report_and_register", dishonest)
	artifact := filepath.Join(t.TempDir(), "dishonest.json")
	writeJSONFile(t, artifact, dishonest)
	badVerify := mustRunJSONData(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
	badRec := badVerify["record"].(map[string]any)
	if badRec["passed"] != false || len(badRec["errors"].([]any)) == 0 {
		t.Fatalf("expected x-session-checks to reject pass when build_page lint_passed=false, got %v", badRec)
	}
	if code, _, _ := run(t, "finish", "--session", sid, "--root", root, "--json"); code != 4 {
		t.Fatalf("expected finish exit 4 on unverified session, got %d", code)
	}
}

func assertScrollCraftCollections(t *testing.T, root string) {
	t.Helper()
	grammars := mustRunJSONData(t, "query", "scroll-craft", "--root", root, "--collection", "grammars", "--json")
	if grammars["count"] != float64(8) {
		t.Fatalf("grammars count = %v, want 8", grammars["count"])
	}
	devices := mustRunJSONData(t, "query", "scroll-craft", "--root", root, "--collection", "devices", "--json")
	if devices["count"] != float64(10) {
		t.Fatalf("devices count = %v, want 10", devices["count"])
	}
	rules := mustRunJSONData(t, "query", "scroll-craft", "--root", root, "--collection", "rules", "--where", `{"stage":"build"}`, "--json")
	if rules["count"].(float64) < 5 {
		t.Fatalf("build rules count = %v, want >= 5", rules["count"])
	}
}

func runLinkedWebVerifyChild(t *testing.T, root, parentSID, buildDir string) string {
	t.Helper()
	child := mustRunJSONEnvelope(t, "start", "web-verify", "--parent-session", parentSID, "--root", root, "--json")
	csid := mustStringField(t, child, "session_id")
	webVerifyNext(t, root, csid, "scope_and_preflight", map[string]any{
		"target": buildDir, "profile": "scroll", "out_dir": t.TempDir(), "fix_authorized": true, "chrome_available": true,
	})
	sweep := map[string]any{
		"ok": true, "profile": "scroll", "mechanical_pass": true,
		"report_path": filepath.Join(t.TempDir(), "report.json"), "contact_sheets": []string{"sheet-desktop.png"},
		"blocker_count": 0, "warning_count": 0, "defect_codes": []string{},
	}
	webVerifyNext(t, root, csid, "sweep_1", sweep)
	webVerifyNext(t, root, csid, "review_1", map[string]any{
		"decision": "clean", "mechanical_pass": true, "visual_issues": []string{}, "fix_plan": []string{},
	})
	verdict := map[string]any{
		"verdict": "pass", "profile": "scroll", "target": buildDir, "rounds_run": 1,
		"latest_report_path": sweep["report_path"], "contact_sheets": []string{"sheet-desktop.png"},
		"mechanical_pass": true, "visual_findings_resolved": []string{}, "open_defects": []string{},
		"not_checked": []string{"real iOS video decoder"},
	}
	webVerifyNext(t, root, csid, "report", verdict)
	art := filepath.Join(t.TempDir(), "verdict.json")
	writeJSONFile(t, art, verdict)
	mustRunOK(t, "verify", "--session", csid, "--artifact", art, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", csid, "--root", root, "--json")
	return csid
}

func scrollCraftNext(t *testing.T, root, sid, from string, result any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return mustRunJSONData(t, "next", "scroll-craft", "--root", root, "--session", sid, "--from", from, "--result", string(encoded), "--json")
}

func scrollCraftScript(t *testing.T, root, sid, script string, args ...string) map[string]any {
	t.Helper()
	cmdArgs := append([]string{"script", "scroll-craft", script, "--session", sid, "--root", root, "--json", "--"}, args...)
	data := mustRunJSONData(t, cmdArgs...)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(data["stdout"].(string)), &parsed); err != nil {
		t.Fatalf("parse script %s stdout: %v\nstdout=%s", script, err, data["stdout"])
	}
	return parsed
}

func writeFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, path, string(raw))
}

func writeScrollCraftCutoutPNG(t *testing.T, path string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 20; y < 40; y++ {
		for x := 0; x < 40; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 50, B: 60, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func sampleScrollCraftPlanJSON() string {
	return `{
		"build": "alpine-studio",
		"grammar": "chaptered-editorial",
		"world": "photographic alpine morning",
		"nav_treatment": "margin folio chapter indicator",
		"hero_device": "three-plane alpha cutout parallax window",
		"close_pattern": "colophon plate with inline text link",
		"signature_move": "window aperture opens from alpine horizon into interior room",
		"hero_layers": [
			{"plane": "far", "asset": "assets/far.png", "rate": -0.31},
			{"plane": "front", "asset": "assets/hero-subject.png", "rate": 0.20}
		],
		"acts": [
			{"beat": "Arrival", "feeling": "stillness", "device": "flow", "span": 1.0},
			{"beat": "Context", "feeling": "curiosity", "device": "reveal", "span": 1.2},
			{"beat": "Window", "feeling": "awe", "device": "pin", "span": 3.2, "is_peak": true},
			{"beat": "Materials", "feeling": "trust", "device": "pan", "span": 2.0},
			{"beat": "Close", "feeling": "resolve", "device": "flow", "span": 1.0}
		]
	}`
}

func sampleCleanScrollPage() string {
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Alpine Studio</title>
<link rel="stylesheet" href="scrollcraft.css">
<style>:root{--sc-canvas:#0c0d0f;--sc-ink:#f2f0ec}.cta{transition:transform 200ms}</style>
</head><body><main>
<section data-sc-act="pin" data-sc-span="2.2"><div data-sc-stage>
  <h1 data-sc-cue="0 0.8 0">Quiet alpine rooms.</h1>
  <img src="assets/hero-subject.png" width="40" height="40" alt="Alpine ridge">
</div></section>
<section data-sc-act="pin" data-sc-span="1.4"><div data-sc-stage>
  <a class="cta" href="#book" data-sc-cue="0.1" data-sc-magnet="0.25" data-sc-rise="0">Book a stay</a>
  <form method="post"><input name="email"></form>
</div></section>
</main><script src="scrollcraft.js"></script><script>ScrollCraft.mount(document.body);</script></body></html>`
}
