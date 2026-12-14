package audit

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestTypedMode(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.24\n")
	write(t, dir, "lib.go", `package lib

import "sync"

type S struct{ mu sync.Mutex }

func doErrPair() (int, error) { return 0, nil }

func F(s S) {
	n, _ := doErrPair()
	_ = n
}
`)
	plain := rules(mustRun(t, Options{CWD: dir}))
	if plain["MUTEX_COPY"] != 0 || plain["BLANK_ERROR_DROP"] != 0 {
		t.Fatalf("AST mode should miss these, got %v", plain)
	}
	typed := rules(mustRun(t, Options{CWD: dir, Typed: true}))
	if typed["MUTEX_COPY"] != 1 || typed["BLANK_ERROR_DROP"] != 1 {
		t.Fatalf("typed mode must catch both, got %v", typed)
	}
}

func TestTypedModeDedupes(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.24\n")
	write(t, dir, "lib.go", `package lib

import (
	"os"
	"sync"
)

func G(m sync.Mutex) {
	f, _ := os.Open("x")
	_ = f
}
`)
	typed := rules(mustRun(t, Options{CWD: dir, Typed: true}))
	if typed["MUTEX_COPY"] != 1 || typed["BLANK_ERROR_DROP"] != 1 {
		t.Fatalf("typed findings must not duplicate AST findings, got %v", typed)
	}
}

func TestTypedModeHonorsDocumentedDiscard(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.24\n")
	write(t, dir, "lib.go", `package lib

import "fmt"

func F() {
	_, _ = fmt.Fprintf(nil, "x") //nolint:errcheck // CLI output write

	_, _ = fmt.Fprintf(nil, "y")
}
`)
	typed := rules(mustRun(t, Options{CWD: dir, Typed: true}))
	if typed["BLANK_ERROR_DROP"] != 1 {
		t.Fatalf("want only the undocumented discard, got %v", typed)
	}
}

func TestTypedModeWorkspace(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.work", "go 1.24\n\nuse (\n\t./app\n\t./lib\n)\n")
	write(t, dir, "app/go.mod", "module example.com/app\n\ngo 1.24\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n")
	write(t, dir, "app/main.go", "package main\n\nimport \"example.com/lib\"\n\nfunc main() { lib.Greeting(\"x\") }\n")
	write(t, dir, "lib/go.mod", "module example.com/lib\n\ngo 1.24\n")
	write(t, dir, "lib/lib.go", "package lib\n\nimport \"sync\"\n\ntype S struct{ mu sync.Mutex }\n\nfunc F(s S) {}\n\nfunc Greeting(name string) string { return \"hi \" + name }\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if got := rules(rep)["MUTEX_COPY"]; got != 1 {
		t.Fatalf("want 1 MUTEX_COPY from lib, got %d (%+v)", got, rep.Findings)
	}
	for _, f := range rep.Findings {
		if f.File != "lib/lib.go" {
			t.Fatalf("want file lib/lib.go relative to root, got %q", f.File)
		}
	}
}

func TestTypedModeExclude(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nfunc clean() {}\n")
	write(t, dir, "sub/x.go", "package sub\n\nimport \"sync\"\n\ntype S struct{ mu sync.Mutex }\n\nfunc F(s S) {}\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true, Exclude: []string{"sub/"}})
	if len(rep.Findings) != 0 {
		t.Fatalf("want no findings under excluded sub/, got %+v", rep.Findings)
	}
	if rep.Files != 1 {
		t.Fatalf("want only the root file scanned, got %d files", rep.Files)
	}
}

func TestTypedModeCancelledContext(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nfunc F() int { return 1 }\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Run(Options{CWD: dir, Typed: true, Ctx: ctx}) //nolint:contextcheck // ctx passed via Options.Ctx by design
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Fatalf("want context canceled error, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("audit did not return promptly on canceled context")
	}
}

func TestTypedNamedGoroutineNoStop(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "a.go", "package x\n\nfunc F() { go worker() }\n")
	// Declared in another file of the same package on purpose.
	write(t, dir, "b.go", "package x\n\nfunc worker() { for { println(\"x\") } }\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if got := rules(rep)["GOROUTINE_NO_STOP"]; got != 1 {
		t.Fatalf("want 1 GOROUTINE_NO_STOP, got %d (%+v)", got, rep.Findings)
	}
}

