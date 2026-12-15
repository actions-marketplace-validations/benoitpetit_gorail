package audit

import (
	"strings"
	"testing"
)

func severityByRule(r *Report) map[string]Severity {
	m := map[string]Severity{}
	for _, f := range r.Findings {
		m[f.Rule] = f.Severity
	}
	return m
}

func TestInvariantRulesAreErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import (
	"context"
	"fmt"
	"os"
	"time"
)

func F(ctx context.Context) error {
	f, _ := os.Open("x")
	_ = f
	_ = context.Background()
	go func() {
		for {
			select {
			case <-time.After(time.Second):
			}
		}
	}()
	err := fmt.Errorf("x")
	return fmt.Errorf("wrap: %v", err)
}
`)
	sev := severityByRule(mustRun(t, Options{CWD: dir}))
	for _, r := range []string{"BLANK_ERROR_DROP", "CTX_BACKGROUND", "ERRORF_NO_WRAP", "GOROUTINE_NO_STOP"} {
		if sev[r] != SevError {
			t.Errorf("%s severity = %q, want error", r, sev[r])
		}
	}
}

func TestDiscardNeedsReason(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "os"

func F() {
	f, _ := os.Open("x") // TODO
	_ = f
	g, _ := os.Open("y") //nolint:errcheck // optional config file
	_ = g
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["BLANK_ERROR_DROP"] != 1 {
		t.Fatalf("want only the TODO discard flagged, got %v", got)
	}
}

func TestContextBackgroundInHTTPHandler(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import (
	"context"
	"net/http"
)

func H(w http.ResponseWriter, r *http.Request) {
	_ = context.Background()
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["CTX_BACKGROUND"] != 1 {
		t.Fatalf("want CTX_BACKGROUND in a handler, got %v", got)
	}
}

func TestInitBodyInspection(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", `package lib

import "flag"

func init() { flag.String("x", "", "x") }
`)
	write(t, dir, "b.go", `package lib

var db int

func connect() int { return 1 }

func init() { db = connect() }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["INIT_SIDE_EFFECT"] != 1 {
		t.Fatalf("want only the connect() init flagged, got %v", got)
	}
}

