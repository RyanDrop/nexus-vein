package goscan

import (
	"go/ast"
	"go/types"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

const ginPath = "github.com/gin-gonic/gin"

// ginMethods maps the registration methods of gin.Engine and gin.RouterGroup
// to the HTTP method they bind.
var ginMethods = map[string]string{
	"GET": "GET", "POST": "POST", "PUT": "PUT", "PATCH": "PATCH", "DELETE": "DELETE",
	"HEAD": "HEAD", "OPTIONS": "OPTIONS", "Any": "*", "Handle": "",
}

// ginRouter reads Gin routes by following the engine from gin.New or
// gin.Default through Group calls and the functions it is passed to, so each
// registration gets the full prefix of its group.
type ginRouter struct{}

// ginPrefix is the path a router value adds to its registrations. Known is
// false when a group prefix could not be resolved statically.
type ginPrefix struct {
	path  string
	known bool
}

type ginWalker struct {
	s      scanner
	result *Result
	seen   map[string]bool
	done   map[ast.Node]bool // Registrations already reached from a root.
}

func (ginRouter) discover(s scanner, files []*sourceFile, result *Result) {
	w := &ginWalker{s: s, result: result, seen: make(map[string]bool), done: make(map[ast.Node]bool)}
	for _, file := range files {
		if !importsGin(file) {
			continue
		}
		for _, decl := range file.node.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !createsEngine(file, fn.Body) {
				continue
			}
			w.walk(target{file: file, body: fn.Body, decl: fn}, map[*ast.Object]ginPrefix{})
		}
	}
	// Registrations no root reaches keep their own path and say why the
	// group prefix is missing, instead of disappearing.
	// The receiver type decides, since a file may use an engine another
	// package built without importing gin itself.
	for _, file := range files {
		ast.Inspect(file.node, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || w.done[call] {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			receiver := valueType(file, selector.X)
			if _, ok := ginMethods[selector.Sel.Name]; !ok || !ginRouterType(receiver) {
				return true
			}
			if receiver.name == "Engine" {
				// An engine registers at the root, wherever it came from.
				w.register(file, call, selector.Sel.Name, ginPrefix{known: true}, "")
				return true
			}
			w.register(file, call, selector.Sel.Name, ginPrefix{known: false},
				"Could not determine the Gin group prefix of this registration.")
			return true
		})
	}
}

func importsGin(file *sourceFile) bool {
	for _, path := range file.imports {
		if path == ginPath {
			return true
		}
	}
	return false
}

func createsEngine(file *sourceFile, body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallExpr); ok && isEngineCall(file, call) {
			found = true
		}
		return !found
	})
	return found
}

func isEngineCall(file *sourceFile, call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	return ok && (selector.Sel.Name == "New" || selector.Sel.Name == "Default") && file.imported(selector.X, ginPath)
}

func ginRouterType(t typeRef) bool {
	if t.importPath != ginPath {
		return false
	}
	switch t.name {
	case "Engine", "RouterGroup", "IRouter", "IRoutes":
		return true
	}
	return false
}

// walk interprets a function body with the router values its variables and
// parameters hold.
func (w *ginWalker) walk(fn target, env map[*ast.Object]ginPrefix) {
	key := w.key(fn.body, env)
	if w.seen[key] {
		return
	}
	w.seen[key] = true
	file := fn.file
	ast.Inspect(fn.body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			// Closures do not run at registration time.
			return false
		case *ast.AssignStmt:
			if len(node.Lhs) == len(node.Rhs) {
				for i, lhs := range node.Lhs {
					if name, ok := lhs.(*ast.Ident); ok && name.Obj != nil {
						if prefix, ok := w.prefixOf(file, node.Rhs[i], env); ok {
							env[name.Obj] = prefix
						}
					}
				}
			}
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if name.Obj != nil && i < len(node.Values) {
					if prefix, ok := w.prefixOf(file, node.Values[i], env); ok {
						env[name.Obj] = prefix
					}
				}
			}
		case *ast.CallExpr:
			if selector, ok := node.Fun.(*ast.SelectorExpr); ok {
				if _, ok := ginMethods[selector.Sel.Name]; ok {
					if prefix, ok := w.prefixOf(file, selector.X, env); ok {
						w.done[node] = true
						problem := ""
						if !prefix.known {
							problem = "Could not resolve the Gin route group prefix statically."
						}
						w.register(file, node, selector.Sel.Name, prefix, problem)
						return true
					}
				}
			}
			w.follow(file, node, env)
		}
		return true
	})
}

