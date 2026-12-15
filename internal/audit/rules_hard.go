package audit

import (
	"go/ast"
	"strings"
)

// checkFuncDecl checks receivers, parameters and init() side effects.
func (v *visitor) checkFuncDecl(fd *ast.FuncDecl) {
	if fd.Recv != nil {
		for _, r := range fd.Recv.List {
			if v.isLockType(r.Type) {
				v.add("MUTEX_COPY", SevError, v.line(fd), "sync type used as a value receiver; use a pointer receiver")
			}
		}
	}
	v.checkParams(fd.Type)
	v.checkResults(fd.Type)
	if fd.Name.Name == "init" && fd.Recv == nil && !v.isMain && v.initHasSideEffect(fd.Body) {
		v.add("INIT_SIDE_EFFECT", SevWarn, v.line(fd), "init() has a side effect; only registration belongs there, wire the rest in main")
	}
}

// checkResults flags sync values returned by value.
func (v *visitor) checkResults(ft *ast.FuncType) {
	if ft == nil || ft.Results == nil {
		return
	}
	for _, p := range ft.Results.List {
		if v.isLockType(p.Type) {
			v.add("MUTEX_COPY", SevError, v.fset.Position(p.Pos()).Line, "sync type returned by value; return a pointer")
		}
	}
}

// checkCompositeLit flags a tls.Config that turns certificate verification off.
func (v *visitor) checkCompositeLit(lit *ast.CompositeLit) {
	if !v.isPkgSelector(lit.Type, "tls", "Config") {
		return
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "InsecureSkipVerify" {
			continue
		}
		if id, ok := kv.Value.(*ast.Ident); ok && id.Name == "true" {
			v.add("TLS_INSECURE", SevError, v.fset.Position(kv.Pos()).Line, "InsecureSkipVerify disables certificate checks; trust a CA or use the system roots")
		}
	}
}

// initHasSideEffect reports a call (or goroutine) in init that is not a
// registration. Registration is how init stays predictable.
func (v *visitor) initHasSideEffect(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.GoStmt:
			found = true
		case *ast.CallExpr:
			if pkg, name := callName(x); !registrationCall(v.pkgName(pkg), name) {
				found = true
			}
		}
		return !found
	})
	return found
}

func registrationCall(pkg, name string) bool {
	switch {
	case pkg == "flag":
		return true
	case pkg == "http" && (name == "Handle" || name == "HandleFunc"):
		return true
	case pkg == "database/sql" && name == "Register":
		return true
	case pkg == "regexp" && name == "MustCompile":
		return true
	case pkg == "template" && name == "Must":
		return true
	case strings.HasPrefix(name, "Register"), strings.HasPrefix(name, "MustRegister"):
		return true
	}
	return false
}

// checkParams flags sync values passed by value and context parameters out of first position.
func (v *visitor) checkParams(ft *ast.FuncType) {
	if ft == nil || ft.Params == nil {
		return
	}
	for i, p := range ft.Params.List {
		if v.isLockType(p.Type) {
			v.add("MUTEX_COPY", SevError, v.fset.Position(p.Pos()).Line, "sync type passed by value; pass a pointer")
		}
		if v.isPkgSelector(p.Type, "context", "Context") && i != 0 {
			v.add("CTX_NOT_FIRST", SevWarn, v.fset.Position(p.Pos()).Line, "context.Context should be the first parameter")
		}
	}
}

func (v *visitor) isLockType(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || v.pkgName(id.Name) != "sync" {
		return false
	}
	switch sel.Sel.Name {
	case "Mutex", "RWMutex", "WaitGroup", "Once", "Cond":
		return true
	}
	return false
}

// inLoop reports whether the current node is inside a loop within the nearest function.
func (v *visitor) inLoop() bool {
	for i := len(v.stack) - 2; i >= 0; i-- {
		switch v.stack[i].(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return false
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		}
	}
	return false
}

// inMustFunc reports whether the nearest enclosing function is a Must* helper.
func (v *visitor) inMustFunc() bool {
	for i := len(v.stack) - 1; i >= 0; i-- {
		if fd, ok := v.stack[i].(*ast.FuncDecl); ok {
			return strings.HasPrefix(fd.Name.Name, "Must") || strings.HasPrefix(fd.Name.Name, "must")
		}
	}
	return false
}
