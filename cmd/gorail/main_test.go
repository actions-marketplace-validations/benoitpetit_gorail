package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benoitpetit/gorail/internal/audit"
	"github.com/benoitpetit/gorail/internal/doctor"
	"github.com/benoitpetit/gorail/internal/scaffold"
)

func TestScaffoldAuditEndToEnd(t *testing.T) {
	dir := t.TempDir()
	for _, kind := range []string{"cli", "lib", "service", "workspace"} {
		var out, errb bytes.Buffer
		if code := run([]string{"new", kind, "demo-" + kind, "--cwd", dir}, &out, &errb); code != 0 {
			t.Fatalf("new %s: code %d: %s", kind, code, errb.String())
		}
		projDir := filepath.Join(dir, "demo-"+kind)
		out.Reset()
		if code := run([]string{"audit", "--cwd", projDir}, &out, &errb); code != 0 {
			t.Fatalf("audit %s: code %d: %s", kind, code, out.String())
		}
		if kind == "workspace" {
			for _, sub := range []string{"app", "lib"} {
				cmd := exec.CommandContext(context.Background(), "go", "test", "./...")
				cmd.Dir = filepath.Join(projDir, sub)
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go test workspace/%s: %v\n%s", sub, err, b)
				}
			}
			continue
		}
		cmd := exec.CommandContext(context.Background(), "go", "test", "./...")
		cmd.Dir = projDir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go test %s: %v\n%s", kind, err, b)
		}
	}
}

func TestUnknownCommandAndHelp(t *testing.T) {
	var out, errb bytes.Buffer
	if run([]string{"bogus"}, &out, &errb) != 2 {
		t.Fatal("unknown command must exit 2")
	}
	out.Reset()
	if run([]string{"help"}, &out, &errb) != 0 || !strings.Contains(out.String(), "Usage:") {
		t.Fatal("help must print usage")
	}
	for _, line := range []string{
		"▄▄▄ ▄▄  ▄▄  ▄▄  ▄ ▄",
		"█ ▄ █ █ █▄▀ █▄█ █ █",
		"▀▄█ ▀▄▀ █ █ █ █ ▄ █▄▄",
		"Go project guardrails for developers and AI agents",
		"\n  audit               zero-compile AST scan, score 0-100",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("help is missing %q", line)
		}
	}
}

func TestSubcommandHelpExitsSuccessfully(t *testing.T) {
	for _, command := range []string{"audit", "gate", "clean", "new", "init", "install", "doctor"} {
		t.Run(command, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := run([]string{command, "--help"}, &out, &errb); code != 0 {
				t.Fatalf("--help must exit 0, got %d: %s", code, errb.String())
			}
			if !strings.Contains(out.String()+errb.String(), "Usage") {
				t.Fatal("--help must print usage")
			}
		})
	}
}

func TestAuditJSON(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "x.go", "package x\n")
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--cwd", dir, "--json"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	var rep audit.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Score != 100 {
		t.Fatalf("want score 100, got %+v", rep)
	}
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAuditFormats(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "x.go", "package x\n")
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--cwd", dir, "--format", "sarif"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["version"] != "2.1.0" {
		t.Fatalf("want SARIF 2.1.0, got %v", doc["version"])
	}
	out.Reset()
	if code := run([]string{"audit", "--cwd", dir, "--format", "xml"}, &out, &errb); code != 2 {
		t.Fatal("an unknown format must exit 2")
	}
}

