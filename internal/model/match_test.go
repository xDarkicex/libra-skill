package model

import (
	"math"
	"testing"
)

func sampleCandidates() []MatchCandidate {
	return []MatchCandidate{
		{
			SkillID: "s1", Name: "db-migration-auditor", Kind: string(SkillHybrid),
			Description: "Audit postgres SQL migrations for lock contention and unsafe DDL",
			Version:     "1.0.0",
			Triggers: TriggerSpec{
				Glob:  []string{"migrations/**/*.sql", "*.sql"},
				Regex: []string{`(?i)alter\s+table`},
			},
		},
		{
			SkillID: "s2", Name: "go-test-guide", Kind: string(SkillKnowledge),
			Description: "Go unit testing patterns and table-driven benchmarks",
			Version:     "1.0.0",
			Triggers: TriggerSpec{
				Glob: []string{"**/*_test.go"},
			},
		},
		{
			SkillID: "s3", Name: "always-policy", Kind: string(SkillKnowledge),
			Description: "Global coding standards and security checklist",
			Version:     "1.0.0",
			Triggers:    TriggerSpec{Always: true},
		},
		{
			SkillID: "s4", Name: "strict-sql-gate", Kind: string(SkillHybrid),
			Description: "Exclusive production schema migration gatekeeper",
			Version:     "1.0.0",
			Triggers: TriggerSpec{
				Glob:      []string{"prod/migrations/*.sql"},
				Exclusive: true,
			},
		},
	}
}

func hasMatch(results []MatchHit, name, reason string, requirePositiveScore bool) bool {
	for _, r := range results {
		if r.Name == name && r.Reason == reason && (!requirePositiveScore || r.Score > 0) {
			return true
		}
	}
	return false
}

func TestMatchSkillsIntentOnly(t *testing.T) {
	results := MatchSkills(sampleCandidates(), MatchQuery{
		Intent: "audit my postgres migration for lock contention",
		Limit:  5,
	})
	if len(results) < 2 {
		t.Fatalf("got %d results, want at least 2 (always + lexical): %+v", len(results), results)
	}
	if !hasMatch(results, "db-migration-auditor", "lexical", true) || !hasMatch(results, "always-policy", "always", false) {
		t.Fatalf("expected db-migration-auditor (lexical) and always-policy (always), got %+v", results)
	}
}

func TestMatchSkillsFileGlobAndRegexAndExclusive(t *testing.T) {
	// Regular migration path matches db-migration-auditor via glob.
	res := MatchSkills(sampleCandidates(), MatchQuery{
		File:  "migrations/2026/001_add_index.sql",
		Kind:  string(SkillHybrid),
		Limit: 5,
	})
	if len(res) != 1 || res[0].Name != "db-migration-auditor" || res[0].Reason != "glob" {
		t.Fatalf("glob match = %+v, want db-migration-auditor (glob)", res)
	}

	// prod/migrations/001.sql matches both strict-sql-gate (exclusive) and
	// db-migration-auditor (non-exclusive, same kind); exclusive suppresses non-exclusive.
	excl := MatchSkills(sampleCandidates(), MatchQuery{
		File:  "prod/migrations/001.sql",
		Limit: 5,
	})
	for _, r := range excl {
		if r.Name == "db-migration-auditor" {
			t.Fatalf("non-exclusive hybrid skill should be suppressed by exclusive hybrid match: %+v", excl)
		}
	}
	if len(excl) == 0 || excl[0].Name != "strict-sql-gate" {
		t.Fatalf("expected strict-sql-gate first, got %+v", excl)
	}
}

func TestMatchSkillsCombinedBackfillAndZeroMatch(t *testing.T) {
	// Combined file + intent: file hits first, lexical backfills remaining slots.
	res := MatchSkills(sampleCandidates(), MatchQuery{
		File:   "pkg/foo_test.go",
		Intent: "postgres migration lock",
		Limit:  5,
	})
	if len(res) < 2 {
		t.Fatalf("expected file match + lexical backfill, got %+v", res)
	}
	if res[0].Name != "go-test-guide" && res[1].Name != "go-test-guide" {
		t.Fatalf("expected go-test-guide among top matches, got %+v", res)
	}

	// Zero-match case (workflow kind has no candidates).
	empty := MatchSkills(sampleCandidates(), MatchQuery{
		Intent: "quantum flux capacitor",
		Kind:   string(SkillWorkflow),
		Limit:  5,
	})
	if len(empty) != 0 {
		t.Fatalf("expected 0 matches, got %+v", empty)
	}
}

