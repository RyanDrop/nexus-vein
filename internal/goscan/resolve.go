package goscan

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// module indexes the packages of the scanned checkout by import path so calls,
// types and constants can be followed across packages without compiling.
type module struct {
	roots    map[string]string // Directory of each go.mod to its module path.
	byPath   map[string]*sourcePackage
	packages []*sourcePackage
	impls    map[typeDecl][]typeRef
}

// assignPaths gives every package the import path derived from the nearest
// go.mod above it.
func (mod *module) assignPaths() {
	for _, pkg := range mod.packages {
		for dir := pkg.dir; ; dir = filepath.Dir(dir) {
			if root, ok := mod.roots[dir]; ok {
				rel, err := filepath.Rel(dir, pkg.dir)
				if err != nil {
					break
				}
				pkg.path = root
				if rel != "." {
					pkg.path += "/" + filepath.ToSlash(rel)
				}
				if _, taken := mod.byPath[pkg.path]; !taken {
					mod.byPath[pkg.path] = pkg
				}
				break
			}
			if parent := filepath.Dir(dir); parent == dir {
				break
			}
		}
	}
}

// packageOf returns the scanned package a qualifier such as constants in
// constants.OrdersURL refers to.
func (file *sourceFile) packageOf(expr ast.Expr) *sourcePackage {
	name, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok || name.Obj != nil {
		return nil
	}
	path, ok := file.imports[name.Name]
	if !ok {
		return nil
	}
	return file.pkg.mod.byPath[path]
}

// scope lists the package of the file followed by its dot imports.
func (file *sourceFile) scope() []*sourcePackage {
	scope := []*sourcePackage{file.pkg}
	for _, path := range file.dots {
		if pkg := file.pkg.mod.byPath[path]; pkg != nil {
			scope = append(scope, pkg)
		}
	}
	return scope
}

func (file *sourceFile) function(name string) target {
	for _, pkg := range file.scope() {
		if fn, ok := pkg.functions[name]; ok {
			return fn
		}
	}
	return target{}
}

func (file *sourceFile) constant(name string) (constDecl, bool) {
	for _, pkg := range file.scope() {
		if decl, ok := pkg.consts[name]; ok {
			return decl, true
		}
	}
	return constDecl{}, false
}

type typeRef struct {
	importPath string // Empty for a type of the package that names it.
	name       string
	pkg        *sourcePackage // Set when the type is declared in the checkout.
}

func (t typeRef) is(importPath, name string) bool {
	return t.importPath == importPath && t.name == name
}

func (t typeRef) decl() (typeDecl, bool) {
	if t.pkg == nil {
		return typeDecl{}, false
	}
	decl, ok := t.pkg.types[t.name]
	return decl, ok
}

func (t typeRef) method(name string) target {
	if t.pkg == nil {
		return target{}
	}
	return t.pkg.methods[t.name][name]
}

func (t typeRef) String() string {
	path := t.importPath
	if t.pkg != nil {
		path = t.pkg.path
	}
	if path == "" {
		return t.name
	}
	return path + "." + t.name
}

// typeOf names the type an expression spells. Pointers and slices resolve to
// their element so a []Order and an *Order both describe Order.
func typeOf(file *sourceFile, expr ast.Expr) typeRef {
	switch expr := expr.(type) {
	case *ast.Ident:
		for _, pkg := range file.scope() {
			if _, ok := pkg.types[expr.Name]; ok {
				if pkg == file.pkg {
					return typeRef{name: expr.Name, pkg: pkg}
				}
				return typeRef{importPath: pkg.path, name: expr.Name, pkg: pkg}
			}
		}
		return typeRef{name: expr.Name}
	case *ast.StarExpr:
		return typeOf(file, expr.X)
	case *ast.ArrayType:
		return typeOf(file, expr.Elt)
	case *ast.IndexExpr:
		return typeOf(file, expr.X)
	case *ast.SelectorExpr:
		if name, ok := expr.X.(*ast.Ident); ok && name.Obj == nil {
			path := file.imports[name.Name]
			ref := typeRef{importPath: path, name: expr.Sel.Name}
			if pkg := file.pkg.mod.byPath[path]; pkg != nil {
				if _, ok := pkg.types[expr.Sel.Name]; ok {
					ref.pkg = pkg
				}
			}
			return ref
		}
	}
	return typeRef{}
}