func TestAuditStyleFlag(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "many.go", `package lib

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
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--cwd", dir, "--style", "--json"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	var rep audit.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range rep.Findings {
		found = found || f.Rule == "ANY_DENSITY"
	}
	if !found {
		t.Fatal("--style must enable ANY_DENSITY")
	}
}

func TestAuditTextOutput(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "lib.go", "package lib\n\nfunc F() { panic(\"x\") }\n")
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--cwd", dir}, &out, &errb); code != 2 {
		t.Fatalf("a blocking finding must exit 2, got %d", code)
	}
	if s := out.String(); !strings.Contains(s, "[error/PROD_PANIC]") || !strings.Contains(s, "score ") {
		t.Fatalf("unexpected text output: %s", s)
	}
}

func TestListRules(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--list-rules"}, &out, &errb); code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, r := range []string{"PROD_PANIC", "GOROUTINE_NO_STOP", "REPLACE_DIRECTIVE"} {
		if !strings.Contains(out.String(), r) {
			t.Errorf("missing rule %s", r)
		}
	}
}

func TestNewJSON(t *testing.T) {
	dir := t.TempDir()
	var out, errb bytes.Buffer
	if code := run([]string{"new", "cli", "demo", "--cwd", dir, "--json"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	var rep scaffold.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Kind != "cli" || rep.Name != "demo" || len(rep.Files) == 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

func TestNewUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"new", "cli"}, &out, &errb); code != 2 {
		t.Fatal("missing name must exit 2")
	}
	if !strings.Contains(errb.String(), "usage: gorail new") {
		t.Fatalf("want usage on stderr, got %s", errb.String())
	}
}

func TestInitText(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module x\n\ngo 1.24\n")
	var out, errb bytes.Buffer
	if code := run([]string{"init", "--cwd", dir}, &out, &errb); code != 0 {
		t.Fatalf("code %d", code)
	}
	s := out.String()
	if !strings.Contains(s, "would create") || !strings.Contains(s, "dry run; pass --apply to write") {
		t.Fatalf("unexpected output: %s", s)
	}
}

func TestInstallText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"install", "--all"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	for _, agent := range []string{"claude", "opencode", "hermes"} {
		if !strings.Contains(out.String(), "installed "+agent) {
			t.Fatalf("missing %s in output: %s", agent, out.String())
		}
	}
}

func TestInstallTargets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"install", "--target", "codex,hermes"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	s := out.String()
	if !strings.Contains(s, "installed codex") || !strings.Contains(s, "installed hermes") {
		t.Fatalf("want codex and hermes: %s", s)
	}
	if strings.Contains(s, "installed claude") {
		t.Fatalf("claude was not requested: %s", s)
	}
}

func TestInstallList(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"install", "--list"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	for _, agent := range []string{"claude", "opencode", "hermes", "agents"} {
		if !strings.Contains(out.String(), agent) {
			t.Fatalf("target %s is not listed: %s", agent, out.String())
		}
	}
}

func TestInstallUnknownTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"install", "--target", "nope"}, &out, &errb); code != 2 {
		t.Fatalf("an unknown target must exit 2, got %d", code)
	}
	if !strings.Contains(errb.String(), "unknown agent") {
		t.Fatalf("want an unknown-agent error: %s", errb.String())
	}
}

func TestDoctorText(t *testing.T) {
	t.Setenv("GOCACHE", t.TempDir())
	t.Setenv("GOMODCACHE", t.TempDir())
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module x\n\ngo 1.24\n")
	var out, errb bytes.Buffer
	if code := run([]string{"doctor", "--cwd", dir}, &out, &errb); code != 0 {
		t.Fatalf("code %d", code)
	}
	s := out.String()
	if !strings.Contains(s, "compiler and toolchain") || !strings.Contains(s, "NO_GOLANGCI_CONFIG") {
		t.Fatalf("unexpected output: %s", s)
	}
}

func TestDoctorInstallHintText(t *testing.T) {
	var out bytes.Buffer
	writeDoctorText(&out, &doctor.Report{Tools: []doctor.Tool{
		{Name: "gotestsum", Purpose: "readable test output", InstallHint: "go install gotest.tools/gotestsum@latest"},
		{Name: "staticcheck", Found: true, Runnable: true, Purpose: "extra static analysis", InstallHint: "must not be shown"},
		{Name: "unknown", Purpose: "no known installation"},
	}})
	text := out.String()
	missing := strings.Index(text, "missing gotestsum")
	hint := strings.Index(text, "install: go install gotest.tools/gotestsum@latest")
	found := strings.Index(text, "ok      staticcheck")
	if missing < 0 || hint < missing || found < hint {
		t.Fatalf("missing tool hint should appear under its status and before found tools:\n%s", text)
	}
	if strings.Contains(text, "must not be shown") || strings.Count(text, "install:") != 1 {
		t.Fatalf("only the missing tool with a hint should show an install line:\n%s", text)
	}
}

func TestDoctorTextBrokenTool(t *testing.T) {
	var out bytes.Buffer
	writeDoctorText(&out, &doctor.Report{Tools: []doctor.Tool{
		{Name: "go", Found: true, Runnable: false, Purpose: "compiler and toolchain"},
		{Name: "gofmt", Found: true, Runnable: true, Purpose: "formatting gate"},
	}})
	text := out.String()
	if !strings.Contains(text, "broken  go") {
		t.Fatalf("broken go must render with broken marker:\n%s", text)
	}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == "go" && fields[0] != "broken" {
			t.Fatalf("go line must carry the broken marker, got %q", line)
		}
	}
	if !strings.Contains(text, "ok      gofmt") {
		t.Fatalf("runnable gofmt must render ok:\n%s", text)
	}
}

func TestCleanText(t *testing.T) {
	t.Setenv("GOCACHE", t.TempDir())
	t.Setenv("GOMODCACHE", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"clean"}, &out, &errb); code != 0 {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(out.String(), "GOCACHE") || !strings.Contains(out.String(), "go clean -cache -testcache") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestCleanTextSkipped(t *testing.T) {
	t.Setenv("GOCACHE", t.TempDir())
	t.Setenv("GOMODCACHE", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"clean", "--apply", "--min-mb", "1024"}, &out, &errb); code != 0 {
		t.Fatalf("code %d (%s)", code, errb.String())
	}
	if !strings.Contains(out.String(), "skipped: GOCACHE below threshold") {
		t.Fatalf("text output must explain the skip:\n%s", out.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"clean", "--min-mb", "1024"}, &out, &errb); code != 0 {
		t.Fatalf("dry-run code %d (%s)", code, errb.String())
	}
	if !strings.Contains(out.String(), "would skip: GOCACHE below threshold") {
		t.Fatalf("dry-run must use would-skip wording:\n%s", out.String())
	}
}

func TestAuditTypedFailureText(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/x\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n\nfunc F() { panic(\"x\") }\n\nvar _ = undefinedThing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--typed", "--cwd", dir}, &out, &errb); code != 2 {
		t.Fatalf("want exit 2, got %d (%s)", code, out.String())
	}
	text := out.String()
	if !strings.Contains(text, "PROD_PANIC") || !strings.Contains(text, "typed_error:") || !strings.Contains(text, "undefinedThing") {
		t.Fatalf("want AST finding and typed_error in text output:\n%s", text)
	}
}

func TestAuditEmptyDirExit2(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--cwd", t.TempDir()}, &out, &errb); code != 2 {
		t.Fatalf("want exit 2 on empty dir, got %d (%s)", code, out.String())
	}
	if !strings.Contains(errb.String(), "no scannable Go files") {
		t.Fatalf("want no-scannable-files error on stderr, got %q", errb.String())
	}
}

func TestVersionFlag(t *testing.T) {
	old := version
	version = "1.2.3"
	defer func() { version = old }()
	var out, errb bytes.Buffer
	code := run([]string{"--version"}, &out, &errb)
	if code != 0 || out.String() != "gorail 1.2.3\n" {
		t.Fatalf("want exit 0 and %q, got code=%d out=%q err=%q", "gorail 1.2.3\n", code, out.String(), errb.String())
	}
	for _, arg := range []string{"-version", "version"} {
		out.Reset()
		errb.Reset()
		if code := run([]string{arg}, &out, &errb); code != 0 || out.String() != "gorail 1.2.3\n" {
			t.Fatalf("%s: want exit 0 and version line, got code=%d out=%q", arg, code, out.String())
		}
	}
}

func TestNewKindsAuditClean(t *testing.T) {
	for _, kind := range scaffold.Kinds {
		dir := t.TempDir()
		var out, errb bytes.Buffer
		if code := run([]string{"new", kind, "demo", "--cwd", dir}, &out, &errb); code != 0 {
			t.Fatalf("new %s: code %d: %s", kind, code, errb.String())
		}
		proj := filepath.Join(dir, "demo")
		out.Reset()
		errb.Reset()
		if code := run([]string{"audit", "--typed", "--strict", "--cwd", proj}, &out, &errb); code != 0 {
			t.Fatalf("%s: typed audit exit %d:\n%s%s", kind, code, out.String(), errb.String())
		}
	}
}

func TestNewWorkspaceGate(t *testing.T) {
	dir := t.TempDir()
	var out, errb bytes.Buffer
	if code := run([]string{"new", "workspace", "demo", "--cwd", dir}, &out, &errb); code != 0 {
		t.Fatalf("new workspace: code %d: %s", code, errb.String())
	}
	proj := filepath.Join(dir, "demo")
	out.Reset()
	errb.Reset()
	// Exit code may be 2 from environment-specific steps (e.g. a broken
	// govulncheck shim); what must hold is that the gate accepted the
	// workspace layout instead of failing top-level with "no go.mod".
	_ = run([]string{"gate", "--json", "--allow-degraded", "--cwd", proj}, &out, &errb)
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("gate JSON: %v (%s)", err, out.String())
	}
	if v, ok := doc["error"]; ok && v != "" {
		t.Fatalf("gate must accept a go.work workspace top-level, got error %v", v)
	}
	steps, ok := doc["gates"].([]any)
	if !ok {
		t.Fatalf("want gates array, got %T", doc["gates"])
	}
	found := false
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok || step["name"] != "app/test" {
			continue
		}
		status := step["status"]
		output, _ := step["output"].(string)
		found = status == "pass" || (status == "degraded" && strings.Contains(output, "race detector unavailable"))
	}
	if !found {
		t.Fatalf("want app/test to pass or report unavailable race support, got %v", steps)
	}
}

func TestUnknownFlag(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"audit", "--bogus"}, &out, &errb); code != 2 {
		t.Fatal("an unknown flag must exit 2")
	}
}
