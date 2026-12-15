# Idiomatic Go, linters and safety gates

Agents write Go that compiles and still drops errors, hides panics, leaks
goroutines or ignores context. Enforce the rules mechanically: lint config,
`go vet`, `govulncheck`, tests with the race detector. Do not rely on review
alone.

## The lint config

`gorail init` writes the config used by this project. It starts from the
standard set (`errcheck`, `govet`, `ineffassign`, `staticcheck`, `unused`) so no
default check is silently lost, then adds:

| Linter | What it catches |
|---|---|
| `gosec` | SQL built from strings, weak crypto, loose file modes, unchecked conversions |
| `errorlint` | `err == ErrX` instead of `errors.Is`, `%v` where `%w` is needed |
| `contextcheck` | a function that has `ctx` but calls a helper with `context.Background()` |
| `gocritic` | suspicious constructs: self-assignment, `append` to another slice, range copies |
| `nilerr` | `if err != nil { return nil }` |
| `noctx` | `http.Get` and `exec.Command` without a context |
| `bodyclose` | response bodies and connections that never close |
| `revive` | missing doc comments, stutter, control-flow style |
| `exhaustive` | a switch over an enum-like type that misses a member |
| `forcetypeassert` | `x.(T)` without the comma-ok form |
| `errname` | `ErrFoo` for sentinels, `FooError` for error types |
| `unparam` | unused parameters and always-same results |
| `unconvert` | redundant conversions |
| `misspell` | typos in comments and strings |
| `rowserrcheck` | `sql.Rows.Err()` never checked after `Next()` |
| `sqlclosecheck` | `sql.Rows`/`sql.Stmt` never closed |
| `errchkjson` | `json.Marshal` errors dropped |
| `nilnil` | `return nil, nil` hiding a missing error |
| `durationcheck` | multiplying two `time.Duration` values |
| `fatcontext` | `context.With*` inside a loop |
| `containedctx` | a `context.Context` stored in a struct field |
| `musttag` | a struct encoded to JSON/DB without tags |
| `makezero` | `append` to a slice with a non-zero length |
| `reassign` | a package-level variable reassigned |
| `copyloopvar` | pre-1.22 loop variable copies on go 1.22+ |
| `depguard` | banned imports: `math/rand`, `crypto/md5`, `crypto/sha1`, `unsafe` |

Settings that matter:

- `govet` runs every analyzer except `fieldalignment` (reordering struct fields
  churns diffs for little gain).
- `errcheck.check-blank: true` flags `_ = f()` too.
- `gocritic` runs the diagnostic, style and performance tags, minus `hugeParam`
  and `importShadow`.
- Tests are linted, but `gosec` and `errcheck` are relaxed for `_test.go` only.
- `depguard` bans the imports that quietly weaken security: `math/rand`,
  `crypto/md5`, `crypto/sha1` and `unsafe`. Add a waiver with a reason if a
  package genuinely needs one.

## The other gates

```bash
go vet ./...
gofmt -l . && goimports -l .        # empty output means clean
go mod tidy -diff
govulncheck ./...
go test -race -count=1 -shuffle=on ./...
```

- `govulncheck` only reports vulnerable symbols you actually call, so it has
  far fewer false positives than a dependency scan.
- `-race` needs cgo. A `CGO_ENABLED=0` build cannot run it, and that must be
  reported as a missing check, never as a pass. `gorail gate` marks the test
  step `degraded` in that case.
- `-count=1` bypasses the test result cache: the cache does not know about
  environment variables or files a test reads.
- `go mod tidy -diff` needs Go 1.23+.

## Suppressions

A suppression states the linter and the reason:

```go
//nolint:gosec // G304: the path is validated against the allowed root above
data, err := os.ReadFile(clean)
```

A bare `//nolint` is a finding. `gorail audit` flags it.

## What the built-in audit does not cover

`gorail audit` is a syntactic AST scan over a fixed set of patterns; it does not
type-check and has no taint analysis. A clean score means only that those
patterns are absent. It does not flag, for example:

- path traversal from a user-controlled filename (`os.ReadFile(base + name)`);
- a response body leaked on an early return before `defer Close`;
- a `context.WithTimeout` whose `cancel` is dropped in a loop;
- secrets logged, an unbounded cache, or a missing graceful shutdown.

For those paths, run the full `gorail gate` with a real `golangci-lint` config
(`gosec`, `bodyclose`, `fatcontext`, `noctx`, `errcheck` catch most of it) or a
dedicated scanner.

In plain mode, `BLANK_ERROR_DROP` flags `x, _ := f()` for known fallible calls
and `_ = f.Close()`-style known error methods; a pure call such as
`_ = time.Now()` is not a finding. `--typed` checks every discard exactly;
when packages fail to load it reports `typed_error` (blocking) and still
returns the AST findings. It complements the gate; it is not a substitute
for it.

`gorail new`/`gorail init` write a strict config without the tool-specific
`gosec` exemptions for `G204|G304|G301|G306`; a legitimate validated path can
therefore fail the strict gate on `G304`. Fix the path or add a reasoned
suppression (`//nolint:gosec // G304: path validated with filepath.Rel`);
do not weaken the whole config.

`gorail install` refuses to overwrite an existing skill without `--force`.
Check `gorail install --list`, inspect or back up the target, ask the user,
then re-run with `--force`.

## Style rules the linters do not enforce

- Accept interfaces where you consume, return concrete types where you produce.
- Keep interfaces small (one to three methods) and define them in the consuming
  package.
- `errors.New` for sentinels, named `ErrX`.
- Document every exported identifier starting with its name.
- Table-driven tests with `t.Run` subtests.
