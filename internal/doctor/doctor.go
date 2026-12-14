// Package doctor audits the Go toolchain, cache layout and project config.
package doctor

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/benoitpetit/gorail/internal/audit"
)

// Tool describes one optional or required binary.
type Tool struct {
	Name        string `json:"name"`
	Required    bool   `json:"required"`
	Found       bool   `json:"found"`
	Runnable    bool   `json:"runnable"`
	Version     string `json:"version,omitempty"`
	Purpose     string `json:"purpose"`
	InstallHint string `json:"install_hint,omitempty"`
}

// Issue is a blocking conflict or a non-blocking warning.
type Issue struct {
	Code     string `json:"code"`
	Blocking bool   `json:"blocking"`
	Message  string `json:"message"`
}

// Report is the doctor result.
type Report struct {
	CWD        string            `json:"cwd"`
	Tools      []Tool            `json:"tools"`
	Env        map[string]string `json:"env"`
	CacheBytes map[string]int64  `json:"cache_bytes"`
	Project    map[string]bool   `json:"project_files"`
	Issues     []Issue           `json:"issues"`
	ExitCode   int               `json:"exit_code"`
}

var toolList = []Tool{
	{Name: "go", Required: true, Purpose: "compiler and toolchain"},
	{Name: "gofmt", Required: true, Purpose: "formatting gate"},
	{Name: "golangci-lint", Purpose: "lint gate (v2)", InstallHint: "go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest"},
	{Name: "govulncheck", Purpose: "vulnerability gate", InstallHint: "go install golang.org/x/vuln/cmd/govulncheck@latest"},
	{Name: "goimports", Purpose: "import grouping", InstallHint: "go install golang.org/x/tools/cmd/goimports@latest"},
	{Name: "gotestsum", Purpose: "readable test output", InstallHint: "go install gotest.tools/gotestsum@latest"},
	{Name: "air", Purpose: "hot reload for services", InstallHint: "go install github.com/air-verse/air@latest (requires Go 1.25+)"},
	{Name: "gow", Purpose: "watch and re-run go commands", InstallHint: "go install github.com/mitranim/gow@latest"},
	{Name: "gremlins", Purpose: "mutation testing (on demand)", InstallHint: "go install github.com/go-gremlins/gremlins/cmd/gremlins@latest"},
	{Name: "just", Purpose: "task runner for the generated justfile", InstallHint: "https://just.systems/man/en/chapter_4.html#installation"},
}

// Run inspects the machine and the project at cwd.
func Run(cwd string) *Report {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = cwd
	}
	r := &Report{CWD: abs, Env: map[string]string{}, CacheBytes: map[string]int64{}, Project: map[string]bool{}, Issues: []Issue{}}

	for _, t := range toolList {
		_, lookErr := exec.LookPath(t.Name)
		t.Found = lookErr == nil
		if t.Found && t.Name == "go" {
			if v, err := goVersion(); err != nil {
				r.add("TOOL_NOT_RUNNABLE", false, "go found on PATH but runnable probe failed: "+err.Error())
			} else {
				t.Version = v
				t.Runnable = true
			}
		} else if t.Found {
			if version, probeErr := probeTool(t.Name); probeErr != nil {
				r.add("TOOL_NOT_RUNNABLE", false, t.Name+" found on PATH but runnable probe failed: "+probeErr.Error())
			} else {
				t.Version = version
				t.Runnable = true
			}
		}
		if t.Runnable {
			t.InstallHint = ""
		}
		r.Tools = append(r.Tools, t)
		if t.Required && !t.Found {
			r.add("MISSING_"+strings.ToUpper(t.Name), true, t.Name+" is required but not on PATH")
		}
	}

	for _, k := range []string{"GOFLAGS", "GOCACHE", "GOMODCACHE", "GOTOOLCHAIN", "CGO_ENABLED", "GOCACHEPROG"} {
		if v := goOut("env", k); v != "" {
			r.Env[k] = v
		}
	}
	for _, k := range []string{"GOCACHE", "GOMODCACHE"} {
		if dir := r.Env[k]; dir != "" {
			r.CacheBytes[k] = dirSize(dir)
		}
	}

	for _, f := range []string{"go.mod", "go.sum", "go.work", ".golangci.yml", "justfile", ".gorail/project.json", ".github/workflows/ci.yml"} {
		_, statErr := os.Stat(filepath.Join(abs, filepath.FromSlash(f)))
		r.Project[f] = statErr == nil
	}

	r.checkProject(abs)
	for _, i := range r.Issues {
		if i.Blocking {
			r.ExitCode = 2
		}
	}
	return r
}

func (r *Report) add(code string, blocking bool, msg string) {
	r.Issues = append(r.Issues, Issue{Code: code, Blocking: blocking, Message: msg})
}

