# libra-skill

`libra-skill` is a planned Go CLI for agent skills: versioned packages of procedural instructions, structured domain knowledge, resources, and optional workflows.

The goal is to let an agent discover a relevant skill, load only the context it needs, query structured knowledge, follow a durable workflow, and resume that workflow later. The host agent remains responsible for reasoning and tool use. `libra-skill` provides the knowledge, workflow state, and explicit contracts around them.

Skills may be knowledge-only, workflow-only, or hybrid. Workflow sessions are designed to pin a published skill revision and its resource contents so updates do not change an active run. Trusted helper scripts may be run through a restricted runner; they are not treated as OS-sandboxed.

## Status

This repository currently contains the project specification in [`SPEC.md`](SPEC.md). The CLI implementation is planned and the command surface and acceptance criteria are described there.

## Design

- Go CLI with short-lived processes; no daemon or embedded LLM.
- One authoritative libraVDB database per skill.
- Separate workflow control-flow from knowledge and resource relationships.
- Keep draft edits isolated from published revisions.
- Pin sessions to immutable skill and resource revisions.
- Use JSON output and a versioned machine-readable CLI protocol for agent callers.

See [`SPEC.md`](SPEC.md) for the full architecture, commands, and acceptance criteria.
