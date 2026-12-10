package goscan

import (
	"go/ast"
	"go/token"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

// opaque lists third-party packages whose calls never reach a database, so
// following them would only add noise to every route.
var opaque = map[string]bool{
	ginPath: true,
}

func (s scanner) trace(fn target, route *Route, visited map[*ast.BlockStmt]bool) {
	s.traceWith(fn, collectAssigns(fn.body), route, visited)
}

// traceWith walks a body with the assignments of its enclosing function, so a
// callback that runs synchronously still sees the variables it captures.
func (s scanner) traceWith(fn target, assigns map[*ast.Object][]ast.Expr, route *Route, visited map[*ast.BlockStmt]bool) {
	if visited[fn.body] {
		return
	}
	visited[fn.body] = true
	writes := countWrites(fn.body)
	ast.Inspect(fn.body, func(node ast.Node) bool {
		if literal, ok := node.(*ast.FuncLit); ok {
			if !visited[literal.Body] {
				route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
					Source: s.source(literal.Pos()), Message: "Could not determine when an inline callback is invoked.",
				})
			}
			return false
		}
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if literal, ok := ast.Unparen(call.Fun).(*ast.FuncLit); ok {
			// func(){...}() and go func(){...}() run the body; the arguments
			// are still inspected by the walk.
			s.traceWith(target{file: fn.file, body: literal.Body}, assigns, route, visited)
			return true
		}
		if s.gormCall(fn.file, assigns, call, route, visited) {
			return false
		}
		if standardCall(fn.file, call.Fun) {
			// Callbacks given to the standard library, such as sort.Slice
			// comparators, run during the call.
			for _, arg := range call.Args {
				if literal, ok := ast.Unparen(arg).(*ast.FuncLit); ok {
					s.traceWith(target{file: fn.file, body: literal.Body}, assigns, route, visited)
				}
			}
		}
		source := s.source(call.Pos())
		if arg, isQuery := sqlArgument(fn.file, call); isQuery {
			var query Query
			query.Source = source
			query.Function = queryFunction(fn.file, call.Pos())
			if arg < len(call.Args) {
				query.Text, query.Static = stringPrefix(fn.file, call.Args[arg], nil, writes)
			}
			route.Queries = append(route.Queries, query)
			if !query.Static {
				route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
					Source: source, Message: "SQL is assembled at runtime; some database dependencies are indeterminate.",
				})
			}
			return true
		}
		next, candidates := resolveCall(fn.file, call.Fun)
		switch {
		case next.body != nil:
			s.trace(next, route, visited)
		case len(candidates) > 0:
			route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
				Source:  source,
				Message: "Could not choose the implementation of an interface call: " + strings.Join(candidates, ", ") + ".",
			})
		case possiblyUnresolved(fn.file, call.Fun):
			route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
				Source: source, Message: "Could not follow a call outside the supported static Go patterns.",
			})
		}
		return true
	})
}

// collectAssigns maps each local variable to every expression assigned to it,
// including inside closures, in source order.
func collectAssigns(body *ast.BlockStmt) map[*ast.Object][]ast.Expr {
	assigns := make(map[*ast.Object][]ast.Expr)
	if body == nil {
		return assigns
	}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			if len(node.Lhs) > 1 && len(node.Rhs) == 1 {
				// sql, args := build() binds the first result, which is
				// what callers of a builder helper read.
				if _, ok := ast.Unparen(node.Rhs[0]).(*ast.CallExpr); ok {
					if name, ok := node.Lhs[0].(*ast.Ident); ok && name.Obj != nil {
						assigns[name.Obj] = append(assigns[name.Obj], node.Rhs[0])
					}
				}
				return true
			}
			if len(node.Lhs) != len(node.Rhs) {
				return true
			}
			for i, lhs := range node.Lhs {
				if name, ok := lhs.(*ast.Ident); ok && name.Obj != nil {
					assigns[name.Obj] = append(assigns[name.Obj], node.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if name.Obj != nil && i < len(node.Values) {
					assigns[name.Obj] = append(assigns[name.Obj], node.Values[i])
				}
			}
		}
		return true
	})
	return assigns
}

func sqlArgument(file *sourceFile, call *ast.CallExpr) (int, bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return 0, false
	}
	receiver := valueType(file, selector.X)
	if receiver.importPath != "database/sql" {
		return 0, false
	}
	switch receiver.name {
	case "DB", "Tx", "Conn":
	default:
		return 0, false
	}
	switch selector.Sel.Name {
	case "QueryContext", "QueryRowContext", "ExecContext", "PrepareContext":
		return 1, true
	case "Query", "QueryRow", "Exec", "Prepare":
		return 0, true
	default:
		return 0, false
	}
}

func possiblyUnresolved(file *sourceFile, expr ast.Expr) bool {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return expr.Obj != nil && (expr.Obj.Kind == ast.Var || expr.Obj.Kind == ast.Fun)
	case *ast.SelectorExpr:
		if name, ok := expr.X.(*ast.Ident); ok && name.Obj == nil {
			path, imported := file.imports[name.Name]
			if !imported {
				return false
			}
			if file.pkg.mod.byPath[path] != nil {
				// A missing function of a scanned package is a real gap.
				return true
			}
			return thirdParty(path)
		}
		receiver := valueType(file, expr.X)
		if receiver.pkg != nil {
			_, localType := receiver.decl()
			return localType
		}
		return thirdParty(receiver.importPath)
	}
	return false
}

// standardCall reports calls to a function of the standard library.
func standardCall(file *sourceFile, expr ast.Expr) bool {
	selector, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name, ok := selector.X.(*ast.Ident)
	if !ok || name.Obj != nil {
		return false
	}
	path, imported := file.imports[name.Name]
	return imported && file.pkg.mod.byPath[path] == nil && !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
}

// thirdParty reports module paths outside the standard library, which may
// hide database access. Known opaque packages are left out.
func thirdParty(path string) bool {
	if opaque[path] {
		return false
	}
	return strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
}

func countWrites(body *ast.BlockStmt) map[*ast.Object]int {
	writes := make(map[*ast.Object]int)
	add := func(expr ast.Expr) {
		if name, ok := ast.Unparen(expr).(*ast.Ident); ok && name.Obj != nil {
			writes[name.Obj]++
		}
	}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for _, lhs := range node.Lhs {
				add(lhs)
			}
		case *ast.RangeStmt:
			if node.Key != nil {
				add(node.Key)
			}
			if node.Value != nil {
				add(node.Value)
			}
		case *ast.UnaryExpr:
			if node.Op == token.AND {
				add(node.X)
			}
		}
		return true
	})
	return writes
}
