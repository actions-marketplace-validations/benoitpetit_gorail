// Package gate runs the verification gate: audit, gofmt, vet, lint, test, vuln, tidy.
package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/benoitpetit/gorail/internal/audit"
)

// Status of a gate step or of the whole run.
type Status string

// Gate statuses. Missing tools are "degraded", never "pass".
const (
	Pass     Status = "pass"
	Fail     Status = "fail"
	Degraded Status = "degraded"
)

// Step is the outcome of one check.
type Step struct {
	Name       string `json:"name"`
	Command    string `json:"command,omitempty"`
	Status     Status `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Output     string `json:"output,omitempty"`
}

// Report is the full gate result.
type Report struct {
	CWD      string `json:"cwd"`
	Status   Status `json:"status"`
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
	Steps    []Step `json:"gates"`
}

// Options control a run.
type Options struct {
	CWD           string
	Timeout       time.Duration
	Strict        bool // audit warnings also block
	AllowDegraded bool // degraded steps do not fail the run
}

// Run executes every gate in order. A directory without go.mod but with a
// go.work is treated as a workspace: every module listed in the work file is
// gated independently and all results are aggregated.
func Run(opts Options) *Report {
	cwd, err := filepath.Abs(opts.CWD)
	rep := &Report{CWD: cwd, Steps: []Step{}}
	if err != nil {
		return failed(rep, "resolve cwd: "+err.Error())
	}
	if _, err := os.Stat(filepath.Join(cwd, "go.mod")); err == nil {
		rep.Steps = moduleSteps(cwd, opts)
	} else if _, err := os.Stat(filepath.Join(cwd, "go.work")); err == nil {
		modules, err := workspaceModules(cwd)
		if err != nil {
			return failed(rep, err.Error())
		}
		names := make([]string, len(modules))
		for i, module := range modules {
			if rel, err := filepath.Rel(cwd, module); err == nil {
				names[i] = rel
			} else {
				names[i] = module
			}
		}
		rep.Steps = append(rep.Steps, Step{
			Name:    "workspace",
			Command: "go.work",
			Status:  Pass,
			Output:  fmt.Sprintf("%d modules: %s", len(modules), strings.Join(names, ", ")),
		})
		for i, module := range modules {
			for _, s := range moduleSteps(module, opts) {
				s.Name = names[i] + "/" + s.Name
				rep.Steps = append(rep.Steps, s)
			}
		}
	} else {
		return failed(rep, "no go.mod in "+cwd)
	}
	finalize(rep, opts)
	return rep
}

func moduleSteps(cwd string, opts Options) []Step {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return []Step{
		auditStep(auditCtx, cwd, opts.Strict, timeout),
		fmtStep(cwd, timeout),
		importsStep(cwd, timeout),
		cmdStep("vet", cwd, timeout, "go", "vet", "./..."),
		cmdStep("build", cwd, timeout, "go", "build", "./..."),
		optionalStep("lint", "golangci-lint", cwd, timeout, "run", "./..."),
		testStep(cwd, timeout),
		optionalStep("vuln", "govulncheck", cwd, timeout, "./..."),
		tidyStep(cwd, timeout),
		cmdStep("verify", cwd, timeout, "go", "mod", "verify"),
	}
}

func finalize(rep *Report, opts Options) {
	rep.Status = Pass
	for _, s := range rep.Steps {
		switch s.Status {
		case Fail:
			rep.Status = Fail
		case Degraded:
			if rep.Status == Pass {
				rep.Status = Degraded
			}
		case Pass:
		}
	}
	if rep.Status == Fail || (rep.Status == Degraded && !opts.AllowDegraded) {
		rep.ExitCode = 2
	}
}

// workspaceModules parses the use directives of go.work and returns the
// absolute module directories. It deliberately uses the work file directly so
// the gate can report a clear error when a module is missing, instead of
// relying on go to fail with a generic message.
func workspaceModules(cwd string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(cwd, "go.work"))
	if err != nil {
		return nil, err
	}
	var modules []string
	seen := make(map[string]bool)
	add := func(raw string) error {
		for _, field := range splitWorkFields(raw) {
			if field == "" {
				continue
			}
			abs := field
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(cwd, abs)
			}
			abs = filepath.Clean(abs)
			if _, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil {
				return fmt.Errorf("go.work use %s: %w", field, err)
			}
			if !seen[abs] {
				seen[abs] = true
				modules = append(modules, abs)
			}
		}
		return nil
	}
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		line = stripWorkComment(line)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if inBlock {
			if trimmed == ")" {
				inBlock = false
				continue
			}
			if err := add(trimmed); err != nil {
				return nil, err
			}
			continue
		}
		if trimmed == "use" || strings.HasPrefix(trimmed, "use ") || strings.HasPrefix(trimmed, "use(") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "use"))
			if rest == "(" {
				inBlock = true
				continue
			}
			if strings.HasPrefix(rest, "(") {
				rest = strings.TrimSpace(rest[1:])
				if strings.HasSuffix(rest, ")") {
					rest = strings.TrimSpace(rest[:len(rest)-1])
				}
				if err := add(rest); err != nil {
					return nil, err
				}
				continue
			}
			if err := add(rest); err != nil {
				return nil, err
			}
		}
	}
	if len(modules) == 0 {
		return nil, fmt.Errorf("go.work in %s has no use modules", cwd)
	}
	return modules, nil
}

// stripWorkComment removes a // comment, respecting quotes in paths.
func stripWorkComment(line string) string {
	var quote rune
	for i, r := range line {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			continue
		}
		switch r {
		case '"', '`':
			quote = r
		case '/':
			if i+1 < len(line) && line[i+1] == '/' {
				return line[:i]
			}
		}
	}
	return line
}

