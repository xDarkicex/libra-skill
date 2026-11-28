# libra-skill

**Versioned, queryable packages of agent knowledge and optional durable workflows — over [`libraVDB`](../libraVDB).**

`libra-skill` is a short-lived Go CLI that turns agentic skills from static Markdown prompt blobs into structured, versioned, queryable packages. The host agent owns reasoning and tool use; `libra-skill` owns storage, zero-DB-open routing, bounded context hydration, relational queries, immutable resource pinning, restricted script execution, and durable workflow state.

It never calls an LLM, holds no API keys, and runs no daemon.

---

## Why `libra-skill`?

Static `SKILL.md` files scale poorly: loading dozens of skills bloats the context window, edits silently mutate active runs, prose instructions drift from scripts and data tables, and multi-step workflows lose state across context resets.

`libra-skill` fixes this with four architectural primitives:

- **Progressive disclosure (zero-DB-open routing):** Hundreds of published skills live in a lightweight derived `registry.json`. `match` runs deterministic Tier-1 triggers (`glob`, `regex`, `always`, `exclusive`) and Tier-2 lexical scoring (stemming + IDF) without opening a single database.
- **Draft / published isolation & crash-safe commits:** Authoring commands mutate `draft.json` under `draft.lock`. Active sessions and routing never observe drafts until `commit` validates the DAG/schemas, hashes resources into `objects/sha256/`, and commits atomically via `libraVDB` `EpochTx` + `publish.journal.json` crash recovery.
- **Queryable knowledge & immutable temporal history:** Skills can be **knowledge-only**, **workflow-only**, or **hybrid**. User-defined relational collections (`user_<name>`) support structured filters and read-only `AS OF LSN` SQL queries; indexed text/Markdown resources are chunked into versioned `resource_chunks` for `libraVDB` FTS (`search` / `context --query`).
- **Pinned, durable sessions & deterministic offloading:** Workflow sessions pin `(skill_id, db_id, revision, lsn)` and SemVer dependencies under per-session `flock(LOCK_EX)` locks with `--request-id` idempotency, bounded `resume --max-bytes` recovery, schema-gated `verify`/`finish`, and explicitly trusted helper scripts.

---

## Architecture

```text
Host Agent (Claude Code, Codex, custom loop)
    │
    │  libra-skill <command> --json   (protocol v1 envelope; 8-code exit taxonomy)
    ▼
┌────────────────────────────────────────────────────────────────────────────┐
│                              libra-skill CLI                               │
│  • Short-lived process (at most 1 .libravdb open concurrently)             │
│  • Zero-DB-open routing: list / index / match / sessions                   │
│  • Single-DB reads & writes: query / search / context / commit / script    │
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

Project-local overlays (`<project>/.libra-skill/skills/<name>`) shadow global skills of the same name without leaking into other projects.

---

## Build & Install

Requires Go `1.25.7+` and the local sibling checkouts (`../libraVDB`, `../lexer`, `../apexJSON/v2`) declared in `go.mod` (`SPEC.md §16.1`).

```sh
make build
./bin/libra-skill --version
./bin/libra-skill capabilities --json
```

Add the built binary to `PATH` before following the quickstart commands:

```sh
export PATH="$PWD/bin:$PATH"
```

---

## Quickstart

### 1. Initialize storage and host agent docs

```sh
libra-skill init --json
```

Creates `~/.libra-skill` (override with `--root` or `LIBRA_SKILL_ROOT`) and injects the managed instruction block into `CLAUDE.md` / `AGENTS.md`.

### 2. Author, validate, and publish a hybrid skill

```sh
# Create a hybrid draft (workflow + relational knowledge + helper script)
libra-skill create db-migration-auditor \
  --kind hybrid --mode read_only --max-steps 5 \
  --description "Audit postgres SQL migrations for lock contention" --json

# Add workflow nodes and control-flow edge
libra-skill node add db-migration-auditor --id inspect --kind step \
  --title "Inspect DDL" --instructions "Check DDL statements against lock_rules" --json
libra-skill node add db-migration-auditor --id report --kind step \
  --title "Emit Report" --instructions "Write report.json matching output schema" --json
libra-skill edge add db-migration-auditor --from inspect --to report --kind next --json

# Add a read-only helper script and bind it to the inspect node
libra-skill resource add db-migration-auditor --id parser --name parse_ddl.sh \
  --kind script --path ./parse_ddl.sh --read-only --json
libra-skill resource bind db-migration-auditor parser inspect --kind uses_script --json

# Add a relational knowledge collection
libra-skill collection add db-migration-auditor --name lock_rules \
  --record '{"id":"r1","data":{"statement":"ALTER TABLE","lock":"ACCESS EXCLUSIVE"}}' --json

# Validate §7.3 invariants and publish v1.0.0
libra-skill validate db-migration-auditor --json
libra-skill commit db-migration-auditor --base 0 --version 1.0.0 --json
```

### 3. Route, query, and run a pinned session

```sh
# Zero-DB-open progressive routing over registry.json
libra-skill match --intent "audit my postgres migration for lock contention" --json

# Query relational knowledge directly (structured or read-only AS OF LSN SQL)
libra-skill query db-migration-auditor --collection lock_rules --json
libra-skill query db-migration-auditor \
  --sql "SELECT id, statement, lock FROM lock_rules WHERE lock = 'ACCESS EXCLUSIVE'" --json

# Start a pinned workflow session and advance it
libra-skill start db-migration-auditor --json
libra-skill next db-migration-auditor --session <id> --from inspect --result '{"findings":1}' --json