func valueType(file *sourceFile, expr ast.Expr) typeRef {
	return inferType(file, expr, make(map[*ast.Object]bool))
}

func inferType(file *sourceFile, expr ast.Expr, visited map[*ast.Object]bool) typeRef {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if expr.Obj == nil || visited[expr.Obj] {
			return typeRef{}
		}
		visited[expr.Obj] = true
		switch decl := expr.Obj.Decl.(type) {
		case *ast.Field:
			return typeOf(file, decl.Type)
		case *ast.AssignStmt:
			if len(decl.Lhs) == len(decl.Rhs) {
				for i, lhs := range decl.Lhs {
					if lhsIdentifies(lhs, expr.Obj) {
						return inferType(file, decl.Rhs[i], visited)
					}
				}
			}
			if len(decl.Rhs) == 1 {
				// a, err := New() takes the first result of the call.
				if call, ok := ast.Unparen(decl.Rhs[0]).(*ast.CallExpr); ok && lhsIdentifies(decl.Lhs[0], expr.Obj) {
					return inferType(file, call, visited)
				}
			}
		case *ast.ValueSpec:
			if decl.Type != nil {
				return typeOf(file, decl.Type)
			}
			for i, name := range decl.Names {
				if name.Obj == expr.Obj && i < len(decl.Values) {
					return inferType(file, decl.Values[i], visited)
				}
			}
		}
	case *ast.UnaryExpr:
		if expr.Op == token.AND {
			return inferType(file, expr.X, visited)
		}
	case *ast.CompositeLit:
		if expr.Type != nil {
			return typeOf(file, expr.Type)
		}
	case *ast.CallExpr:
		if name, ok := expr.Fun.(*ast.Ident); ok && name.Name == "new" && name.Obj == nil && len(expr.Args) == 1 {
			// new(T) yields *T; method lookup treats both alike.
			return typeOf(file, expr.Args[0])
		}
		if selector, ok := expr.Fun.(*ast.SelectorExpr); ok &&
			selector.Sel.Name == "NewServeMux" && file.imported(selector.X, "net/http") {
			return typeRef{importPath: "net/http", name: "ServeMux"}
		}
		if callee, _ := resolveCall(file, expr.Fun); callee.decl != nil {
			if results := callee.decl.Type.Results; results != nil && len(results.List) > 0 {
				return typeOf(callee.file, results.List[0].Type)
			}
		}
	case *ast.SelectorExpr:
		receiver := inferType(file, expr.X, visited)
		if decl, ok := receiver.decl(); ok {
			if definition, ok := decl.node.(*ast.StructType); ok {
				for _, field := range definition.Fields.List {
					for _, name := range field.Names {
						if name.Name == expr.Sel.Name {
							return typeOf(decl.file, field.Type)
						}
					}
				}
			}
		}
	}
	return typeRef{}
}

func lhsIdentifies(expr ast.Expr, obj *ast.Object) bool {
	name, ok := expr.(*ast.Ident)
	return ok && name.Obj == obj
}

func (file *sourceFile) imported(expr ast.Expr, path string) bool {
	name, ok := expr.(*ast.Ident)
	return ok && name.Obj == nil && file.imports[name.Name] == path
}

