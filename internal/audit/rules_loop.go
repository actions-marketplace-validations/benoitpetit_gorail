package audit

import (
	"go/ast"
	"go/token"
)

// checkGo inspects goroutine literals for loop-variable capture and missing exits.
func (v *visitor) checkGo(g *ast.GoStmt) {
	if v.inLoop() {
		v.add("GO_IN_LOOP", SevWarn, v.line(g), "go statement inside a loop; bound it (errgroup.SetLimit, semaphore) or make the count fixed")
	}
	lit, ok := g.Call.Fun.(*ast.FuncLit)
	if !ok {
		return
	}
	v.checkWaitGroupAdd(lit)
	if v.goMinor < 22 {
		if names := v.enclosingLoopVars(); len(names) > 0 && usesAny(lit.Body, names) && !paramsShadow(lit, names) {
			v.add("LOOPVAR_CAPTURE", SevWarn, v.line(g), "goroutine captures loop variable with go < 1.22; pass it as an argument")
		}
	}
	if v.hasInfiniteLoopWithoutExit(lit.Body) {
		v.add("GOROUTINE_NO_STOP", SevError, v.line(g), "goroutine runs an infinite loop with no ctx.Done()/done channel/return; it can never stop")
	}
}

// enclosingLoopVars collects the variables bound by enclosing loops.
func (v *visitor) enclosingLoopVars() map[string]bool {
	names := map[string]bool{}
	for i := len(v.stack) - 2; i >= 0; i-- {
		switch s := v.stack[i].(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return names
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{s.Key, s.Value} {
				if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
					names[id.Name] = true
				}
			}
		case *ast.ForStmt:
			if as, ok := s.Init.(*ast.AssignStmt); ok {
				for _, l := range as.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						names[id.Name] = true
					}
				}
			}
		}
	}
	return names
}

func usesAny(body ast.Node, names map[string]bool) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && names[id.Name] {
			found = true
		}
		return !found
	})
	return found
}

func paramsShadow(lit *ast.FuncLit, names map[string]bool) bool {
	if lit.Type.Params == nil {
		return false
	}
	for _, p := range lit.Type.Params.List {
		for _, n := range p.Names {
			if names[n.Name] {
				return true
			}
		}
	}
	return false
}

// selectHasExit reports a select clause whose body really leaves the loop.
func (v *visitor) selectHasExit(sel *ast.SelectStmt) bool {
	for _, stmt := range sel.Body.List {
		clause, ok := stmt.(*ast.CommClause)
		if !ok {
			continue
		}
		exits := false
		ast.Inspect(&ast.BlockStmt{List: clause.Body}, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ReturnStmt:
				exits = true
			case *ast.BranchStmt:
				if x.Tok == token.BREAK || x.Tok == token.GOTO {
					exits = true
				}
			case *ast.CallExpr:
				if pkg, name := callName(x); v.pkgName(pkg) == "os" && name == "Exit" {
					exits = true
				}
			}
			return !exits
		})
		if exits {
			return true
		}
	}
	return false
}

// enclosingFunc returns the nearest enclosing function node.
func (v *visitor) enclosingFunc() ast.Node {
	for i := len(v.stack) - 1; i >= 0; i-- {
		switch v.stack[i].(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return v.stack[i]
		}
	}
	return nil
}

// hasStopCall reports a call to name.Stop() inside n.
func hasStopCall(n ast.Node, name string) bool {
	if n == nil {
		return false
	}
	found := false
	ast.Inspect(n, func(x ast.Node) bool {
		if found {
			return false
		}
		if call, ok := x.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Stop" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == name {
					found = true
				}
			}
		}
		return !found
	})
	return found
}

// hasInfiniteLoopWithoutExit reports a top-level `for { ... }` that has no
// return, break, labeled exit, or select/channel receive that could stop it.
func (v *visitor) hasInfiniteLoopWithoutExit(body *ast.BlockStmt) bool {
	if body == nil {
		return false // body-less declaration (e.g. assembly-implemented)
	}
	for _, stmt := range body.List {
		f, ok := stmt.(*ast.ForStmt)
		if !ok || f.Cond != nil || f.Init != nil || f.Post != nil {
			continue
		}
		exits := false
		ast.Inspect(f.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ReturnStmt:
				exits = true
			case *ast.BranchStmt:
				if x.Tok == token.BREAK || x.Tok == token.GOTO {
					exits = true
				}
			case *ast.SelectStmt:
				if v.selectHasExit(x) {
					exits = true
				}
			case *ast.CallExpr:
				if pkg, name := callName(x); v.pkgName(pkg) == "os" && name == "Exit" {
					exits = true
				}
			}
			return !exits
		})
		if !exits {
			return true
		}
	}
	return false
}