# Explicitly trust and execute a pinned helper script
libra-skill trust db-migration-auditor parse_ddl.sh --json
libra-skill script db-migration-auditor parse_ddl.sh --session <id> --json

# Complete terminal node, verify deliverable, and finalize with typed cleanup
libra-skill next db-migration-auditor --session <id> --from report --result '{"done":true}' --json
libra-skill verify --session <id> --artifact report.json --json
libra-skill finish --session <id> --json
```

### 4. Interchange & Host Shims

```sh
# Deterministically import an Agent Skills directory (SKILL.md + scripts/ + references/ + assets/)
libra-skill ingest my-guide ./path/to/skill-dir --format agent-skill --json

# Export any published or historical revision as canonical lossless skill.yaml (with content_base64)
libra-skill export db-migration-auditor --revision 1.0.0

# Sync managed CLAUDE.md / AGENTS.md block or export a per-skill static shim
libra-skill agentdocs sync --json
libra-skill shim --target claude --skill db-migration-auditor --out ./shims --json
```

---

## Command Surface

Every command accepts `--json`, `--root <path>`, `--registry <path>`, `--verbose`, `--quiet`, and `--help` (including `--json --help`).

| Group | Commands |
| --- | --- |
| **Discovery & routing** | `list`, `show`, `index`, `match`, `search`, `graph`, `status [--integrity]`, `verify-integrity`, `capabilities`, `schema <command>` |
| **Lifecycle** | `init`, `create`, `update`, `delete [--force]`, `clone`, `ingest`, `export`, `validate`, `commit`, `rollback`, `tag`, `history`, `reindex`, `gc` |
| **Authoring CRUD** *(non-upsert, edits `draft.json`)* | `node list\|get\|add\|update\|remove`, `edge list\|add\|remove`, `resource list\|get\|add\|update\|remove\|bind\|unbind`, `collection list\|get\|add\|update\|remove`, `dep list\|add\|remove` |
| **Execution & knowledge** | `start`, `next`, `context`, `query`, `script`, `verify`, `resume`, `finish`, `abort` |
| **Sessions & trust** | `sessions list\|show\|abandon\|prune`, `trust`, `untrust` |
| **Host integration** | `agentdocs sync\|status`, `shim --target claude\|codex` |

---

## Machine Protocol & Exit Codes

All `--json` responses emit a versioned envelope (`stdout` on success, `stderr` on error):

```json
{
  "protocol_version": "1",
  "command": "next",
  "ok": true,
  "session_id": "sess_01jq8x...",
  "session_revision": 2,
  "data": { "...": "..." }
}
```

Agents can inspect the entire contract dynamically via `libra-skill capabilities --json` and `libra-skill schema <command> --json`.

| Code | Kind | Meaning |
| --- | --- | --- |
| `0` | `ok` | Success (including zero matches on `match`) |
| `1` | `failed` | Unclassified failure; trusted script exited non-zero (`data.exit_code` holds child code) |
| `2` | `usage` | Unknown command, missing required flag/arg, invalid argument |
| `3` | `notfound` | Missing skill, session, node, resource, collection, or revision |
| `4` | `conflict` | `--from`/revision mismatch, duplicate ID on `add`, `--base` mismatch, recreated `db_id`, ambiguous branch |
| `5` | `refused` | Untrusted or modified script, path/symlink escape, `read_only` violation, disallowed SQL |
| `6` | `config` | Malformed YAML/JSON, unsupported format version, DAG/schema validation failure, dependency cycle |
| `7` | `unreachable` | Lock acquisition timeout (`registry.lock`, `draft.lock`, `publish.lock`, `session.lock`) |
| `8` | `indeterminate` | Retention expired, script timeout/output cap exceeded, or uncertain cleanup state |

---

## Security Boundaries & Non-Goals

- **No LLM calls, no daemon, no vector/ANN:** `libra-skill` is a deterministic, metadata-only knowledge and state CLI.
- **Restricted script runner ≠ OS sandbox:** Declared scripts run with the user's OS privileges. `libra-skill` enforces explicit SHA-256 trust (`trust.json`), declaration allowlisting, canonical path/symlink containment, `read_only` mode gating, a minimal environment allowlist, and Unix process-group termination (`Setpgid` + `SIGKILL`) on timeout or 1 MiB output caps — not seccomp, Landlock, or containers.
- **CLI-boundary enforcement only:** Per-node `Mode`, `RequiredTools`, and `MaxSteps` are emitted as declarative contracts for the host agent; `libra-skill` enforces its own CLI boundary and does not intercept the host agent's own tool calls.
- **Parallel workflows (`fork` / `join`):** Sessions track an `active_nodes` frontier for `fork` fan-out and `join` barrier synchronization under the per-session lock, allowing concurrent branch workers to advance safely via `next --from <branch>`.

---

## Testing, Verification & Benchmarks

All four test layers from [`SPEC.md`](SPEC.md) §17 plus property tests, fuzz targets, and benchmarks are included:

```sh
# Full test suite with race detector (Layers 1–4: unit, integration, golden 0..8, multi-process concurrency)
go test -race -count=1 ./...

# Static checks and cyclomatic complexity gate (CC < 10 across all functions)
go vet ./...
gocyclo -over 9 .

# Benchmarks (matching, bounded hydration, historical retrieval, session advancement)
go test -run=^$ -bench=. -benchtime=100ms ./internal/cli

# Native Go fuzz targets
make fuzz
```

See [`SPEC.md`](SPEC.md) for the complete v1 specification, schemas, and acceptance criteria.