// resolveCall finds the body a call runs. A method called on an interface
// goes to the only type of the checkout that implements it; when several do,
// the target is empty and candidates lists them.
func resolveCall(file *sourceFile, expr ast.Expr) (fn target, candidates []string) {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if expr.Obj == nil || expr.Obj.Kind == ast.Fun {
			return file.function(expr.Name), nil
		}
	case *ast.SelectorExpr:
		if pkg := file.packageOf(expr.X); pkg != nil {
			return pkg.functions[expr.Sel.Name], nil
		}
		receiver := valueType(file, expr.X)
		if fn := receiver.method(expr.Sel.Name); fn.body != nil {
			return fn, nil
		}
		impls := receiver.implementations()
		switch len(impls) {
		case 0:
		case 1:
			return impls[0].method(expr.Sel.Name), nil
		default:
			for _, impl := range impls {
				candidates = append(candidates, impl.String())
			}
			return target{}, candidates
		}
	case *ast.FuncLit:
		return target{file: file, body: expr.Body}, nil
	case *ast.CallExpr:
		selector, ok := expr.Fun.(*ast.SelectorExpr)
		if ok && len(expr.Args) == 1 && selector.Sel.Name == "HandlerFunc" && file.imported(selector.X, "net/http") {
			return resolveCall(file, expr.Args[0])
		}
	}
	return target{}, nil
}

// implementations lists the checkout types whose methods cover an interface.
// Mock folders do not count; test files are never indexed.
func (t typeRef) implementations() []typeRef {
	decl, ok := t.decl()
	if !ok {
		return nil
	}
	iface, ok := decl.node.(*ast.InterfaceType)
	if !ok {
		return nil
	}
	mod := t.pkg.mod
	if mod.impls == nil {
		mod.impls = make(map[typeDecl][]typeRef)
	}
	if found, ok := mod.impls[decl]; ok {
		return found
	}
	wanted := map[string]string{}
	for _, method := range iface.Methods.List {
		fn, ok := method.Type.(*ast.FuncType)
		if !ok {
			continue
		}
		for _, name := range method.Names {
			wanted[name.Name] = signature(fn)
		}
	}
	var found []typeRef
	if len(wanted) > 0 {
		for _, pkg := range mod.packages {
			if mockDir(pkg.dir) {
				continue
			}
			for typeName, methods := range pkg.methods {
				complete := true
				for name, shape := range wanted {
					fn, ok := methods[name]
					if !ok || fn.decl == nil || signature(fn.decl.Type) != shape {
						complete = false
						break
					}
				}
				if complete {
					found = append(found, typeRef{importPath: pkg.path, name: typeName, pkg: pkg})
				}
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].String() < found[j].String() })
	found = narrowImplementations(t, found)
	mod.impls[decl] = found
	return found
}

// narrowImplementations chooses among types with the same method set, which
// is common for a service and the repository it wraps. Types that a
// constructor returns as the interface win; otherwise types declared beside
// the interface do. Without either signal every candidate stays.
func narrowImplementations(iface typeRef, found []typeRef) []typeRef {
	if len(found) < 2 {
		return found
	}
	candidates := map[typeRef]bool{}
	for _, impl := range found {
		candidates[impl] = true
	}
	constructed := map[typeRef]bool{}
	for _, pkg := range iface.pkg.mod.packages {
		if mockDir(pkg.dir) {
			continue
		}
		for _, fn := range pkg.functions {
			results := fn.decl.Type.Results
			if results == nil || len(results.List) == 0 {
				continue
			}
			result := typeOf(fn.file, results.List[0].Type)
			if result.pkg != iface.pkg || result.name != iface.name {
				continue
			}
			ast.Inspect(fn.body, func(node ast.Node) bool {
				if _, ok := node.(*ast.FuncLit); ok {
					return false
				}
				ret, ok := node.(*ast.ReturnStmt)
				if !ok || len(ret.Results) == 0 {
					return true
				}
				value := ast.Unparen(ret.Results[0])
				if unary, ok := value.(*ast.UnaryExpr); ok {
					value = unary.X
				}
				if literal, ok := value.(*ast.CompositeLit); ok {
					returned := typeOf(fn.file, literal.Type)
					for impl := range candidates {
						if impl.pkg == returned.pkg && impl.name == returned.name {
							constructed[impl] = true
						}
					}
				}
				return true
			})
		}
	}
	pick := func(keep func(typeRef) bool) []typeRef {
		var out []typeRef
		for _, impl := range found {
			if keep(impl) {
				out = append(out, impl)
			}
		}
		return out
	}
	if chosen := pick(func(impl typeRef) bool { return constructed[impl] }); len(chosen) > 0 {
		return chosen
	}
	if chosen := pick(func(impl typeRef) bool { return impl.pkg == iface.pkg }); len(chosen) > 0 {
		return chosen
	}
	return found
}

