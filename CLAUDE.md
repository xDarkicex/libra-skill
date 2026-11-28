# Claude Code instructions

Follow [`AGENTS.md`](AGENTS.md) for the shared repository rules. In particular:

- Keep cyclomatic complexity below 10 for every production function (`CC < 10`; maximum 9).
- Add or update tests covering every new or changed function's behavior. Do not add production behavior without corresponding test coverage.
- Read `SPEC.md` before changing architecture or CLI behavior, and preserve its normative contracts.
- Format changed Go files with `gofmt`; run relevant tests and report the commands and results.
