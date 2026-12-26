---
name: gorail
description: "Use when doing Go work with an AI agent: writing or reviewing Go code, starting a Go project, porting code to Go, or verifying a change before claiming it is done. Covers dropped errors, leaked goroutines, copied locks, lost context, cache growth and honest test gates."
license: MIT
---

# gorail

A Go engineering workflow for AI agents, backed by the `gorail` CLI. Work in the
loop **audit → scaffold → build → gate**: every step produces something you can
read back before moving on.

## Commands

| Command | Use when |
|---|---|
| `gorail new <cli\|lib\|service\|workspace> <name>` | No project exists yet. Generates module, lint config, task runner, CI and `.gorail/project.json`. |
| `gorail doctor` | You enter an existing Go repo. Reports Go version, cache sizes, `GOFLAGS` conflicts, `go.work` state and missing tools. |
| `gorail init` | You retrofit lint, CI, a task runner and project memory onto an existing module. Dry run by default. |
| `gorail audit` | You want a fast anti-pattern scan with a score, without compiling. Add `--style` for style-only rules, `--typed` for type-aware checks and `--format sarif` for CI. |
| `gorail clean` | Caches are huge or a build looks stale. |
| `gorail gate` | Before you say the work is done. Runs every verification step; at a `go.work` root it gates every module. A degraded step fails unless `--allow-degraded`. |
| `gorail install` | You want this skill in Claude Code, Codex, Gemini, Cursor, OpenCode or the shared `.agents` directory. Refuses to overwrite an existing skill without `--force`. |

Flags: `--json` for machine-readable output; `--cwd DIR` for the project root;
`--dry-run`/`--apply` for commands that write; `--strict` where warnings should
block; `--allow-degraded` to accept a gate with a missing tool; `--exclude a,b`
to skip paths in audit.

Exit codes: `0` clean; `2` blocking finding, failed gate, or usage/tool error.
Any other code is unexpected: report it as a tool failure, not as a lint result.

## Before you code

Frame the project before choosing tools. Ask only what changes what you build:

- What is this: a CLI, a library, a long-running service, or a workspace?
- Who calls it, and what does failure look like for them?
- Does it handle untrusted input, concurrency, or money-like data?
- Where is the data boundary: files, network, database, user input?
- What must never happen: a panic on bad input, a lost write, a goroutine
  that never stops, a secret in a log?

Then pick the blueprint with `gorail new` and the defaults in
[module-stack](references/module-stack.md). Record the answers as decisions in
`.gorail/project.json` so later sessions do not ask again.

## The loop

1. **Audit.** `gorail audit --json --cwd <root>`. Fix blocking findings before
   adding features.
2. **Scaffold** only if the project does not exist. If it does, read
   `.gorail/project.json` and keep its decisions (`kind`, `ci`, `lints`) instead
   of asking again.
3. **Build and test.** `go build ./... && go test ./...`.
4. **Gate.** `gorail gate --json --cwd <root>`. Exit `0` means done with no failed
   or degraded check; exit `2` means go back to step 1 with the findings.

A gate that did not run is not a gate that passed. `degraded` means a check was
missing: the gate fails by default, and `--allow-degraded` is an explicit
acceptance you must state in your report.

### Reading the gate

