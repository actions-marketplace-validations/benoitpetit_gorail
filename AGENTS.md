# gorail: agent conventions

- Go 1.24, stdlib only in the root module. The typed audit uses `go list -export` + `go/types`, no third-party dependency. No new dependency without a design decision.
- Test first: every behavior change starts with a failing test, watched failing, then made to pass.
- Before committing: `gofmt -l .`, `go vet ./...`, `go test -race ./...`.
- Exit codes: `0` success, `2` blocking finding or failure. JSON on stdout, errors on stderr.
- The embedded skill lives in `skills/gorail/` and is compiled into the binary with `embed`.
- Small, focused commits with a clear message.
