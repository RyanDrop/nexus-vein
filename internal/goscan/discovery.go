// Package goscan discovers Go HTTP routes and the database calls reachable from them.
package goscan

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type Result struct {
	Routes      []Route
	Diagnostics []analysis.Diagnostic
	// Unsupported names the HTTP router the checkout imports when no route
	// could be read, such as "Echo".
	Unsupported string
}

type Route struct {
	Method      string
	Path        string
	Source      analysis.Source
	Queries     []Query
	Diagnostics []analysis.Diagnostic
}

type Query struct {
	Function string
	Source   analysis.Source
	Text     string // SQL, its static pieces, or the reconstructed ORM chain.
	Static   bool
	// ORM describes a query an ORM assembles from SQL fragments. Lenient
	// queries use those fragments directly; raw SQL also uses them as a
	// fallback outside the strict PostgreSQL subset.
	ORM *ORMQuery
}

// ORMQuery is a statement rebuilt from ORM calls: the main table, the SQL
// fragments passed to builder methods and the columns of the mapped struct.
type ORMQuery struct {
	// Lenient keeps evidence text out of the SQL parser when the query is
	// reconstructed from builder calls or runtime SQL pieces.
	Lenient   bool
	Statement analysis.Statement
	Table     string // Table text as written, such as "tb_orders o".
	Fragments []Fragment
	Columns   []analysis.ColumnUse // Columns of the main table.
	// Optional are columns a SELECT * may fill: kept when the main table has
	// them and dropped silently otherwise.
	Optional []string
}

// Fragment is SQL text whose columns default to Role until a clause keyword
// inside the text changes it.
type Fragment struct {
	Text string
	Role analysis.ColumnRole
}

type sourceFile struct {
	pkg     *sourcePackage
	node    *ast.File
	imports map[string]string
	dots    []string // Import paths imported with a dot.
}

type sourcePackage struct {
	path      string // Import path; empty outside a Go module.
	dir       string
	mod       *module
	functions map[string]target
	methods   map[string]map[string]target
	types     map[string]typeDecl
	consts    map[string]constDecl
}

type typeDecl struct {
	file *sourceFile
	node ast.Expr
}

type constDecl struct {
	file  *sourceFile
	spec  *ast.ValueSpec
	index int
}

type target struct {
	file *sourceFile
	body *ast.BlockStmt
	decl *ast.FuncDecl // Nil for function literals.
}

type scanner struct {
	root string
	fset *token.FileSet
}

// routerAdapter discovers the routes one HTTP router registers. Every adapter
// sees all files, so a checkout may mix routers.
type routerAdapter interface {
	discover(s scanner, files []*sourceFile, result *Result)
}

var adapters = []routerAdapter{netHTTP{}, ginRouter{}}

// Discover walks a checkout using the current Go build context. A malformed Go
// file is reported as a coverage gap so other packages can still be analyzed.
func Discover(root string) (Result, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	s := scanner{root: root, fset: token.NewFileSet()}
	var result Result
	mod := &module{byPath: make(map[string]*sourcePackage), roots: make(map[string]string)}
	packages := make(map[string]*sourcePackage)
	var files []*sourceFile
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata" || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == "go.mod" {
			if module := modulePath(path); module != "" {
				mod.roots[filepath.Dir(path)] = module
			}
			return nil
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		matches, err := build.Default.MatchFile(filepath.Dir(path), entry.Name())
		if err != nil {
			result.Diagnostics = append(result.Diagnostics, s.fileDiagnostic(path, "Could not read Go build constraints: "+err.Error()))
			return nil
		}
		if !matches {
			return nil
		}
		node, err := parser.ParseFile(s.fset, path, nil, parser.AllErrors)
		if err != nil {
			result.Diagnostics = append(result.Diagnostics, s.fileDiagnostic(path, "Could not parse Go source: "+err.Error()))
			return nil
		}
		key := filepath.Dir(path) + ":" + node.Name.Name
		pkg := packages[key]
		if pkg == nil {
			pkg = &sourcePackage{
				dir:       filepath.Dir(path),
				mod:       mod,
				functions: make(map[string]target),
				methods:   make(map[string]map[string]target),
				types:     make(map[string]typeDecl),
				consts:    make(map[string]constDecl),
			}
			packages[key] = pkg
			mod.packages = append(mod.packages, pkg)
		}
		file := &sourceFile{pkg: pkg, node: node, imports: make(map[string]string)}
		for _, spec := range node.Imports {
			path, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				continue
			}
			name := filepath.Base(path)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			if name == "." {
				file.dots = append(file.dots, path)
				continue
			}
			file.imports[name] = path
		}
		index(file)
		files = append(files, file)
		return nil
	})
	if err != nil {
		return Result{}, fmt.Errorf("scan Go checkout: %w", err)
	}
	mod.assignPaths()
	for _, adapter := range adapters {
		adapter.discover(s, files, &result)
	}
	if len(result.Routes) == 0 {
		s.reportUnsupportedRouter(files, &result)
	}
	sort.SliceStable(result.Routes, func(i, j int) bool {
		a, b := result.Routes[i], result.Routes[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Method < b.Method
	})
	return result, nil
}

// modulePath reads the module directive of a go.mod file.
func modulePath(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if rest, ok := strings.CutPrefix(line, "module"); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}

