// Package audit performs a zero-compile, AST-based static scan of Go sources.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Severity of a finding.
type Severity string

// Severity levels.
const (
	SevError Severity = "error"
	SevWarn  Severity = "warn"
)

// Finding is a single rule violation.
type Finding struct {
	Rule     string   `json:"rule"`
	Severity Severity `json:"severity"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Message  string   `json:"message"`
}

// Waiver silences a rule, optionally only below a path prefix.
type Waiver struct {
	Rule   string `json:"rule"`
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ProjectConfig is the subset of .gorail/project.json audit reads.
type ProjectConfig struct {
	Waivers []Waiver          `json:"waivers"`
	Rules   map[string]string `json:"rules,omitempty"` // rule ID -> error|warn|off
}

// Report is the audit result.
type Report struct {
	CWD      string `json:"cwd"`
	Score    int    `json:"score"`
	Files    int    `json:"files_scanned"`
	Errors   int    `json:"errors"`
	Warnings int    `json:"warnings"`
	Waived   int    `json:"waived"`
	Blocking bool   `json:"blocking"`
	// ConfigWarnings lists project.json entries that were ignored (missing
	// reason, protected rule, malformed file). They never silence a finding.
	ConfigWarnings []string `json:"config_warnings,omitempty"`
	// TypedError reports a typed-pass load failure. AST findings are still
	// complete; the failure blocks like an error finding.
	TypedError string    `json:"typed_error,omitempty"`
	Findings   []Finding `json:"findings"`
}

// Options control a run.
type Options struct {
	CWD     string
	Strict  bool            // warnings also block
	Style   bool            // enable style-only rules such as ANY_DENSITY
	Typed   bool            // add type-aware checks (loads packages)
	Exclude []string        // slash-separated path prefixes (relative to CWD) to skip
	Ctx     context.Context //nolint:containedctx // per-call config consumed synchronously by Run; nil means Background
}

// RuleDoc describes a rule for --list-rules.
type RuleDoc struct {
	ID       string
	Severity Severity
	Summary  string
}

// Rules lists every rule the audit implements.
var Rules = []RuleDoc{
	{"PROD_PANIC", SevError, "panic() in non-main, non-test code (except Must* helpers)"},
	{"MUTEX_COPY", SevError, "sync.Mutex/RWMutex/WaitGroup/Once/Cond passed or received by value"},
	{"DEFER_IN_LOOP", SevError, "defer inside a for/range body (runs at function exit, leaks resources)"},
	{"BLANK_ERROR_DROP", SevError, "error discarded into _: `x, _ := f()` for known fallible calls, or a known error-returning method in `_ = f()`; --typed checks every discard exactly"},
	{"CTX_BACKGROUND", SevError, "context.Background()/TODO() inside a function that already has a ctx"},
	{"CTX_NOT_FIRST", SevWarn, "context.Context parameter that is not the first parameter"},
	{"ERRORF_NO_WRAP", SevError, "fmt.Errorf formats an error without %w"},
	{"INIT_SIDE_EFFECT", SevWarn, "func init() in a non-main, non-test package"},
	{"ANY_DENSITY", SevWarn, "file with many interface{}/any types"},
	{"TIME_AFTER_IN_LOOP", SevWarn, "time.After in a loop allocates a timer per iteration"},
	{"GOROUTINE_NO_STOP", SevError, "go func with an infinite for loop and no ctx/done/return exit"},
	{"GO_IN_LOOP", SevWarn, "go statement inside a loop: one goroutine per item is unbounded"},
	{"EXIT_IN_LIB", SevError, "log.Fatal* or os.Exit outside main (skips defers, kills the process)"},
	{"DEFER_CLOSE_UNCHECKED", SevWarn, "defer Close() discards the error after a write"},
	{"SCANNER_ERR_UNCHECKED", SevWarn, "for scanner.Scan() without scanner.Err()"},
	{"TIME_TICK", SevWarn, "time.Tick cannot be stopped (use NewTicker + Stop)"},
	{"HTTP_NO_TIMEOUT", SevWarn, "http.Get/Post/Head uses the default client with no timeout"},
	{"ERROR_NEW_SPRINTF", SevWarn, "errors.New(fmt.Sprintf(...)) loses %w (use fmt.Errorf)"},
	{"WG_ADD_IN_GOROUTINE", SevError, "WaitGroup.Add inside the goroutine races with Wait"},
	{"TLS_INSECURE", SevError, "tls.Config with InsecureSkipVerify enabled"},
	{"READALL_BODY", SevWarn, "io.ReadAll on an HTTP body without a size limit"},
	{"PRINT_IN_LIB", SevWarn, "fmt.Print* in a library package (use log/slog or return values)"},
	{"NOLINT_NO_REASON", SevWarn, "//nolint without an explanation"},
	{"LOOPVAR_CAPTURE", SevWarn, "closure captures loop variable and go.mod go < 1.22"},
	{"REPLACE_DIRECTIVE", SevWarn, "replace directive in go.mod"},
	{"TYPED_LOAD", SevError, "typed pass could not load packages (see typed_error); AST findings are unaffected"},
}

var skipDirs = map[string]bool{
	".git": true, "vendor": true, "node_modules": true, "testdata": true, ".gorail": true,
}

// Run audits every Go file below opts.CWD.
func Run(opts Options) (*Report, error) {
	root, err := filepath.Abs(opts.CWD)
	if err != nil {
		return nil, fmt.Errorf("resolve cwd: %w", err)
	}
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, configWarnings := loadConfig(root)
	rep := &Report{CWD: root, Findings: []Finding{}, ConfigWarnings: configWarnings}
	var all []Finding

	ignored := gitignorePatterns(root)
	mods := collectModules(root, opts.Exclude, ignored)
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			relDir, relErr := filepath.Rel(root, path)
			if relErr != nil {
				relDir = path
			}
			relDir = filepath.ToSlash(relDir)
			if skipDirs[d.Name()] || gitignoredDir(ignored, relDir) || excluded(opts.Exclude, relDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		fnds, scanned := auditFile(path, rel, minorFor(filepath.Dir(path), mods), opts.Style)
		if scanned {
			rep.Files++
		}
		all = append(all, fnds...)
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("walk %s: %w", root, walkErr)
	}
	all = append(all, auditGoMods(root, mods)...)
	if rep.Files == 0 && !hasRule(all, "PARSE_ERROR") {
		return nil, fmt.Errorf("no scannable Go files found under %s (check --cwd)", root)
	}
	if opts.Typed {
		typed, typedErr := typedFindings(ctx, root, opts.Exclude)
		if typedErr != nil {
			rep.TypedError = typedErr.Error()
		}
		seen := make(map[string]bool, len(all))
		for _, f := range all {
			seen[findingKey(f)] = true
		}
		for _, f := range typed {
			if !seen[findingKey(f)] {
				all = append(all, f)
				seen[findingKey(f)] = true
			}
		}
	}

	for _, f := range all {
		if waived(cfg, f) {
			rep.Waived++
			continue
		}
		switch cfg.Rules[f.Rule] {
		case "off":
			continue
		case "error":
			f.Severity = SevError
		case "warn":
			f.Severity = SevWarn
		}
		rep.Findings = append(rep.Findings, f)
		if f.Severity == SevError {
			rep.Errors++
		} else {
			rep.Warnings++
		}
	}
	sort.Slice(rep.Findings, func(i, j int) bool {
		a, b := rep.Findings[i], rep.Findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	score := 100 - rep.Errors*8 - rep.Warnings*2
	if rep.TypedError != "" {
		score -= 8 // a typed load failure deducts like one error
	}
	rep.Score = max(0, score)
	rep.Blocking = rep.Errors > 0 || rep.TypedError != "" || (opts.Strict && rep.Warnings > 0)
	return rep, nil
}

type moduleInfo struct {
	dir   string
	minor int
}

// collectModules finds every go.mod (root included) so each file is judged
// against its own module's Go version.
func collectModules(root string, exclude []string, ignored []ignorePattern) []moduleInfo {
	var mods []moduleInfo
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				rel = path
			}
			if skipDirs[d.Name()] || gitignoredDir(ignored, filepath.ToSlash(rel)) || excluded(exclude, filepath.ToSlash(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "go.mod" {
			dir := filepath.Dir(path)
			mods = append(mods, moduleInfo{dir: dir, minor: goDirectiveMinor(dir)})
		}
		return nil
	})
	if walkErr != nil {
		return mods
	}
	return mods
}

// minorFor returns the Go minor of the nearest enclosing module, or 99.
func minorFor(dir string, mods []moduleInfo) int {
	best := -1
	minor := 99
	for _, m := range mods {
		if dir == m.dir || strings.HasPrefix(dir, m.dir+string(filepath.Separator)) {
			if len(m.dir) > best {
				best, minor = len(m.dir), m.minor
			}
		}
	}
	return minor
}

// hasRule reports whether any finding carries the given rule ID.
func hasRule(findings []Finding, rule string) bool {
	for _, f := range findings {
		if f.Rule == rule {
			return true
		}
	}
	return false
}

// excluded reports whether rel (a slash path) is at or below any exclude prefix.
func excluded(prefixes []string, rel string) bool {
	for _, p := range prefixes {
		p = strings.Trim(filepath.ToSlash(p), "/")
		if p != "" && (rel == p || strings.HasPrefix(rel, p+"/")) {
			return true
		}
	}
	return false
}

// ignorePattern is one directory pattern from the root .gitignore.
// Anchored patterns (leading "/") match only at the root; others match
// a path segment at any depth. Wildcard and negation patterns are not
// interpreted (documented limitation).
type ignorePattern struct {
	pattern  string
	anchored bool
}

// gitignorePatterns reads the root .gitignore into directory patterns.
func gitignorePatterns(root string) []ignorePattern {
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return nil
	}
	return parseGitignore(string(data))
}

func parseGitignore(content string) []ignorePattern {
	var out []ignorePattern
	for _, line := range strings.Split(content, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "!") {
			continue
		}
		anchored := strings.HasPrefix(l, "/")
		l = strings.Trim(l, "/")
		if l == "" || strings.ContainsAny(l, "*?[") {
			continue
		}
		out = append(out, ignorePattern{pattern: l, anchored: anchored})
	}
	return out
}

// gitignoredDir reports whether the root-relative slash path relSlash
// (a directory) is matched by any pattern.
func gitignoredDir(patterns []ignorePattern, relSlash string) bool {
	if relSlash == "" || relSlash == "." {
		return false
	}
	segments := strings.Split(relSlash, "/")
	for _, p := range patterns {
		if p.anchored {
			if relSlash == p.pattern || strings.HasPrefix(relSlash, p.pattern+"/") {
				return true
			}
			continue
		}
		for _, seg := range segments {
			if seg == p.pattern {
				return true
			}
		}
	}
	return false
}

// protectedRules cannot be silenced from project.json: waiving or
// downgrading them would let a project file turn off a security gate.
var protectedRules = map[string]bool{
	"TLS_INSECURE": true,
}

// isKnownRule reports whether id names a configurable rule. PARSE_ERROR
// is emitted but not listed in Rules; it stays configurable as before.
func isKnownRule(id string) bool {
	if id == "PARSE_ERROR" {
		return true
	}
	for _, r := range Rules {
		if r.ID == id {
			return true
		}
	}
	return false
}

// sanitizeConfig drops invalid waivers and protected-rule overrides, and
// returns a warning for each. An invalid waiver must not silently disappear:
// the finding stays and the warning explains why.
func sanitizeConfig(cfg ProjectConfig) (result ProjectConfig, warns []string) {
	result = ProjectConfig{
		Waivers: make([]Waiver, 0, len(cfg.Waivers)),
		Rules:   make(map[string]string, len(cfg.Rules)),
	}
	warns = make([]string, 0, len(cfg.Waivers)+len(cfg.Rules))
	for _, w := range cfg.Waivers {
		if strings.TrimSpace(w.Reason) == "" {
			warns = append(warns, fmt.Sprintf("waiver %q (%s): reason is required, ignored", w.Rule, w.Path))
			continue
		}
		if protectedRules[w.Rule] {
			warns = append(warns, fmt.Sprintf("waiver %q: rule is protected and cannot be waived, ignored", w.Rule))
			continue
		}
		if !isKnownRule(w.Rule) {
			warns = append(warns, fmt.Sprintf("waiver %q (%s): unknown rule, ignored", w.Rule, w.Path))
			continue
		}
		result.Waivers = append(result.Waivers, w)
	}
	for rule, sev := range cfg.Rules {
		if protectedRules[rule] {
			if sev != "error" {
				warns = append(warns, fmt.Sprintf("rule %q: protected rules must be error, override ignored", rule))
			}
			continue
		}
		if !isKnownRule(rule) {
			warns = append(warns, fmt.Sprintf("rule %q: unknown rule, ignored", rule))
			continue
		}
		switch sev {
		case "error", "warn", "off":
			result.Rules[rule] = sev
		default:
			warns = append(warns, fmt.Sprintf("rule %q: invalid severity %q (want error|warn|off), ignored", rule, sev))
		}
	}
	return result, warns
}

// ParseProjectConfig parses .gorail/project.json contents and sanitizes
// them, returning one warning per ignored entry. A malformed file keeps
// the defaults so underlying findings stay visible.
func ParseProjectConfig(data []byte) (cfg ProjectConfig, warns []string) {
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ProjectConfig{}, []string{"cannot parse .gorail/project.json: " + err.Error()}
	}
	return sanitizeConfig(cfg)
}

func loadConfig(root string) (cfg ProjectConfig, warns []string) {
	data, err := os.ReadFile(filepath.Join(root, ".gorail", "project.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, []string{"cannot read .gorail/project.json: " + err.Error()}
	}
	return ParseProjectConfig(data)
}

func waived(cfg ProjectConfig, f Finding) bool {
	for _, w := range cfg.Waivers {
		if w.Rule != f.Rule {
			continue
		}
		if w.Path == "" {
			return true
		}
		p := strings.Trim(strings.TrimPrefix(filepath.ToSlash(w.Path), "./"), "/")
		if p != "" && (f.File == p || strings.HasPrefix(f.File, p+"/")) {
			return true
		}
	}
	return false
}

// goDirectiveMinor returns N from "go 1.N" in go.mod, or 99 when unknown.
func goDirectiveMinor(root string) int {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return 99
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "go" {
			parts := strings.Split(fields[1], ".")
			if len(parts) >= 2 {
				if n, convErr := strconv.Atoi(parts[1]); convErr == nil {
					return n
				}
			}
		}
	}
	return 99
}

func isGenerated(file *ast.File) bool {
	for _, cg := range file.Comments {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "// Code generated") && strings.HasSuffix(c.Text, "DO NOT EDIT.") {
				return true
			}
		}
	}
	return false
}

func auditFile(path, rel string, goMinor int, style bool) ([]Finding, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		var list interface{ Error() string }
		if errors.As(err, &list) {
			return []Finding{{Rule: "PARSE_ERROR", Severity: SevError, File: rel, Line: 1, Message: err.Error()}}, false
		}
		return nil, false
	}
	if isGenerated(file) {
		return nil, false
	}
	v := &visitor{
		fset: fset, rel: rel, goMinor: goMinor, style: style, commentLines: commentLines(fset, file),
		isTest:  strings.HasSuffix(rel, "_test.go"),
		isMain:  file.Name.Name == "main",
		imports: importBases(file),
	}
	v.scanComments(file)
	if v.isTest {
		return v.out, true
	}
	ast.Inspect(file, v.visit)
	if v.style && v.anyCount > anyThreshold {
		v.add("ANY_DENSITY", SevWarn, 1, fmt.Sprintf("%d uses of interface{}/any; prefer concrete types or generics", v.anyCount))
	}
	return v.out, true
}

type visitor struct {
	fset     *token.FileSet
	rel      string
	goMinor  int
	style    bool
	isTest   bool
	isMain   bool
	stack    []ast.Node
	anyCount int
	out      []Finding
	// commentLines holds the comment text per line; a documented discard needs a reason.
	commentLines map[int]string
	// imports maps a local package name to the base of its import path,
	// so aliased imports (s "sync") resolve to the canonical package.
	imports map[string]string
	// bodyVars tracks, per enclosing function, variables assigned from a
	// .Body selector so io.ReadAll(b) is recognized like io.ReadAll(r.Body).
	bodyVars map[ast.Node]map[string]bool
}

// importBases maps each local import name in file to the base of its
// import path. Blank and dot imports are skipped (unresolved).
func importBases(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		local := path.Base(p)
		if imp.Name != nil {
			local = imp.Name.Name
			if local == "_" || local == "." {
				continue
			}
		}
		out[local] = path.Base(p)
	}
	return out
}

// pkgName resolves a syntactic package identifier to its import base
// (s -> sync), falling back to the identifier itself when unknown.
func (v *visitor) pkgName(local string) string {
	if base, ok := v.imports[local]; ok {
		return base
	}
	return local
}

func commentLines(fset *token.FileSet, file *ast.File) map[int]string {
	m := map[int]string{}
	for _, cg := range file.Comments {
		for _, c := range cg.List {
			start, end := fset.Position(c.Pos()).Line, fset.Position(c.End()).Line
			for l := start; l <= end; l++ {
				if m[l] != "" {
					m[l] += " "
				}
				m[l] += c.Text
			}
		}
	}
	return m
}

func (v *visitor) add(rule string, sev Severity, line int, msg string) {
	v.out = append(v.out, Finding{Rule: rule, Severity: sev, File: v.rel, Line: line, Message: msg})
}

func (v *visitor) line(n ast.Node) int { return v.fset.Position(n.Pos()).Line }

func (v *visitor) visit(n ast.Node) bool {
	if n == nil {
		v.stack = v.stack[:len(v.stack)-1]
		return true
	}
	v.stack = append(v.stack, n)

	switch node := n.(type) {
	case *ast.FuncDecl:
		v.checkFuncDecl(node)
	case *ast.FuncLit:
		v.checkParams(node.Type)
		v.checkResults(node.Type)
	case *ast.CallExpr:
		v.checkCall(node)
	case *ast.AssignStmt:
		v.checkAssign(node)
	case *ast.ValueSpec:
		v.trackBodyValueSpec(node)
	case *ast.GoStmt:
		v.checkGo(node)
	case *ast.ForStmt:
		v.checkScannerLoop(node)
	case *ast.CompositeLit:
		v.checkCompositeLit(node)
	case *ast.DeferStmt:
		if v.inLoop() {
			v.add("DEFER_IN_LOOP", SevError, v.line(node), "defer inside a loop runs at function exit; wrap the body in a func or close explicitly")
		}
		if id, ok := closeReceiver(node.Call); ok && (hasMethodCall(v.enclosingFunc(), id, "Write") || hasMethodCall(v.enclosingFunc(), id, "Sync")) {
			v.add("DEFER_CLOSE_UNCHECKED", SevWarn, v.line(node), "defer "+id+".Close() discards the error; check it when writes can be lost")
		}
	case *ast.InterfaceType:
		if node.Methods == nil || len(node.Methods.List) == 0 {
			v.anyCount++
		}
	case *ast.Ident:
		if node.Name == "any" && node.Obj == nil && v.isTypePosition() {
			v.anyCount++
		}
	}
	return true
}

func (v *visitor) checkCall(c *ast.CallExpr) {
	pkg, name := callName(c)
	pkg = v.pkgName(pkg)
	switch {
	case pkg == "" && name == "panic":
		if !v.isMain && !v.inMustFunc() {
			v.add("PROD_PANIC", SevError, v.line(c), "panic in library code; return an error instead")
		}
	case pkg == "fmt" && name == "Errorf":
		v.checkErrorf(c)
	case pkg == "context" && (name == "Background" || name == "TODO"):
		if v.enclosingHasCtx() {
			v.add("CTX_BACKGROUND", SevError, v.line(c), "context."+name+"() inside a function that already receives a ctx")
		}
	case pkg == "time" && (name == "After" || name == "Tick"):
		if v.inLoop() {
			v.add("TIME_AFTER_IN_LOOP", SevWarn, v.line(c), "time."+name+" in a loop; reuse a time.Timer or use context deadlines")
		} else if name == "Tick" {
			v.add("TIME_TICK", SevWarn, v.line(c), "time.Tick cannot be stopped; use time.NewTicker and Stop it")
		}
	case pkg == "http" && (name == "Get" || name == "Post" || name == "Head" || name == "PostForm"):
		v.add("HTTP_NO_TIMEOUT", SevWarn, v.line(c), "http."+name+" uses the default client with no timeout; use an http.Client with a Timeout")
	case pkg == "errors" && name == "New" && len(c.Args) == 1:
		if inner, ok := c.Args[0].(*ast.CallExpr); ok {
			if ipkg, iname := callName(inner); v.pkgName(ipkg) == "fmt" && iname == "Sprintf" {
				v.add("ERROR_NEW_SPRINTF", SevWarn, v.line(c), "errors.New(fmt.Sprintf(...)) loses %w; use fmt.Errorf")
			}
		}
	case pkg == "io" && name == "ReadAll" && len(c.Args) == 1:
		isBody := false
		switch arg := c.Args[0].(type) {
		case *ast.SelectorExpr:
			isBody = arg.Sel.Name == "Body"
		case *ast.Ident:
			isBody = v.bodyVars[v.enclosingFunc()][arg.Name]
		}
		if isBody {
			v.add("READALL_BODY", SevWarn, v.line(c), "reading a body unbounded; cap it with http.MaxBytesReader or io.LimitReader")
		}
	case pkg == "fmt" && strings.HasPrefix(name, "Print"):
		if !v.isMain {
			v.add("PRINT_IN_LIB", SevWarn, v.line(c), "fmt."+name+" in library code; use log/slog or return the data")
		}
	case !v.isMain && pkg == "log" && strings.HasPrefix(name, "Fatal"),
		!v.isMain && pkg == "os" && name == "Exit":
		v.add("EXIT_IN_LIB", SevError, v.line(c), pkg+"."+name+" outside main ends the process and skips defers; return an error instead")
	}
}

func callName(c *ast.CallExpr) (pkg, name string) {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return "", f.Name
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			return id.Name, f.Sel.Name
		}
	}
	return "", ""
}
