// Command libra-skill turns agentic skills into versioned, queryable packages
// of procedural and declarative knowledge.
//
// The CLI is a short-lived process: it stores knowledge, serves context, and
// tracks workflow state. It never calls an LLM, never runs an agent, and never
// keeps a daemon alive. The host agent owns reasoning and tool use.
package main

import (
	"os"

	"github.com/xDarkicex/libra-skill/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
