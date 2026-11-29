package agentdocs_test

import (
	"fmt"
	"os"

	"github.com/xDarkicex/libra-skill/internal/agentdocs"
)

func ExampleSync() {
	dir, err := os.MkdirTemp("", "agentdocs-example-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	results, err := agentdocs.Sync(dir, []string{agentdocs.TargetCodex})
	if err != nil {
		panic(err)
	}
	for _, r := range results {
		fmt.Println(r.Target, r.Action)
	}

	// Running Sync again is a no-op when the managed block is already current.
	again, err := agentdocs.Sync(dir, []string{agentdocs.TargetCodex})
	if err != nil {
		panic(err)
	}
	for _, r := range again {
		fmt.Println(r.Target, r.Action)
	}
	// Output:
	// codex created
	// codex unchanged
}