func TestTypedNamedGoroutineWithExitExempt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nimport \"context\"\n\nfunc worker(ctx context.Context) {\n\tfor {\n\t\tselect {\n\t\tcase <-ctx.Done():\n\t\t\treturn\n\t\tdefault:\n\t\t}\n\t}\n}\n\nfunc F(ctx context.Context) { go worker(ctx) }\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if got := rules(rep)["GOROUTINE_NO_STOP"]; got != 0 {
		t.Fatalf("want 0 GOROUTINE_NO_STOP with ctx exit, got %d (%+v)", got, rep.Findings)
	}
}

func TestTypedMethodGoroutineSkipped(t *testing.T) {
	// Documented limit: method values are not resolved to declarations.
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\ntype T struct{}\n\nfunc (T) Run() { for { println(\"x\") } }\n\nfunc F(t T) { go t.Run() }\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if got := rules(rep)["GOROUTINE_NO_STOP"]; got != 0 {
		t.Fatalf("want 0 GOROUTINE_NO_STOP for method value (documented skip), got %d", got)
	}
}

func TestTypedNamedGoroutineNoBodyDecl(t *testing.T) {
	// worker is implemented in assembly: its declaration has no body.
	// Typed named-goroutine resolution must not panic on it.
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nfunc worker()\n\nfunc F() { go worker() }\n")
	write(t, dir, "worker.s", "#include \"textflag.h\"\n\nTEXT ·worker(SB), NOSPLIT, $0-0\n\tRET\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if rep.TypedError != "" {
		t.Fatalf("asm-backed declaration must type-check, got TypedError %q", rep.TypedError)
	}
	if got := rules(rep)["GOROUTINE_NO_STOP"]; got != 0 {
		t.Fatalf("want 0 GOROUTINE_NO_STOP for body-less declaration, got %d", got)
	}
}

func TestTypedNamedGoroutineAliasedExitExempt(t *testing.T) {
	// o "os" alias: the worker exits via o.Exit(1), which the AST pass
	// now resolves; typed named-goroutine detection must resolve it too.
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nimport o \"os\"\n\nfunc worker() {\n\tfor {\n\t\to.Exit(1)\n\t}\n}\n\nfunc F() { go worker() }\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if got := rules(rep)["GOROUTINE_NO_STOP"]; got != 0 {
		t.Fatalf("want 0 GOROUTINE_NO_STOP for aliased os.Exit worker, got %d (%+v)", got, rep.Findings)
	}
	if got := rules(rep)["EXIT_IN_LIB"]; got != 1 {
		t.Fatalf("want EXIT_IN_LIB=1 from AST alias resolution, got %d", got)
	}
}

func TestTypedScoreDeductsLoadFailure(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nvar _ = undefinedThing\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if rep.TypedError == "" {
		t.Fatalf("want TypedError, got %+v", rep)
	}
	if len(rep.Findings) != 0 {
		t.Fatalf("want AST-clean fixture, got %+v", rep.Findings)
	}
	if rep.Score != 92 {
		t.Fatalf("want score 92 (one error deducted for typed load failure), got %d", rep.Score)
	}
	if !rep.Blocking {
		t.Fatal("want Blocking=true")
	}
}

func TestTypedModeReportsLoadErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.24\n")
	write(t, dir, "broken.go", "package lib\n\nfunc {\n")
	rep, err := Run(Options{CWD: dir, Typed: true})
	if err != nil {
		t.Fatalf("typed load failure must degrade to TypedError, not abort Run: %v", err)
	}
	if rep.TypedError == "" {
		t.Fatal("want TypedError set for a broken package in typed mode")
	}
	if !rep.Blocking {
		t.Fatal("want Blocking=true when TypedError is set")
	}
}

func TestTypedModeLoadFailureKeepsASTFindings(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nfunc F() { panic(\"x\") }\n\nvar _ = undefinedThing\n")
	rep := mustRun(t, Options{CWD: dir, Typed: true})
	if rep.TypedError == "" {
		t.Fatalf("want TypedError set, got %+v", rep)
	}
	if got := rules(rep)["PROD_PANIC"]; got != 1 {
		t.Fatalf("want AST PROD_PANIC preserved, got %d (%+v)", got, rep.Findings)
	}
	if !rep.Blocking {
		t.Fatal("want Blocking=true when TypedError is set")
	}
}
