package audit

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// errorReturning lists well-known callees whose last result is an error.
var errorReturning = map[string]bool{
	"Open": true, "OpenFile": true, "Create": true, "ReadFile": true, "WriteFile": true,
	"ReadAll": true, "ReadDir": true, "Stat": true, "Atoi": true, "ParseInt": true,
	"ParseUint": true, "ParseFloat": true, "ParseBool": true, "Marshal": true,
	"MarshalIndent": true, "Unmarshal": true, "Decode": true, "Encode": true, "Copy": true,
	"Mkdir": true, "MkdirAll": true, "Remove": true, "Rename": true, "Getwd": true,
	"Abs": true, "Rel": true,
}

// errorReturnMethods are common single-result methods whose last result is an
// error. The receiver type is not available to the AST pass, so the method
// name is the signal; --typed gives the exact answer.
var errorReturnMethods = map[string]bool{
	"Close":       true,
	"Flush":       true,
	"Commit":      true,
	"Rollback":    true,
	"Sync":        true,
	"Encode":      true,
	"EncodeToken": true,
	"Execute":     true,
}

// errorReturnFuncs are package-level functions with a single error result that
// are worth flagging when discarded into _. Most entries in errorReturning
// return multiple values, which cannot be assigned to a single blank.
var errorReturnFuncs = map[string]bool{
	"flag.Set": true,
}

// recordBodyVar remembers name when rhs is a .Body selector, scoped to
// the enclosing function, for READALL_BODY detection through variables.
func (v *visitor) recordBodyVar(name string, rhs ast.Expr) {
	sel, ok := rhs.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Body" {
		return
	}
	fn := v.enclosingFunc()
	if fn == nil {
		return
	}
	if v.bodyVars == nil {
		v.bodyVars = map[ast.Node]map[string]bool{}
	}
	set := v.bodyVars[fn]
	if set == nil {
		set = map[string]bool{}
		v.bodyVars[fn] = set
	}
	set[name] = true
}

// trackBodyValueSpec records `var b io.Reader = r.Body` declarations.
func (v *visitor) trackBodyValueSpec(spec *ast.ValueSpec) {
	for i, name := range spec.Names {
		if i < len(spec.Values) {
			v.recordBodyVar(name.Name, spec.Values[i])
		}
	}
}

func (v *visitor) checkAssign(a *ast.AssignStmt) {
	v.checkTimerAssign(a)
	if len(a.Rhs) == 1 {
		for _, lhs := range a.Lhs {
			if id, ok := lhs.(*ast.Ident); ok {
				v.recordBodyVar(id.Name, a.Rhs[0])
			}
		}
	}
	if len(a.Rhs) != 1 {
		return
	}
	call, ok := a.Rhs[0].(*ast.CallExpr)
	if !ok {
		return
	}
	last, ok := a.Lhs[len(a.Lhs)-1].(*ast.Ident)
	if !ok || last.Name != "_" {
		return
	}
	pkg, name := callName(call)
	pkg = v.pkgName(pkg)
	// In `x, _ := f()` only calls known to return an error last are flagged,
	// to avoid false positives (the audit has no type information). In
	// `_ = f()`, package functions use the same known-fallible list and method
	// calls are matched against common error-returning method names. Anything
	// else is not proven to fail here; --typed checks every discard exactly.
	if len(a.Lhs) > 1 {
		if !errorReturning[name] {
			return
		}
	} else if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if !errorReturnMethods[sel.Sel.Name] && !errorReturnFuncs[pkg+"."+name] {
			return
		}
	} else if !errorReturning[name] {
		return
	}
	if ln := v.line(a); documentedDiscard(v.commentLines[ln]) || documentedDiscard(v.commentLines[ln-1]) {
		return // documented discard
	}
	v.add("BLANK_ERROR_DROP", SevError, v.line(a), "result of "+qualified(pkg, name)+" discarded into _; handle or explicitly document the error")
}

var documentedDiscardRe = regexp.MustCompile(`//\s*nolint:errcheck\s*//\s*\S`)

// documentedDiscard accepts a discard only with a stated reason.
func documentedDiscard(comment string) bool {
	return documentedDiscardRe.MatchString(comment)
}

// checkTimerAssign flags tickers and timers created in a loop without Stop.
func (v *visitor) checkTimerAssign(a *ast.AssignStmt) {
	if len(a.Rhs) != 1 || !v.inLoop() {
		return
	}
	call, ok := a.Rhs[0].(*ast.CallExpr)
	if !ok {
		return
	}
	pkg, name := callName(call)
	pkg = v.pkgName(pkg)
	if pkg != "time" || (name != "NewTicker" && name != "NewTimer") {
		return
	}
	id, _ := a.Lhs[0].(*ast.Ident)
	if id != nil && id.Name != "_" && hasStopCall(v.enclosingFunc(), id.Name) {
		return
	}
	v.add("TIME_AFTER_IN_LOOP", SevWarn, v.line(a), "time."+name+" in a loop without Stop leaks a ticker/timer")
}

func qualified(pkg, name string) string {
	if pkg == "" && name == "" {
		return "call"
	}
	if pkg == "" {
		return name + "()"
	}
	return pkg + "." + name + "()"
}

func (v *visitor) checkErrorf(c *ast.CallExpr) {
	if len(c.Args) < 2 {
		return
	}
	lit, ok := c.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return
	}
	format, err := strconv.Unquote(lit.Value)
	if err != nil || strings.Contains(format, "%w") {
		return
	}
	for _, a := range c.Args[1:] {
		id, ok := a.(*ast.Ident)
		if ok && (id.Name == "err" || strings.HasSuffix(id.Name, "Err") || strings.HasPrefix(id.Name, "err")) {
			v.add("ERRORF_NO_WRAP", SevError, v.line(c), "fmt.Errorf formats "+id.Name+" without %w; wrap it so errors.Is/As keep working")
			return
		}
	}
}
