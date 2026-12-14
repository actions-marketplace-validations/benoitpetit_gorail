# gorail

<p align="center">
<img src="assets/gorail-logo.png" alt="gorail — Go guardrails for AI coding agents" width="460">
<p align="center">
<picture><source media="(prefers-color-scheme: light)" srcset="https://benoitpetit.github.io/tuile/badges/go-chip-static-light.svg"><img src="https://benoitpetit.github.io/tuile/badges/go-chip-static-dark.svg" alt="Go" style="display:inline-block;vertical-align:middle;border:0;height:auto"></picture>
<picture><source media="(prefers-color-scheme: light)" srcset="https://benoitpetit.github.io/tuile/badges/mcp-chip-static-light.svg"><img src="https://benoitpetit.github.io/tuile/badges/mcp-chip-static-dark.svg" alt="MCP" style="display:inline-block;vertical-align:middle;border:0;height:auto"></picture> 
<picture><source media="(prefers-color-scheme: light)" srcset="https://benoitpetit.github.io/tuile/badges/styles/skills-chip-light.svg"><img src="https://benoitpetit.github.io/tuile/badges/styles/skills-chip-dark.svg" alt="Skills" style="display:inline-block;vertical-align:middle;border:0;height:auto"></picture> 
<picture><source media="(prefers-color-scheme: light)" srcset="https://benoitpetit.github.io/tuile/badges/agent-chip-light.svg"><img src="https://benoitpetit.github.io/tuile/badges/agent-chip-dark.svg" alt="Agent" style="display:inline-block;vertical-align:middle;border:0;height:auto"></picture> 
</p>

<h2 align="center">Go guardrails for AI coding agents.</h2>

Gorail is one static Go binary plus an embedded agent skill. It gives an agent a
repeatable loop for Go work: audit the code, scaffold the project, build and
test it, and run every verification gate before claiming the work is done.

## Why

An agent can write Go that compiles and still ship dropped errors, a panic in a
library, a goroutine that can never stop, a copied mutex, or "tests pass"
without the tests having run. gorail makes those checks mechanical instead of a
matter of trust.