// signature describes a function type by the shape of its parameters and
// results, ignoring names and package qualifiers, which may be aliased
// differently in the interface and in the implementation.
func signature(fn *ast.FuncType) string {
	var out strings.Builder
	list := func(fields *ast.FieldList) {
		out.WriteByte('(')
		if fields != nil {
			for _, field := range fields.List {
				count := len(field.Names)
				if count == 0 {
					count = 1
				}
				shape := typeShape(field.Type)
				for i := 0; i < count; i++ {
					out.WriteString(shape)
					out.WriteByte(',')
				}
			}
		}
		out.WriteByte(')')
	}
	list(fn.Params)
	list(fn.Results)
	return out.String()
}

func typeShape(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.Ident:
		return expr.Name
	case *ast.SelectorExpr:
		return expr.Sel.Name
	case *ast.StarExpr:
		return "*" + typeShape(expr.X)
	case *ast.ArrayType:
		return "[]" + typeShape(expr.Elt)
	case *ast.Ellipsis:
		return "..." + typeShape(expr.Elt)
	case *ast.MapType:
		return "map[" + typeShape(expr.Key) + "]" + typeShape(expr.Value)
	case *ast.IndexExpr:
		return typeShape(expr.X) + "[" + typeShape(expr.Index) + "]"
	case *ast.IndexListExpr:
		parts := make([]string, len(expr.Indices))
		for i, index := range expr.Indices {
			parts[i] = typeShape(index)
		}
		return typeShape(expr.X) + "[" + strings.Join(parts, ",") + "]"
	case *ast.ChanType:
		return "chan " + typeShape(expr.Value)
	case *ast.FuncType:
		return "func" + signature(expr)
	case *ast.InterfaceType:
		return "interface"
	case *ast.StructType:
		return "struct"
	}
	return "?"
}

func mockDir(dir string) bool {
	for _, part := range strings.Split(filepath.ToSlash(dir), "/") {
		if part == "mock" || part == "mocks" {
			return true
		}
	}
	return false
}

// stringPrefix evaluates a string expression from literals, concatenation,
// constants of any scanned package and fmt.Sprintf with %s verbs. Static is
// false when part of the value is only known at runtime; the text is then the
// known prefix.
func stringPrefix(file *sourceFile, expr ast.Expr, active map[*ast.Object]bool, writes map[*ast.Object]int) (string, bool) {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.BasicLit:
		if expr.Kind == token.STRING {
			value, err := strconv.Unquote(expr.Value)
			return value, err == nil
		}
	case *ast.BinaryExpr:
		if expr.Op == token.ADD {
			left, static := stringPrefix(file, expr.X, active, writes)
			if !static {
				return left, false
			}
			right, static := stringPrefix(file, expr.Y, active, writes)
			return left + right, static
		}
	case *ast.SelectorExpr:
		if pkg := file.packageOf(expr.X); pkg != nil {
			if decl, ok := pkg.consts[expr.Sel.Name]; ok {
				return decl.value(active)
			}
		}
	case *ast.CallExpr:
		return sprintf(file, expr, active, writes)
	case *ast.Ident:
		if expr.Obj == nil {
			if decl, ok := file.constant(expr.Name); ok {
				return decl.value(active)
			}
			return "", false
		}
		if active[expr.Obj] {
			return "", false
		}
		if active == nil {
			active = make(map[*ast.Object]bool)
		}
		active[expr.Obj] = true
		defer delete(active, expr.Obj)
		switch decl := expr.Obj.Decl.(type) {
		case *ast.ValueSpec:
			if expr.Obj.Kind == ast.Con {
				for i, name := range decl.Names {
					if name.Obj == expr.Obj && i < len(decl.Values) {
						return stringPrefix(file, decl.Values[i], active, writes)
					}
				}
			}
		case *ast.AssignStmt:
			// An initializer can supply evidence only if the variable cannot
			// have been reassigned or modified through its address.
			if writes[expr.Obj] != 1 {
				return "", false
			}
			if len(decl.Lhs) == len(decl.Rhs) {
				for i, lhs := range decl.Lhs {
					if lhsIdentifies(lhs, expr.Obj) {
						return stringPrefix(file, decl.Rhs[i], active, writes)
					}
				}
			}
		}
	}
	return "", false
}

