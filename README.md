# libra-skill

**Stop stuffing 30 `SKILL.md` files into your agent's context window.**

`libra-skill` is a fast, zero-daemon Go CLI that turns AI agent skills into **versioned, queryable packages of procedural knowledge, relational data, immutable resources, and optional durable workflows** — backed by [`libraVDB`](../libraVDB).

[![Go](https://img.shields.io/badge/Go-1.25.7+-00ADD8?logo=go&logoColor=white)](#build--install)
[![Protocol](https://img.shields.io/badge/CLI_Protocol-v1_JSON-2ea44f)](#machine-protocol--exit-codes)
[![Architecture](https://img.shields.io/badge/Runtime-Zero_Daemon_%7C_Zero_LLM-blueviolet)](#honest-boundaries--non-goals)
[![Tests](https://img.shields.io/badge/Tests-Layers_1--4_%2B_-race-brightgreen)](#testing-verification--benchmarks)

The host agent (Claude Code, OpenAI Codex, Cursor, Antigravity, or your own loop) owns reasoning and tool use. `libra-skill` owns **zero-DB-open progressive routing, bounded context hydration, read-only SQL knowledge tables, content-addressed script trust, crash-safe publishing, and multi-process-safe workflow sessions**.

---

## Why `libra-skill` Exists

Plain `SKILL.md` folders are great for getting started, until you scale past a handful of skills:
- **Context bloat:** Loading dozens of skill files and giant reference docs eats your token budget before work even begins.
- **Mutable live edits:** Editing a Markdown file or helper script on disk silently mutates in-flight agent runs — and never invalidates prior script approvals.
- **Unqueryable prose:** Agents end up grepping 1,500-line Markdown tables instead of running a structured query.
- **Amnesia on compaction:** Long multi-step workflows lose track of where they were when context compacts or handoffs happen across subagents.

Heavy Python/.NET orchestrators (LangGraph, CrewAI, Semantic Kernel) solve state, but force you to embed your agent inside their runtime.

**`libra-skill` bridges the gap:** database-grade determinism and versioning in a single static Go CLI that works with *any* host agent.

| Capability | Static `SKILL.md` Folders | Heavy Agent Frameworks | `libra-skill` |
| --- | :---: | :---: | :---: |
| **Works with any host agent (Claude, Codex, Cursor, custom)** | Yes | No (owns the LLM loop) | **Yes** (single Go CLI + `--json`) |
| **Zero-DB-open 3-tier routing (`glob`/`regex` + lexical IDF)** | Host-dependent | Manual | **Yes** (`registry.json`, ~0.2ms) |
| **Draft / published isolation** | No (live files) | Code deploy only | **Yes** (`draft.json` vs `.libravdb`) |
| **Immutable LSN pinning & time-travel (`export --revision`)** | No | State only | **Yes** (`AS OF LSN` + `objects/sha256`) |
| **Queryable relational knowledge tables + read-only SQL** | No | External DB required | **Yes** (`user_<name>` + SQL guard) |
| **Versioned FTS & byte-bounded section/line slicing** | Whole-file reads | External RAG required | **Yes** (`--section`, `--lines`, `--max-bytes`) |
| **Multi-process-safe durable sessions (`flock`, `fork`/`join`)** | No | In-process only | **Yes** (per-session lock + `--request-id`) |
| **SHA-256 content-addressed script trust** | No | No | **Yes** (`trust.json` auto-invalidates edits) |
| **`agentskills.io` (`SKILL.md`) import & shim export** | Native | No | **Yes** (`ingest` + `shim`) |

---

## See It in Action (60-Second Walkthrough)

### 1. Define a skill declaratively (`skill.yaml`) or import an existing `SKILL.md` folder

```yaml
version: 1
entry_node: inspect
skill:
  name: db-migration-auditor
  display_name: DB Migration Auditor
  kind: hybrid                  # workflow | knowledge | hybrid
  mode: read_only               # read_only | plan_first | autonomous | requires_human_approval
  max_steps: 5
  description: Audit PostgreSQL SQL migrations for lock contention and unsafe DDL
  triggers:
    glob: ["migrations/**/*.sql", "*.sql"]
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
    instructions: Check migration DDL against lock_rules and run parse_ddl.sh.
    scripts: [parser]
  - id: report
    kind: step
    title: Emit Report
    instructions: Write report.json matching output_schema.
edges:
  - id: e1
    from: inspect
    to: report
    kind: next
resources:
  - id: parser
    name: parse_ddl.sh
    kind: script
    source_path: scripts/parse_ddl.sh
    read_only: true
collections:
  - name: lock_rules
    records:
      - id: r1
        statement: ALTER TABLE
        lock: ACCESS EXCLUSIVE
        blocks_reads: true
```

```sh
# Import, validate (§7.3 DAG + schema + containment checks), and publish v1.0.0
libra-skill ingest db-migration-auditor ./skill.yaml --format skill-yaml --json
libra-skill commit db-migration-auditor --base 0 --version 1.0.0 --json

# Or import any existing Agent Skills (agentskills.io) folder deterministically:
libra-skill ingest my-guide ./path/to/skill-folder --format agent-skill --json
```

### 2. Route with zero database opens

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
        "skill_id": "5c2a8f...",
        "name": "db-migration-auditor",
        "kind": "hybrid",
        "version": "1.0.0",
        "score": 1.414,
        "reason": "lexical",
        "description": "Audit PostgreSQL SQL migrations for lock contention and unsafe DDL"
      }
    ]
  }
}
```

### 3. Query relational knowledge or search versioned docs — no session required

```sh
# Structured filter or bounded read-only SQL (automatically rewritten to AS OF LSN)
libra-skill query db-migration-auditor \
  --sql "SELECT id, statement, lock FROM lock_rules WHERE lock = 'ACCESS EXCLUSIVE'" --json

# Full-text search over nodes & chunked references, then slice only the section you need
libra-skill search "ACCESS EXCLUSIVE" --skill db-migration-auditor --json
libra-skill resource get db-migration-auditor locks-ref --mode section --section "Locks" --max-bytes 4096 --json
```

### 4. Run an auditable, LSN-pinned workflow session

```sh
# Start pins (skill_id, db_id, revision, lsn) + SemVer dependencies
libra-skill start db-migration-auditor --json

# Advance with schema-validated results & idempotency keys
libra-skill next db-migration-auditor --session <id> --from inspect \
  --result '{"findings":1}' --request-id req-001 --json

# Explicitly approve script SHA-256 once, then run the pinned object bytes
libra-skill trust db-migration-auditor parse_ddl.sh --json
libra-skill script db-migration-auditor parse_ddl.sh --session <id> --json

# Context compacted? Reconstruct exact bounded state with zero chat history:
libra-skill resume <id> --max-bytes 8192 --json

# Complete terminal node -> verify deliverable against OutputSchema -> run typed cleanup
libra-skill next db-migration-auditor --session <id> --from report --result '{"done":true}' --json
libra-skill verify --session <id> --artifact report.json --json
libra-skill finish --session <id> --json
```

---

## Core Capabilities

- **Zero-DB-Open 3-Tier Routing (`match`):** Reads only `registry.json` (`flock` + content CAS). Evaluates Tier-1 deterministic triggers (`glob` with `**`, `regex`, `always`, `exclusive`) and Tier-2 lexical scoring (tokenization, English stemming, IDF), handing a bounded top-`k` JSON list to the host LLM for Tier-3 selection.
- **Draft / Published Separation & Crash-Safe Publishing (`commit`):** Every authoring edit (`create`, `node`, `edge`, `resource`, `collection`, `dep`, `ingest`) writes pretty-printed `draft.json` under `draft.lock`. Publishing acquires `publish.lock -> draft.lock -> registry.lock`, hashes resources into `objects/sha256/`, extracts versioned `resource_chunks`, commits atomically via `libraVDB` `EpochTx`, and reconciles crashes via `publish.journal.json`.
- **Relational Knowledge & Read-Only SQL Guard (`query`):** Declare typed `user_<name>` collections versioned at every publication LSN. `--sql` queries are tokenized via `../lexer`, restricted to single `SELECT` statements over allowlisted user collections and safe scalar/aggregate/FTS functions, rewritten to `AS OF LSN <lsn>`, and bounded by `--limit`, `--max-bytes`, and a 5s timeout.
- **Bounded Selective Hydration (`context`, `resource get`, `search`):** Supports `metadata`, `path`, `content`, `range` (`--lines` / `--bytes`), and `section` modes using bounded streaming reads — never loading whole multi-megabyte files into memory to return a small slice.
- **Durable Multi-Cursor Sessions (`start`, `next`, `resume`, `verify`, `finish`, `abort`):**
  - Per-session `flock(LOCK_EX)` prevents lost updates across concurrent OS processes.
  - `(skill_id, db_id, revision, lsn)` pinning detects deleted-and-recreated skills (exit `4`).
  - Deterministic branch predicates (`eq`, `ne`, `gt`, `gte`, `lt`, `lte`, `in`, `exists`), linked parent/child subskill sessions, and parallel `fork`/`join` barrier scheduling with deadlock validation.
- **Content-Addressed Script Trust (`trust`, `untrust`, `script`):** `trust.json` keys approvals by `(skill_id, script_name, sha256)`. Any byte change automatically revokes trust (exit `5`). Runs with path/symlink containment, `read_only` mode gating, minimal env allowlist, and Unix process-group kill (`Setpgid` + `SIGKILL`) on timeout or 1 MiB output cap.
- **Lossless Interchange & Host Integration (`ingest`, `export`, `agentdocs`, `shim`):** Canonical sorted `skill.yaml` (embedding pinned bytes as `content_base64`), deterministic `agent-skill` (`SKILL.md` + resource folders) import, managed `CLAUDE.md`/`AGENTS.md` instruction blocks, and single-skill `claude`/`codex` shims.

---

## Architecture

```text
Host Agent (Claude Code, Codex CLI, Cursor, Antigravity, custom loop)
    │
    │  libra-skill <command> --json   (protocol v1 envelope; 8-code exit taxonomy)
    ▼
┌────────────────────────────────────────────────────────────────────────────┐
│                              libra-skill CLI                               │
│  • Short-lived Go binary (opens at most 1 .libravdb concurrently)          │
│  • Zero-DB-open discovery: list / index / match / sessions / capabilities  │
│  • Single-DB reads & commits: query / search / context / commit / script   │
└───────┬──────────────────────────┬──────────────────────────┬──────────────┘
        │                          │                          │
        ▼                          ▼                          ▼
 ~/.libra-skill/            ~/.libra-skill/            ~/.libra-skill/skills/<name>/
  ├─ registry.json           ├─ sessions/               ├─ <name>.libravdb   (published LSN history)
  ├─ registry.lock           │   ├─ <id>.json           ├─ draft.json / draft.lock
  ├─ trust.json              │   └─ <id>.lock           ├─ publish.lock / publish.journal.json
  └─ trust.lock              └─ scratch/<id>/           ├─ objects/sha256/<prefix>/<hash>
                                                        └─ scripts/ references/ assets/
```

Project overlays (`<project>/.libra-skill/skills/<name>`) shadow global skills of the same name without leaking into other projects. `registry.json` is a derived cache that can be deleted and rebuilt at any time with `libra-skill reindex`.

---

## Build & Install

Requires Go `1.25.7+` and the local sibling checkouts (`../libraVDB`, `../lexer`, `../apexJSON/v2`) declared in `go.mod` ([SPEC.md §16.1](SPEC.md#L627-L640)).

```sh
make build
./bin/libra-skill init --json
./bin/libra-skill capabilities --json
./bin/libra-skill schema commit --json
```

---

## Command Reference

Every command supports `--json`, `--root <path>`, `--registry <path>`, `--verbose`, `--quiet`, and `--help` (including `--json --help`).

| Group | Commands |
| --- | --- |
| **Discovery & routing** | `list`, `show`, `index`, `match`, `search`, `graph`, `status [--integrity]`, `verify-integrity`, `capabilities`, `schema <command>` |
| **Lifecycle** | `init`, `create`, `update`, `delete [--force]`, `clone`, `ingest`, `export [--revision]`, `validate`, `commit`, `rollback`, `tag`, `history`, `reindex`, `gc` |
| **Authoring CRUD** *(non-upsert, edits `draft.json`)* | `node list\|get\|add\|update\|remove`, `edge list\|add\|remove`, `resource list\|get\|add\|update\|remove\|bind\|unbind`, `collection list\|get\|add\|update\|remove`, `dep list\|add\|remove` |
| **Execution & knowledge** | `start`, `next`, `context`, `query`, `script`, `verify`, `resume`, `finish`, `abort` |
| **Sessions & trust** | `sessions list\|show\|abandon\|prune`, `trust`, `untrust` |
| **Host integration** | `agentdocs sync\|status`, `shim --target claude\|codex` |

---

## Machine Protocol & Exit Codes

All `--json` responses use a strict protocol v1 envelope (`stdout` on success, `stderr` on failure). Agents can introspect every command's input/output JSON Schema via `capabilities --json` and `schema <command> --json`.

| Code | Kind | Meaning |
| --- | --- | --- |
| `0` | `ok` | Success (including zero matches on `match`) |
| `1` | `failed` | Unclassified failure; trusted script exited non-zero (`data.exit_code` holds child exit code) |
| `2` | `usage` | Unknown command, missing required arg/flag, invalid argument |
| `3` | `notfound` | Missing skill, session, node, resource, collection, or revision |
| `4` | `conflict` | `--from`/revision mismatch, duplicate ID on `add`, `--base` mismatch, recreated `db_id`, ambiguous branch |
| `5` | `refused` | Untrusted or modified script, path/symlink escape, `read_only` violation, disallowed SQL |
| `6` | `config` | Malformed YAML/JSON, unsupported format version, DAG/schema validation failure, dependency cycle |
| `7` | `unreachable` | Lock acquisition timeout (`registry.lock`, `draft.lock`, `publish.lock`, `session.lock`) |
| `8` | `indeterminate` | Retention expired, script timeout/output cap exceeded, or uncertain cleanup state |

---

## Honest Boundaries & Non-Goals

- **No LLM calls, no API keys, no vector/ANN:** `libra-skill` is 100% deterministic, local, and metadata-only.
- **No daemon, no server:** Every invocation is a short-lived CLI process opening at most one `.libravdb` concurrently.
- **Restricted script runner ≠ OS sandbox:** Declared scripts run with the user's OS privileges. `libra-skill` enforces explicit SHA-256 trust, declaration allowlisting, canonical path/symlink containment, `read_only` mode gating, minimal env allowlisting, and Unix process-group kill — not seccomp, Landlock, or containers.
- **CLI-boundary enforcement only:** Per-node `Mode`, `RequiredTools`, and `MaxSteps` are declarative contracts emitted to the host agent; `libra-skill` cannot intercept the host agent's own native tool calls.

---

## Testing, Verification & Benchmarks

All four test layers from [SPEC.md §17](SPEC.md#L669-L702) plus property tests, fuzz targets, and benchmarks pass with strict cyclomatic complexity enforcement (`CC < 10` on every function):

```sh
# Full test suite with race detector (Unit, Integration, Golden 0..8, Multi-process Concurrency, E2E)
go test -race -count=1 ./...

# Static analysis & complexity gate
go vet ./...
gocyclo -over 9 .

# Benchmarks (Apple M2: match ~0.22ms, section hydration ~0.17ms, historical export ~2.0ms, session start ~7.8ms)
go test -run=^$ -bench=. -benchtime=100ms ./internal/cli

# Native Go fuzz targets
make fuzz
```

---

## Roadmap

All core specification phases (**P0–P3**, including parallel `fork`/`join` scheduling) are implemented and verified. Planned ecosystem extensions:

- [ ] **Thin MCP Server Mode (`libra-skill mcp`):** Expose `match`, `context`, `query`, `search`, `resource get`, `start`, `next`, `resume`, `verify`, and `finish` over stdio MCP so shell-less and MCP-only clients can use `libra-skill` natively without changing storage or adding a background daemon.
- [ ] **Routing Diagnostics (`match --explain`):** Deterministic breakdown of glob, regex, token, and IDF scores showing exactly why each skill matched or missed.
- [ ] **Deterministic Trigger Eval Harness (`eval-match <cases.yaml>`):** Zero-LLM CI test runner asserting that representative prompts and file paths route to the expected skills without regressions.
- [ ] **Remote Skill Install (`install <git-or-yaml-url>`):** Fetch external `skill.yaml` or `agent-skill` packages directly through the validated, containment-checked `ingest` pipeline.

---

See [`SPEC.md`](SPEC.md) for the complete authoritative specification, storage schemas, and acceptance criteria.