func TestSortMatchHitsPreservesReasonGroupsAndOrdering(t *testing.T) {
	hits := []MatchHit{
		{Name: "z-lex", Reason: "lexical", Score: 5},
		{Name: "always-low", Reason: "always", Score: 1},
		{Name: "file-low", Reason: "glob", Score: 1},
		{Name: "file-high", Reason: "regex", Score: 2},
		{Name: "always-high", Reason: "always", Score: 2},
		{Name: "lex-high", Reason: "lexical", Score: 6},
		{Name: "a-lex", Reason: "lexical", Score: 5},
	}
	sortMatchHits(hits)
	want := []string{"file-high", "file-low", "always-high", "always-low", "lex-high", "a-lex", "z-lex"}
	for i, name := range want {
		if hits[i].Name != name {
			t.Fatalf("hit %d = %q (%s, %v), want %q", i, hits[i].Name, hits[i].Reason, hits[i].Score, name)
		}
	}
}

func TestMatchSkillsNeitherFileNorIntentReturnsAlwaysOnly(t *testing.T) {
	res := MatchSkills(sampleCandidates(), MatchQuery{Limit: 10})
	if len(res) != 1 || res[0].Name != "always-policy" || res[0].Reason != "always" {
		t.Fatalf("got %+v, want only always-policy", res)
	}
}

func TestMatchSkillsExclusiveDoesNotSuppressOtherExclusive(t *testing.T) {
	cands := []MatchCandidate{
		{
			SkillID: "s-always", Name: "gamma", Kind: string(SkillKnowledge),
			Description: "Always-on exclusive policy",
			Triggers:    TriggerSpec{Always: true, Exclusive: true},
		},
		{
			SkillID: "s-excl", Name: "epsilon", Kind: string(SkillKnowledge),
			Description: "Exclusive postgres tuning handbook",
			Triggers:    TriggerSpec{Exclusive: true},
		},
		{
			SkillID: "s-normal", Name: "delta", Kind: string(SkillKnowledge),
			Description: "Non-exclusive postgres tuning notes",
		},
	}
	results := MatchSkills(cands, MatchQuery{Intent: "postgres tuning", Limit: 10})
	if !hasMatch(results, "gamma", "always", false) {
		t.Fatalf("expected gamma (always), got %+v", results)
	}
	if !hasMatch(results, "epsilon", "lexical", true) {
		t.Fatalf("exclusive skill epsilon must not be suppressed by gamma: %+v", results)
	}
	if hasMatch(results, "delta", "lexical", false) {
		t.Fatalf("non-exclusive skill delta should be suppressed: %+v", results)
	}
}

func TestComputeIDFAndScoreCandidate(t *testing.T) {
	docs := [][]string{
		{"go", "benchmark"},
		{"go", "profile"},
	}
	query := []string{"go", "benchmark", "benchmark", "missing"}
	idf := computeIDF(docs, query)
	if got, want := idf["go"], 1.0; got != want {
		t.Fatalf("idf[go] = %v, want %v", got, want)
	}
	wantBenchmarkIDF := math.Log(3.0/2.0) + 1.0
	if got := idf["benchmark"]; math.Abs(got-wantBenchmarkIDF) > 1e-9 {
		t.Fatalf("idf[benchmark] = %v, want %v", got, wantBenchmarkIDF)
	}

	wantScore := idf["go"] + idf["benchmark"]
	if got := scoreCandidate(docs[0], query, idf); math.Abs(got-wantScore) > 1e-9 {
		t.Fatalf("scoreCandidate = %v, want %v", got, wantScore)
	}
	if got := scoreCandidate(docs[0], nil, idf); got != 0 {
		t.Fatalf("scoreCandidate with empty query = %v, want 0", got)
	}
	if got := scoreCandidate([]string{"missing"}, query, idf); got != 1.0 {
		t.Fatalf("scoreCandidate with an out-of-corpus token = %v, want fallback weight 1", got)
	}
}

func TestUniqueTokens(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  []string
	}{
		{name: "duplicates preserve first occurrence", input: []string{"go", "go", "bench", "go"}, want: []string{"go", "bench"}},
		{name: "empty", input: nil, want: nil},
		{name: "unique input", input: []string{"go", "bench"}, want: []string{"go", "bench"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := uniqueTokens(append([]string(nil), test.input...))
			if len(got) != len(test.want) {
				t.Fatalf("uniqueTokens() = %v, want %v", got, test.want)
			}
			for i := range got {
				if got[i] != test.want[i] {
					t.Fatalf("uniqueTokens() = %v, want %v", got, test.want)
				}
			}
		})
	}
}
