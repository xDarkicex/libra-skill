# libra-skill — Specification

A globally installed Go CLI that turns **agentic skills** into **versioned, queryable packages of procedural and declarative knowledge**, optionally exposing a stateful workflow cursor over [libraVDB](https://github.com/xDarkicex/libravdb).

This document is the single authoritative specification for `libra-skill` v1. All earlier draft/amendment splits have been reconciled and verified against `libraVDB v1.6.20` source.

---

## 1. What this is

An agentic skill is a modular, self-contained package of procedural knowledge, declarative data, domain heuristics, and execution constraints that dynamically specializes a general-purpose agent for a specific class of task.

Where a **tool** (or function call) provides mechanical capability to interact with an environment (`bash`, `read_file`, `sql_query`), a **skill** provides queryable knowledge and, optionally, *operational policy* — when to invoke those tools, in what sequence, what invariants to enforce, and what failure modes to avoid. A skill may be **knowledge-only**, **workflow-only**, or **hybrid**.

| Primitive | Scope | Nature |
| --- | --- | --- |
| System prompt | Static, global, always loaded | Baseline context |
| Tool / MCP server | Typed I/O to external APIs or state | Capability |
| RAG / static docs | Retrieved by similarity | Passive reference |
| **Skill** | **Dynamically routed, lazy-loaded** | **Queryable knowledge & imperative policy: alters control flow, decision boundaries, and tool permissions** |

### Core domain model

```go
type SkillKind string

const (
    SkillWorkflow  SkillKind = "workflow"
    SkillKnowledge SkillKind = "knowledge"
    SkillHybrid    SkillKind = "hybrid"
)

type SkillState string

const (
    StateDraft     SkillState = "draft"
    StatePublished SkillState = "published"
    StateArchived  SkillState = "archived"
)

type Skill struct {
    // 1. Identity & Routing (always in index/router context)
    SkillID     string      // stable generated UUID, distinct from name/path
    DBID        string      // unique database identity generated on DB creation
    Name        string      // unique slug/directory name, e.g. "db-migration-auditor"
    DisplayName string      // human-readable label
    Kind        SkillKind   // workflow | knowledge | hybrid
    State       SkillState  // draft | published | archived
    Description string      // semantic trigger summary used by the router
    Triggers    TriggerSpec // regex / file-glob / always / exclusive predicates
    Version     string      // SemVer tag pointer onto an immutable publication
    Revision    int64       // monotonic published revision number

    // 2. Behavioral & structural contracts (lazy-loaded on match)
    OutputSchema  *JSONSchema     // optional structural contract on final deliverable
    RequiredTools []string        // allowlist of tools permitted while active
    Mode          ExecutionMode   // read_only | plan_first | autonomous | requires_human_approval
    MaxSteps      int             // step budget before checkpoint or escalation
    CleanupPolicy []CleanupAction // typed, idempotent cleanup operations (no arbitrary shell)
}
```

### Key architectural properties

- **Programmable procedural & declarative knowledge store.** `libra-skill` is not an agent framework, an MCP server, or a Markdown reader. It stores declarative knowledge (nodes, typed resources, relational collections) and optional workflows; the host agent owns reasoning and tool execution.
- **Progressive disclosure (context tiering).** A runtime holds hundreds of skills. Only lightweight routing metadata sits in `registry.json`. On activation, only the active node's instructions hydrate. References, scripts, assets, and relational collections hydrate on demand with explicit byte budgets.
- **Deterministic offloading.** Pair probabilistic LLM reasoning with explicitly trusted, deterministic helper scripts. The skill instructs the agent to execute a bundled helper and reason over structured output rather than parsing raw logs in-context.
- **Declarative authority contracts.** Activating a skill emits per-node policy contracts (`Mode`, `RequiredTools`, `MaxSteps`) for the host agent to honor — e.g., read-only during an audit, destructive writes unlocked only after verification passes. `libra-skill` enforces only its own CLI boundary (script trust, read-only script gating, SQL read-only guard, step-budget accounting, schema validation); it cannot police or intercept the host agent's own tool calls.
- **Dynamic skill loading & swapping.** Agents discover, load, query, and swap between skills dynamically through `libra-skill` using explicit `--session <id>` handles, allowing parallel agents and multi-skill workflows without stomping on shared state.

---

## 2. Non-goals

- **No LLM calls, no API keys, no provider config.** `libra-skill` is a deterministic DAG hydrator, knowledge store, and session-cursor tracker. The host agent owns the LLM, context window, and tool runner.
- **No vector / ANN.** Collections are metadata-only. No `VECTOR(n)` column, no embedding backend, no ANN index.
- **No daemon, no server, no pgwire.** The CLI is a short-lived process: open at most one skill DB concurrently, do work, close, exit.
- **No agent execution.** `libra-skill` does not reason or execute workflows on behalf of the host. It validates transitions, serves context, queries collections, and executes explicitly trusted helper scripts at the host's request.
- **No LLM-based authoring or NL-to-DAG inference.** Authoring commands (`node`, `edge`, `resource`, `commit`) and `ingest` are strictly deterministic.
- **No OS-level sandbox.** The restricted script runner provides path containment, declaration allowlisting, trust verification, env filtering, and process-group timeouts — not seccomp, Landlock, or containers.

---

## 3. Architecture

### 3.1 Runtime model — stateful context steward & knowledge store

`libra-skill` serves two complementary access patterns:

1. **Workflow execution** (`workflow` and `hybrid` skills): a step-cursor DAG state machine with progressive node hydration, schema-validated node results, and LSN-pinned sessions.
2. **Direct knowledge access** (`knowledge` and `hybrid` skills): sessionless queries against relational collections (`query`), typed resources (`resource get`), nodes (`context`), and lexical search (`search`).

```
host agent                       libra-skill                        skill store
    |                                |                                   |
    |-- libra-skill match --json --->| read registry.json (0 DB opens)   |
    |<- ranked candidates -----------|                                   |
    |                                |                                   |
    |-- libra-skill start db-audit ->| open db-audit.libravdb            |
    |<- session_id, pinned LSN, -----| resolve & pin dependencies        |
    |   entry node, tools, refs      |                                   |
    |                                |                                   |
    |-- libra-skill next --session s | lock session, validate result,    |
    |     --from n0 --result ... --->| check transition, advance cursor  |
    |<- node 1 payload --------------|                                   |
    |                                |                                   |
    |-- libra-skill script db-audit  | verify trust hash + path + mode,  |
    |     parse-log --session s ---->| run pinned script object          |
    |<- structured stdout + exit ----|                                   |
    |                                |                                   |
    |-- libra-skill verify --session | validate artifact vs OutputSchema |
    |     s --artifact report.json ->| record result (session stays open)|
    |<- ok / validation errors ------|                                   |
    |                                |                                   |
    |-- libra-skill finish --session | finalize session, run typed       |
    |     s ------------------------>| cleanup policy                    |
    |<- finished --------------------|                                   |
```

**Per-node emission contract.** `Mode`, `RequiredTools`, and `MaxSteps` are emitted per node as *declarative contracts for the host agent to honor*. `libra-skill` cannot inspect or block the host agent's own tool invocations; it enforces only its own CLI boundary — specifically script trust and `read_only` mode gating in `script`, read-only SQL validation in `query`, `MaxSteps` accounting in `next`, and schema validation in `next`/`verify`.

### 3.2 Host integration (`agentdocs` + optional shims)

Primary host integration follows the `../mneme` `internal/agentdocs` pattern:

- `libra-skill init` (and `libra-skill agentdocs sync`) injects or updates a clearly fenced, managed instruction block in `CLAUDE.md` and `AGENTS.md`.
- That block teaches host agents (Claude Code, Codex CLI, etc.) how to discover (`index`, `match`, `list`), load and swap (`start`, `next`, `context`, `query`, `resume`), and author skills via `libra-skill --json`.
- Because agents discover and swap skills dynamically via the CLI, hosts do not need dozens of static `SKILL.md` files loaded into context at startup.
- Optional per-skill static export remains available via `libra-skill shim --target claude|codex --skill <s> --out <dir>` for environments that specifically require a generated `SKILL.md` or `AGENTS.md` entry pointing at a single skill.

### 3.3 Storage layout

References to `flock` describe the Unix implementation. Windows uses equivalent shared or exclusive byte-range locks on lock files (§15).

```
~/.libra-skill/
  registry.json                 derived routing cache (published skills only)
  registry.lock                 flock(LOCK_EX) guarding registry.json RMW
  trust.json                    global script trust approvals (keyed by skill_id, script_name, sha256)
  trust.lock                    flock(LOCK_EX) guarding trust.json RMW
  sessions/
    <session-id>.json           durable session state (atomic temp + rename)
    <session-id>.lock           per-session flock(LOCK_EX) for safe concurrent mutations
  scratch/
    <session-id>/               per-session isolated working/scratch directory
  skills/
    <skill-name>/
      <skill-name>.libravdb     authoritative immutable published revisions, DAG, collections, history
      draft.json                pretty-printed staged draft state (zero DB writes until commit)
      draft.lock                flock(LOCK_EX) guarding draft mutations
      publish.lock              flock(LOCK_EX) serializing publication & crash recovery
      publish.journal.json      durable publication intent log for crash recovery
      objects/
        sha256/<prefix>/<hash>  immutable content-addressed resource byte store
      scripts/                  editable working copies of helper scripts
      references/               editable working copies of reference docs
      assets/                   editable working copies of templates & fixtures
```

Plus an optional project overlay:

```
<project>/.libra-skill/skills/<skill-name>/...
```

**Resolution order:** project overlay shadows the global root for a same-named skill. `reindex` and `status` scan both roots and flag directories present on disk but absent from the registry. Each skill directory is self-contained and portable.

### 3.4 Authoritative skill database (`<skill-name>.libravdb`)

Each skill's `.libravdb` stores only **published** immutable revisions (never unvalidated draft mutations). Collections are metadata-only (`libravdb.WithMetadataOnly()`).

| Collection | Purpose | Graph / Indexes |
| --- | --- | --- |
| `skill` | Single authoritative package record (`skill_id`, `db_id`, `name`, `kind`, `state`, `published_revision`, `published_lsn`, `version`, `description`, `triggers`, `mode`, `max_steps`, `output_schema`, `required_tools`, `cleanup_policy`, `content_hash`) | Metadata-only |
| `nodes` | Workflow & knowledge nodes (`id` is the collection record ID) | Native `WithGraph(g)` |
| `edges` | Versioned edge records (`id`, `kind`, `from`, `to`, `label`, `predicate`, `properties`) providing durable, reopen-safe `AS OF LSN` history for multigraph edges and edge property updates alongside the live native graph | Metadata-only, indexed by `from`, `to`, `kind` |
| `resources` | Typed resource manifests (`id`, `name`, `kind`, `description`, `media_type`, `size`, `sha256`, `tags`, `indexed`, `read_only`, `timeout_ms`) referencing `objects/sha256/...` | Metadata-only, indexed by `kind`, `name` |
| `resource_chunks` | Versioned searchable text chunks extracted at `commit` from `indexed: true` text/Markdown resources (`id`, `resource_id`, `resource_name`, `sha256`, `chunk_index`, `section`, `start_line`, `end_line`, `start_byte`, `end_byte`, `content`) | Metadata-only, indexed by `resource_id` |
| `dependencies` | Authoritative cross-skill relationships (`id`, `target_skill`, `target_skill_id`, `kind`, `version_constraint`, `input_schema`, `output_schema`) | Metadata-only |
| `publications` | Immutable publication ledger (`publication_id`, `revision`, `lsn`, `version`, `source_revision`, `message`, `content_hash`, `resource_manifest`, `created_at`) | Metadata-only |
| `tags` | Immutable SemVer tag pointers (`version` record ID -> `lsn`, `revision`, `publication_id`, `created_at`) | Metadata-only |
| `user_<name>` | User-defined relational knowledge collections declared by the package (§8) | Metadata-only + declared `WithIndexedFields` |

**`nodes` metadata schema (v1):**

```go
libravdb.MetadataSchema{
    "id":            libravdb.StringField, // stable node id (matches record ID)
    "kind":          libravdb.StringField, // step | knowledge | branch | checkpoint | subskill
    "title":         libravdb.StringField,
    "instructions":  libravdb.StringField, // canonical node text (body is legacy import alias only)
    "tools":         libravdb.JSONField,   // []string
    "scripts":       libravdb.JSONField,   // []string (declared resource IDs/names)
    "references":    libravdb.JSONField,   // []string (declared resource IDs/names)
    "assets":        libravdb.JSONField,   // []string (declared resource IDs/names)
    "fewshot":       libravdb.JSONField,   // []Example
    "input_schema":  libravdb.JSONField,   // optional JSON Schema
    "output_schema": libravdb.JSONField,   // optional JSON Schema
    "mode":          libravdb.StringField, // optional per-node ExecutionMode override
    "max_steps":     libravdb.IntField,    // optional per-node step cap
    "subskill_ref":  libravdb.StringField, // target dependency ID when kind == "subskill"
    "revision":      libravdb.IntField,    // publication revision when last changed
    "created_at":    libravdb.StringField,
    "updated_at":    libravdb.StringField,
}
```

Runtime node execution status is **never** stored on `nodes`; it belongs exclusively to session records (§9).

### 3.5 Edge kinds & two graph projections

Edge kinds are fixed and registered at process startup via `libravdb.RegisterEdgeKindWithDirection(name, kind, false)` before opening any database. This guarantees global consistency across `libravdb.EdgeKindRegistry` (`internal/graph/kindset.go`) so runtime registry conflicts are unreachable.

The graph is interpreted as **two logical projections**. Only control-flow edges advance a session cursor:

| Kind | Number | Projection | Direction | Meaning | Advances cursor? |
| --- | --- | --- | --- | --- | --- |
| `next` | 1 | Control-flow | directed | Unconditional transition | Yes |
| `branch` | 2 | Control-flow | directed | Conditional transition; `label` and optional `predicate` stored in edge properties | Yes |
| `on_failure` | 3 | Control-flow | directed | Error recovery transition | Yes |
| `reference` | 4 | Knowledge/Resource | directed | Attach knowledge node or reference | No |
| `uses_script` | 5 | Knowledge/Resource | directed | Bind declared helper script | No |
| `uses_asset` | 6 | Knowledge/Resource | directed | Bind template or fixture | No |
| `requires` | 7 | Knowledge/Resource | directed | Prerequisite knowledge | No |
| `related_to` | 8 | Knowledge/Resource | directed | Knowledge association | No |

`subskill` and `checkpoint` are node kinds, not edge kinds. Control-flow edges (`next`, `branch`, `on_failure`) must form an acyclic subgraph; knowledge/resource edges may be cyclic.

### 3.6 One concurrently open skill database per process

**Invariant:** a single `libra-skill` invocation opens **at most one** skill `.libravdb` concurrently.

- `index`, `list`, `match`, `status` (default), and `sessions` open **zero** skill databases.
- `reindex` and dependency resolution open skill databases **sequentially**, closing each before opening the next.
- Cross-skill invocation (`invokes`) uses linked parent/child sessions executed in separate CLI calls rather than holding two DBs open simultaneously.

---

## 4. The registry

`~/.libra-skill/registry.json` is a **derived cache** of **published** skills only. Drafts never appear in the registry. It is safe to delete and rebuild at any time via `libra-skill reindex`.

```json
{
  "version": 1,
  "updated_at": "2026-11-27T10:00:00Z",
  "skills": {
    "db-migration-auditor": {
      "skill_id": "01JQ8X...",
      "db_id": "01JQ8Y...",
      "name": "db-migration-auditor",
      "display_name": "DB Migration Auditor",
      "kind": "hybrid",
      "path": "/home/example/.libra-skill/skills/db-migration-auditor",
      "version": "1.4.0",
      "published_revision": 4,
      "published_lsn": 4821,
      "description": "Audits PostgreSQL migrations for lock contention and unsafe DDL.",
      "triggers": {
        "regex": ["(?i)audit.*migration"],
        "glob": ["**/migrations/**"],
        "always": false,
        "exclusive": false
      },
      "mode": "read_only",
      "max_steps": 40,
      "dependencies": [
        {"target": "postgres-locks", "kind": "depends_on", "constraint": "^1.0.0"}
      ],
      "content_hash": "sha256:9f2b...",
      "published_at": "2026-11-27T10:00:00Z"
    }
  },
  "projects": {
    "/path/to/project/.libra-skill/skills": {
      "local-skill": { "...": "project-scoped overlay entry" }
    }
  }
}
```

- **Project overlay scoping:** Global published skills live under `skills`. Project overlay skills live under `projects[<overlay-skills-dir>]` so a project skill never leaks into other projects; readers (`list`, `index`, `match`, `status`) merge `skills` with the caller's own `projects[<overlay-skills-dir>]`, with the project entry shadowing any same-named global skill. `reindex` updates `skills` and only the caller's project section (removing that section if empty) without touching other projects.
- **Authority:** Each skill's `.libravdb` is authoritative for metadata, dependencies, kind, and DAG. `registry.json` mirrors published routing fields for zero-DB-open discovery.
- **Concurrency:** `registry.lock` (`flock(LOCK_EX)`) guards all read-modify-write cycles (including content-based compare-and-set over both `skills` and `projects`); writes go to a temp file in the same directory, `fsync`, and `rename()` atomically into place.
- **Drift & integrity:** `status` performs a cheap filesystem + registry check (missing dirs, unregistered dirs, pending publication journals). Full content-hash verification runs only on `status --integrity` or `verify-integrity`.

---

## 5. Drafts, publication, and crash recovery

### 5.1 Draft staging (`draft.json`)

Every authoring mutation (`create`, `update`, `node`, `edge`, `resource`, `collection`) edits `<skill-dir>/draft.json` under `<skill-dir>/draft.lock` (`flock(LOCK_EX)`), written via atomic temp-file + `rename()`. `draft.json` carries a monotonic `draft_rev` counter incremented on every mutation.

- **Why separate staging:** Abandoned or incomplete draft edits never pollute `.libravdb`'s temporal LSN history, and active sessions or routing commands never observe unpublished draft changes.
- **Human-readable & inspectable:** `draft.json` is pretty-printed JSON. Humans authoring in an editor can also use `ingest` / `export` with `skill.yaml` or `agent-skill` (`SKILL.md` + resource folders).
- **Non-upsert semantics:** `add` operations (`node add`, `edge add`, `resource add`, `collection add`) fail with conflict (`4`) if the entity ID already exists. `update` fails with notfound (`3`) if it does not exist.

### 5.2 Recoverable publication protocol (`commit`)

Publication spans three durable stores (object store, `.libravdb`, `registry.json`) and cannot be a single OS atomic operation.

**Lock hierarchy (strictly ordered, deadlock-free):** `publish.lock` -> `draft.lock` -> `registry.lock`.

`commit` acquires `publish.lock` and then `draft.lock`, holding both across the publication so that no concurrent draft edit or working-file mutation can race validation, resource hashing, DB commit, or `base_revision` update. Concurrent authoring commands wait for `draft.lock` (or exit `7` unreachable on lock timeout) and then apply cleanly on top of the newly published `base_revision`.

1. **Snapshot, validate & check base:** Read `draft.json` (recording `draft_rev`) into an immutable in-memory snapshot. Validate the snapshot (§7.3) and verify `--base <revision>` matches the skill's current `published_revision` (else exit `4` conflict). Generate a unique `publication_id`.
2. **Stage immutable objects & search chunks:** Hash and write all referenced resource bytes into `objects/sha256/<prefix>/<hash>` (write-temp, `fsync`, `rename`, `fsync` dir). For every `indexed: true` text/Markdown resource, deterministically extract its section/window chunks (§6) from those exact bytes.
3. **Write publication journal:** Persist `publish.journal.json` with `{publication_id, expected_base, target_revision, version, resource_manifest, state: "objects_staged"}` and `fsync`.
4. **Commit to `.libravdb`:** Open `.libravdb`, execute a single `EpochTx` that writes `skill`, `nodes`, graph edges (with JSON properties), `resources`, `resource_chunks`, `dependencies`, `user_*` collections, `publications` (keyed by `publication_id`), and optional `tags`. Call `EpochTx.Commit(ctx)` and immediately capture `commitLSN, _ := db.LatestCommitLSN(ctx)` (exact while `publish.lock` serializes all DB commits). Update `publish.journal.json` to `state: "db_committed", lsn: commitLSN` and `fsync`.
5. **Update registry (CAS):** Acquire `registry.lock`, verify the registry entry's `published_revision` matches `expected_base` (or absent for revision 1), then atomically write the updated `registry.json` and release `registry.lock`.
6. **Finalize:** Update `draft.json`'s `base_revision` to `target_revision`, remove `publish.journal.json`, and release `draft.lock` then `publish.lock`.

**Crash recovery (closing the DB-commit window):** On startup of any mutating command, `status`, or `reindex`, if `publish.journal.json` exists, acquire `publish.lock` and reconcile:
- If `state == "objects_staged"`: **do not discard blindly** — open `.libravdb` and check whether `publications[publication_id]` already exists:
  - **Exists:** the `EpochTx.Commit` succeeded just before the crash. Resolve `commitLSN` via `db.LatestCommitLSN(ctx)` (valid because `publish.lock` prevents any subsequent DB commit before recovery runs), persist `state: "db_committed", lsn: commitLSN`, complete step 5 (registry CAS update), and remove the journal.
  - **Does not exist:** the DB commit never became durable. Discard `publish.journal.json` safely and leave the prior published revision intact.
- If `state == "db_committed"`: complete step 5 (registry CAS update idempotently) and remove `publish.journal.json`.
- Unreferenced objects in `objects/sha256/` are garbage-collected only by an explicit `gc` pass after verifying no retained publication manifest references them.

### 5.3 Versioning, tags, and rollback

- **SemVer tags are immutable.** `tag <skill> <semver>` binds `<semver>` to a durable publication LSN; re-tagging an existing SemVer fails with conflict (`4`).
- **Rollback never rewrites history or repoints tags.** `rollback <skill> <revision|semver>` loads the historical state at that revision's LSN, stages it, and publishes a **new** immutable revision whose `publications` record cites `source_revision`.
- **No automatic temporal pruning.** `libraVDB` is opened with default retention (`0` = keep full history) so historical `--as-of` reads and `export --revision` always succeed.

---

## 6. Immutable resources & typed resource API

Scripts, references, and assets are typed resources (`kind: script | reference | asset`) with stable `id`, `name`, `description`, `media_type`, `size`, `tags`, `sha256`, and optional `indexed: bool` (opt-in for lexical search) and `read_only: bool` (advisory flag for scripts).

- Editable working files may live under `scripts/`, `references/`, and `assets/`, but `commit` copies their exact bytes into `objects/sha256/<prefix>/<hash>`.
- Historical database manifests reference object hashes, never mutable working paths. Sessions resolve resource hashes from their pinned publication LSN and always read those exact bytes even after newer publications.
- **Hydration modes** (`resource get` and `context`):
  - `metadata` (default — returns descriptor only, no bytes)
  - `path` (returns immutable object path)
  - `content` (returns content up to `--max-bytes`)
  - `range` (`--lines start:end` or `--bytes start:end`, bounded by `--max-bytes`)
  - `section` (`--section <heading>` for Markdown/document sections, bounded by `--max-bytes`)
- `resource` commands operate without a workflow session. Mutations edit `draft.json` and become visible to routing/sessions only upon `commit`.
- **Resource search storage contract (`resource_chunks`):** Immutable raw bytes remain in `objects/sha256/<prefix>/<hash>`, while searchable text for `indexed: true` text/Markdown resources (`text/*`, `application/json`, `application/yaml`) is deterministically chunked at `commit` and stored in the `resource_chunks` collection inside `.libravdb`:
  - **Chunking:** Markdown files split on heading boundaries (recording canonical `section` path, `start_line`, `end_line`, `start_byte`, `end_byte`, capped at 4 KiB per chunk with deterministic sub-splits for oversized sections); non-Markdown text splits on fixed line/byte windows.
  - **Versioning:** Because `resource_chunks` is committed in the same `EpochTx` as `resources` and `nodes`, it is automatically versioned per publication LSN. `search` and `context --query` query `resource_chunks` at the resolved or session-pinned `AS OF LSN <lsn>`, never reading mutable working files.
  - **Result mapping:** Every resource search hit returns `resource_id`, `resource_name`, `sha256`, `section`, `start_line`, `end_line`, `snippet`, and `score`, which map directly to `resource get --section <section>` or `--lines <start:end>`.

---

## 7. The DAG model & validation

### 7.1 Node kinds

| Kind | Purpose |
| --- | --- |
| `step` | Unit of procedural work with instructions, contracts, and optional input/output schemas. |
| `knowledge` | Declarative knowledge unit; directly retrievable via `context` or `search` without a session. |
| `branch` | Conditional fork; outgoing `branch` edges carry unique `label`s and optional predicates. |
| `checkpoint` | Step-budget checkpoint or human-escalation gate. |
| `subskill` | Delegates to a declared `invokes` dependency; creates a linked child session. |
| `fork` | Parallel fan-out node; completing it activates all outgoing `next` targets concurrently in `session.active_nodes`. |
| `join` | Parallel synchronization barrier; waits until all incoming control-flow predecessors have completed before activating. |

### 7.2 Traversal, branching, parallel fan-out/join, and terminal nodes

- `next` advances an active cursor in `session.active_nodes` along `next` or `branch` edges (or `on_failure` on `--status fail`).
- Branch selection may be **agent-selected** (`--branch <label>`) or **predicate-evaluated** over the submitted structured node result using a bounded predicate set: `eq`, `ne`, `gt`, `gte`, `lt`, `lte`, `in`, `exists`. Arbitrary expression languages are out of scope.
- For non-`fork` nodes, each cursor chooses exactly one successor. Ambiguous transitions (multiple eligible outgoing edges with no `--branch` or matching predicate) return conflict (`4`) and leave cursors, results, and revision unchanged.
- **Parallel fan-out (`fork`) and barrier synchronization (`join`):**
  - Completing a `fork` node activates **all** outgoing `next` targets concurrently in `session.active_nodes` (and hydrates all newly activated nodes and their combined bound resource descriptors).
  - Advancing a branch into a `join` node records its arrival in `session.join_arrivals[join_id]`. While other incoming predecessors have not yet arrived, `next` returns `waiting_for_join: <join_id>` with the remaining `active_nodes` (or transitions to `failed` if no runnable nodes remain). Once all incoming predecessors have arrived, the `join` node activates in `active_nodes`.
- **Terminal nodes:** A workflow node with zero outgoing `next` and `branch` edges is terminal. Submitting its result via `next --from <terminal_node_id>` validates and records the node result and removes it from `active_nodes`. Once `active_nodes` is empty, `current_node` is cleared and the session transitions to `ready_to_finish` (§9.3).

### 7.3 Validation rules (enforced at `validate`, `commit`, and `ingest`)

1. Package identity (`name`, `kind`, `description`) is valid; `MaxSteps > 0` for workflow/hybrid skills.
2. Every node ID, resource ID, and collection name is unique within the skill.
3. Every edge's `from` and `to` resolve to existing nodes; edge kind is one of the 8 fixed kinds.
4. Every `branch` edge has a non-empty `label`, unique per source node; any branch predicate uses only allowed operators.
5. **Workflow-bearing skills (`workflow`, `hybrid`) only:**
   - Exactly one entry node (designated `entry_node` or unique node with zero incoming control-flow edges).
   - Control-flow subgraph (`next`, `branch`, `on_failure`) is strictly acyclic (knowledge/resource cycles are allowed).
   - Every control-flow node is reachable from the entry node (unless `--allow-unreachable` is explicitly passed).
   - Every `fork` node has at least two distinct outgoing `next` edges and no outgoing `branch` edges; every `join` node has at least two distinct incoming control-flow predecessors that are unconditionally reachable (via `next` paths) from distinct legs of a common `fork` node so mutually exclusive branches cannot deadlock the barrier.
6. **Knowledge-only skills (`knowledge`):** require no entry node, terminal node, or control-flow edges.
7. Every `subskill` node references a declared `invokes` dependency; cross-skill dependency graph has no cycles (explicit cycle path reported on failure).
8. Every script/reference/asset referenced by a node is declared in `resources` and its source file/object exists.
9. Every declared `input_schema`, `output_schema`, and relational collection schema is valid; record-to-node references resolve to existing node IDs.

Validation failures exit `6` (config) with the specific rule and entity ID.

### 7.4 Interchange formats (`ingest` / `export`)

- **`skill-yaml` (`skill.yaml`):** Canonical lossless YAML representation (`version: 1` required) of package metadata, nodes, edges, resources, dependencies, and relational collections. `export` emits sorted IDs/edges for deterministic diffs and supports `--revision <rev|semver>` to reconstruct any historical version, embedding each pinned resource's immutable bytes as `content_base64` (verified against `sha256` on `ingest`).
- **`agent-skill` (`SKILL.md` + `scripts/` + `references/` + `assets/`):** Deterministic import mapping YAML frontmatter to routing metadata, preserving the Markdown body as an initial instruction node, and registering companion files (verified to reside strictly inside the source directory) as typed resources. Does not infer a DAG from prose. Both formats run §7.3 validation before staging or writing `draft.json`.

---

### 7.5 Git snapshot hub

The optional `hub` transport uses a dedicated repository on branch `main`. `hub init <url>` validates an empty repository or a version-1 hub and records its GitHub HTTPS/SSH URL or absolute local path in `<root>/hub.json`. Git handles authentication. Public and private hubs use the same format. The version-1 configuration contains a `hubs` map from local names to Git URLs. Read a legacy JSON string as the URL named `default`. Save changes atomically with owner-only permissions. Operations without an explicit repository use the applicable skill binding or `default`. Hub discovery, download and update accept `--from <name|url>` for one invocation. Push accepts only `--to <name>` and rejects `--from`. Hub operations target the selected storage root's skills, independent of project overlays. Local commands require no remote access.

- `hub init <url>` sets or replaces only `default`. `hub add <name> <url>` validates a repository before saving the name. Names are case sensitive, begin with an ASCII letter or digit, and may also contain dots, underscores and hyphens. Reject duplicate names (4) and the reserved name `default` (2). `hub list` returns sorted local `hubs` entries with `name`, `url` and `default`. `hub remove <name>` forgets only that mapping. Both work offline. Removal never promotes another hub or deletes skills or repositories. Unknown names return 3 and a missing implicit default returns 6.
- `hub push <skill>|--all [--source-root <parent>] [--history]` captures each selected installation with a published database. A single push accepts `--version` as an assertion on the current snapshot. An untagged publication uses `r<revision>`. With a source parent, bulk selection is restricted to skill directories under that parent. The corresponding source tree is included under the reserved `hub-source/` directory, replacing any staged copy. Publisher receipts in `<root>/hub-published/` associate the installed file digest with its augmented snapshot. They exclude external authoring files from local status comparisons.
- Capture the database bytes, IDs, LSNs, tags, publication records, historical objects, draft and working files. Preserve file contents, permission bits and empty directories. Exclude top-level draft and publication locks. Reject a pending publication journal, symlinks, special files, nested Git metadata and files at least 100 MiB. Global session state, scratch, trust, registry and credentials are outside the snapshot. A restored draft stays separate from published state.
- The root README links to `skills/<name>/README.md`. `index.json` maps names to versioned manifests also written as `skills/<name>/manifest.json`. Each `versions/r<N>/` snapshot contains `installed/`, `files.json` and canonical `skill.yaml`. The release SHA-256 covers the JSON file inventory including relative paths, permission modes and file SHA-256 digests. `--history` also exports YAML for prior revisions without inventing missing historical file trees. Identical pushes are idempotent. A revision or version cannot be rebound to different snapshot bytes. A successor must preserve the existing skill and database identity, publications and tags. Push one ordinary Git commit for the batch, never force.
- `hub skills` (also `hub list --from <name|url>`), `search <query>`, `info <skill>`, `versions <skill>` and `status` expose remote inventory, case-insensitive name/description search, metadata, captured releases and installation comparisons. `hub download <skill>|--all` installs the latest capture by default. A single download may select a captured version or numeric revision with `--version`. `hub update <skill>|--all [--dry-run]` targets installed skills. Both operations support `--with-deps` for dependency-first traversal with version checks. Dry runs report comparisons without installing.
- Installation verifies paths, inventory, file hashes, database identity, published content hash and referenced objects in a temporary directory before replacing a skill. Rebuild its registry entry from the database with the destination path. Restore the previous directory on registry failure. A matching snapshot is a no-op. Refuse downgrades, unrecognized local files, edits and divergent publications. Bulk installation proceeds per skill and stops at the first error. No downloaded script is run or newly trusted.
- Participating CLI processes use a shared storage-directory lock for ordinary access and an exclusive lock during hub commands. Contention returns unreachable (7). Repository conflicts return conflict (4), malformed inventories or checksums return config (6), unsafe paths return refused (5), and unknown snapshots return not found (3). Git availability and access errors return unreachable (7). The remote must be trusted. Hashes provide integrity within the selected Git tree, without authenticating its author.

### 7.6 Repository bindings, Git history and private integration tests

- A fresh root has no hubs. Successful pushes bind publication to the selected repository. A download records a read origin without newly enabling publication. `hub track <skill>|--all [--to <name>] [--source-root <parent>]` enables publishing for exact installed matches. `hub tracking <skill>` inspects the local record. `hub untrack <skill>` forgets it. Store repository name and URL, immutable skill/database IDs, optional absolute source root, publication flag and optional Git pin under `<root>/hub-tracking/<skill>.json`. Never include these records in skill snapshots.
- Single-skill updates use the recorded origin. Bulk updates group installations by origin. An explicit `--from` selects one repository. Single-skill pushes follow saved publishing bindings unless explicitly overridden with `--to`. Refuse stale or retargeted repository aliases and cross-hub bulk pushes. Automatic publication is limited to a matching tracked global installation after successful `commit --version`. Skip it for overlays, unversioned commits and `--no-push`. Include hub results alongside the existing commit data on success. On transport failure report the local publication and failed push with the applicable error code. Retry through `hub push`, never by replaying a local commit.
- `hub log <skill>` lists Git commits changing the skill manifest. `hub rollback <skill> <hash>` and `hub pin <skill> <hash>` resolve unique hexadecimal prefixes of at least seven digits reachable from main. Match the historical release digest and publication lineage against the retained snapshots before installation. Reject dirty or unknown installations and any rollback that would invalidate a stored session or dependency pin. Keep the displaced directory as a local backup. These are installation operations distinct from §5.3 publication rollback. A pin records the full Git hash, suppresses updates, and blocks commit, local rollback, untracking and pushes. `hub unpin` removes the pin without installing another version.
- `hub push-tests --to <name>` explicitly publishes a separate `private-tests/` inventory and test workspace containing the checkout's `.private-tests/` and matching skill authoring trees. Only `hub download --all --with-tests` restores those trees to the working directory. Verify the inventory, reject unsafe entries and refuse conflicting files. Never execute downloaded tests or include the bundle in ordinary pushes. Repository visibility and test trust remain user responsibilities.

---

## 8. Relational knowledge collections & `query`

A skill package may declare user-defined relational collections in its schema, stored as metadata-only `user_<name>` collections in `.libravdb`:

```yaml
collections:
  lock_rules:
    schema:
      operation:    {type: string, indexed: true}
      lock_type:    {type: string}
      blocks_reads: {type: boolean, indexed: true}
      risk:         {type: string, indexed: true}
    records:
      - id: drop-table
        operation: "DROP TABLE"
        lock_type: "ACCESS EXCLUSIVE"
        blocks_reads: true
        risk: critical
```

Collection schemas and records participate in validation, `commit`, `AS OF LSN` temporal history, `export`, content hashing, and session pinning.

**`libra-skill query <skill>`** supports two modes, both usable without a workflow session (or pinned to a session/version via `--session <id>` / `--as-of <semver|lsn>`):

1. **Structured filter:** `--collection <name> [--where <json>] [--limit N] [--max-bytes N]` — reads via `ListVisibleAtLSN` / `GetAtLSN` at the resolved published or pinned LSN.
2. **Bounded read-only SQL:** `--sql "<SELECT ...>" [--limit N] [--max-bytes N]` — validated and rewritten by a dedicated read-only SQL guard before reaching `libraVDB`:
   - **Statement parsing:** Lexed and parsed (using `../lexer` + a strict single-statement validator). Multi-statement inputs (`;`), empty statements, and non-`SELECT` root forms are rejected with exit `5` (refused). Only a single `SELECT` (optionally preceded by non-mutating `WITH` CTEs) is permitted.
   - **Collection identifier allowlist & unified Cypher graph joins:** Every table reference in `FROM` and `JOIN` clauses is extracted and checked against `nodes` (for read-only graph + SQL queries using `JOIN MATCH (...)` / `WHERE MATCH (...)`) and the skill's declared user collections (`<name>` -> `user_<name>`). Internal metadata collections (`skill`, `edges`, `resources`, `resource_chunks`, `dependencies`, `publications`, `tags`) and undeclared tables are rejected (`5` refused / `3` notfound).
   - **Mandatory LSN rewriting:** Caller-supplied `AS OF` clauses are rejected (`5` refused — callers must use `--session` or `--as-of`). The guard rewrites every allowlisted table reference (preserving aliases) to `<table [alias]> AS OF LSN <resolved_lsn>` (verified supported by `libraVDB` unified SQL + Cypher + Temporal).
   - **Disallowed clauses & functions:** Rejects all DDL/DML (`INSERT`, `UPDATE`, `DELETE`, `UPSERT`, `CREATE`, `DROP`, `ALTER`, `TRUNCATE`, `ATTACH`, `DETACH`, `PRAGMA`, `COPY`, `INTO`, `VACUUM`, `BEGIN`, `COMMIT`, `ROLLBACK`), Cypher write clauses (`MERGE`, `SET`, `REMOVE`), and any function outside an explicit allowlist of safe scalar, aggregate, JSON, and FTS functions (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`, `LOWER`, `UPPER`, `LENGTH`, `COALESCE`, `NULLIF`, `SUBSTR`, `TRIM`, `JSON_EXTRACT`, `to_tsvector`, `plainto_tsquery`, `websearch_to_tsquery`, `phraseto_tsquery`, `ts_rank`, `FTS_RANK`).
   - **Execution bounds:** Enforces row limit (`--limit`, default 100, hard max 1000), serialized JSON output cap (`--max-bytes`, default 256 KiB), and a 5-second query context timeout.

---

## 9. Sessions & workflow protocol

### 9.1 Storage, locking, and concurrency

- Stored at `~/.libra-skill/sessions/<session-id>.json` with a dedicated per-session lock `~/.libra-skill/sessions/<session-id>.lock` (`flock(LOCK_EX)`).
- Every session mutation acquires the per-session lock, checks expected `revision` (and `--from <node_id>` for `next`), applies the transition, increments `revision`, and writes atomically via temp file + `rename()`.
- **Request-ID idempotency:** Callers may pass `--request-id <id>`. The session stores recent `(request_id -> response)` entries; replaying the same request ID returns the original committed result without double-advancing.
- **Explicit `--session <id>` required:** No implicit global "current session" pointer. Parallel agents never collide; swapping skills simply means calling `start`/`query` on another skill and `resume <session-id>` on the first.

### 9.2 Session record & pinning

```json
{
  "session_id": "01JQ8X...",
  "skill_id": "01JQ8A...",
  "db_id": "01JQ8B...",
  "skill_name": "db-migration-auditor",
  "published_revision": 4,
  "version": "1.4.0",
  "pinned_lsn": 4821,
  "pinned_dependencies": {
    "postgres-locks": {"skill_id": "...", "db_id": "...", "revision": 2, "lsn": 1104}
  },
  "parent_session_id": "",
  "child_session_ids": [],
  "revision": 3,
  "current_node": "scan",
  "active_nodes": ["scan"],
  "join_arrivals": {},
  "status": "active",
  "mode": "read_only",
  "step_count": 1,
  "visited": ["scan"],
  "completed_nodes": [],
  "node_results": {},
  "branch_history": [],
  "script_runs": [],
  "verifications": [],
  "started_at": "2026-11-27T10:00:00Z",
  "updated_at": "2026-11-27T10:03:00Z",
  "cleanup_state": "pending"
}
```

- **Identity & LSN pinning:** `start` pins `skill_id`, `db_id`, `published_revision`, `pinned_lsn`, and resolved dependencies. All reads within the session use `GetAtLSN`, `ListVisibleAtLSN`, `NeighborsAtLSNWithProperties`, and `AS OF LSN`.
- **Delete & recreate detection:** If a skill is deleted and recreated with the same name, its `skill_id`/`db_id` changes; any session referencing the old identity fails with conflict (`4`) rather than reading the recreated skill.
- **No auto-expiry of active sessions:** Active sessions are never TTL-pruned. `sessions prune [--older-than <dur>]` deletes only terminal (`finished`, `aborted`) or explicitly `abandoned` sessions.

### 9.3 Node execution, failure, verification, and finalization

1. **Hydrate:** `start` / `next` / `context` / `resume` return the active node(s)' instructions, schemas, tools, and combined bound resource descriptors.
2. **Submit & advance (including parallel fan-out/join and terminal nodes):** `next <skill> --session <id> --from <node_id> [--result <json|@path>] [--branch <label>] [--status ok|fail] [--request-id <id>]` verifies `node_id` is in `active_nodes`, validates `--result` against the node's `output_schema`, checks `MaxSteps`, and atomically updates the session:
   - **Standard non-terminal node:** resolves the single eligible outgoing transition, appends `node_id` to `completed_nodes`, stores `node_results[node_id]`, and replaces `node_id` in `active_nodes` with the successor (keeping `current_node` synced to the first active node).
   - **`fork` node:** removes `node_id` from `active_nodes` and activates all outgoing `next` targets concurrently in `active_nodes`, returning all newly activated nodes and their combined bound resource descriptors.
   - **Transition into a `join` node:** removes `node_id` from `active_nodes` and records arrival in `join_arrivals[join_id]`. Until all incoming predecessors arrive, returns `waiting_for_join: <join_id>` (or marks the session `failed` if `active_nodes` becomes empty); once all arrive, activates `join_id` in `active_nodes`.
   - **Terminal node (zero outgoing `next`/`branch` edges):** validates and stores `node_results[node_id]`, appends `node_id` to `completed_nodes`, and removes `node_id` from `active_nodes`. When `active_nodes` becomes empty, clears `current_node: ""` and transitions `status` from `active` to `ready_to_finish` (returning `terminal: true, status: "ready_to_finish"`). Calling `next` on a `ready_to_finish` session exits `4` (conflict).
   - Invalid results, non-active `--from` nodes, or invalid/ambiguous branches leave cursors, results, and session revision untouched.
3. **Failure handling (`--status fail`):** If the current node has an eligible `on_failure` edge, advance along it. Otherwise transition status to `failed` — the session remains inspectable and resumable for diagnosis/recovery, and **does not** automatically run cleanup.
4. **Verification (`verify`):** Validates `--artifact <path>` against the skill's package-level `OutputSchema`. Supported JSON Schema keywords include `minItems`, `minLength` (Unicode code points), `pattern` (Go regular expressions), `const`, `not`, `allOf`, `anyOf`, and `if`/`then`/`else`. With `additionalProperties: false`, object keys must be declared in the same schema object's `properties`. Optional `x-session-checks` rules reconcile the verdict with saved node results and runs. For skills opting into `x-evidence-bindings`, the artifact must equal the terminal report and match the intake mode. Every claimed pass binds the script and target to a planned JSON input or explicitly projected input fields. Verification uses the latest exact matching run's exit and top-level result. A sound artifact requires a passing receipt for each planned check. A binding with `require_report: true` also requires a passing receipt at other verdicts when its check is planned. A binding with `require_report_entry: true` requires exactly one entry for each planned script and target at every verdict. A failed or unresolved entry may use `passed: false`. A passing entry still requires a matching receipt. Field bindings marked `optional` skip an absent saved field. Present empty strings and JSON nulls are matched as values.
   - Optional `x-evidence-bindings.checks` reconcile the report and saved node results after recorded proof checks pass. Each check has an `id` and optional `when` and `require` predicate arrays. All predicates in each array must hold. Paths start with `report` or `nodes.<node-id>`. The `match` array compares `field` with `node_field` by canonical JSON, with `optional: true` allowing both fields to be absent. A `current_file` check reads the absolute regular file at `path_field` and compares the SHA-256 of its bytes with `digest_field`. Reads are limited to 1 MiB per file. Active file checks also run during ordinary `finish`.
   - A check's optional `current_files` reads a bounded list from `list_field` and applies the same checks to the `path_field` and `digest_field` inside each entry. The list must contain 1 to 4,096 entries. If the configured `directory_field` is true in an entry, its digest hashes the canonical JSON array of sorted non-directory `.go` filenames at that absolute directory path. These checks run at verification and ordinary finalization.
   - If the configured `tree_field` is true in a `current_files` entry, its digest instead hashes the canonical JSON array of slash-separated relative `.go` paths under the absolute directory, in lexical directory-walk order. The walk skips subdirectories named `vendor` or `testdata` or beginning with `.` or `_`, and does not follow symlinked directories.
   - A binding's optional `match_report_outcome_digest` compares a field of the passing `formal_checks` entry (`report_field`) with a top-level object in the exact recorded script result (`field`). The runner retains the object's canonical JSON SHA-256 with the script receipt. Verification requires the report object and matching receipt digest, including when the raw stdout preview has been truncated.
   - A binding's positive `max_input_bytes` optionally caps session-bound input before execution or snapshotting. If several bindings for a script declare caps, the smallest applies. Exceeding the cap exits `8` (`indeterminate`) before a run starts.
   - The runner records input digests and a top-level outcome before truncating diagnostic logs. Records of unfinished executions block verification. The command records the verification outcome (`pass` | `fail`, artifact hash, timestamp, errors) in `session.verifications`. `verify` leaves the session open without running cleanup, and a failed verification leaves the session recoverable.
5. **Context recovery (`resume <session> [--max-bytes N]`):** Reconstructs a bounded recovery payload (identity/version, status, `current_node`, full `active_nodes` frontier when parallel branches are active, completed nodes, results, verifications, remaining budget, current instructions, and combined bound resources across active nodes) with no dependency on prior LLM conversation history.
6. **Finalization (`finish` / `abort`):**
   - `finish --session <id> [--force]` requires `status == "ready_to_finish"` (i.e., the workflow reached and completed a terminal node) AND, if the skill declares a package-level `OutputSchema`, at least one passing `verify` record. Calling `finish` while `active` or without required verification fails with conflict (`4`) unless `--force` is passed (which records `forced_finish: true` in the session audit trail). For skills opting into bound evidence, the latest verification must pass against the current script-run count and the artifact bytes must still match its verified hash. On success, `finish` transitions status to `finished` and runs the typed `CleanupPolicy`.
   - `abort --session <id>` explicitly terminates a session from any non-terminal status (`active`, `failed`, `ready_to_finish`), transitions status to `aborted`, and runs the typed `CleanupPolicy`.
   - Cleanup actions (e.g., `remove_session_scratch`, `release_session_resource`) must be idempotent; if an external side effect is uncertain after crash, record `cleanup_state: "indeterminate"` rather than claiming success.

---

## 10. Routing & `match` semantics

Three-tier progressive routing with zero skill DB opens:

```
Tier 1  deterministic   regex / glob / always / exclusive   exact hits, highest precision
Tier 2  lexical (Go)    token + stem + IDF over description  ranked top-k over registry.json
Tier 3  semantic        bounded top-k JSON -> host LLM       host selects & calls start/query
```

`libra-skill match [--intent <text>] [--file <path>] [--kind <k>] [--limit N] [--json]`:

1. Load `registry.json` (published skills only; zero DB opens) and apply `--kind` (`workflow | knowledge | hybrid`) filter if supplied.
2. **Always-on pool:** Collect skills with `triggers.always == true` (`reason: "always"`).
3. **Tier 1 (`--file` triggers):** If `--file` is supplied, evaluate `glob` and `regex` triggers across the `--kind`-filtered registry (`reason: "glob"` or `"regex"`). If any matched skill (including an `always` skill) has `exclusive: true`, suppress non-exclusive skills of the same `kind`.
4. **Tier 2 (`--intent` lexical ranking):**
   - **Intent-only (no `--file`):** Score **all** published skills in the `--kind`-filtered registry (excluding any suppressed by an `always` + `exclusive` skill) using English stemming + token overlap + IDF over cached `description` and `triggers`. Keep skills with `score > 0`, ranked descending, up to `--limit` (default 10), merged with `always` skills.
   - **Combined (`--file` + `--intent`):** Rank Tier-1 `--file` matches first (using lexical score for tie-breaking). If fewer than `--limit` Tier-1 matches exist and no `exclusive` suppression applies, backfill remaining slots up to `--limit` from the rest of the `--kind`-filtered registry by lexical score (`score > 0`, `reason: "lexical"`).
   - **Neither `--file` nor `--intent`:** Return `always` skills only (use `list` or `index` for the full catalog).
5. Return `id`, `skill_id`, `name`, `kind`, `description`, `version`, `triggers`, `score`, `reason` (`always` | `regex` | `glob` | `lexical`). Exit `0` even with zero matches.

Inside a single open skill DB, `search <query> --skill <s>` and `context --query <text>` run two-stage lexical retrieval over `nodes` (`title` and `instructions`), versioned `resource_chunks` (§6), and user-defined collections (§8) at the resolved or session-pinned LSN:

- **Pass 1 (strict):** `libraVDB` FTS (`to_tsvector`, `websearch_to_tsquery`, `ts_rank`) plus strict multi-term matching over node titles and user collection rows.
- **Pass 2 (relaxed `OR` fallback):** when Pass 1 yields zero hits, punctuation and code symbols (such as `@` or `-`) are tokenized, stopwords are dropped, and the query is retried as a ranked `OR` search so multi-topic and identifier queries degrade gracefully instead of returning empty results.
- `search` returns compact snippets; `context --query` hydrates full matched content up to `--max-bytes` and, when zero hits still match, returns available `collections`, `resources`, and a `hint` pointing to `query` and `resource get`.

---

## 11. Dependencies & composition

Cross-skill relationships are stored authoritatively in each skill's `dependencies` collection (and mirrored into `registry.json` for fast inspection).

- **Supported kinds:** `depends_on` (required), `optional`, `extends`, `invokes`, `conflicts_with`, `supersedes`, each with a SemVer constraint.
- **Validation:** Dependency cycles are rejected at `validate` / `commit` with the explicit cycle path.
- **Session initialization:** `start` sequentially resolves and pins every `depends_on` dependency (recording `skill_id`, `db_id`, `revision`, `lsn`) before emitting the entry node. Unresolved or incompatible required dependencies fail `start` without creating a session. Optional unresolved dependencies are reported and omitted.
- **Subskill composition (`invokes`):** Carries explicit input/output schemas. The host starts a child session via `start <subskill> --parent-session <id>`, linking parent and child durably without opening two DBs in one process.

---

## 12. Restricted script runner & trust store

`libra-skill script <skill> <script_name> [--session <id>] [-- args...] [--json]`

This is a **restricted script runner**, not an OS sandbox. Declared scripts execute with the user's OS privileges; this limitation is stated plainly in `--help` and `capabilities --json`.

**Enforcement guarantees:**

1. **Explicit trust verification:** `~/.libra-skill/trust.json` (guarded by `trust.lock`) stores user approvals keyed by `(skill_id, script_name, sha256)`. Running an untrusted script exits `5` (refused). Any change to a script's content changes its SHA-256 and automatically invalidates prior trust for that script without invalidating unchanged scripts. Managed via `trust` / `untrust`.
2. **Declaration allowlist & pinned resolution:** Only scripts declared in the skill's published `resources` manifest may run. Under `--session <id>`, the script bytes are resolved from the session's pinned object hash in `objects/sha256/...`.
3. **Path containment:** All paths are canonicalized and verified to reside within the allowed object store or `<skill-dir>/scripts/` root (`..`, absolute paths, and escaping symlinks rejected with exit `5`).
4. **Mode enforcement:** Under `Mode: read_only`, scripts not marked `read_only: true` are refused with exit `5`. (`read_only` is advisory metadata, not OS isolation.)
5. **Environment allowlist & scratch isolation:** Windows also passes `SystemRoot` to child processes. Runs with an explicit minimal env allowlist (`PATH`, `HOME`, `TMPDIR`, `LANG`, plus `LIBRA_SKILL_SKILL_DIR`, `LIBRA_SKILL_SCRATCH`, `LIBRA_SKILL_SESSION_ID`) in the per-session scratch directory.
6. **Resource limits & process-tree termination:** Wall-clock timeout (default 30s, per-script override) and stdout/stderr capture caps (default 1 MiB each). On Windows the runner assigns the suspended process to a kill-on-close Job Object before resuming it and terminates the job on timeout or output overflow. On Unix the process is spawned with `SysProcAttr{Setpgid: true}`; on timeout or cap exceeded, terminates the entire process group (`syscall.Kill(-pid, syscall.SIGKILL)`) and exits `8` (indeterminate).
7. **Exit code handling:** Child exit codes are returned as data in the JSON payload (`data.exit_code`). A nonzero child exit maps to CLI exit code `1` (failed) — never mirrored to CLI usage code `2`.

---

## 13. Command surface & versioned protocol

Explicit subcommands only. Every command supports `--json` (machine-readable envelope on stdout; human diagnostics on stderr).

### 13.1 Protocol envelope & discovery

Every `--json` response uses a versioned envelope:

```json
{
  "protocol_version": "1",
  "command": "next",
  "ok": true,
  "session_id": "01JQ8X...",
  "session_revision": 4,
  "data": {}
}
```

`libra-skill capabilities --json` and `libra-skill schema <command> --json` expose protocol version, commands, arguments, flags, input/output JSON Schemas, supported hydration modes, limits, security disclaimers, and error kinds.

### 13.2 Commands

- **Discovery & routing:** `list`, `show`, `index`, `match`, `search`, `graph`, `status [--integrity]`, `verify-integrity`, `capabilities`, `schema <command>`
- **Git hub (§7.5):** `hub init|add|list|remove|skills|track|tracking|untrack|log|pin|unpin|rollback|push-tests|push|search|info|versions|status|download|update`
- **Lifecycle:** `init`, `create`, `update`, `delete [--force]`, `clone`, `ingest [--format skill-yaml|agent-skill]`, `export [--revision <rev>]`, `validate`, `commit --base <rev> [--version <semver>] [--message <m>]`, `rollback <skill> <rev>`, `tag`, `history`, `reindex`, `gc`
- **Authoring CRUD (edits `draft.json`, non-upsert):**
  - `node list|get|add|update|remove <skill> ...`
  - `edge list|add|remove <skill> ...`
  - `resource list|get|add|update|remove|bind|unbind <skill> ...`
  - `collection list|get|add|update|remove <skill> ...`
  - `dep list|add|remove <skill> ...`
- **Execution & knowledge:** `start`, `next`, `context`, `query`, `script`, `verify`, `resume`, `finish`, `abort`
- **Sessions & trust:** `sessions list|show|abandon|prune`, `trust`, `untrust`
- **Host integration:** `agentdocs sync|status`, `shim --target claude|codex`
- **Global flags:** `--json`, `--registry <path>`, `--root <path>`, `--verbose`, `--quiet`, `--version`, `--help`

---

## 14. Error taxonomy & exit codes

Reuses `../mneme`'s 8-code contract verbatim (`internal/errs`):

| Code | Kind | Examples |
| --- | --- | --- |
| `0` | `ok` | Success (including zero matches on `match`) |
| `1` | `failed` | Unclassified failure; trusted script exited non-zero |
| `2` | `usage` | Unknown subcommand, missing flag, invalid argument |
| `3` | `notfound` | No such skill, session, node, resource, or collection |
| `4` | `conflict` | `--from` or revision mismatch; duplicate ID on `add`; base revision mismatch on `commit`; recreated skill `db_id` mismatch; ambiguous branch |
| `5` | `refused` | Untrusted script; hash changed since trust; undeclared script; `Mode` forbids operation; non-`SELECT` in `--sql` |
| `6` | `config` | Malformed YAML/JSON, DAG validation failure, dependency cycle, schema mismatch |
| `7` | `unreachable` | Lock acquisition timeout (`registry.lock`, `session.lock`, DB lock) |
| `8` | `indeterminate` | LSN retention expired; script timeout/output cap exceeded; uncertain cleanup side effect |

`libraVDB` SQL errors are classified via `libravdb.AsSQLError(err).Code`; sentinel errors (`ErrRecordNotFound`, `ErrRetentionExpired`, `ErrVersionConflict`, `ErrDatabaseClosed`) via `errors.Is`.

---

## 15. Verified libraVDB v1.6.20 guarantees & Go implementation notes

All implementation-level guarantees have been verified directly against `../libraVDB` (`v1.6.20`) source:

1. **Temporal reads across all collections, graph properties, and SQL (Verified):**
   - Every `*libravdb.Collection` provides `GetAtLSN(ctx, id, snapshotLSN)` and `ListVisibleAtLSN(ctx, snapshotLSN, fn)` (`libravdb/temporal_collection.go:12,35`). Resource manifests, dependencies, publications, and user-defined collections all support LSN-pinned reads.
   - Graph edges with properties support temporal reads via `gr.NeighborsAtLSNWithProperties(nodeID, snapshotLSN)` returning `[]libravdb.EdgeView` (exported alias at `libravdb/graph.go:69`).
   - SQL natively supports `SELECT ... FROM <collection> AS OF LSN <lsn> ...` (`libravdb/temporal_sql_test.go:270`), enabling LSN-pinned `--sql` queries.
2. **Atomic multi-collection + graph commits & durable LSN identity (Verified):**
   - `db.BeginEpochTx(ctx)` (`libravdb/epoch_tx.go:103`) stages mutations across multiple collections AND graph edges (`AddGraphEdge`, `AddGraphEdgeWithPropertiesJSON`, `RemoveGraphEdge`) into a single atomic WAL commit (`EpochTx.Commit(ctx)`).
   - Because `EpochTx.Commit` returns `error` (not `CommitReceipt`), `commit` captures `db.LatestCommitLSN(ctx)` immediately after `EpochTx.Commit(ctx)` while holding `<skill-dir>/publish.lock`.
   - Record-only transactions also have `db.WithTxReceipt(ctx, fn)` returning `CommitReceipt{CommitLSN}`.
   - Uniqueness of logical IDs is enforced via collection primary record IDs + pre-commit draft validation under `publish.lock`; `WithMetadataSchema` validates field types (`StringField`, `IntField`, `FloatField`, `BoolField`, `TimeField`, `StringArrayField`, `IntArrayField`, `FloatArrayField`, `BigIntField`, `JSONField`, `JSONBField`) and `WithIndexedFields` creates secondary indexes.
3. **Platform locking & process-group termination (Decided):**
   - Target platforms include Windows, macOS and Linux. On Unix (`darwin` and `linux`), file locks use `syscall.Flock` (`LOCK_EX`); script runner uses `SysProcAttr{Setpgid: true}` + `syscall.Kill(-pid, syscall.SIGKILL)`.
   - Windows uses nonblocking `LockFileEx` on byte zero of the same lock files and `storage.lock` for the root directory guard. Registry and draft replacements use a flushed temporary file and `MoveFileEx` with replace-existing and write-through flags. Directory permissions inherit the Windows ACL.
   - Hub inventory names use forward slashes. Verify the original inventory digest before translating modes for Windows comparisons. Windows reflects the read-only attribute and preserves prior Unix modes on publication except for owner write access. Newly published Windows files and directories use owner bits only.
   - Windows runs pinned `.sh` files with Git for Windows Bash, `.py` with Python and `.js` with Node.js. Trust, argument boundaries and resource checks still apply.
4. **Additional `libraVDB` constraints to respect:**
   - No `Database.Exec` — all SQL goes through `db.Query(ctx, sql)` with `libravdb.QueryParams`.
   - Storage path must be an explicit `.libravdb` file path.
   - Graph handles come from `Collection.GetGraph()` on a native `WithGraph` collection.
   - Never hold a `*TemporalSnapshot` across commands; always `Close()` before process exit.
   - `AS OF` is rejected inside an active `EpochTx` (`ErrEpochSnapshotMismatch`); session reads always run outside epoch transactions.
   - Schema v1 mismatch on open exits `6` (refuse, never silently migrate).

---

## 16. Module, Go layout, and phased implementation

### 16.1 Module & dependencies

- **Module:** `github.com/xDarkicex/libra-skill`
- **Go version:** `1.25.7` (matching `libraVDB v1.6.20`)
- **CLI framework:** `github.com/spf13/cobra`
- **Core dependencies:** `github.com/xDarkicex/libravdb v1.6.20`, `github.com/xDarkicex/lexer v0.1.12`, `github.com/xDarkicex/apexJSON/v2 v2.0.4` (all fetched directly from published GitHub tags; no local `replace` directives required).

### 16.2 Go package layout (mirroring `../mneme`)

```
cmd/libra-skill/       main entrypoint
internal/
  agentdocs/           managed CLAUDE.md + AGENTS.md instruction blocks
  cli/                 cobra commands, flags, capabilities, schema, golden tests
  errs/                8-code exit taxonomy & libraVDB error mapping
  model/               domain types, DAG validator, branch predicates, routing scorer
  output/              versioned JSON envelope & human formatting
  registry/            registry.json cache, flock, atomic rename, reindex
  runner/              restricted script runner, trust.json, path containment, pgid kill
  session/             session files, per-session flock, request-id idempotency, cleanup
  store/               .libravdb wrapper, EpochTx publisher, publication journal, objects/sha256, draft.json
```

### 16.3 Implementation order (full v1)

| Priority | Scope | Exit Gate |
| --- | --- | --- |
| **P0** | Skeleton (`go.mod`, `errs`, `output`, `registry`, `agentdocs`); `draft.json` staging; `objects/sha256` immutable store; `.libravdb` publisher with `EpochTx` + `publish.journal.json` recovery; per-session locking, identity/LSN pinning, request-ID idempotency; `trust.json` + restricted script runner + typed cleanup. | Crash-safe publish, concurrent session advancement, pinned resource reads, and trust enforcement pass under `-race`. |
| **P1** | Complete non-upsert CRUD (`node`, `edge`, `resource`, `collection`, `dep`); relational knowledge collections + `query` (`--collection`/`--where` + read-only `AS OF LSN` `--sql`); two-projection graph validation; `context` selective/bounded hydration + `search` (FTS) + `resume` context recovery. | Knowledge-only skills query without sessions; full CRUD round-trips; bounded hydration & `resume` pass. |
| **P2** | `ingest`/`export` (`skill.yaml` + `agent-skill`, historical `--revision`); dependency resolver + cycle detection + linked parent/child sessions; deterministic branch predicates; `capabilities --json` + `schema <command> --json`; optional `shim`; golden CLI tests & benchmarks. | All 20 mandatory acceptance tests, Layer 1–4 test suites, and benchmarks pass. |
| **P3** | Parallel workflow fan-out / join scheduling (`fork` / `join` node kinds, multi-cursor `active_nodes` frontier, `join_arrivals` barrier synchronization). | Fork/join validation, parallel branch completion under `-race`, join barrier gating, and `resume` multi-cursor recovery pass. |

---

## 17. Verification & mandatory acceptance criteria

Public build, module resolution, lint and tests must work without personal skills, private tests or a configured hub. Keep private integration tests under the ignored `.private-tests/` tree. Only the explicit `make test-private` target overlays them into public packages. Public CI must never fetch private skill repositories.

All four test layers and all 20 mandatory acceptance tests are required for v1 completion:

- **Layer 1 (Unit):** DAG traversal & cycle detection, branch predicates, trigger matching, Tier-2 lexical scorer, YAML/JSON schema validation, path containment, SQL read-only guard.
- **Layer 2 (Integration):** Real `.libravdb` files in `t.TempDir()`, `EpochTx` commits, `AS OF LSN` / `NeighborsAtLSNWithProperties`, `publish.journal.json` crash recovery, `reindex`, project overlay shadowing.
- **Layer 3 (Golden CLI):** Exact stdout bytes for all `--json` envelopes and every non-zero exit code.
- **Layer 4 (Concurrency & Soak):** Multi-process `go test -race`, parallel `next` contention, concurrent `ingest`/`commit` under locks.
- **Benchmarks:** Registry matching, node hydration, historical retrieval, and cross-process session advancement.

| Acceptance Test | Required Outcome |
| --- | --- |
| Same-session concurrent advancement | Exactly one transition wins; others exit `4` (conflict) without lost updates |
| Draft visibility | Active routing (`index`/`match`/`list`) and sessions never observe `draft.json` edits |
| Immutable resource pinning | Historical resource bytes remain identical and retrievable via `objects/sha256` |
| Delete and recreate same name | Existing session rejects mismatched `skill_id`/`db_id` with exit `4` |
| Registry reconstruction | `reindex` restores all dependencies, kinds, and published pointers from `.libravdb` |
| Interrupted publication | Crash before or after `EpochTx.Commit` (even while journal is `objects_staged`) reconciles via `publications[publication_id]`: either prior publication remains usable or recovery completes the new publication |
| Terminal completion & finish gating | Completing a terminal node via `next` transitions to `ready_to_finish`; `finish` rejects `active` or unverified sessions (exit `4`) unless `--force` |
| SQL read-only & allowlist boundary | Multi-statement, DDL/DML, system-collection, caller `AS OF`, or non-allowlisted function queries are refused (exit `5`); valid `SELECT` queries run pinned at `AS OF LSN` |
| Versioned resource search | `search` / `context --query` over `resource_chunks` returns section/line metadata matching the pinned publication LSN |
| Dependency cycle | `validate`/`commit` fails (`6`) with explicit cycle path |
| Failed output verification | Session remains recoverable; cleanup is not triggered |
| Invalid branch selection | Cursor, node results, and session revision remain unchanged |
| Context recovery | `resume` reconstructs bounded state without prior conversation history |
| Historical export | `export --revision` reconstructs nodes, collections, resources, and manifests at that LSN |
| CRUD round-trip | Every authorable entity can be listed, inspected, added, updated, and removed (non-upsert) |
| Knowledge-only skill | Collections and resources can be queried without entry node or session |
| Untrusted script | Execution is refused with exit `5` |
| Script content changed | Previous trust cannot authorize changed SHA-256 content |
| Resource hydration bounds | `range`/`section`/`content` responses obey `--max-bytes` |
| Request retry | Repeated `--request-id` returns the original committed transition result |

**End-to-end acceptance scenario:** Create and edit a `db-migration-auditor` draft (hybrid workflow + `lock_rules` collection + trusted parser script) -> `validate` -> `commit` -> `match --intent "audit my postgres migration for lock contention"` returns the published skill -> `query` checks `lock_rules` -> `start` -> advance nodes with structured results -> `trust` and execute bundled parser via `script` -> `verify --artifact report.json` validates against `OutputSchema` while keeping session open -> `finish` applies typed cleanup -> exit `0`.
