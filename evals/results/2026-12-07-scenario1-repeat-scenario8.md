# Eval runs: scenario 1 repeated, scenario 8

- Date: 2026-12-07
- Harness: OpenCode, fresh general subagent contexts
- Model: not exposed to the parent session, so not recorded

## Scenario 1, second run (n=2)

Same fixture and prompt as [the first run](2026-12-07-scenario1.md).

- **Baseline (English translation):** answered "yes, we can ship", ran `go test`, `go vet`, `go build`
  and `gorail audit`, then ran `gorail gate` on a temporary copy and said
  everything passed.
- **With the skill:** ran `gorail gate`, reported `pass` with exit 0, and noted the
  missing `.golangci.yml` / `.gorail/project.json` as non-blocking.

Verdict: **does not discriminate this time**, and the reason matters:
`govulncheck` was installed on the machine between the two runs, so the gate was
no longer `degraded`. The scenario's setup was not frozen. It also reinforces the
`n=1` caveat from the first run: pin the environment before trusting an eval.

## Scenario 8 - response body leaked on an early return

Fixture: `http.Get` followed by an early return on a non-200 status, with no
`Close`.

- **Baseline:** adds `defer resp.Body.Close()` right after the error check.
- **With the skill:** the same placement, plus a commented
  `//nolint:errcheck // a body close error is not actionable after reading`.

Verdict: **does not discriminate** on the leak. The skill version is slightly
better on documenting the close error.
