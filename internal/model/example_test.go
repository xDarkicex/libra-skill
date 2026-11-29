package model_test

import (
	"fmt"

	"github.com/xDarkicex/libra-skill/internal/model"
)

func ExampleMatchSkills() {
	candidates := []model.MatchCandidate{
		{
			SkillID:     "skill-1",
			Name:        "doc-writer",
			Kind:        string(model.SkillHybrid),
			Version:     "1.0.0",
			Description: "Write and audit Go documentation",
			Triggers: model.TriggerSpec{
				Regex: []string{`(?i)\bgodoc\b`},
			},
		},
		{
			SkillID:     "skill-2",
			Name:        "go-perf",
			Kind:        string(model.SkillHybrid),
			Version:     "1.0.0",
			Description: "Profile CPU and allocations",
			Triggers: model.TriggerSpec{
				Glob: []string{"*_bench_test.go"},
			},
		},
	}

	hits := model.MatchSkills(candidates, model.MatchQuery{
		Intent: "audit godoc coverage",
		Limit:  5,
	})
	for _, h := range hits {
		fmt.Printf("%s (%s)\n", h.Name, h.Reason)
	}
	// Output:
	// doc-writer (lexical)
}

func ExampleValidCollectionName() {
	fmt.Println(model.ValidCollectionName("doc_rules"))
	fmt.Println(model.ValidCollectionName("Invalid-Name"))
	// Output:
	// true
	// false
}
