<div align="center">

# libra-skill

**Versioned, queryable knowledge and durable workflow state for AI coding agents — shipped as a single Go CLI.**

[![CI](https://github.com/xDarkicex/libra-skill/actions/workflows/ci.yml/badge.svg)](https://github.com/xDarkicex/libra-skill/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.25.7+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Protocol](https://img.shields.io/badge/protocol-v1_JSON-2ea44f)](#agent-protocol-and-exit-codes)
[![Zero LLM](https://img.shields.io/badge/LLM_calls-zero-blueviolet)](#what-it-is-not)
[![Zero daemon](https://img.shields.io/badge/daemon-none-lightgrey)](#what-it-is-not)

Works with Claude Code · OpenAI Codex · Cursor · Antigravity · any agent that can run a shell command

[How it works](#how-it-works) · [Quickstart](#quickstart) · [See it work](#see-it-work) · [Protocol](#agent-protocol-and-exit-codes) · [Compare](#how-it-compares) · [Commands](#command-reference) · [Spec](SPEC.md)

</div>

---

## Why libra-skill

Static `SKILL.md` folders break down once a workspace grows past a handful of skills:

| Failure mode | What happens with plain `SKILL.md` | How `libra-skill` fixes it |
| --- | --- | --- |
| **Context bloat** | Every skill and reference doc competes for tokens before work starts. | `match` ranks skills from a JSON cache without opening a database; `resource get` reads bounded sections/ranges. |
| **Live edit leaks** | Editing a skill mid-run mutates what the agent reads next. | Drafts stay isolated in `draft.json` until atomic `commit`; sessions pin `(skill_id, revision, LSN)`. |
| **Silent script swaps** | A helper script changes on disk and runs unchallenged. | `trust` pins `(skill_id, script, sha256)`; changing one byte blocks execution until re-approved. |
| **Grep as a database** | Agents grep 1,500-line Markdown tables instead of filtering them. | Typed relational collections support read-only SQL and graph queries pinned `AS OF LSN`. |
| **Compaction amnesia** | Context compacts mid-workflow and the agent guesses its step. | Durable, lock-guarded sessions track cursor, parallel frontiers, and step results for `resume`. |

## How it works

The host agent owns reasoning and tool use. `libra-skill` is a short-lived CLI that stores each skill as an embedded database and replies in strict JSON:

```mermaid
flowchart LR
    Host["Host Agent (Claude / Codex / Cursor)"] -- "libra-skill ... --json" --> CLI["libra-skill CLI"]
    CLI -- "match / list / index" --> Reg[("registry.json (derived cache)")]
    CLI -- "start / next / resume" --> Sess[("sessions/*.json + flock")]
    CLI -- "query / search / commit" --> DB[("skill.libravdb (authoritative)")]
    CLI -- "script / resource get" --> Obj[("objects/sha256 (immutable)")]
    DB -. "reindex rebuilds" .-> Reg
```

- **One database per skill**, opened at most one at a time, with no background daemon.
- **`registry.json` is a derived cache.** Delete it at any time; `libra-skill reindex` rebuilds it from the skill databases.
- **Project overlays** (`<repo>/.libra-skill/skills/`) shadow global skills without leaking across repositories.

Full storage layout, schemas, and invariants live in [`SPEC.md`](SPEC.md).

---

## Quickstart

Install with Go 1.25.7+ or download a binary from [GitHub Releases](https://github.com/xDarkicex/libra-skill/releases):

```sh
go install github.com/xDarkicex/libra-skill/cmd/libra-skill@latest
libra-skill init
```

Or build from source:

```sh
git clone https://github.com/xDarkicex/libra-skill && cd libra-skill
make build
./bin/libra-skill init
```

`init` creates `~/.libra-skill` and writes a managed instruction block into `CLAUDE.md` / `AGENTS.md` (controlled by `agentdocs sync`) so the host agent knows how to discover and invoke skills.

---

## See it work

### 1. Import existing `SKILL.md` folders or author `skill.yaml`

Import an existing Agent Skills directory as-is:

```sh
libra-skill ingest pr-reviewer ./skills/pr-reviewer --format agent-skill
libra-skill commit pr-reviewer --base 0 --version 1.0.0
```

`SKILL.md` frontmatter becomes routing metadata, the body becomes an instruction node, and subdirectories (`scripts/`, `references/`, `assets/`) become typed resources. Symlinks pointing outside the source folder are rejected.

<details>
<summary><b>Example: hybrid skill in <code>skill.yaml</code> (workflow + SQL collection + trusted script)</b></summary>

```yaml
version: 1
entry_node: inspect
skill:
  name: db-migration-auditor
  kind: hybrid                       # workflow | knowledge | hybrid
  mode: read_only
  max_steps: 5
  description: Audit PostgreSQL migrations for lock contention and unsafe DDL
  triggers:
    glob: ["migrations/**/*.sql"]
    regex: ["(?i)alter\\s+table"]
  output_schema:
    type: object
    required: [status, findings]
  cleanup_policy:
    - type: remove_session_scratch
nodes:
  - id: inspect
    kind: step
    title: Inspect DDL
    instructions: Check each statement against lock_rules. Run parse_ddl.sh for structure.
    scripts: [parser]
  - id: report
    kind: step
    title: Emit report
    instructions: Write report.json matching the output schema.
edges:
  - { id: e1, from: inspect, to: report, kind: next }
resources:
  - id: parser
    name: parse_ddl.sh
    kind: script
    source_path: scripts/parse_ddl.sh
    read_only: true
  - id: locks
    name: locks.md
    kind: reference
    source_path: references/locks.md
    indexed: true                    # chunked for full-text search at commit
collections:
  - name: lock_rules
    records:
      - { id: r1, statement: ALTER TABLE, lock: ACCESS EXCLUSIVE, blocks_reads: true }
      - { id: r2, statement: CREATE INDEX, lock: SHARE, blocks_reads: false }
```

```sh
libra-skill ingest db-migration-auditor ./skill.yaml
libra-skill commit db-migration-auditor --base 0 --version 1.0.0
```

Both `ingest` and `commit` validate DAG structure, reachability, schemas, dependency cycles, and resource integrity.

</details>

### 2. Route without opening a database

```sh
libra-skill match --intent "audit my postgres migration for lock contention" --json
```

```json
{
  "protocol_version": "1",
  "command": "match",
  "ok": true,
  "data": {
    "count": 1,
    "candidates": [
      {
        "name": "db-migration-auditor",
        "kind": "hybrid",
        "version": "1.0.0",
        "score": 1.414,
        "reason": "lexical"
      }
    ]
  }
}
```

Tier 1 evaluates `glob`, `regex`, and `always` / `exclusive` triggers. Tier 2 scores descriptions with stemming and IDF. Tier 3 hands the ranked shortlist to the host agent.

### 3. Query knowledge, traverse graphs, and read bounded sections

```sh
# Read-only SQL over skill collections (rewritten to AS OF LSN)
libra-skill query db-migration-auditor \
  --sql "SELECT statement, lock FROM lock_rules WHERE blocks_reads = true" --json

# Unified SQL + Cypher graph traversal over workflow nodes
libra-skill query db-migration-auditor \
  --sql "SELECT tgt.id, tgt.title FROM nodes src JOIN MATCH (src)-[:next]->(tgt) WHERE src.id = 'inspect'" --json

# Full-text search and bounded section hydration
libra-skill search "ACCESS EXCLUSIVE" --skill db-migration-auditor --json
libra-skill resource get db-migration-auditor locks --mode section --section "Locks" --max-bytes 4096
```

`--sql` runs through a read-only guard limited to single-statement `SELECT` over `nodes` and declared `user_*` collections, with every table reference automatically pinned `AS OF LSN <resolved_lsn>`. See [`SPEC.md §8`](SPEC.md#8-relational-knowledge-collections--query) for the full allowlist.

### 4. Run durable workflows that survive compaction

```sh
SID=$(libra-skill start db-migration-auditor --json | jq -r .session_id)

libra-skill next db-migration-auditor --session "$SID" --from inspect \
  --result '{"findings":1}' --request-id step-1 --json

libra-skill trust  db-migration-auditor parse_ddl.sh
libra-skill script db-migration-auditor parse_ddl.sh --session "$SID"

libra-skill resume "$SID" --max-bytes 8192 --json

libra-skill next   db-migration-auditor --session "$SID" --from report --result '{"done":true}'
libra-skill verify --session "$SID" --artifact report.json
libra-skill finish --session "$SID"
```

Publishing v2 mid-run does not affect an active v1 session. Retrying `next` with the same `--request-id` returns the cached response instead of advancing twice.

**Parallel `fork` / `join`:** When a `fork` node fans out, `session.active_nodes` tracks the runnable frontier. Each branch calls `next --from <branch> --result '...'` under the per-session file lock and writes to `node_results[<branch>]` without overwriting siblings:

```sh
libra-skill next audit --session "$SID" --from fork1
libra-skill next audit --session "$SID" --from branch_a --result '{"a":1}'
libra-skill next audit --session "$SID" --from branch_b --result '{"b":2}'
```

---

## Agent protocol and exit codes

Every `--json` command returns the same versioned envelope (`protocol_version: "1"`):

```json
{
  "protocol_version": "1",
  "command": "next",
  "ok": true,
  "session_id": "sess_…",
  "session_revision": 2,
  "data": {}
}
```

Exit codes are fixed by [`SPEC.md §14`](SPEC.md#14-error-taxonomy--exit-codes) and discoverable at runtime:

| Code | Kind | Meaning |
| :-: | --- | --- |
| `0` | `ok` | Success (including zero matches) |
| `1` | `failed` | Operation or script failed |
| `2` | `usage` | Unknown command, bad flag, invalid argument |
| `3` | `notfound` | Skill, revision, resource, or session not found |
| `4` | `conflict` | Stale cursor, duplicate ID, base revision mismatch |
| `5` | `refused` | Untrusted script, disallowed SQL, path escape |
| `6` | `config` | Invalid YAML, broken DAG, schema error, dependency cycle |
| `7` | `unreachable` | Lock timeout or unreachable dependency |
| `8` | `indeterminate` | Script timeout, expired retention, uncertain cleanup |

Agents can introspect every command, flag, limit, and schema without scraping docs:

```sh
libra-skill capabilities --json
libra-skill schema next --json
```

---

## How it compares

| Capability | `SKILL.md` folders | Agent frameworks (LangGraph, CrewAI) | `libra-skill` |
| --- | :-: | :-: | :-: |
| Works with any host agent | Yes | No (owns the loop) | Yes |
| Lazy, tiered loading | Yes | Manual | Yes |
| Drafts isolated from live runs | No | Via deploys | Yes |
| Pin a run to an exact revision + LSN | No | State only | Yes |
| Read-only SQL + graph queries over skill data | No | Bring a DB | Yes |
| Bounded section / line / byte reads | No | Bring RAG | Yes |
| Multi-process-safe workflow state | No | In-process | Yes |
| Hash-pinned script trust | No | No | Yes |
| Native IDE auto-injection | Yes | Partial | Via `agentdocs` / `shim` |
| OS-level script sandbox | Host-dependent | Host-dependent | No (by design) |

---

## What it is not

- **Not an agent.** Makes zero LLM calls, holds no API keys, computes no embeddings.
- **Not a daemon.** Runs as a short-lived CLI process.
- **Not an OS sandbox.** Trusted scripts run with your user's privileges. `libra-skill` enforces SHA-256 pinning, path containment, an env allowlist, output caps, and process-group kill — not containers.
- **Not a host tool firewall.** `mode`, `required_tools`, and `max_steps` are declared contracts for the host agent; `libra-skill` enforces only its own CLI boundary.

---

## Quality bar

```sh
make test                        # unit, property, integration, and Example* tests
make race                        # race detector across all packages
make vet                         # go vet ./...
make complexity                  # gocyclo -over 9 . (every function has CC < 10)
make fuzz                        # Go fuzzing across cli, output, model, registry, errs
go test -run=^$ -bench=. ./internal/cli
```

---

## Roadmap

- [x] Versioned skills, isolated drafts, crash-safe publish, immutable tags, rollback
- [x] Relational collections, read-only SQL + Cypher graph queries, FTS, bounded reads
- [x] Pinned sessions, conditional branches, `on_failure`, parallel `fork` / `join`, sub-skills, `resume`
- [x] `SKILL.md` ingest, lossless `skill.yaml` export, Claude / Codex `agentdocs` and `shim`
- [x] Standalone `go install` + CI and GoReleaser release pipeline
- [ ] **`libra-skill mcp`** — stdio MCP server exposing read and workflow commands for shell-less clients
- [ ] **`match --explain`** — print glob, regex, token, and IDF scoring breakdown per candidate
- [ ] **`eval-match cases.yaml`** — deterministic CI routing assertions for prompts and file paths
- [ ] **`install <url>`** — fetch remote `skill.yaml` or Agent Skills repositories through `ingest`

---

## Command reference

<details>
<summary><b>All 44 top-level commands (verified against <code>libra-skill --help</code>)</b></summary>

| Group | Commands |
| --- | --- |
| Discovery & introspection | `list` `show` `index` `match` `search` `graph` `status` `verify-integrity` `capabilities` `schema` `version` |
| Lifecycle & storage | `init` `create` `update` `delete` `clone` `ingest` `export` `validate` `commit` `rollback` `tag` `history` `reindex` `gc` |
| Draft authoring | `node` `edge` `resource` `collection` `dep` (`list` / `get` / `add` / `update` / `remove`; `resource` also supports `bind` / `unbind`) |
| Workflow execution | `start` `next` `context` `query` `script` `verify` `resume` `finish` `abort` |
| Sessions & trust | `sessions` (`list` / `show` / `abandon` / `prune`) `trust` `untrust` |
| Host integration | `agentdocs` (`sync` / `status`) `shim` (`--target claude\|codex`) |

Global flags: `--json` `--root` `--registry` `--verbose` `--quiet` `--version` `--help`

</details>

---

## Contributing

1. Read [`SPEC.md`](SPEC.md) before changing contracts or storage behavior.
2. Keep every production function under cyclomatic complexity 10 (`make complexity` must print nothing).
3. Add deterministic tests for new behavior and run `make fmt`, `make vet`, and `make race`.

See [`AGENTS.md`](AGENTS.md) for the repository rules.

## License

[MIT](LICENSE) © 2026 xDarkicex
