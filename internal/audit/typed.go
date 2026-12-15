package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// listedPackage is the subset of `go list -json` this package needs.
type listedPackage struct {
	ImportPath      string   `json:"ImportPath"`
	Dir             string   `json:"Dir"`
	Export          string   `json:"Export"`
	CompiledGoFiles []string `json:"CompiledGoFiles"`
	DepOnly         bool     `json:"DepOnly"`
}

// typedFindings adds the checks that need type information: exact dropped
// errors and sync values hidden inside structs.
//
// It loads packages with the standard toolchain only: `go list -export` gives
// the export data of every dependency, then go/types checks the target
// packages against it.
func typedFindings(ctx context.Context, root string, exclude []string) ([]Finding, error) {
	mods := collectModules(root, exclude, gitignorePatterns(root))
	if len(mods) == 0 {
		return nil, fmt.Errorf("typed load: no go.mod found under %s", root)
	}
	exports := map[string]string{}
	var roots []listedPackage
	seenRoots := map[string]bool{}
	var firstErr error
	recordErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, m := range mods {
		cmd := exec.CommandContext(ctx, "go", "list", "-export", "-deps", "-compiled", "-json", "./...")
		cmd.Dir = m.dir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			recordErr(fmt.Errorf("typed load: %s", msg))
			continue
		}
		dec := json.NewDecoder(&stdout)
		for {
			var p listedPackage
			if err := dec.Decode(&p); err == io.EOF {
				break
			} else if err != nil {
				recordErr(fmt.Errorf("typed load: %w", err))
				break
			}
			if p.Export != "" {
				exports[p.ImportPath] = p.Export
			}
			if p.DepOnly {
				continue
			}
			if rel, relErr := filepath.Rel(root, p.Dir); relErr == nil && excluded(exclude, filepath.ToSlash(rel)) {
				continue
			}
			key := p.Dir + "\x00" + p.ImportPath
			if !seenRoots[key] {
				seenRoots[key] = true
				roots = append(roots, p)
			}
		}
	}

	var out []Finding
	seen := map[string]bool{}
	for _, p := range roots {
		pkgFindings, err := typedPackageFindings(p, exports, root)
		if err != nil {
			recordErr(err)
			continue
		}
		for _, f := range pkgFindings {
			if k := findingKey(f); !seen[k] {
				seen[k] = true
				out = append(out, f)
			}
		}
	}
	return out, firstErr
}

// typedPackageFindings type-checks one listed package against the export
// data collected by typedFindings and returns its findings.
func typedPackageFindings(p listedPackage, exports map[string]string, root string) ([]Finding, error) {
	var out []Finding
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range p.CompiledGoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("typed load: %w", err)
		}
		files = append(files, f)
	}
	info := &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{},
		Defs:  map[*ast.Ident]types.Object{},
		Uses:  map[*ast.Ident]types.Object{},
	}
	var typeErrs []string
	conf := types.Config{
		Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
			export, ok := exports[path]
			if !ok {
				return nil, fmt.Errorf("no export data for %s", path)
			}
			return os.Open(export)
		}),
		Error: func(err error) { typeErrs = append(typeErrs, err.Error()) },
	}
	if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil && len(typeErrs) == 0 {
		typeErrs = append(typeErrs, err.Error())
	}
	if len(typeErrs) > 0 {
		return nil, fmt.Errorf("typed load: %s", strings.Join(typeErrs, "; "))
	}

	// Resolve package-level function declarations so `go worker()`
	// (named goroutine) can be checked like `go func() { ... }()`.
	// Imports travel with the declaration: exit detection inside the
	// worker body (os.Exit) must resolve aliases from its own file.
	type namedDecl struct {
		decl    *ast.FuncDecl
		imports map[string]string
	}
	decls := map[*types.Func]namedDecl{}
	for _, file := range files {
		imports := importBases(file)
		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn, ok := info.Defs[fd.Name].(*types.Func); ok {
				decls[fn] = namedDecl{decl: fd, imports: imports}
			}
		}
	}

	for _, file := range files {
		filename := fset.Position(file.Pos()).Filename
		rel, relErr := filepath.Rel(root, filename)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			continue // outside the audited root (should not happen for collected modules)
		}
		rel = filepath.ToSlash(rel)
		comments := commentLines(fset, file)
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				out = append(out, typedAssign(info, fset, x, rel, comments)...)
			case *ast.FuncType:
				out = append(out, typedFields(info, fset, x.Params, rel, "parameter")...)
				out = append(out, typedFields(info, fset, x.Results, rel, "result")...)
			case *ast.FuncDecl:
				out = append(out, typedFields(info, fset, x.Recv, rel, "receiver")...)
			case *ast.GoStmt:
				id, ok := x.Call.Fun.(*ast.Ident)
				if !ok {
					break
				}
				fn, ok := info.Uses[id].(*types.Func)
				if !ok {
					break
				}
				named, ok := decls[fn]
				if !ok {
					break // cross-package or method value: documented skip
				}
				v := &visitor{imports: named.imports}
				if v.hasInfiniteLoopWithoutExit(named.decl.Body) {
					out = append(out, Finding{
						Rule: "GOROUTINE_NO_STOP", Severity: SevError, File: rel,
						Line:    fset.Position(x.Pos()).Line,
						Message: "goroutine runs an infinite loop with no ctx.Done()/done channel/return; it can never stop",
					})
				}
			}
			return true
		})
	}
	return out, nil
}