// splitWorkFields splits a use directive on whitespace outside quotes.
func splitWorkFields(s string) []string {
	var fields []string
	var b strings.Builder
	var quote rune
	flush := func() {
		if b.Len() > 0 {
			fields = append(fields, b.String())
			b.Reset()
		}
	}
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
			continue
		}
		switch r {
		case '"', '`':
			quote = r
		case ' ', '	', '\r', '\n':
			flush()
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return fields
}

func failed(rep *Report, msg string) *Report {
	rep.Status, rep.ExitCode, rep.Error = Fail, 2, msg
	return rep
}

func auditStep(ctx context.Context, cwd string, strict bool, timeout time.Duration) Step {
	start := time.Now()
	s := Step{Name: "audit", Command: "gorail audit"}
	if ctx.Err() != nil {
		s.Status, s.Output = Fail, fmt.Sprintf("timed out after %s", timeout)
		s.DurationMS = time.Since(start).Milliseconds()
		return s
	}
	r, err := audit.Run(audit.Options{CWD: cwd, Strict: strict, Ctx: ctx}) //nolint:contextcheck // ctx passed via Options.Ctx by design
	s.DurationMS = time.Since(start).Milliseconds()
	switch {
	case err != nil:
		s.Status = Fail
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			s.Output = fmt.Sprintf("timed out after %s", timeout)
		} else {
			s.Output = err.Error()
		}
	case r.Blocking:
		s.Status = Fail
		s.Output = fmt.Sprintf("score %d/100: %d errors, %d warnings (run `gorail audit`)", r.Score, r.Errors, r.Warnings)
	default:
		s.Status = Pass
	}
	if err == nil && len(r.ConfigWarnings) > 0 {
		s.Output = strings.Join(r.ConfigWarnings, "\n") + "\n" + s.Output
	}
	return s
}

func fmtStep(cwd string, timeout time.Duration) Step {
	return listStep(cmdStep("fmt", cwd, timeout, "gofmt", "-l", "."))
}

// importsStep checks import grouping; goimports is optional, so its absence
// degrades the gate like every other missing tool.
func importsStep(cwd string, timeout time.Duration) Step {
	return listStep(optionalStep("imports", "goimports", cwd, timeout, "-l", "."))
}

// listStep fails a passing step that printed unformatted files.
func listStep(s Step) Step {
	if s.Status == Pass && strings.TrimSpace(s.Output) != "" {
		s.Status = Fail
		s.Output = "unformatted files:\n" + s.Output
	}
	return s
}

func testStep(cwd string, timeout time.Duration) Step {
	args := []string{"test", "-count=1", "-shuffle=on"}
	race := raceAvailable()
	if race {
		args = append(args, "-race")
	}
	args = append(args, "./...")
	s := cmdStep("test", cwd, timeout, "go", args...)
	if !race && s.Status == Pass {
		s.Status = Degraded
		s.Output = "race detector unavailable (CGO_ENABLED != 1); tests ran without -race"
	}
	return s
}

func raceAvailable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "env", "CGO_ENABLED").Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}

// optionalStep runs bin, or reports "degraded" when it is not installed.
func optionalStep(name, bin, cwd string, timeout time.Duration, args ...string) Step {
	if _, err := exec.LookPath(bin); err != nil {
		return Step{Name: name, Command: bin, Status: Degraded, Output: bin + " not installed; this gate did not run"}
	}
	return cmdStep(name, cwd, timeout, bin, args...)
}

func cmdStep(name, cwd string, timeout time.Duration, bin string, args ...string) Step {
	s := Step{Name: name, Command: bin + " " + strings.Join(args, " ")}
	if _, err := exec.LookPath(bin); err != nil {
		s.Status, s.Output = Fail, bin+" not found on PATH"
		return s
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = cwd
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	start := time.Now()
	err := cmd.Run()
	s.DurationMS = time.Since(start).Milliseconds()
	out := strings.TrimSpace(buf.String())
	if len(out) > 2000 {
		out = "..." + out[len(out)-2000:]
	}
	s.Output = out
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.Status, s.TimedOut = Fail, true
		s.Output = fmt.Sprintf("timed out after %s", timeout)
	case err != nil:
		s.Status = Fail
	default:
		s.Status = Pass
	}
	return s
}

// tidyStep needs `go mod tidy -diff` (Go 1.23+). Detect the toolchain
// version instead of matching an error string: on older Go the check is
// skipped (degraded), on newer Go any failure is a real failure.
func tidyStep(cwd string, timeout time.Duration) Step {
	if !supportsTidyDiff(cwd) {
		return Step{Name: "tidy", Status: Degraded, Output: "go mod tidy -diff needs Go 1.23+; this gate did not run"}
	}
	return cmdStep("tidy", cwd, timeout, "go", "mod", "tidy", "-diff")
}

// supportsTidyDiff reports whether the go in PATH is at least 1.23.
func supportsTidyDiff(cwd string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "GOVERSION")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return goMinorAtLeast(strings.TrimSpace(string(out)), 23)
}

// goMinorAtLeast parses the minor version from `go env GOVERSION`
// ("go1.23.4", "go1.24rc1") and reports whether it is >= minor.
func goMinorAtLeast(version string, minor int) bool {
	v := strings.TrimPrefix(version, "go")
	parts := strings.SplitN(v, ".", 2)
	if len(parts) != 2 {
		return false
	}
	i := 0
	for i < len(parts[1]) && parts[1][i] >= '0' && parts[1][i] <= '9' {
		i++
	}
	if i == 0 {
		return false
	}
	n, err := strconv.Atoi(parts[1][:i])
	return err == nil && n >= minor
}