// routers maps import paths of HTTP routers the analyzer does not read yet.
var routers = []struct{ prefix, name string }{
	{"github.com/labstack/echo", "Echo"},
	{"github.com/go-chi/chi", "Chi"},
	{"github.com/gofiber/fiber", "Fiber"},
	{"github.com/gorilla/mux", "Gorilla mux"},
	{"github.com/julienschmidt/httprouter", "httprouter"},
}

// reportUnsupportedRouter explains an empty route list when the checkout
// registers its routes with a router the analyzer does not read yet.
func (s scanner) reportUnsupportedRouter(files []*sourceFile, result *Result) {
	for _, router := range routers {
		for _, file := range files {
			for _, spec := range file.node.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil || (path != router.prefix && !strings.HasPrefix(path, router.prefix+"/")) {
					continue
				}
				result.Unsupported = router.name
				result.Diagnostics = append(result.Diagnostics, analysis.Diagnostic{
					Source:  s.source(spec.Pos()),
					Message: fmt.Sprintf("No net/http routes found. The checkout uses %s (%s), which the analyzer does not support yet.", router.name, router.prefix),
				})
				return
			}
		}
	}
}

func index(file *sourceFile) {
	for _, decl := range file.node.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if decl.Body == nil {
				continue
			}
			fn := target{file: file, body: decl.Body, decl: decl}
			if decl.Recv == nil {
				file.pkg.functions[decl.Name.Name] = fn
				continue
			}
			receiver := typeOf(file, decl.Recv.List[0].Type)
			if receiver.name == "" || receiver.importPath != "" {
				continue
			}
			if file.pkg.methods[receiver.name] == nil {
				file.pkg.methods[receiver.name] = make(map[string]target)
			}
			file.pkg.methods[receiver.name][decl.Name.Name] = fn
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					file.pkg.types[spec.Name.Name] = typeDecl{file: file, node: spec.Type}
				case *ast.ValueSpec:
					if decl.Tok != token.CONST {
						continue
					}
					for i, name := range spec.Names {
						if i < len(spec.Values) {
							file.pkg.consts[name.Name] = constDecl{file: file, spec: spec, index: i}
						}
					}
				}
			}
		}
	}
}

// netHTTP reads routes registered on net/http with HandleFunc or Handle.
type netHTTP struct{}

func (netHTTP) discover(s scanner, files []*sourceFile, result *Result) {
	for _, file := range files {
		s.discoverRoutes(file, result)
	}
}

func (s scanner) discoverRoutes(file *sourceFile, result *Result) {
	ast.Inspect(file.node, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (selector.Sel.Name != "HandleFunc" && selector.Sel.Name != "Handle") {
			return true
		}
		if !file.imported(selector.X, "net/http") && !valueType(file, selector.X).is("net/http", "ServeMux") {
			return true
		}
		if len(call.Args) != 2 {
			return true
		}
		source := s.source(call.Pos())
		pattern, static := stringPrefix(file, call.Args[0], nil, nil)
		method, path, valid := routePattern(pattern)
		if !static || !valid {
			result.Diagnostics = append(result.Diagnostics, analysis.Diagnostic{
				Source: source, Message: "Could not resolve the net/http route pattern.",
			})
			return true
		}
		route := Route{Method: method, Path: path, Source: source}
		if handler, _ := resolveCall(file, call.Args[1]); handler.body != nil {
			s.trace(handler, &route, make(map[*ast.BlockStmt]bool))
		} else {
			route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{
				Source: source, Message: "Could not resolve the registered HTTP handler.",
			})
		}
		result.Routes = append(result.Routes, route)
		return true
	})
}

func routePattern(pattern string) (method, path string, valid bool) {
	method, path = "*", pattern
	if index := strings.IndexAny(pattern, " \t"); index >= 0 {
		method, path = pattern[:index], strings.TrimLeft(pattern[index:], " \t")
	}
	// Host-qualified patterns are outside the route identity supported by v1.
	return method, path, method != "" && strings.HasPrefix(path, "/") && !strings.ContainsAny(path, " \t\n\r")
}

func (s scanner) source(pos token.Pos) analysis.Source {
	position := s.fset.PositionFor(pos, false)
	path, err := filepath.Rel(s.root, position.Filename)
	if err != nil {
		path = filepath.Base(position.Filename)
	}
	return analysis.Source{File: filepath.ToSlash(path), Line: position.Line}
}

// queryFunction names the enclosing declaration, including for calls in closures.
func queryFunction(file *sourceFile, pos token.Pos) string {
	for _, decl := range file.node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || pos < fn.Pos() || pos > fn.End() {
			continue
		}
		name := file.node.Name.Name + "."
		if fn.Recv != nil && len(fn.Recv.List) > 0 {
			var receiver bytes.Buffer
			_ = format.Node(&receiver, token.NewFileSet(), fn.Recv.List[0].Type)
			name += "(" + receiver.String() + ")."
		}
		return name + fn.Name.Name
	}
	return ""
}

func (s scanner) fileDiagnostic(path, message string) analysis.Diagnostic {
	relative, err := filepath.Rel(s.root, path)
	if err != nil {
		relative = filepath.Base(path)
	}
	relative = filepath.ToSlash(relative)
	message = strings.ReplaceAll(message, path, relative)
	message = strings.ReplaceAll(message, filepath.ToSlash(path), relative)
	return analysis.Diagnostic{Source: analysis.Source{File: relative, Line: 1}, Message: message}
}
