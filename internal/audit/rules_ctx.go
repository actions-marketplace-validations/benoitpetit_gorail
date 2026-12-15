package audit

import "go/ast"

// enclosingHasCtx reports whether any enclosing function receives a context.Context.
func (v *visitor) enclosingHasCtx() bool {
	for i := len(v.stack) - 2; i >= 0; i-- {
		var ft *ast.FuncType
		switch f := v.stack[i].(type) {
		case *ast.FuncDecl:
			ft = f.Type
		case *ast.FuncLit:
			ft = f.Type
		default:
			continue
		}
		if v.hasCtxParam(ft) {
			return true
		}
	}
	return false
}

func (v *visitor) hasCtxParam(ft *ast.FuncType) bool {
	if ft == nil || ft.Params == nil {
		return false
	}
	for _, p := range ft.Params.List {
		if v.isPkgSelector(p.Type, "context", "Context") {
			return true
		}
		if star, ok := p.Type.(*ast.StarExpr); ok && v.isPkgSelector(star.X, "http", "Request") {
			return true
		}
	}
	return false
}

func isSelector(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}

// isPkgSelector is isSelector with the package identifier resolved
// through the file's imports, so aliased packages match their base.
func (v *visitor) isPkgSelector(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || v.pkgName(id.Name) != pkg {
		return false
	}
	return isSelector(e, id.Name, name)
}