func (decl constDecl) value(active map[*ast.Object]bool) (string, bool) {
	obj := decl.spec.Names[decl.index].Obj
	if obj != nil {
		if active[obj] {
			return "", false
		}
		if active == nil {
			active = make(map[*ast.Object]bool)
		}
		active[obj] = true
		defer delete(active, obj)
	}
	return stringPrefix(decl.file, decl.spec.Values[decl.index], active, nil)
}

// sprintf evaluates fmt.Sprintf calls whose verbs are all %s or %v.
func sprintf(file *sourceFile, call *ast.CallExpr, active map[*ast.Object]bool, writes map[*ast.Object]int) (string, bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Sprintf" || !file.imported(selector.X, "fmt") || len(call.Args) == 0 {
		return "", false
	}
	format, static := stringPrefix(file, call.Args[0], active, writes)
	if !static {
		return format, false
	}
	var out strings.Builder
	arg := 1
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 == len(format) {
			out.WriteByte(format[i])
			continue
		}
		i++
		switch format[i] {
		case '%':
			out.WriteByte('%')
		case 's', 'v':
			if arg >= len(call.Args) {
				return out.String(), false
			}
			value, static := stringPrefix(file, call.Args[arg], active, writes)
			out.WriteString(value)
			if !static {
				return out.String(), false
			}
			arg++
		default:
			return out.String(), false
		}
	}
	return out.String(), true
}

// sprintfTemplate renders an fmt.Sprintf call with a static format for SQL
// evidence: static %s and %v arguments are inlined and every other argument
// becomes a ? placeholder, so the whole format survives. It also returns the
// runtime arguments, since one of them may itself be SQL.
func sprintfTemplate(file *sourceFile, call *ast.CallExpr) (string, []ast.Expr, bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Sprintf" || !file.imported(selector.X, "fmt") || len(call.Args) == 0 {
		return "", nil, false
	}
	format, static := stringPrefix(file, call.Args[0], nil, nil)
	if !static {
		return "", nil, false
	}
	var out strings.Builder
	var runtime []ast.Expr
	var quote byte
	arg := 1
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 == len(format) {
			switch c := format[i]; {
			case quote != 0 && c == quote:
				quote = 0
			case quote == 0 && (c == '\'' || c == '"'):
				quote = c
			}
			out.WriteByte(format[i])
			continue
		}
		i++
		if format[i] == '%' {
			out.WriteByte('%')
			continue
		}
		// Skip flags, width and precision up to the verb letter.
		for i < len(format) && strings.IndexByte("+-# 0123456789.*[]", format[i]) >= 0 {
			i++
		}
		if i == len(format) {
			break
		}
		verb := format[i]
		if arg >= len(call.Args) {
			out.WriteByte('?')
			continue
		}
		value, static := "", false
		if verb == 's' || verb == 'v' {
			value, static = stringPrefix(file, call.Args[arg], nil, nil)
		}
		if static {
			out.WriteString(value)
		} else {
			out.WriteByte('?')
			// Only text spliced outside quotes can be SQL; a quoted
			// argument is a value.
			if quote == 0 && (verb == 's' || verb == 'v') {
				runtime = append(runtime, call.Args[arg])
			}
		}
		arg++
	}
	return out.String(), runtime, true
}