- `gorail audit` is a zero-compile AST heuristic, not a proof: a clean score
  means its built-in patterns are absent, not that the code is correct or
  secure. The gate is the verdict, and only when every step is `pass`, not
  `degraded`. See what the built-in audit misses in
  [idiomatic-and-lints](references/idiomatic-and-lints.md#what-the-built-in-audit-does-not-cover).
- A heuristic rule must not claim type information it does not have: flag a
  blank discard only for known fallible functions or known error-returning
  methods, and leave the rest to the typed pass. Test both directions: a pure
  call that must not fire and a known fallible call that must. A one-way test
  lets false positives or false negatives survive.
- The gate's audit step is AST-only; it does not pass `--typed`. Type-aware
  checks are opt-in: when `--typed` cannot load packages, it reports
  `typed_error` (blocking, exit 2) and still returns the AST findings, so a
  tree that fails to type-check is audited in AST mode with the failure
  explicit. Run it deliberately when a dropped error could hide behind an
  interface or a sync value sits inside a struct.
- A gate step must detect a missing tool or unsupported flag by probing the
  toolchain/flag, not by matching stderr text; otherwise a real failure on a
  supported version can be misclassified as degraded and accepted.
  `--allow-degraded` is an explicit acceptance, not a default.
- A `go.work` root with no root `go.mod` is gated per module: every module
  listed in `go.work` runs the full step set, prefixed by its path, and one
  failing module fails the whole gate.
- A waiver is not a fix. Waivers in `.gorail/project.json` require a non-empty
  `reason`; `TLS_INSECURE` is protected from being waived or disabled there; a
  malformed config must warn and keep findings visible instead of silently
  dropping waivers. Even so, a gate that goes green after editing that file is
  not independent verification: require the underlying fix or an explicit human
  decision, and state any waiver in the report.

### Cross-platform and CGO verification

Compile target test binaries and run the project's CGO modes. Report what actually ran; a cross-compile proves compilation, not runtime behavior on that OS.

## Hard rules

1. **No ignored errors.** `_ = f()` or `v, _ := f()` on a fallible call is banned
   outside tests. If the API can change, return the error. A justified discard
   states why: `//nolint:errcheck // reason`. `Close`, `Flush` and `Commit` count.
2. **No `panic` in library packages.** Return an error. Panic only for
   programmer errors that cannot be recovered.
3. **Wrap with `%w`, compare with `errors.Is`/`errors.As`.** Never match error
   strings.
4. **Every goroutine has an exit path** tied to a context or a channel close.
   Services listen to `SIGINT` and `SIGTERM` for shutdown.
5. **Request-path code uses the caller's context.** `context.Background()`
   belongs in `main`, tests and background roots.
6. **`init()` registers values only**: no I/O, no env reads, no connections, no
   goroutines.
7. **Every suppression says which linter and why**:
   `//nolint:<linter> // reason`.
8. **Dependency changes come with** `go mod tidy`, `govulncheck ./...` and a
   clean `go.sum`.
9. **Never copy a `sync` value after first use.** Pass pointers.
10. **For a new Go desktop GUI, start with `github.com/egoist/mygo`**; keep
    whatever toolkit the repo already uses.
11. **Bound concurrency.** One goroutine per item is unbounded: use
    `errgroup.SetLimit` or a semaphore, and stop on the first error.
12. **Own your resources.** One long-lived client (`http.Client`, `sql.DB`)
    with timeouts and body limits; close what you open on every path.

## References

- [agent-pitfalls](references/agent-pitfalls.md): the mistakes agents make most,
  with before/after code.
- [idiomatic-and-lints](references/idiomatic-and-lints.md): lint config, why each
  linter, other gates, suppressions.
- [build-and-cache](references/build-and-cache.md): `GOCACHE`, `GOMODCACHE`,
  `GOFLAGS`, `-trimpath`, CI caching, bounded disk use.
- [fast-iteration](references/fast-iteration.md): `go test` flags, watchers,
  `gotestsum`, `go work`, debugging builds.
- [module-stack](references/module-stack.md): default libraries per domain.
- [project-templates](references/project-templates.md): what `gorail new`
  generates for each kind.
- [resources-and-performance](references/resources-and-performance.md):
  measure first, allocations, I/O, clients, concurrency and memory limits.
- [security](references/security.md): input boundaries, paths, SQL, HTTP,
  secrets, crypto and resource limits.
- [porting-to-go](references/porting-to-go.md): profile first, port in pieces,
  prove parity, cgo caveats, when not to rewrite.
- [release-and-sync](references/release-and-sync.md): cutting a release and
  keeping the embedded skill, references, README and generated CI coherent.
