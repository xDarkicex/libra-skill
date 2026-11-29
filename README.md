<div align="center">

# 🧠 libra-skill

### Git-grade versioning for AI agent skills.

**Stop stuffing 30 `SKILL.md` files into your agent's context window.**<br/>
Route to the right skill without opening a database, pull only the section you need,<br/>
query reference tables with SQL, and run workflows that survive context compaction.

[![CI](https://github.com/xDarkicex/libra-skill/actions/workflows/ci.yml/badge.svg)](https://github.com/xDarkicex/libra-skill/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.25.7+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Protocol](https://img.shields.io/badge/protocol-v1_JSON-2ea44f)](#-built-for-agents-to-call)
[![Zero LLM](https://img.shields.io/badge/LLM_calls-zero-blueviolet)](#-what-it-is-not)
[![Zero daemon](https://img.shields.io/badge/daemon-none-lightgrey)](#-what-it-is-not)
[![SKILL.md compatible](https://img.shields.io/badge/SKILL.md-compatible-orange)](#-bring-your-existing-skills)

**Works with** Claude Code · OpenAI Codex · Cursor · Antigravity · any agent that can run a shell command

[Quickstart](#-quickstart) · [Why](#-the-problem) · [Features](#-features) · [Examples](#-see-it-work) · [Compare](#-how-it-compares) · [Roadmap](#-roadmap) · [Spec](SPEC.md)

</div>

---

## 🔥 The problem

`SKILL.md` folders are a great start. Then you hit 20 skills and things break down:

| Pain | What actually happens |
| --- | --- |
| 🎈 **Context bloat** | Every skill and reference doc competes for tokens before the agent does any work. |
| ✏️ **Live edits leak** | Edit a skill mid-run and the agent reads the new version halfway through. |
| 🔓 **Silent script swaps** | Someone changes `scripts/deploy.sh`. Nothing notices. It still runs. |
| 🔍 **Grep as a database** | Agents grep 1,500-line Markdown tables instead of querying them. |
| 🫥 **Amnesia** | Context compacts mid-workflow and the agent guesses which step it was on. |

## ✨ The fix

`libra-skill` is a single Go binary that stores each skill as a **versioned database**. Your agent calls it like any other CLI and gets back strict JSON.

```text
 agent: "audit my postgres migration for lock contention"
   │
   ├─▶ libra-skill match   → ranks every skill from a JSON cache (no DB opened)
   ├─▶ libra-skill query   → SELECT … FROM lock_rules  (read-only, pinned to a revision)
   ├─▶ libra-skill start   → pins skill revision + resource hashes for this run
   ├─▶ libra-skill next    → validates the step result, advances the workflow
   ├─▶ libra-skill script  → runs a helper only if its SHA-256 is trusted
   └─▶ libra-skill finish  → verifies the deliverable, runs typed cleanup
```

The agent keeps doing the reasoning. `libra-skill` keeps the knowledge, the versions, and the state.

---

## 🚀 Quickstart

Install in one command (Go 1.25.7+) or grab a pre-built binary from [GitHub Releases](https://github.com/xDarkicex/libra-skill/releases):

```sh
go install github.com/xDarkicex/libra-skill/cmd/libra-skill@latest
libra-skill init                 # creates ~/.libra-skill and writes the agent instruction block
```

Or build from source:

```sh
git clone https://github.com/xDarkicex/libra-skill && cd libra-skill
make build                       # → ./bin/libra-skill
./bin/libra-skill init
```

`init` adds a managed block to `CLAUDE.md` / `AGENTS.md` that teaches your agent how to discover and use skills. That's the whole integration.

---

## 🎬 See it work

### 1. Bring your existing skills

Already have Agent Skills folders? Import them as-is:

```sh
libra-skill ingest pr-reviewer ./skills/pr-reviewer --format agent-skill
libra-skill commit pr-reviewer --base 0 --version 1.0.0
```

`SKILL.md` frontmatter becomes routing metadata, the body becomes an instruction node, and `scripts/`, `references/`, `assets/` become typed resources. Symlinks that point outside the folder are rejected.

### 2. Or author something richer in `skill.yaml`

<details>
<summary><b>Show a full hybrid skill (workflow + SQL table + trusted script)</b></summary>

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

`ingest` and `commit` both run the full validator: DAG shape, reachability, schemas, dependency cycles, resource existence.

</details>

### 3. Route without opening a database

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
      { "name": "db-migration-auditor", "kind": "hybrid", "version": "1.0.0",
        "score": 1.414, "reason": "lexical" }
    ]
  }
}
```

Tier 1 checks `glob` / `regex` / `always` triggers. Tier 2 scores the description with stemming + IDF. Tier 3 is your agent picking from a short list.

### 4. Query knowledge & traverse the graph in one unified query

```sh
# Relational SQL over the skill's own tables (automatically pinned AS OF LSN)
libra-skill query db-migration-auditor \
  --sql "SELECT statement, lock FROM lock_rules WHERE blocks_reads = true" --json

# Unified SQL + Cypher graph traversal + temporal LSN pinning in a single query
libra-skill query db-migration-auditor \
  --sql "SELECT tgt.id, tgt.title FROM nodes src JOIN MATCH (src)-[:next]->(tgt) WHERE src.id = 'inspect'" --json

libra-skill search "ACCESS EXCLUSIVE" --skill db-migration-auditor --json
libra-skill resource get db-migration-auditor locks --mode section --section "Locks" --max-bytes 4096
```

Powered by `libraVDB`'s unified SQL + Cypher + Temporal engine, `--sql` supports `JOIN MATCH (...)` / `WHERE MATCH (...)` graph traversals over `nodes`, `JOIN`s across a skill's own collections, non-mutating `WITH` CTEs, `WHERE`, `IN`, `LIKE`, `GROUP BY`, `ORDER BY`, `LIMIT`, aggregates, JSON extraction, and FTS functions (`to_tsvector`, `websearch_to_tsquery`, `ts_rank`). `libra-skill`'s read-only guard restricts queries to single-statement `SELECT` over `nodes` and declared `user_*` collections and automatically rewrites every table reference to `AS OF LSN <resolved_lsn>` — see [`SPEC.md §8`](SPEC.md#8-relational-knowledge-collections--query) for the exact allowlist. Search hits come back with `section` and line numbers you can feed straight into `resource get`.

### 5. Run a workflow that survives compaction

```sh
SID=$(libra-skill start db-migration-auditor --json | jq -r .session_id)

libra-skill next db-migration-auditor --session $SID --from inspect \
  --result '{"findings":1}' --request-id step-1 --json

libra-skill trust  db-migration-auditor parse_ddl.sh          # approve this exact SHA-256
libra-skill script db-migration-auditor parse_ddl.sh --session $SID

libra-skill resume $SID --max-bytes 8192 --json               # 🧠 context lost? rebuild it.

libra-skill next   db-migration-auditor --session $SID --from report --result '{"done":true}'
libra-skill verify --session $SID --artifact report.json      # checked against output_schema
libra-skill finish --session $SID                             # runs typed cleanup
```

Publish v2 halfway through? This session keeps reading v1. Retry a step with the same `--request-id`? You get the original result back, not a double advance.

**Parallel `fork` / `join` without state races:** When a `fork` node fans out to multiple branches, `session.active_nodes` tracks the full runnable frontier. Each branch calls `next --from <branch> --result '...'` under the per-session `flock`, writing its payload cleanly to `node_results[<branch>]` without overwriting siblings:

```sh
libra-skill next audit --session $SID --from fork1                     # activates [branch_a, branch_b] + combined resources
libra-skill next audit --session $SID --from branch_a --result '{"a":1}'  # records node_results.branch_a → waiting_for_join: sync
libra-skill next audit --session $SID --from branch_b --result '{"b":2}'  # activates sync with joined_results: {branch_a, branch_b}
```

If context compacts while both branches are in flight, `resume $SID --max-bytes 8192` returns the entire `active_nodes` frontier, all `node_results` recorded so far, and the combined bound resource descriptors for every active branch.

---

## 🧩 Features

<table>
<tr>
<td width="50%" valign="top">

### ⚡ Zero-DB-open routing
`match`, `list`, and `index` read a single JSON cache. Glob, regex, `always` / `exclusive` triggers, then stemmed IDF scoring.

### 🕰️ Versioned like a database
Drafts live in `draft.json` and are invisible until `commit`. Every publish is an atomic transaction with crash recovery. Tags are immutable; `rollback` publishes a new revision instead of rewriting history.

### 🗄️ SQL over your reference data
Typed tables ship inside the skill. Query with `--where` JSON or read-only `SELECT`, always pinned to a revision.

### 🔎 Search + surgical reads
Full-text search over nodes and chunked docs. Read by `section`, `--lines`, or `--bytes`, capped by `--max-bytes`, streamed so large files never load whole.

</td>
<td width="50%" valign="top">

### 📌 Pinned, concurrent sessions
Sessions pin skill identity, revision, LSN, and dependency versions. Per-session file locks mean parallel agents can't clobber each other. Delete-and-recreate a skill and old sessions refuse to read the impostor.

### 🔀 Branches, forks, joins
Labelled branches with predicates (`eq`, `gt`, `in`, `exists`…), `on_failure` recovery edges, parallel `fork` / `join` with deadlock checks at validate time, and linked sub-skill sessions.

### 🔐 Hash-pinned script trust
Trust is keyed by `(skill_id, script, sha256)`. Change one byte and it stops running until re-approved. Timeouts kill the whole process group.

### 📦 Portable both ways
`export` any past revision to lossless `skill.yaml` (resource bytes included). `ingest` Agent Skills folders. `shim` back out to `SKILL.md` for hosts that want static files.

</td>
</tr>
</table>

---

## 🤖 Built for agents to call

Every command speaks the same envelope and the same exit codes, so an agent never has to parse prose.

```json
{ "protocol_version": "1", "command": "next", "ok": true,
  "session_id": "sess_…", "session_revision": 2, "data": { … } }
```

| Exit | Meaning | Exit | Meaning |
| :-: | --- | :-: | --- |
| `0` | ok (even zero matches) | `5` | refused — untrusted script, bad SQL, path escape |
| `1` | failed — script exited non-zero | `6` | config — invalid YAML, DAG, schema, cycle |
| `2` | usage | `7` | unreachable — lock timeout |
| `3` | not found | `8` | indeterminate — script timeout, uncertain cleanup |
| `4` | conflict — stale cursor, duplicate ID, base mismatch | | |

Agents can discover the whole surface at runtime:

```sh
libra-skill capabilities --json      # every command, flag, limit, and error kind
libra-skill schema next --json       # JSON Schema for one command's input and output
```

---

## 📊 How it compares

| | `SKILL.md` folders | Agent frameworks<br/><sub>LangGraph, CrewAI, SK</sub> | **libra-skill** |
| --- | :-: | :-: | :-: |
| Works with any host agent | ✅ | ❌ owns the loop | ✅ |
| Lazy, tiered loading | ✅ | ➖ manual | ✅ |
| Drafts isolated from live | ❌ | ➖ via deploys | ✅ |
| Pin a run to an exact revision | ❌ | ➖ state only | ✅ |
| SQL over skill data | ❌ | ➖ bring a DB | ✅ |
| Section / line-range reads | ❌ | ➖ bring RAG | ✅ |
| Multi-process-safe workflow state | ❌ | ➖ in-process | ✅ |
| Script trust tied to content hash | ❌ | ❌ | ✅ |
| Native IDE auto-injection | ✅ | ➖ | ➖ via `agentdocs` / `shim` |
| Skill marketplace | ✅ Claude plugins | ✅ PyPI | ❌ not yet |
| OS-level sandbox | ➖ host-dependent | ➖ | ❌ by design |

---

## 🏗️ How it works

```mermaid
flowchart LR
    A["Host agent"] -- "libra-skill ... --json" --> C["libra-skill CLI"]
    C -- "match / list / index" --> R[("registry.json")]
    C -- "start / next / resume" --> S[("sessions/*.json + lock")]
    C -- "query / search / commit" --> D[("skill.libravdb")]
    C -- "script / resource get" --> O[("objects/sha256")]
    D -. "derived cache" .-> R
```

- **One database per skill**, opened at most one at a time, never by a daemon.
- **`registry.json` is a cache.** Delete it anytime; `reindex` rebuilds it from the databases.
- **Project overlays** (`<repo>/.libra-skill/skills/`) shadow global skills without leaking into other projects.

Full storage layout, schemas, and guarantees are in [`SPEC.md`](SPEC.md).

---

## 🙅 What it is not

- **Not an agent.** No LLM calls, no API keys, no embeddings. Same input, same output.
- **Not a daemon.** Short-lived process. Nothing to keep running.
- **Not a sandbox.** Trusted scripts run with your user's permissions. You get hash pinning, path containment, an env allowlist, and process-group kill — not containers.
- **Not a policy enforcer for your agent's own tools.** `mode`, `required_tools`, and `max_steps` are contracts handed to the host. `libra-skill` only enforces its own commands.

---

## 🧪 Quality bar

```sh
go test -race -count=1 ./...    # unit · integration · golden envelopes (exit 0–8) · multi-process races · E2E
gocyclo -over 9 .               # every function stays under cyclomatic complexity 10
make fuzz                        # native Go fuzzing of the CLI, envelope, and domain types
go test -run=^$ -bench=. ./internal/cli
```

Benchmarks on an Apple M2: in-memory routing over 50 skills ≈ 0.2 ms, section hydration ≈ 0.2 ms, historical export ≈ 2 ms, full session start ≈ 8 ms (process-in-loop, includes DB open).

---

## 🗺️ Roadmap

- [x] Versioned skills, drafts, crash-safe publish, tags, rollback
- [x] Relational tables, read-only SQL, full-text search, bounded reads
- [x] Pinned sessions, branches, `on_failure`, sub-skills, `resume`
- [x] Parallel `fork` / `join`
- [x] `SKILL.md` import, `skill.yaml` export, Claude / Codex shims
- [x] Standalone `go install` (no sibling checkouts) + CI & GoReleaser release pipeline
- [ ] **`libra-skill mcp`** — thin stdio MCP server exposing `match`, `context`, `query`, `search`, `resource get`, `start`, `next`, `resume`, `verify`, `finish` for shell-less clients. No daemon, no new storage.
- [ ] **`match --explain`** — show the glob / regex / token / IDF breakdown behind every match or miss
- [ ] **`eval-match cases.yaml`** — zero-LLM CI tests that prompts and paths route to the right skills
- [ ] **`install <url>`** — fetch remote `skill.yaml` or Agent Skills repos through the validated `ingest` path

---

## 📚 Command cheat sheet

<details>
<summary><b>All commands</b></summary>

| Group | Commands |
| --- | --- |
| Discovery | `list` `show` `index` `match` `search` `graph` `status` `verify-integrity` `capabilities` `schema` |
| Lifecycle | `init` `create` `update` `delete` `clone` `ingest` `export` `validate` `commit` `rollback` `tag` `history` `reindex` `gc` |
| Authoring | `node` `edge` `resource` `collection` `dep` — each with `list` / `get` / `add` / `update` / `remove` (non-upsert) |
| Execution | `start` `next` `context` `query` `script` `verify` `resume` `finish` `abort` |
| Sessions & trust | `sessions list\|show\|abandon\|prune` `trust` `untrust` |
| Host integration | `agentdocs sync\|status` `shim --target claude\|codex` |

Global flags: `--json` `--root` `--registry` `--verbose` `--quiet` `--version` `--help`

</details>

---

## 🤝 Contributing

Issues and PRs welcome. Before opening a PR:

1. Read [`SPEC.md`](SPEC.md) — it's the contract.
2. Keep every function under cyclomatic complexity 10 (`gocyclo -over 9 .` must print nothing).
3. Add tests for new behavior and run `gofmt`, `go vet ./...`, and `go test -race ./...`.

See [`AGENTS.md`](AGENTS.md) for the full rules (they apply to humans too).

## 📄 License

[MIT](LICENSE) © 2026 xDarkicex

<div align="center">
<br/>

**If `libra-skill` saved your context window, a ⭐ helps other people find it.**

</div>
