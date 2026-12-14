// Command gorail is the Go AI-agent skill CLI: new, doctor, init, audit, clean, gate, install.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/benoitpetit/gorail/internal/audit"
	"github.com/benoitpetit/gorail/internal/clean"
	"github.com/benoitpetit/gorail/internal/doctor"
	"github.com/benoitpetit/gorail/internal/gate"
	"github.com/benoitpetit/gorail/internal/initcmd"
	"github.com/benoitpetit/gorail/internal/install"
	"github.com/benoitpetit/gorail/internal/out"
	"github.com/benoitpetit/gorail/internal/scaffold"
)

const usage = `▄▄▄ ▄▄  ▄▄  ▄▄  ▄ ▄
█ ▄ █ █ █▄▀ █▄█ █ █
▀▄█ ▀▄▀ █ █ █ █ ▄ █▄▄

Go project guardrails for developers and AI agents

Usage: gorail <command> [flags]

Commands:
  new <kind> <name>   scaffold cli|lib|service|workspace
  doctor              audit toolchain, caches and missing tools; show install hints
  init                add project config (--apply); optionally CI (--ci github)
  audit               zero-compile AST scan, score 0-100
  clean               measure caches; compact GOCACHE (--apply), GOMODCACHE (--modcache)
  gate                fmt, imports, vet, lint, test, vuln, tidy
  install             install the agent skill (--target NAME, --list, --all, --project DIR, --force)

Common flags: --json  --cwd DIR.  Exit codes: 0 clean, 2 blocking issue.
`

// version is stamped at release time with -X main.version=<tag-without-v>.
var version = "dev"

// resolvedVersion reports the ldflags-stamped version, else the module
// version recorded in build info (go install module@version), else dev.
func resolvedVersion() string {
	if version != "" && version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		pr(stdout, usage)
		return 0
	}
	if args[0] == "--version" || args[0] == "-version" || args[0] == "version" {
		pf(stdout, "gorail %s\n", resolvedVersion())
		return 0
	}
	cmd, rest := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "machine-readable output")
	cwd := fs.String("cwd", ".", "project directory")

	// parse accepts flags before and after positional arguments.
	parse := func(args []string) ([]string, error) {
		var pos []string
		for {
			if err := fs.Parse(args); err != nil {
				return nil, err
			}
			if fs.NArg() == 0 {
				return pos, nil
			}
			pos = append(pos, fs.Arg(0))
			args = fs.Args()[1:]
		}
	}
	var code int
	var err error
	var pos []string
	switch cmd {
	case "audit":
		strict := fs.Bool("strict", false, "warnings also block")
		style := fs.Bool("style", false, "enable style-only rules")
		typed := fs.Bool("typed", false, "type-aware checks (loads packages)")
		list := fs.Bool("list-rules", false, "print rules and exit")
		format := fs.String("format", "", "output format: text|json|sarif")
		exclude := fs.String("exclude", "", "comma-separated path prefixes to skip, e.g. other/,generated/")
		if err = fs.Parse(rest); err != nil {
			return flagExit(err)
		}
		f := *format
		switch {
		case f == "" && *asJSON:
			f = "json"
		case f == "":
			f = "text"
		case f == "text" || f == "json" || f == "sarif":
		default:
			pf(stderr, "unknown --format %q (use text|json|sarif)\n", f)
			return 2
		}
		code, err = cmdAudit(stdout, audit.Options{CWD: *cwd, Strict: *strict, Style: *style, Typed: *typed, Exclude: splitList(*exclude)}, f, *list)
	case "gate":
		strict := fs.Bool("strict", false, "audit warnings also block")
		allowDegraded := fs.Bool("allow-degraded", false, "exit 0 even when a gate is degraded")
		timeout := fs.Duration("timeout", 5*time.Minute, "per-step timeout")
		if err = fs.Parse(rest); err != nil {
			return flagExit(err)
		}
		code, err = cmdGate(stdout, *cwd, *asJSON, *strict, *allowDegraded, *timeout)
	case "doctor":
		if err = fs.Parse(rest); err != nil {
			return flagExit(err)
		}
		code, err = cmdDoctor(stdout, *cwd, *asJSON)
	case "init":
		apply := fs.Bool("apply", false, "write files (default is dry-run)")
		fs.Bool("dry-run", false, "plan only (default)") // accepted for CLI compatibility
		force := fs.Bool("force", false, "overwrite existing files")
		ci := fs.String("ci", "", "also write CI workflow: github")
		if err = fs.Parse(rest); err != nil {
			return flagExit(err)
		}
		code, err = cmdInit(stdout, initcmd.Options{CWD: *cwd, Apply: *apply, Force: *force, CI: *ci}, *asJSON)
	case "clean":
		apply := fs.Bool("apply", false, "run go clean (default is measure only)")
		mod := fs.Bool("modcache", false, "also clear the module cache")
		minMB := fs.Int64("min-mb", 0, "only clean when GOCACHE is larger than this many MiB")
		if err = fs.Parse(rest); err != nil {
			return flagExit(err)
		}
		code, err = cmdClean(stdout, clean.Options{CWD: *cwd, Apply: *apply, ModCache: *mod, MinMB: *minMB}, *asJSON)
	case "new":
		module := fs.String("module", "", "Go module path (default: project name)")
		if pos, err = parse(rest); err != nil {
			return flagExit(err)
		}
		if len(pos) != 2 {
			pf(stderr, "usage: gorail new <%s> <name> [--module path] [--cwd parent]\n", strings.Join(scaffold.Kinds, "|"))
			return 2
		}
		code, err = cmdNew(stdout, scaffold.Options{Kind: pos[0], Name: pos[1], Module: *module, Parent: *cwd}, *asJSON)
	case "install":
		targets := &targetList{}
		fs.Var(targets, "target", "agent to install into (repeatable, comma-separated)")
		all := fs.Bool("all", false, "install to every agent directory")
		project := fs.String("project", "", "install into DIR/.agents/skills/gorail")
		list := fs.Bool("list", false, "list install targets and whether they are detected")
		force := fs.Bool("force", false, "overwrite an existing skill without asking")
		if err = fs.Parse(rest); err != nil {
			return flagExit(err)
		}
		if *list {
			code, err = cmdInstallList(stdout, *asJSON)
		} else {
			code, err = cmdInstall(stdout, install.Options{Targets: *targets, All: *all, Project: *project, Force: *force}, *asJSON)
		}
	default:
		pf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if err != nil {
		pl(stderr, "gorail:", err)
		return 2
	}
	return code
}

func flagExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

func exit(blocking bool) int {
	if blocking {
		return out.ExitBlocking
	}
	return out.ExitOK
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdAudit(w io.Writer, opts audit.Options, format string, list bool) (int, error) {
	if list {
		for _, r := range audit.Rules {
			pf(w, "%-20s %-5s %s\n", r.ID, r.Severity, r.Summary)
		}
		return 0, nil
	}
	rep, err := audit.Run(opts)
	if err != nil {
		return 2, err
	}
	switch format {
	case "json":
		return exit(rep.Blocking), out.JSON(w, rep)
	case "sarif":
		return exit(rep.Blocking), out.JSON(w, audit.ToSARIF(rep))
	}
	for _, warning := range rep.ConfigWarnings {
		pf(w, "config: %s\n", warning)
	}
	for _, f := range rep.Findings {
		pf(w, "%s:%d: [%s/%s] %s\n", f.File, f.Line, f.Severity, f.Rule, f.Message)
	}
	if rep.TypedError != "" {
		pf(w, "typed_error: %s\n", rep.TypedError)
	}
	pf(w, "score %d/100 | %d files | %d errors | %d warnings | %d waived\n", rep.Score, rep.Files, rep.Errors, rep.Warnings, rep.Waived)
	return exit(rep.Blocking), nil
}

func cmdGate(w io.Writer, cwd string, asJSON, strict, allowDegraded bool, timeout time.Duration) (int, error) {
	rep := gate.Run(gate.Options{CWD: cwd, Strict: strict, AllowDegraded: allowDegraded, Timeout: timeout})
	if asJSON {
		return rep.ExitCode, out.JSON(w, rep)
	}
	if rep.Error != "" {
		pl(w, "gate: "+rep.Error)
	}
	for _, s := range rep.Steps {
		pf(w, "%-9s %-6s %5dms  %s\n", s.Status, s.Name, s.DurationMS, s.Command)
		if s.Status != gate.Pass && s.Output != "" {
			pl(w, "          "+strings.ReplaceAll(s.Output, "\n", "\n          "))
		}
	}
	pf(w, "gate: %s\n", rep.Status)
	return rep.ExitCode, nil
}

func cmdDoctor(w io.Writer, cwd string, asJSON bool) (int, error) {
	rep := doctor.Run(cwd)
	if asJSON {
		return rep.ExitCode, out.JSON(w, rep)
	}
	writeDoctorText(w, rep)
	return rep.ExitCode, nil
}

func writeDoctorText(w io.Writer, rep *doctor.Report) {
	for _, t := range rep.Tools {
		mark := "ok     "
		if !t.Found {
			mark = "missing"
		} else if !t.Runnable {
			mark = "broken "
		}
		pf(w, "%s %-14s %s", mark, t.Name, t.Purpose)
		if t.Version != "" {
			pf(w, " %s", t.Version)
		}
		pl(w, "")
		if !t.Runnable && t.InstallHint != "" {
			pf(w, "        install: %s\n", t.InstallHint)
		}
	}
	for k, v := range rep.CacheBytes {
		pf(w, "cache   %-10s %.1f MiB\n", k, float64(v)/1048576)
	}
	for _, i := range rep.Issues {
		tag := "warn"
		if i.Blocking {
			tag = "BLOCK"
		}
		pf(w, "%-5s %s: %s\n", tag, i.Code, i.Message)
	}
}

func cmdInit(w io.Writer, o initcmd.Options, asJSON bool) (int, error) {
	rep, err := initcmd.Run(o)
	if err != nil {
		return 2, err
	}
	if asJSON {
		return 0, out.JSON(w, rep)
	}
	verb := "would"
	if rep.Applied {
		verb = "did"
	}
	for _, a := range rep.Actions {
		pf(w, "%s %-12s %s %s\n", verb, a.Op, a.Path, a.Reason)
	}
	if !rep.Applied {
		pl(w, "dry run; pass --apply to write")
	}
	return 0, nil
}

func cmdClean(w io.Writer, o clean.Options, asJSON bool) (int, error) {
	rep, err := clean.Run(o)
	if err != nil {
		return 2, err
	}
	if asJSON {
		return 0, out.JSON(w, rep)
	}
	for k, b := range rep.Before {
		pf(w, "%-10s %.1f MiB\n", k, float64(b)/1048576)
	}
	for _, c := range rep.Commands {
		pl(w, c)
	}
	skipLabel := "skipped: "
	if !rep.Applied {
		skipLabel = "would skip: "
	}
	for _, s := range rep.Skipped {
		pl(w, skipLabel+s)
	}
	if rep.Applied {
		pf(w, "freed %.1f MiB\n", float64(rep.Freed)/1048576)
	}
	return 0, nil
}

func cmdNew(w io.Writer, o scaffold.Options, asJSON bool) (int, error) {
	rep, err := scaffold.Run(o)
	if err != nil {
		return 2, err
	}
	if asJSON {
		return 0, out.JSON(w, rep)
	}
	pf(w, "created %s %q in %s (%d files)\nnext: cd %s && gorail gate\n", rep.Kind, rep.Name, rep.Dir, len(rep.Files), rep.Dir)
	return 0, nil
}

// targetList collects repeatable, comma-separated --target values.
type targetList []string

func (t *targetList) String() string { return strings.Join(*t, ",") }

func (t *targetList) Set(v string) error {
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*t = append(*t, p)
		}
	}
	return nil
}