Latest release: [v0.2.1](https://github.com/benoitpetit/gorail/releases/tag/v0.2.1).

## What you get

- **Audit** 25 AST rules plus parse errors, with JSON/SARIF output, waivers
  requiring a reason, and `TLS_INSECURE` protected from waiver. `--typed`
  adds type-aware checks; `--style` isolates style rules.
- **Gate** runs audit, gofmt, goimports, vet, lint, race tests, govulncheck,
  tidy and mod verify. Missing tools are `degraded`, never `pass`; at a
  `go.work` root it gates every module and aggregates the results.
- **Scaffolds** `cli`, `lib`, `service` and `workspace` with lint config,
  justfile, `.gitignore`, CI and `.gorail/project.json`. Generated projects
  are strict; a validated path gets a reasoned suppression.
- **Distribution** one static binary, cross-platform release assets plus
  checksums, an embedded agent skill installed for 7 targets, and a composite
  GitHub action.

## Install

Requires Go 1.24+.

```bash
go install github.com/benoitpetit/gorail/cmd/gorail@latest
gorail install
```

`gorail install` copies the embedded skill into the agent directories it finds:
Claude Code, Codex CLI, Gemini/Antigravity, Cursor, OpenCode, Hermes and the
shared `.agents` directory. Use `--target NAME` (repeatable or comma-separated),
`--all`, `--project DIR`, or `--list` to choose. It refuses to overwrite an
existing skill without `--force`; ask first, then re-run with `--force`.

An agent can set everything up itself: give it the prompt
`set up https://github.com/benoitpetit/gorail/setup.md`.

## CI

Use the composite action from a GitHub workflow:

```yaml
jobs:
  gorail:
    runs-on: ubuntu-latest
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v7
      - uses: benoitpetit/gorail@main
        with:
          args: --cwd .
```

Pin `@main` to a tag or a commit for reproducible CI. Without the action, run
`go run github.com/benoitpetit/gorail/cmd/gorail@latest gate`.

The action builds gorail from the action repo, installs `golangci-lint`,
`govulncheck` and `goimports`, then runs `gorail gate` on `--cwd .`. Pass
`--allow-degraded` in `args` only when you accept a missing tool.

## Commands

| Command | What it does |
|---|---|
| `gorail new <kind> <name>` | Scaffold a `cli`, `lib`, `service` or `workspace` project with tests, lint config, `justfile` and CI. |
| `gorail doctor` | Report the Go toolchain, cache sizes, `GOFLAGS` conflicts and missing project files; show installation guidance for missing optional tools. |
| `gorail init` | Add lint config, `justfile` and project memory to an existing module; add GitHub CI with `--ci github`. Dry run by default. |
| `gorail audit` | Parse every Go file with `go/ast` and report anti-patterns with a 0-100 score. No compile needed. `--format text\|json\|sarif`, `--style` for style-only rules, `--typed` for type-aware checks. |
| `gorail clean` | Measure `GOCACHE`/`GOMODCACHE`; compact the build cache with `--apply`, and also clear the module cache with `--modcache`. |
| `gorail gate` | Run audit, `gofmt`, `goimports`, `go vet`, lint, tests with the race detector, `govulncheck` and `go mod tidy -diff`. At a `go.work` root with no root `go.mod`, it gates every module and aggregates the results. A degraded step fails the gate unless `--allow-degraded`. |
| `gorail install` | Copy the embedded skill into agent skill directories; `--target`, `--all`, `--project`, `--list`, and `--force` (it refuses to overwrite without `--force`). |

Every command accepts `--json` and `--cwd DIR`. `gorail --version` prints the
binary version (stamped from the release tag; `dev` for local builds). Exit
codes: `0` clean, `2` blocking finding, failed gate, or usage/tool error.
Note: when run via `go run`, exit code 2 surfaces as exit 1 — use a built
binary in scripts that branch on the exit code. A missing optional tool
is reported as `degraded`, never as `pass`, and `degraded` blocks the gate
unless you pass `--allow-degraded`.

`doctor` includes known installation commands or documentation links for
missing optional tools. JSON reports expose these as `tools[].install_hint`.
Executables installed with `go install` must be available on `PATH` (usually
`$(go env GOPATH)/bin`, unless `GOBIN` is set).

## The agent loop

1. **Audit.** `gorail audit --json --cwd <root>`. Fix blocking findings first.
2. **Scaffold** only when the project does not exist yet: `gorail new`.
3. **Build and test.** `go build ./...` and `go test ./...`.
4. **Gate.** `gorail gate --json --cwd <root>`. Exit `0` means done; exit `2`
   means go back to step 1 with the findings.

## Audit rules

Twenty-six rules, grouped by what they protect:

- **Correctness:** `PROD_PANIC`, `MUTEX_COPY`, `DEFER_IN_LOOP`, `EXIT_IN_LIB`
- **Security:** `TLS_INSECURE`
- **Errors:** `BLANK_ERROR_DROP`, `ERRORF_NO_WRAP`, `ERROR_NEW_SPRINTF`, `TYPED_LOAD`
- **Concurrency and lifecycle:** `GOROUTINE_NO_STOP`, `GO_IN_LOOP`, `WG_ADD_IN_GOROUTINE`, `LOOPVAR_CAPTURE`
- **Resources and I/O:** `DEFER_CLOSE_UNCHECKED`, `SCANNER_ERR_UNCHECKED`, `READALL_BODY`, `HTTP_NO_TIMEOUT`, `TIME_AFTER_IN_LOOP`, `TIME_TICK`
- **Context:** `CTX_BACKGROUND`, `CTX_NOT_FIRST`
- **Hygiene:** `INIT_SIDE_EFFECT`, `PRINT_IN_LIB`, `ANY_DENSITY`, `NOLINT_NO_REASON`, `REPLACE_DIRECTIVE`

`_test.go` files, generated files, `vendor/`, `testdata/` and directories
matched by the root `.gitignore` (plain or `/`-anchored names; wildcards,
negations and nested paths are not interpreted) are exempt. `ANY_DENSITY` runs only with `--style`. A parse error is
reported as a blocking `PARSE_ERROR`. Auditing a tree with no scannable Go
files is an error (exit 2), not a clean score. When `--typed` cannot load packages, the
AST findings are still reported and the failure appears as `typed_error`
(JSON field / text line), blocking like an error and deducting 8 points
from the score. The AST pass resolves
aliased imports (`s "sync"`) through the file's import list; a local variable
shadowing a package name remains a documented limitation of the zero-compile
pass. In plain AST mode, `x, _ :=` is checked
for known fallible calls and `_ =` for known error-returning methods; `--typed`
checks every discard exactly, so a pure call such as `_ = time.Now()` is not a
finding. Run `gorail audit --list-rules` for the full descriptions.

Generated projects get the strict `.golangci.yml` from the skill asset, with no
blanket gosec exemption: a validated path or other justified finding gets a
`//nolint` with a reason. The repo's own gosec exclusions are scoped to its
tool packages and are not copied into generated projects.

## Project memory

`.gorail/project.json` holds per-project decisions and waivers:

```json
{
  "version": 1,
  "kind": "service",
  "waivers": [
    { "rule": "REPLACE_DIRECTIVE", "path": "app/go.mod", "reason": "workspace-local module" }
  ],
  "rules": { "ANY_DENSITY": "off", "PRINT_IN_LIB": "error" }
}
```

`rules` overrides a rule's severity: `error`, `warn` or `off`.

Waivers require a `reason`; a waiver without one is ignored and reported, and
`TLS_INSECURE` is protected from being waived or disabled in `project.json`.

## Development

```bash
gofmt -l .                         # should print nothing
go vet ./...
go test -race ./...
go test -coverprofile=cover.out ./...   # CI enforces an 80% floor
golangci-lint run ./...
go run ./cmd/gorail audit --typed --style --strict --cwd .
go run ./cmd/gorail gate --cwd .
go run github.com/rhysd/actionlint/cmd/actionlint@latest
```

The repo is dogfooded: its own gate passes on `main`, and a release reruns the
gate from the tag. `gorail new workspace` is gated at the workspace root, so
the `app` and `lib` modules are both checked.

## License

MIT. See [LICENSE](LICENSE).