// typedAssign flags a discarded result whose static type is error.
func typedAssign(info *types.Info, fset *token.FileSet, a *ast.AssignStmt, rel string, comments map[int]string) []Finding {
	if len(a.Rhs) != 1 || len(a.Lhs) == 0 {
		return nil
	}
	if id, ok := a.Lhs[len(a.Lhs)-1].(*ast.Ident); !ok || id.Name != "_" {
		return nil
	}
	call, ok := a.Rhs[0].(*ast.CallExpr)
	if !ok {
		return nil
	}
	tv, ok := info.Types[call]
	if !ok || tv.Type == nil {
		return nil
	}
	t := tv.Type
	if tuple, ok := t.(*types.Tuple); ok {
		if tuple.Len() == 0 {
			return nil
		}
		t = tuple.At(tuple.Len() - 1).Type()
	}
	if !isErrorType(t) {
		return nil
	}
	line := fset.Position(a.Pos()).Line
	if documentedDiscard(comments[line]) || documentedDiscard(comments[line-1]) {
		return nil // documented discard
	}
	return []Finding{{
		Rule: "BLANK_ERROR_DROP", Severity: SevError, File: rel,
		Line:    line,
		Message: "error returned by " + types.ExprString(call.Fun) + " is discarded; handle or document it",
	}}
}

func isErrorType(t types.Type) bool {
	if t == nil {
		return false
	}
	obj := types.Universe.Lookup("error")
	if obj == nil {
		return false
	}
	iface, ok := obj.Type().Underlying().(*types.Interface)
	return ok && types.Implements(t, iface)
}

// typedFields flags parameters, results and receivers whose type contains a sync lock.
func typedFields(info *types.Info, fset *token.FileSet, fl *ast.FieldList, rel, where string) []Finding {
	if fl == nil {
		return nil
	}
	var out []Finding
	for _, field := range fl.List {
		if containsSync(info.TypeOf(field.Type)) {
			out = append(out, Finding{
				Rule: "MUTEX_COPY", Severity: SevError, File: rel,
				Line:    fset.Position(field.Pos()).Line,
				Message: "sync type in a " + where + " passed by value; pass a pointer",
			})
		}
	}
	return out
}

func isSyncLock(t types.Type) bool {
	named, ok := t.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	if obj.Pkg() == nil || obj.Pkg().Path() != "sync" {
		return false
	}
	switch obj.Name() {
	case "Mutex", "RWMutex", "WaitGroup", "Once", "Cond", "Map":
		return true
	}
	return false
}

// containsSync reports a sync lock directly or inside a struct/array by value.
func containsSync(t types.Type) bool {
	if t == nil {
		return false
	}
	if isSyncLock(t) {
		return true
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if containsSync(u.Field(i).Type()) {
				return true
			}
		}
	case *types.Array:
		return containsSync(u.Elem())
	}
	return false
}

// findingKey deduplicates the AST and typed passes.
func findingKey(f Finding) string {
	return f.Rule + "|" + f.File + "|" + strconv.Itoa(f.Line)
}
