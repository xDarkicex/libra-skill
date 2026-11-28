package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
)

func BenchmarkMatch(b *testing.B) {
	candidates := make([]model.MatchCandidate, 50)
	for i := range candidates {
		candidates[i] = model.MatchCandidate{
			SkillID:     fmt.Sprintf("skill-%d", i),
			Name:        fmt.Sprintf("skill-%d", i),
			Kind:        string(model.SkillHybrid),
			Description: fmt.Sprintf("Audit postgres migration %d for lock contention and DDL safety", i),
			Version:     "1.0.0",
			Triggers: model.TriggerSpec{
				Glob: []string{fmt.Sprintf("migrations/%d/*.sql", i)},
			},
		}
	}
	q := model.MatchQuery{
		Intent: "audit postgres migration lock contention",
		File:   "migrations/42/001.sql",
		Limit:  10,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := model.MatchSkills(candidates, q)
		if len(res) == 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkHydrateResource(b *testing.B) {
	root := b.TempDir()
	refFile := filepath.Join(b.TempDir(), "guide.md")
	if err := os.WriteFile(refFile, []byte("# Intro\nLine 1\nLine 2\n# Locks\nACCESS EXCLUSIVE\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	mustRunBench(b, "create", "bench-kb", "--kind", "knowledge", "--description", "Bench KB", "--root", root, "--json")
	mustRunBench(b, "node", "add", "bench-kb", "--id", "n1", "--kind", "knowledge", "--title", "KB", "--instructions", "Read guide", "--root", root, "--json")
	mustRunBench(b, "resource", "add", "bench-kb", "--id", "guide", "--name", "guide.md", "--kind", "reference", "--path", refFile, "--indexed", "--root", root, "--json")
	mustRunBench(b, "commit", "bench-kb", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mustRunBench(b, "resource", "get", "bench-kb", "guide", "--mode", "section", "--section", "Locks", "--root", root, "--json")
	}
}

func BenchmarkHistoricalRetrieval(b *testing.B) {
	root := b.TempDir()
	mustRunBench(b, "create", "bench-hist", "--kind", "knowledge", "--description", "v1 desc", "--root", root, "--json")
	mustRunBench(b, "node", "add", "bench-hist", "--id", "n1", "--kind", "knowledge", "--title", "N1", "--instructions", "v1 body", "--root", root, "--json")
	mustRunBench(b, "commit", "bench-hist", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	mustRunBench(b, "update", "bench-hist", "--description", "v2 desc", "--root", root, "--json")
	mustRunBench(b, "commit", "bench-hist", "--base", "1", "--version", "2.0.0", "--root", root, "--json")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mustRunBench(b, "export", "bench-hist", "--revision", "1.0.0", "--root", root, "--json")
	}
}

func BenchmarkSessionAdvance(b *testing.B) {
	root := b.TempDir()
	mustRunBench(b, "create", "bench-wf", "--kind", "workflow", "--description", "Bench workflow", "--max-steps", "5", "--root", root, "--json")
	mustRunBench(b, "node", "add", "bench-wf", "--id", "s1", "--kind", "step", "--title", "S1", "--instructions", "Step 1", "--root", root, "--json")
	mustRunBench(b, "node", "add", "bench-wf", "--id", "s2", "--kind", "step", "--title", "S2", "--instructions", "Step 2", "--root", root, "--json")
	mustRunBench(b, "edge", "add", "bench-wf", "--from", "s1", "--to", "s2", "--kind", "next", "--root", root, "--json")
	mustRunBench(b, "commit", "bench-wf", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out, errBuf bytes.Buffer
		if code := Run([]string{"start", "bench-wf", "--root", root, "--json"}, &out, &errBuf); code != 0 {
			b.Fatalf("start exit=%d stderr=%s", code, errBuf.String())
		}
	}
}

func mustRunBench(b *testing.B, args ...string) {
	b.Helper()
	var out, errBuf bytes.Buffer
	if code := Run(args, &out, &errBuf); code != 0 {
		b.Fatalf("run %v exit=%d stderr=%s", args, code, errBuf.String())
	}
}