func cmdInstallList(w io.Writer, asJSON bool) (int, error) {
	ags, err := install.Agents()
	if err != nil {
		return 2, err
	}
	if asJSON {
		return 0, out.JSON(w, ags)
	}
	for _, a := range ags {
		mark := "-"
		if a.Detected {
			mark = "detected"
		}
		pf(w, "%-9s %-8s %s\n", a.Name, mark, a.Path)
	}
	return 0, nil
}

func cmdInstall(w io.Writer, o install.Options, asJSON bool) (int, error) {
	res, err := install.Run(o)
	if err != nil {
		return 2, err
	}
	code := 0
	if asJSON {
		for _, r := range res {
			if !r.OK {
				code = 2
			}
		}
		return code, out.JSON(w, res)
	}
	for _, r := range res {
		if r.OK {
			pf(w, "installed %-9s %s\n", r.Agent, r.Path)
		} else {
			code = 2
			pf(w, "FAILED    %-9s %s: %s\n", r.Agent, r.Path, r.Error)
		}
	}
	return code, nil
}

// Output helpers: a failed write to stdout/stderr has no useful recovery in a CLI.
func pf(w io.Writer, format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) } //nolint:errcheck // CLI output write
func pl(w io.Writer, a ...any)                { _, _ = fmt.Fprintln(w, a...) }        //nolint:errcheck // CLI output write
func pr(w io.Writer, a ...any)                { _, _ = fmt.Fprint(w, a...) }          //nolint:errcheck // CLI output write