func TestGoStatementInLoop(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.22\n")
	write(t, dir, "lib.go", `package lib

func F(xs []int) {
	for _, x := range xs {
		go func() { _ = x }()
	}
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["GO_IN_LOOP"] != 1 {
		t.Fatalf("want GO_IN_LOOP for a goroutine per item, got %v", got)
	}
}

func TestGoStatementLoopExemptions(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.22\n")
	write(t, dir, "lib.go", `package lib

func F() {
	go func() {
		for {
			return
		}
	}()
}
`)
	got := rules(mustRun(t, Options{CWD: dir}))
	if got["GO_IN_LOOP"] != 0 || got["GOROUTINE_NO_STOP"] != 0 {
		t.Fatalf("a loop inside the goroutine is not a spawn loop, got %v", got)
	}
}

func TestExitInLibrary(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import (
	"log"
	"os"
)

func F() {
	log.Fatal("boom")
	os.Exit(1)
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["EXIT_IN_LIB"] != 2 {
		t.Fatalf("want EXIT_IN_LIB for log.Fatal and os.Exit, got %v", got)
	}
}

func TestExitInMainAllowed(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "main.go", `package main

import (
	"log"
	"os"
)

func main() {
	log.Fatal("boom")
	os.Exit(1)
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["EXIT_IN_LIB"] != 0 {
		t.Fatalf("main may end the process, got %v", got)
	}
}

func TestGoroutineSelectWithoutDone(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

func F(jobs <-chan int) {
	go func() {
		for {
			select {
			case v := <-jobs:
				_ = v
			}
		}
	}()
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["GOROUTINE_NO_STOP"] != 1 {
		t.Fatalf("want GOROUTINE_NO_STOP for a select without a done path, got %v", got)
	}
}

func TestMutexCopyInResult(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "sync"

func New() sync.Mutex { return sync.Mutex{} }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["MUTEX_COPY"] != 1 {
		t.Fatalf("want MUTEX_COPY for a sync value result, got %v", got)
	}
}

func TestTimeTickAndTickerInLoop(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "time"

func F(ch <-chan int) {
	for range ch {
		<-time.Tick(time.Second)
		t := time.NewTicker(time.Second)
		_ = t
	}
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["TIME_AFTER_IN_LOOP"] != 2 {
		t.Fatalf("want Tick and unstopped Ticker flagged, got %v", got)
	}
}

func TestWorkspaceGoModsAudited(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.work", "go 1.22\n\nuse (\n\t./app\n)\n")
	write(t, dir, "app/go.mod", "module x/app\n\ngo 1.21\n\nreplace x/lib => ../lib\n")
	write(t, dir, "app/main.go", `package main

func F(xs []int) {
	for _, v := range xs {
		go func() { _ = v }()
	}
}
`)
	got := rules(mustRun(t, Options{CWD: dir}))
	if got["LOOPVAR_CAPTURE"] != 1 {
		t.Fatalf("want the nested module's go version applied, got %v", got)
	}
	if got["REPLACE_DIRECTIVE"] != 0 {
		t.Fatalf("a workspace-relative replace is not a finding, got %v", got)
	}
	write(t, dir, "app/go.mod", "module x/app\n\ngo 1.21\n\nreplace x/lib => example.com/lib v1.0.0\n")
	got = rules(mustRun(t, Options{CWD: dir}))
	if got["REPLACE_DIRECTIVE"] != 1 {
		t.Fatalf("want REPLACE_DIRECTIVE for a module replace, got %v", got)
	}
}

func TestAnyDensityOnlyInStyle(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "many.go", `package lib

var A any
var B any
var C any
var D any
var E any
var F any
var G any
var H any
var I any
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["ANY_DENSITY"] != 0 {
		t.Fatalf("ANY_DENSITY must be off by default, got %v", got)
	}
	if got := rules(mustRun(t, Options{CWD: dir, Style: true})); got["ANY_DENSITY"] != 1 {
		t.Fatalf("ANY_DENSITY must fire with Style, got %v", got)
	}
}

func TestRuleSeverityOverride(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "fmt"

func F() { fmt.Println("x") }
`)
	write(t, dir, ".gorail/project.json", `{"rules":{"PRINT_IN_LIB":"error"}}`)
	if sev := severityByRule(mustRun(t, Options{CWD: dir})); sev["PRINT_IN_LIB"] != SevError {
		t.Fatalf("override to error not applied, got %v", sev)
	}
	write(t, dir, ".gorail/project.json", `{"rules":{"PRINT_IN_LIB":"off"}}`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["PRINT_IN_LIB"] != 0 {
		t.Fatalf("override to off not applied, got %v", got)
	}
}

func TestSARIF(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

func F() { panic("x") }
`)
	rep := mustRun(t, Options{CWD: dir})
	doc := ToSARIF(rep)
	if doc["version"] != "2.1.0" {
		t.Fatalf("want SARIF 2.1.0, got %v", doc["version"])
	}
	runs, ok := doc["runs"].([]any)
	if !ok || len(runs) != 1 {
		t.Fatalf("want one run, got %v", doc["runs"])
	}
	runMap, ok := runs[0].(map[string]any)
	if !ok {
		t.Fatalf("run is not an object: %v", runs[0])
	}
	results, ok := runMap["results"].([]any)
	if !ok {
		t.Fatalf("results is not a list: %v", runMap["results"])
	}
	if len(results) != len(rep.Findings) {
		t.Fatalf("want %d results, got %d", len(rep.Findings), len(results))
	}
	first, ok := results[0].(map[string]any)
	if !ok {
		t.Fatalf("result is not an object: %v", results[0])
	}
	if first["ruleId"] != "PROD_PANIC" || first["level"] != "error" {
		t.Fatalf("unexpected first result: %v", first)
	}
}

func TestDeferCloseAfterWrite(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "os"

func F() error {
	f, err := os.Create("x")
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write([]byte("x"))
	return err
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["DEFER_CLOSE_UNCHECKED"] != 1 {
		t.Fatalf("want DEFER_CLOSE_UNCHECKED after a write, got %v", got)
	}
}

func TestDeferCloseReadOnlyExempt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "os"

func F() error {
	f, err := os.Open("x")
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Read(make([]byte, 1))
	return err
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["DEFER_CLOSE_UNCHECKED"] != 0 {
		t.Fatalf("a read-only close is exempt, got %v", got)
	}
}

func TestScannerErrUnchecked(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "bufio"

func F(sc *bufio.Scanner) {
	for sc.Scan() {
		_ = sc.Text()
	}
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["SCANNER_ERR_UNCHECKED"] != 1 {
		t.Fatalf("want SCANNER_ERR_UNCHECKED, got %v", got)
	}
}

func TestScannerErrChecked(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "bufio"

func F(sc *bufio.Scanner) error {
	for sc.Scan() {
		_ = sc.Text()
	}
	return sc.Err()
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["SCANNER_ERR_UNCHECKED"] != 0 {
		t.Fatalf("Err() is checked, got %v", got)
	}
}

func TestTimeTickOutsideLoop(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "time"

func F() <-chan time.Time { return time.Tick(time.Second) }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["TIME_TICK"] != 1 {
		t.Fatalf("want TIME_TICK, got %v", got)
	}
}

func TestHTTPGetWithoutTimeout(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "net/http"

func F(url string) (*http.Response, error) { return http.Get(url) }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["HTTP_NO_TIMEOUT"] != 1 {
		t.Fatalf("want HTTP_NO_TIMEOUT, got %v", got)
	}
}

func TestErrorsNewSprintf(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import (
	"errors"
	"fmt"
)

func F(n int) error { return errors.New(fmt.Sprintf("bad %d", n)) }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["ERROR_NEW_SPRINTF"] != 1 {
		t.Fatalf("want ERROR_NEW_SPRINTF, got %v", got)
	}
}

func TestWaitGroupAddInGoroutine(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "sync"

func F(xs []int) {
	var wg sync.WaitGroup
	for range xs {
		go func() {
			wg.Add(1)
			defer wg.Done()
		}()
	}
	wg.Wait()
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["WG_ADD_IN_GOROUTINE"] != 1 {
		t.Fatalf("want WG_ADD_IN_GOROUTINE, got %v", got)
	}
}

func TestWaitGroupAddOutsideExempt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "sync"

func F() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
	}()
	wg.Wait()
}
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["WG_ADD_IN_GOROUTINE"] != 0 {
		t.Fatalf("Add before the goroutine is the correct pattern, got %v", got)
	}
}

func TestTLSInsecureSkipVerify(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "crypto/tls"

func F() *tls.Config { return &tls.Config{InsecureSkipVerify: true} }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["TLS_INSECURE"] != 1 {
		t.Fatalf("want TLS_INSECURE, got %v", got)
	}
}

func TestTLSVerifiedExempt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import "crypto/tls"

func F() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS12} }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["TLS_INSECURE"] != 0 {
		t.Fatalf("a verified config is fine, got %v", got)
	}
}

func TestReadAllBody(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import (
	"io"
	"net/http"
)

func F(r *http.Request) ([]byte, error) { return io.ReadAll(r.Body) }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["READALL_BODY"] != 1 {
		t.Fatalf("want READALL_BODY, got %v", got)
	}
}

func TestReadAllFileExempt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lib.go", `package lib

import (
	"io"
	"os"
)

func F(f *os.File) ([]byte, error) { return io.ReadAll(f) }
`)
	if got := rules(mustRun(t, Options{CWD: dir})); got["READALL_BODY"] != 0 {
		t.Fatalf("a file read is not a body, got %v", got)
	}
}

func TestReadAllBodyViaVariable(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nimport (\n\t\"io\"\n\t\"net/http\"\n)\n\nfunc G(r *http.Request) {\n\tvar b io.Reader = r.Body\n\t_, _ = io.ReadAll(b)\n}\n")
	if got := rules(mustRun(t, Options{CWD: dir})); got["READALL_BODY"] != 1 {
		t.Fatalf("want READALL_BODY for body held in a variable, got %v", got)
	}
}

func TestReadAllBodyVariableScope(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
	write(t, dir, "x.go", "package x\n\nimport (\n\t\"io\"\n\t\"net/http\"\n)\n\nfunc G(r *http.Request) io.Reader {\n\tvar b io.Reader = r.Body\n\treturn b\n}\n\nfunc H(b io.Reader) {\n\tc := b\n\t_, _ = io.ReadAll(c)\n}\n")
	if got := rules(mustRun(t, Options{CWD: dir})); got["READALL_BODY"] != 0 {
		t.Fatalf("want no READALL_BODY outside the assigning function, got %v", got)
	}
}

func TestSanitizeConfigUnknownEntries(t *testing.T) {
	cases := []struct{ name, config, want string }{
		{"waiver-unknown-rule", "{\"waivers\":[{\"rule\":\"PROD_PANCS\",\"path\":\"x.go\",\"reason\":\"typo\"}]}\n", "unknown rule"},
		{"rules-unknown-rule", "{\"rules\":{\"PROD_PANCS\":\"off\"}}\n", "unknown rule"},
		{"severity-bogus", "{\"rules\":{\"PROD_PANIC\":\"blocking\"}}\n", "invalid severity"},
		{"severity-uppercase", "{\"rules\":{\"PROD_PANIC\":\"WARN\"}}\n", "invalid severity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "go.mod", "module example.com/x\n\ngo 1.24\n")
			write(t, dir, "x.go", "package x\n\nfunc F() { panic(\"x\") }\n")
			write(t, dir, ".gorail/project.json", tc.config)
			rep := mustRun(t, Options{CWD: dir})
			joined := strings.Join(rep.ConfigWarnings, "\n")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("want config warning containing %q, got %v", tc.want, rep.ConfigWarnings)
			}
			if got := severityByRule(rep)["PROD_PANIC"]; got != SevError {
				t.Fatalf("want PROD_PANIC still error, got %q (%+v)", got, rep.Findings)
			}
		})
	}
}

func TestSARIFTypedError(t *testing.T) {
	rep := &Report{
		TypedError: "typed load: boom",
		Findings:   []Finding{{Rule: "PROD_PANIC", Severity: SevError, File: "x.go", Line: 3, Message: "panic"}},
	}
	doc := ToSARIF(rep)
	runs, ok := doc["runs"].([]any)
	if !ok || len(runs) != 1 {
		t.Fatalf("want one run, got %v", doc["runs"])
	}
	runMap, ok := runs[0].(map[string]any)
	if !ok {
		t.Fatalf("run is not an object: %v", runs[0])
	}
	results, _ := runMap["results"].([]any)
	foundResult := false
	for _, raw := range results {
		if res, ok := raw.(map[string]any); ok && res["ruleId"] == "TYPED_LOAD" {
			foundResult = true
		}
	}
	if !foundResult {
		t.Fatalf("want TYPED_LOAD result in SARIF, got %v", results)
	}
	tool, _ := runMap["tool"].(map[string]any)
	driver, _ := tool["driver"].(map[string]any)
	rulesList, _ := driver["rules"].([]any)
	foundRule := false
	for _, raw := range rulesList {
		if rule, ok := raw.(map[string]any); ok && rule["id"] == "TYPED_LOAD" {
			foundRule = true
		}
	}
	if !foundRule {
		t.Fatalf("want TYPED_LOAD rule descriptor, got %v", rulesList)
	}
}

func TestHasInfiniteLoopNilBody(t *testing.T) {
	v := &visitor{}
	if v.hasInfiniteLoopWithoutExit(nil) {
		t.Fatal("nil body must not be reported as an infinite loop")
	}
}

func TestBlankErrorDropPureCallIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.22\n")
	write(t, dir, "lib.go", `package lib

import "time"

func F() {
	_ = time.Now()
}
`)
	rep := mustRun(t, Options{CWD: dir})
	for _, f := range rep.Findings {
		if f.Rule == "BLANK_ERROR_DROP" {
			t.Fatalf("pure call must not be flagged as an error drop: %+v", f)
		}
	}
	if rep.Errors != 0 {
		t.Fatalf("want 0 errors, got %d: %+v", rep.Errors, rep.Findings)
	}
}

func TestBlankErrorDropKnownMethodIsError(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.22\n")
	write(t, dir, "lib.go", `package lib

import "encoding/json"

func F(v any) {
	var enc json.Encoder
	_ = enc.Encode(v)
}
`)
	rep := mustRun(t, Options{CWD: dir})
	if got := rules(rep)["BLANK_ERROR_DROP"]; got != 1 {
		t.Fatalf("want 1 BLANK_ERROR_DROP, got %d (%+v)", got, rep.Findings)
	}
}

func TestBlankErrorDropKnownFuncIsError(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n\ngo 1.22\n")
	write(t, dir, "lib.go", `package lib

import "flag"

func F() {
	_ = flag.Set("x", "y")
}
`)
	rep := mustRun(t, Options{CWD: dir})
	if got := rules(rep)["BLANK_ERROR_DROP"]; got != 1 {
		t.Fatalf("want 1 BLANK_ERROR_DROP, got %d (%+v)", got, rep.Findings)
	}
}