func (r *Report) checkProject(cwd string) {
	r.checkGorailConfig(cwd)
	if !r.Project["go.mod"] {
		r.add("NO_GO_MOD", false, "no go.mod in "+cwd+"; run `gorail new` or `go mod init`")
		return
	}
	flags := r.Env["GOFLAGS"]
	if strings.Contains(flags, "-mod=vendor") {
		if _, err := os.Stat(filepath.Join(cwd, "vendor")); err != nil {
			r.add("VENDOR_FLAG_NO_VENDOR", true, "GOFLAGS has -mod=vendor but there is no vendor/ directory")
		}
	}
	if strings.Contains(flags, "-race") && r.Env["CGO_ENABLED"] == "0" {
		r.add("RACE_WITHOUT_CGO", true, "GOFLAGS has -race but CGO_ENABLED=0; the race detector needs cgo")
	}
	if want := goDirective(cwd); want != "" && r.Env["GOTOOLCHAIN"] == "local" {
		if have := goOut("env", "GOVERSION"); versionLess(have, want) {
			r.add("TOOLCHAIN_TOO_OLD", true, "go.mod needs go "+want+" but local toolchain is "+have+" and GOTOOLCHAIN=local")
		}
	}
	if !r.Project[".golangci.yml"] {
		r.add("NO_GOLANGCI_CONFIG", false, "no .golangci.yml; run `gorail init --apply`")
	}
}

// checkGorailConfig validates .gorail/project.json independently of the
// go.mod checks: a workspace root has no go.mod but its config still
// matters, and read failures must be reported, not dropped.
func (r *Report) checkGorailConfig(cwd string) {
	if !r.Project[".gorail/project.json"] {
		r.add("NO_GORAIL_CONFIG", false, "no .gorail/project.json; run `gorail init --apply`")
		return
	}
	data, err := os.ReadFile(filepath.Join(cwd, ".gorail", "project.json"))
	if err != nil {
		r.add("INVALID_PROJECT_CONFIG", false, "cannot read .gorail/project.json: "+err.Error())
		return
	}
	_, warns := audit.ParseProjectConfig(data)
	for _, w := range warns {
		r.add("INVALID_PROJECT_CONFIG", false, w)
	}
}

// versionProbeArgs are the runnable probes for tools that reject
// --version (verified against the real binaries): usage (-h) or -v
// proves the binary executes; only --version probes yield a version.
var versionProbeArgs = map[string][]string{
	"gofmt":     {"-h"},
	"goimports": {"-h"},
	"gow":       {"-h"},
	"air":       {"-v"},
}

// probeTool runs a cheap runnable probe for name. It returns the version
// string for --version probes, "" for usage probes, and an error when the
// binary cannot execute (broken shim, crash, timeout). Exit code 2 with
// usage output counts as runnable: that is how goimports answers -h.
func probeTool(name string) (string, error) {
	args, usageProbe := versionProbeArgs[name]
	if !usageProbe {
		args = []string{"--version"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 && strings.Contains(strings.ToLower(buf.String()), "usage") {
			return "", nil
		}
		return "", err
	}
	if usageProbe {
		return "", nil
	}
	lines := strings.Split(buf.String(), "\n")
	pick := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if pick == "" {
			pick = line
		}
		if strings.Contains(strings.ToLower(line), "version") {
			pick = line
			break
		}
	}
	if runes := []rune(pick); len(runes) > 120 {
		pick = string(runes[:120])
	}
	return pick, nil
}

func goDirective(cwd string) string {
	data, err := os.ReadFile(filepath.Join(cwd, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "go" {
			return f[1]
		}
	}
	return ""
}

// versionLess compares "go1.22.3" style (have) with "1.22" style (want).
func versionLess(have, want string) bool {
	h, w := parts(strings.TrimPrefix(have, "go")), parts(want)
	for i := 0; i < len(w); i++ {
		hv := 0
		if i < len(h) {
			hv = h[i]
		}
		if hv != w[i] {
			return hv < w[i]
		}
	}
	return false
}

func parts(v string) []int {
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}

// goVersion runs `go version` with a short bound so a hanging shim
// cannot hang doctor.
func goVersion() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "version").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func goOut(args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// sizeBudget bounds how long a cache measurement may take.
const sizeBudget = 4 * time.Second

func dirSize(dir string) int64 {
	var total int64
	deadline := time.Now().Add(sizeBudget)
	// Errors on single entries only make the size approximate.
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error { //nolint:errcheck // best-effort size
		if time.Now().After(deadline) {
			return fs.SkipAll
		}
		if err != nil {
			return fs.SkipDir //nolint:nilerr // unreadable entries only make the size approximate
		}
		if d.IsDir() {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// DirSize measures dir (lower bound when the time budget is hit); used by clean.
func DirSize(dir string) int64 { return dirSize(dir) }