// follow enters a function that receives a router value, binding the
// parameters to the prefixes of the arguments.
func (w *ginWalker) follow(file *sourceFile, call *ast.CallExpr, env map[*ast.Object]ginPrefix) {
	bound := make(map[int]ginPrefix)
	for i, arg := range call.Args {
		if prefix, ok := w.prefixOf(file, arg, env); ok {
			bound[i] = prefix
		}
	}
	if len(bound) == 0 {
		return
	}
	callee, _ := resolveCall(file, call.Fun)
	if callee.decl == nil {
		return
	}
	next := make(map[*ast.Object]ginPrefix)
	index := 0
	for _, field := range callee.decl.Type.Params.List {
		names := field.Names
		if len(names) == 0 {
			index++
			continue
		}
		for _, name := range names {
			if prefix, ok := bound[index]; ok && name.Obj != nil {
				next[name.Obj] = prefix
			}
			index++
		}
	}
	if len(next) > 0 {
		w.walk(callee, next)
	}
}

// prefixOf evaluates an expression that yields a router value.
func (w *ginWalker) prefixOf(file *sourceFile, expr ast.Expr, env map[*ast.Object]ginPrefix) (ginPrefix, bool) {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if expr.Obj != nil {
			prefix, ok := env[expr.Obj]
			return prefix, ok
		}
	case *ast.UnaryExpr:
		return w.prefixOf(file, expr.X, env)
	case *ast.CallExpr:
		if isEngineCall(file, expr) || valueType(file, expr).is(ginPath, "Engine") {
			return ginPrefix{known: true}, true
		}
		selector, ok := expr.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Group" || len(expr.Args) == 0 {
			return ginPrefix{}, false
		}
		parent, ok := w.prefixOf(file, selector.X, env)
		if !ok {
			return ginPrefix{}, false
		}
		segment, static := stringPrefix(file, expr.Args[0], nil, nil)
		return ginPrefix{path: joinPaths(parent.path, segment), known: parent.known && static}, true
	}
	return ginPrefix{}, false
}

// register records one route. The last handler argument is the endpoint;
// the ones before it are middleware.
func (w *ginWalker) register(file *sourceFile, call *ast.CallExpr, name string, prefix ginPrefix, problem string) {
	source := w.s.source(call.Pos())
	args := call.Args
	method := ginMethods[name]
	if name == "Handle" {
		if len(args) == 0 {
			return
		}
		value, static := stringPrefix(file, args[0], nil, nil)
		if !static || value == "" {
			w.result.Diagnostics = append(w.result.Diagnostics, analysis.Diagnostic{
				Source: source, Message: "Could not resolve the HTTP method of a Gin route.",
			})
			return
		}
		method, args = strings.ToUpper(value), args[1:]
	}
	if len(args) < 2 {
		return
	}
	relative, static := stringPrefix(file, args[0], nil, nil)
	route := Route{Method: method, Source: source}
	if !static {
		// The path lives where the analyzer cannot read it, such as a
		// dependency that is not downloaded. The route keeps the expression.
		relative = "{" + types.ExprString(args[0]) + "}"
		route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
			Source: source, Message: "Could not resolve the Gin route path " + types.ExprString(args[0]) + " statically.",
		})
	}
	route.Path = joinPaths(prefix.path, relative)
	if problem != "" {
		route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{Source: source, Message: problem})
	}
	handler, candidates := resolveCall(file, args[len(args)-1])
	switch {
	case handler.body != nil:
		w.s.trace(handler, &route, make(map[*ast.BlockStmt]bool))
	case len(candidates) > 0:
		route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
			Source:  source,
			Message: "Could not choose the implementation of an interface call: " + strings.Join(candidates, ", ") + ".",
		})
	default:
		route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
			Source: source, Message: "Could not resolve the registered HTTP handler.",
		})
	}
	w.result.Routes = append(w.result.Routes, route)
}

func (w *ginWalker) key(body *ast.BlockStmt, env map[*ast.Object]ginPrefix) string {
	parts := make([]string, 0, len(env))
	for obj, prefix := range env {
		parts = append(parts, obj.Name+"="+prefix.path)
	}
	sort.Strings(parts)
	return strconv.Itoa(int(body.Pos())) + "|" + strings.Join(parts, ",")
}

// joinPaths mirrors gin's joinPaths: a clean join that keeps a trailing slash.
func joinPaths(base, relative string) string {
	if relative == "" {
		if base == "" {
			return "/"
		}
		return base
	}
	joined := path.Join("/", base, relative)
	if strings.HasSuffix(relative, "/") && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}
	return joined
}
