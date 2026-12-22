# Agent instructions

## Project context

This repository defines `libra-skill`, a Go CLI for versioned, queryable agent knowledge and optional durable workflows. Read `SPEC.md` before making design or implementation changes. The host agent owns reasoning and tool use; this project owns skill storage, retrieval, workflow state, and its CLI contracts.

## Go code requirements

- Keep every production function's cyclomatic complexity below 10 (`CC < 10`). Treat 9 as the maximum. Split branching logic into small, named helpers when needed; do not hide complexity in nested closures or boolean expressions.
- Add or update tests for every new or changed function's behavior. Prefer direct unit tests for pure functions and table-driven tests for multiple cases. For functions whose behavior is best tested through a caller, add a test covering that observable behavior.
- Do not add production behavior without corresponding test coverage. Tests should cover success, invalid input, and relevant boundary or failure cases.
- Keep tests deterministic and isolated. Use temporary directories for filesystem and database tests; do not depend on user data or network access.
- Run `gofmt` on changed Go files. Run the relevant tests and report exactly what was run and whether it passed.
- Preserve the error taxonomy, versioned JSON protocol, draft/published separation, session identity and locking, resource pinning, and other normative guarantees in `SPEC.md`.

## Working practices

- Make the smallest change that satisfies the task while preserving the specification.
- Do not claim that a libraVDB guarantee is verified unless the relevant source or test has been checked.
- Update `SPEC.md` when implementation decisions change a specified contract.

## Phase releases for formal-logic-audit

After every completed phase of `formal-logic-audit`, publish the skill to the private `libra-skill-hub` and verify the remote source before reporting completion.

- Check the installed revision, draft, destination and `libra-skill hub tracking formal-logic-audit --json`. Confirm publication is enabled with this checkout's `skills` as the source root. Review the entire skill tree for unintended files.
- Ingest `skills/formal-logic-audit/skill.yaml`, validate the draft and run the relevant tests. Use a new SemVer and the current base revision for the versioned skill commit. If automatic publication fails after local commit, retry `libra-skill hub push formal-logic-audit --source-root ./skills` without repeating the commit.
- Fetch the hub from its remote. Check the version and revision in the manifest. Compare every relative path, file digest and executable bit under the fetched revision's `installed/hub-source/` against `skills/formal-logic-audit/`. Report the remote commit, version, revision and file count. Treat missing, extra or changed files as a failed release check.
