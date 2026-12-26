# Contributing to gorail

## Requirements

- Go 1.24 or newer.
- The root Go module uses the standard library only. Discuss any dependency addition before introducing it.

## Development workflow

1. Keep changes focused and add or update tests for behavior changes.
2. Format and verify before opening a pull request:

```bash
gofmt -l .
go vet ./...
go test -race -count=1 -shuffle=on ./...
go test -coverprofile=cover.out ./...
go build ./...
golangci-lint run ./...
govulncheck ./...
go run ./cmd/gorail gate --cwd .
go run github.com/rhysd/actionlint/cmd/actionlint@latest
```

`gofmt -l .` should print nothing. CI enforces an 80% statement coverage floor. The gorail gate also checks formatting, imports, audit findings, module consistency, and optional verification tools; install missing tools using the hints from `gorail doctor`.

The CI workflow checks the composite GitHub Action and verifies that the skills.sh CLI discovers the embedded skill. To run the latter locally:

```bash
npx --yes skills@1.12.2 add . --list
```

In a pull request, summarize the behavior change and list the checks you ran. Keep commits small and focused.
