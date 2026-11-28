# libra-skill

`libra-skill` is a planned Go CLI for agent skills: versioned packages of procedural instructions, structured domain knowledge, resources, and optional workflows.

The goal is to let an agent discover a relevant skill, load only the context it needs, query structured knowledge, follow a durable workflow, and resume that workflow later. The host agent remains responsible for reasoning and tool use. `libra-skill` provides the knowledge, workflow state, and explicit contracts around them.

Skills may be knowledge-only, workflow-only, or hybrid. Workflow sessions are designed to pin a published skill revision and its resource contents so updates do not change an active run. Trusted helper scripts may be run through a restricted runner; they are not treated as OS-sandboxed.

## Status

The implementation follows the phases in [`SPEC.md`](SPEC.md) §16.3.

**Phase 1 — scaffold (done).** The module, the package layout, and the CLI entry points:

- `cmd/libra-skill` is the process entry point; `internal/cli` builds the command tree.
- The full command surface of §13.2 is registered, with each command's positional arguments and flags declared as data. Arguments and required flags are validated before the command runs, so a malformed invocation is a usage error (`2`) rather than a stub failure.
- `internal/errs` holds the eight-code exit taxonomy and the libraVDB error mapping of §14.
- `internal/output` holds the versioned JSON envelope of §13.1.
- `internal/model` holds the domain types: skill kinds and states, execution modes, node kinds, the eight edge kinds, dependency kinds, and the `Node`, `Edge`, `Dependency`, `Resource` and `Collection` records whose field names match the collection schemas of §3.4.
- `internal/registry` resolves the storage root and holds `registry.json` under `flock(LOCK_EX)` with an atomic temp-file rename. The cache holds the global skills, and a project overlay's skills in a section of their own, so indexing one project never exposes its skills to another. A write is a compare-and-set against the cache the caller read: a publisher that wrote in between is not overwritten.
- `internal/store` opens a skill's `.libravdb` with the collection schemas of §3.4 and reads the published package record back. The schema is the contract: a database written with a different one — a different field, a missing graph, a missing index — is refused rather than migrated. A read never creates the database it reads.
- `internal/agentdocs` writes the managed instruction block into `CLAUDE.md` and `AGENTS.md`.

**Phase 1 (Registry + Host Docs) — done.** These commands answer for real:

| Command | What it does |
| --- | --- |
| `init` | Creates the storage root, the routing cache, and the managed instruction block. |
| `list` | Lists the published skills from the routing cache. No database is opened. |
| `index` | Prints the routing index the matcher reads. |
| `reindex` | Rebuilds `registry.json` from the skill databases, one database at a time. |
| `status` | Compares the cache with the file system; `--integrity` also checks the content hashes. |
| `agentdocs sync\|status` | Writes or reports the managed instruction block. |

**What is left of P0.** The publication protocol (`draft.json` under `draft.lock`, the `objects/sha256` object store, the `EpochTx` publisher and `publish.journal.json` crash recovery), the session store (per-session locking, identity and LSN pinning, request-id idempotency, typed cleanup), and the restricted script runner (`trust.json`, path containment, process-group termination). The authoring commands (`create`, `node`, `edge`, `commit`, …) report that they are not implemented yet and exit `1`.

Build and test:

```sh
make build
make test
```

The sibling modules `libraVDB`, `lexer` and `apexJSON` are replaced with local working copies, as §16.1 requires; the tree builds against `../libraVDB`, `../lexer` and `../apexJSON/v2`.

## Testing

The suite has three layers beyond the ordinary unit tests.

**Unit tests** cover each function's behaviour, including the failure and boundary cases.

**Property-based tests** (`internal/*/property_test.go`) state the invariants that must hold for *every* input rather than for a list of examples. They use `testing/quick`, so they run as part of `make test`:

- an error keeps its exit code however deeply it is wrapped, and a code outside the taxonomy reads as a plain failure;
- a reply is always a well-formed envelope with the versioned key set, and the text rendering is never mistakable for one;
- exactly the three control-flow edge kinds move a workflow cursor, and every kind is valid exactly when it is one of its defined values;
- a skill's directory stays inside the skills directory for every name the store accepts;
- no argument vector can make the CLI answer outside the exit taxonomy, print a failure on stdout, or return an envelope that does not name the command that failed;
- an argument after the `--` separator belongs to the command rather than to the CLI, so a script's own `--version` is never read as the CLI's.

A `--json` invocation always answers with an envelope, help included: `--json --help` returns the description of the command it is about, as data rather than as a page of text.

**Fuzz tests** (`internal/*/fuzz_test.go`) are native Go fuzz targets. `go test` replays their seed corpus — including the regression seeds under `testdata/fuzz/` — and `make fuzz` runs each target against the fuzzer's generated corpus:

```sh
make fuzz                    # every target, 30s each
make fuzz FUZZTIME=5m        # longer
make fuzz-cli                # one package
```

The targets drive the whole command tree with arbitrary argument vectors, the envelope writer with arbitrary payloads, and the domain kinds and the storage layout with arbitrary names.

One property the fuzzer settled: JSON carries valid UTF-8 exactly and replaces bytes that are not valid UTF-8 with the replacement character, so an exact round trip is only promised for the strings a document may contain.

## Design

- Go CLI with short-lived processes; no daemon or embedded LLM.
- One authoritative libraVDB database per skill.
- Separate workflow control-flow from knowledge and resource relationships.
- Keep draft edits isolated from published revisions.
- Pin sessions to immutable skill and resource revisions.
- Use JSON output and a versioned machine-readable CLI protocol for agent callers.

See [`SPEC.md`](SPEC.md) for the full architecture, commands, and acceptance criteria.
