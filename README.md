# libra-skill

`libra-skill` is a Go CLI for versioned, queryable packages of agent knowledge and optional durable workflows, backed by [`libraVDB`](../libraVDB).

The host agent owns reasoning and tool use; `libra-skill` owns skill storage, zero-DB-open routing, bounded context hydration, relational knowledge queries, immutable resource pinning, restricted script execution, and durable workflow sessions. It never calls an LLM and never runs a daemon.

## Status

**v1 complete (P0–P2 implemented & verified).** Every command in [`SPEC.md`](SPEC.md) §13.2 is implemented and covered by unit, integration, golden CLI, concurrency, property, fuzz, and benchmark tests. (P3 parallel workflow fan-out/join is deferred post-v1.)

## Build & Install

The sibling modules `libraVDB`, `lexer`, and `apexJSON/v2` are replaced with local working copies as specified in `SPEC.md` §16.1 (`../libraVDB`, `../lexer`, `../apexJSON/v2`).

```sh
make build            # builds ./bin/libra-skill
./bin/libra-skill capabilities --json
```

## Quickstart

Initialize a storage root and create, publish, match, query, and run a skill:

```sh
# Initialize storage root (~/.libra-skill or --root /path) and host docs
libra-skill init --json

# Create a hybrid skill draft, add nodes/edges/resources/collections, validate, and publish
libra-skill create db-migration-auditor --kind hybrid --mode read_only --max-steps 5 \
  --description "Audit postgres SQL migrations for lock contention" --json
libra-skill node add db-migration-auditor --id inspect --kind step --title "Inspect DDL" \
  --instructions "Check DDL statements against lock_rules" --json
libra-skill collection add db-migration-auditor --name lock_rules \
  --record '{"id":"r1","data":{"statement":"ALTER TABLE","lock":"ACCESS EXCLUSIVE"}}' --json
libra-skill validate db-migration-auditor --json
libra-skill commit db-migration-auditor --base 0 --version 1.0.0 --json

# Zero-DB-open progressive routing over registry.json
libra-skill match --intent "audit my postgres migration for lock contention" --json

# Query relational knowledge (structured or read-only AS OF LSN SQL)
libra-skill query db-migration-auditor --collection lock_rules --json

# Start and advance a pinned durable workflow session
libra-skill start db-migration-auditor --json
libra-skill next db-migration-auditor --session <id> --from inspect --result '{"findings":1}' --json
libra-skill finish --session <id> --json
```

### Interchange & Host Integration

```sh
# Import an Agent Skills folder (SKILL.md + scripts/ + references/ + assets/)
libra-skill ingest my-guide ./path/to/skill-dir --format agent-skill --json

# Export any published or historical revision as canonical lossless skill.yaml
libra-skill export my-guide --revision 1.0.0

# Sync managed CLAUDE.md / AGENTS.md instruction block or emit a single-skill shim
libra-skill agentdocs sync --json
libra-skill shim --target claude --skill my-guide --out ./shims --json
```

## Architecture & Guarantees

- **One authoritative `.libravdb` per skill:** `registry.json` is a derived routing cache protected by `flock(LOCK_EX)` and content compare-and-set. `reindex` reconstructs it from `.libravdb` files one DB at a time.
- **Draft / published separation:** Authoring edits `draft.json` under `draft.lock`; active routing and sessions never observe unpublished changes.
- **Crash-safe publication:** `commit` uses `EpochTx` + `publish.journal.json` with automatic recovery via `publications[publication_id]`.
- **Pinned immutable resources:** Content-addressed under `objects/sha256/<prefix>/<hash>`, hydrated selectively (`metadata`, `path`, `content`, `range`, `section`) within `--max-bytes`.
- **Durable sessions:** Per-session `flock`, `(skill_id, db_id, revision, lsn)` pinning, `--request-id` idempotency, strict `resume --max-bytes` recovery, and typed cleanup on `finish`/`abort`.
- **Restricted script runner (not an OS sandbox):** Explicit `trust.json` keyed by `(skill_id, script_name, sha256)`, path/symlink containment, minimal env allowlist, and Unix process-group kill on timeout/output caps.
- **Versioned CLI protocol & 8-code exit taxonomy:** Every command supports `--json` (`protocol_version: "1"`), `capabilities --json`, and `schema <command> --json`.

## Testing & Benchmarks

```sh
# Full test suite with race detector (Layers 1–4 + property tests + fuzz seed replay)
go test -race -count=1 ./...

# Complexity & static checks (CC < 10 enforced across all packages)
go vet ./...
gocyclo -over 9 .

# Benchmarks (matching, bounded hydration, historical retrieval, session advancement)
go test -run=^$ -bench=. -benchtime=100ms ./internal/cli

# Fuzz targets
make fuzz
```

See [`SPEC.md`](SPEC.md) for the complete specification, schemas, and acceptance criteria.
