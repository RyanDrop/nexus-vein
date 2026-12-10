package goscan

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

const gormPath = "gorm.io/gorm"

// gormBuilders return a *gorm.DB that carries more of the statement.
var gormBuilders = map[string]bool{
	"Table": true, "Model": true, "Select": true, "Omit": true, "Where": true, "Or": true, "Not": true,
	"Joins": true, "InnerJoins": true, "Group": true, "Having": true, "Order": true, "Distinct": true,
	"Limit": true, "Offset": true, "Preload": true, "Clauses": true, "WithContext": true, "Session": true,
	"Debug": true, "Unscoped": true, "Raw": true, "Attrs": true, "Assign": true, "Scopes": true, "Begin": true,
}

// gormTerminals run the statement. The value is the statement they run.
var gormTerminals = map[string]analysis.Statement{
	"Find": analysis.Select, "First": analysis.Select, "Take": analysis.Select, "Last": analysis.Select,
	"Scan": analysis.Select, "Count": analysis.Select, "Pluck": analysis.Select, "Row": analysis.Select,
	"Rows": analysis.Select, "FirstOrInit": analysis.Select, "FirstOrCreate": analysis.Insert,
	"Create": analysis.Insert, "CreateInBatches": analysis.Insert, "Save": analysis.Insert,
	"Update": analysis.Update, "Updates": analysis.Update, "UpdateColumn": analysis.Update, "UpdateColumns": analysis.Update,
	"Delete": analysis.Delete, "Exec": "",
}

// gormStep is one call of a chain, with the arguments the analyzer can read.
type gormStep struct {
	method  string
	pos     ast.Node
	file    *sourceFile
	args    []ast.Expr
	assigns map[*ast.Object][]ast.Expr // Of the function that made the call.
}

// chainScope evaluates chain variables of one function. Bound holds the
// chains passed in as *gorm.DB parameters.
type chainScope struct {
	file    *sourceFile
	assigns map[*ast.Object][]ast.Expr
	bound   map[*ast.Object][]gormStep
}

func isGormType(t typeRef) bool { return t.is(gormPath, "DB") }

// isGorm reports whether an expression is a *gorm.DB, looking through the
// builder calls of a chain to the value it starts from.
func isGorm(file *sourceFile, expr ast.Expr) bool {
	for depth := 0; depth < 64; depth++ {
		call, ok := ast.Unparen(expr).(*ast.CallExpr)
		if !ok {
			if isGormType(valueType(file, expr)) {
				return true
			}
			// query := db.Model(...) declares a chain whose builder result
			// type the analyzer cannot read from the external package.
			if next := declaredValue(expr); next != nil {
				expr = next
				continue
			}
			return false
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !gormBuilders[selector.Sel.Name] {
			return isGormType(valueType(file, call))
		}
		expr = selector.X
	}
	return false
}

// declaredValue returns the value a local variable was declared with by :=.
func declaredValue(expr ast.Expr) ast.Expr {
	ident, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok || ident.Obj == nil {
		return nil
	}
	assign, ok := ident.Obj.Decl.(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != len(assign.Rhs) {
		return nil
	}
	for i, lhs := range assign.Lhs {
		if name, ok := lhs.(*ast.Ident); ok && name.Obj == ident.Obj {
			return assign.Rhs[i]
		}
	}
	return nil
}

// gormCall handles a call on a *gorm.DB. Terminal calls become queries,
// transactions run their callback inline and builder calls are skipped. It
// reports false for calls that are not GORM.
func (s scanner) gormCall(file *sourceFile, assigns map[*ast.Object][]ast.Expr, call *ast.CallExpr, route *Route, visited map[*ast.BlockStmt]bool) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := selector.Sel.Name
	_, terminal := gormTerminals[name]
	if !terminal && !gormBuilders[name] && name != "Transaction" {
		return false
	}
	if !isGorm(file, selector.X) {
		return false
	}
	switch {
	case name == "Transaction":
		for _, arg := range call.Args {
			if literal, ok := arg.(*ast.FuncLit); ok {
				s.traceWith(target{file: file, body: literal.Body}, assigns, route, visited)
			}
		}
	case terminal:
		sc := chainScope{file: file, assigns: assigns, bound: map[*ast.Object][]gormStep{}}
		steps := s.steps(sc, selector.X, map[*ast.Object]bool{}, 0)
		steps = append(steps, gormStep{method: name, pos: call, file: file, args: call.Args, assigns: assigns})
		s.gormQuery(steps, route)
	}
	return true
}

// steps collects the builder calls that shaped a chain: the ones written
// before the terminal call, those assigned to the variables it starts from
// and those made by helper functions that return the chain.
func (s scanner) steps(sc chainScope, expr ast.Expr, active map[*ast.Object]bool, depth int) []gormStep {
	if depth > 16 {
		return nil
	}
	switch expr := ast.Unparen(expr).(type) {
	case *ast.CallExpr:
		selector, ok := expr.Fun.(*ast.SelectorExpr)
		if ok && gormBuilders[selector.Sel.Name] && isGorm(sc.file, selector.X) {
			out := s.steps(sc, selector.X, active, depth+1)
			return append(out, gormStep{method: selector.Sel.Name, pos: expr, file: sc.file, args: expr.Args, assigns: sc.assigns})
		}
		callee, _ := resolveCall(sc.file, expr.Fun)
		if callee.decl == nil || callee.decl.Type.Results == nil || len(callee.decl.Type.Results.List) == 0 ||
			!isGormType(typeOf(callee.file, callee.decl.Type.Results.List[0].Type)) {
			return nil
		}
		next := chainScope{file: callee.file, assigns: collectAssigns(callee.body), bound: map[*ast.Object][]gormStep{}}
		index := 0
		for _, field := range callee.decl.Type.Params.List {
			if len(field.Names) == 0 {
				index++
				continue
			}
			for _, name := range field.Names {
				if index < len(expr.Args) && name.Obj != nil && isGorm(sc.file, expr.Args[index]) {
					next.bound[name.Obj] = s.steps(sc, expr.Args[index], active, depth+1)
				}
				index++
			}
		}
		var out []gormStep
		ast.Inspect(callee.body, func(node ast.Node) bool {
			if _, ok := node.(*ast.FuncLit); ok {
				return false
			}
			if ret, ok := node.(*ast.ReturnStmt); ok && len(ret.Results) > 0 {
				out = appendSteps(out, s.steps(next, ret.Results[0], map[*ast.Object]bool{}, depth+1))
			}
			return true
		})
		return out
	case *ast.Ident:
		if expr.Obj == nil || active[expr.Obj] {
			return nil
		}
		active[expr.Obj] = true
		defer delete(active, expr.Obj)
		out := appendSteps(nil, sc.bound[expr.Obj])
		for _, value := range sc.assigns[expr.Obj] {
			out = appendSteps(out, s.steps(sc, value, active, depth+1))
		}
		return out
	}
	return nil
}

func appendSteps(out, more []gormStep) []gormStep {
	for _, step := range more {
		seen := false
		for _, existing := range out {
			if existing.pos == step.pos {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, step)
		}
	}
	return out
}

// gormQuery turns the steps of one chain into a query the correlator can
// resolve against the DDL.
func (s scanner) gormQuery(steps []gormStep, route *Route) {
	last := steps[len(steps)-1]
	source := s.source(last.pos.Pos())
	function := queryFunction(last.file, last.pos.Pos())
	static := true
	gap := func(step gormStep, message string) {
		static = false
		route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{Source: s.source(step.pos.Pos()), Message: message})
	}
	text := func(step gormStep, arg int) (string, bool) {
		if arg >= len(step.args) {
			return "", false
		}
		value, static := stringPrefix(step.file, step.args[arg], nil, nil)
		if !static {
			gap(step, "GORM clause is built at runtime; some columns are indeterminate.")
		}
		return value, static
	}
	var raw *gormStep
	for i := range steps {
		if steps[i].method == "Raw" || steps[i].method == "Exec" {
			raw = &steps[i]
		}
	}
	if raw != nil {
		sql, static := text(*raw, 0)
		sql = placeholders(sql)
		query := Query{Source: source, Function: function, Text: sql, Static: static, ORM: &ORMQuery{
			Statement: leadingStatement(sql),
			Fragments: []Fragment{{Text: sql, Role: analysis.Projection}},
		}}
		if !static && len(raw.args) > 0 {
			// SQL assembled from pieces, such as a base constant with
			// filters appended: every static piece is read leniently.
			pieces := sqlPieces(raw.file, raw.args[0], raw.assigns, map[*ast.Object]bool{}, 0)
			if len(pieces) > 0 {
				joined := placeholders(strings.Join(pieces, "\n"))
				query = Query{Source: source, Function: function, Text: joined, Static: false, ORM: &ORMQuery{
					Lenient:   true,
					Statement: leadingStatement(joined),
					Fragments: []Fragment{{Text: joined, Role: analysis.Projection}},
				}}
			}
		}
		route.Queries = append(route.Queries, query)
		return
	}
	statement := gormTerminals[last.method]
	orm := &ORMQuery{Statement: statement, Lenient: true}
	var model, dest, updated typeRef
	var selects, writes []string
	omit := map[string]bool{}
	for _, step := range steps {
		switch step.method {
		case "Table":
			if value, static := text(step, 0); static {
				orm.Table = strings.TrimSpace(value)
			}
		case "Model":
			if len(step.args) > 0 {
				model = valueType(step.file, step.args[0])
			}
		case "Select", "Distinct":
			for i, arg := range step.args {
				if i > 0 && !stringish(arg) {
					break
				}
				for _, value := range stringValues(step.file, arg) {
					selects = append(selects, value)
				}
				if len(stringValues(step.file, arg)) == 0 {
					gap(step, "GORM clause is built at runtime; some columns are indeterminate.")
				}
			}
		case "Omit":
			for _, arg := range step.args {
				for _, value := range stringValues(step.file, arg) {
					// GORM splits a single "A,B" argument itself.
					for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
						omit[part] = true
					}
				}
			}
		case "Where", "Or", "Not", "Having":
			if len(step.args) == 0 {
				continue
			}
			if !stringish(step.args[0]) {
				gap(step, "GORM condition given as a struct or map; its columns were not read.")
				continue
			}
			if value, _ := text(step, 0); value != "" {
				orm.Fragments = append(orm.Fragments, Fragment{Text: placeholders(value), Role: analysis.Filter})
			}
		case "Joins", "InnerJoins":
			value, _ := text(step, 0)
			if strings.ContainsAny(strings.TrimSpace(value), " \t\n") {
				if step.method == "InnerJoins" && !strings.Contains(strings.ToLower(value), "join") {
					value = "join " + value
				}
				orm.Fragments = append(orm.Fragments, Fragment{Text: placeholders(value), Role: analysis.Join})
			} else if value != "" {
				gap(step, "GORM association join "+value+" was not read.")
			}
		case "Group":
			if value, _ := text(step, 0); value != "" {
				orm.Fragments = append(orm.Fragments, Fragment{Text: value, Role: analysis.Projection})
			}
		case "Order":
			if len(step.args) > 0 && stringish(step.args[0]) {
				if value, _ := text(step, 0); value != "" {
					orm.Fragments = append(orm.Fragments, Fragment{Text: value, Role: analysis.Sort})
				}
			}
		case "Pluck":
			if value, static := text(step, 0); static {
				selects = append(selects, value)
			}
			if len(step.args) > 1 {
				dest = valueType(step.file, step.args[1])
			}
		case "Update", "UpdateColumn":
			if value, static := text(step, 0); static {
				writes = append(writes, value)
			}
		case "Updates", "UpdateColumns":
			if len(step.args) > 0 {
				keys, entity := updateKeys(step.file, step.args[0])
				writes = append(writes, keys...)
				if entity.pkg != nil {
					updated = entity
				}
			}
		case "Find", "First", "Take", "Last", "Scan", "Create", "CreateInBatches", "Save", "Delete",
			"FirstOrInit", "FirstOrCreate":
			if len(step.args) > 0 {
				dest = valueType(step.file, step.args[0])
			}
			// First(&order, "id = ?", id) takes an inline condition.
			if len(step.args) > 1 && stringish(step.args[1]) {
				if value, _ := text(step, 1); value != "" {
					orm.Fragments = append(orm.Fragments, Fragment{Text: placeholders(value), Role: analysis.Filter})
				}
			}
		}
	}
	entity := model
	if entity.pkg == nil {
		entity = dest
	}
	if orm.Table == "" {
		orm.Table = tableName(entity)
	}
	if orm.Table == "" {
		gap(last, "Could not determine the table of a GORM query.")
		return
	}
	if updated.pkg == nil {
		updated = entity
	}
	switch {
	case statement == analysis.Select:
		for _, column := range selects {
			orm.Fragments = append(orm.Fragments, Fragment{Text: column, Role: analysis.Projection})
		}
		if len(selects) == 0 && last.method != "Count" {
			// Without Select, GORM runs SELECT * and fills the fields of the
			// destination that exist, so its columns are only candidates.
			reads := entity
			if dest.pkg != nil {
				reads = dest
			}
			orm.Optional = entityColumns(reads, omit, false)
		}
	case statement == analysis.Insert:
		for _, column := range entityColumns(entity, omit, true) {
			orm.Columns = append(orm.Columns, analysis.ColumnUse{Name: column, Role: analysis.Write})
		}
	case statement == analysis.Update:
		// Select limits the columns an update writes.
		switch {
		case len(selects) > 0:
			writes = nil
			for _, value := range selects {
				for _, part := range strings.Split(value, ",") {
					writes = append(writes, strings.TrimSpace(part))
				}
			}
		case len(writes) == 0:
			writes = entityColumns(updated, omit, true)
		}
		for _, column := range writes {
			if column == "" || column == "*" {
				continue
			}
			orm.Columns = append(orm.Columns, analysis.ColumnUse{Name: fieldColumn(updated, column), Role: analysis.Write})
		}
	}
	route.Queries = append(route.Queries, Query{Source: source, Function: function, Text: gormText(steps), Static: static, ORM: orm})
}

// gormText prints the collected steps in execution order, including helper calls.
func gormText(steps []gormStep) string {
	var out bytes.Buffer
	for i, step := range steps {
		if i > 0 {
			out.WriteByte('.')
		}
		call := &ast.CallExpr{Fun: ast.NewIdent(step.method), Args: step.args}
		if original, ok := step.pos.(*ast.CallExpr); ok {
			call.Ellipsis = original.Ellipsis
		}
		_ = format.Node(&out, token.NewFileSet(), call)
	}
	return out.String()
}

// sqlPieces collects the static string pieces an SQL value may be built
// from: literals and constants, every value assigned or appended to a local
// variable, and the values returned by helper functions of the checkout.
func sqlPieces(file *sourceFile, expr ast.Expr, assigns map[*ast.Object][]ast.Expr, active map[*ast.Object]bool, depth int) []string {
	if depth > 12 {
		return nil
	}
	if value, static := stringPrefix(file, expr, nil, nil); static {
		return []string{value}
	}
	switch expr := ast.Unparen(expr).(type) {
	case *ast.BinaryExpr:
		return append(sqlPieces(file, expr.X, assigns, active, depth+1), sqlPieces(file, expr.Y, assigns, active, depth+1)...)
	case *ast.Ident:
		if expr.Obj == nil || active[expr.Obj] {
			return nil
		}
		active[expr.Obj] = true
		defer delete(active, expr.Obj)
		var out []string
		for _, value := range assigns[expr.Obj] {
			out = append(out, sqlPieces(file, value, assigns, active, depth+1)...)
		}
		return out
	case *ast.CallExpr:
		if template, args, ok := sprintfTemplate(file, expr); ok {
			// Runtime arguments become placeholders, so quotes the format
			// opens stay balanced; an argument may still carry SQL itself.
			out := []string{template}
			for _, arg := range args {
				out = append(out, sqlPieces(file, arg, assigns, active, depth+1)...)
			}
			return out
		}
		var out []string
		callee, _ := resolveCall(file, expr.Fun)
		if callee.decl == nil {
			// Arguments of opaque calls, such as strings.Join, may still
			// carry SQL.
			for _, arg := range expr.Args {
				out = append(out, sqlPieces(file, arg, assigns, active, depth+1)...)
			}
			return out
		}
		inner := collectAssigns(callee.body)
		var returns []ast.Expr
		ast.Inspect(callee.body, func(node ast.Node) bool {
			if _, ok := node.(*ast.FuncLit); ok {
				return false
			}
			if ret, ok := node.(*ast.ReturnStmt); ok && len(ret.Results) > 0 {
				returns = append(returns, ret.Results[0])
			}
			return true
		})
		// Alternative returns are exclusive: gluing them together yields
		// SQL no branch runs, so a fully static one stands for the helper.
		for _, ret := range returns {
			if value, static := stringPrefix(callee.file, ret, nil, nil); static && strings.TrimSpace(value) != "" {
				return append(out, value)
			}
		}
		for _, ret := range returns {
			out = append(out, sqlPieces(callee.file, ret, inner, map[*ast.Object]bool{}, depth+1)...)
		}
		return out
	}
	return nil
}

func stringish(expr ast.Expr) bool {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.BasicLit:
		return true
	case *ast.CompositeLit:
		return false
	case *ast.UnaryExpr:
		return false
	case *ast.BinaryExpr, *ast.SelectorExpr, *ast.CallExpr:
		return true
	case *ast.Ident:
		return expr.Obj == nil || expr.Obj.Kind == ast.Con || expr.Obj.Kind == ast.Var
	}
	return false
}

// stringValues reads a string or a []string literal of static strings.
func stringValues(file *sourceFile, expr ast.Expr) []string {
	if literal, ok := ast.Unparen(expr).(*ast.CompositeLit); ok {
		var out []string
		for _, element := range literal.Elts {
			if value, static := stringPrefix(file, element, nil, nil); static {
				out = append(out, value)
			}
		}
		return out
	}
	if value, static := stringPrefix(file, expr, nil, nil); static {
		return []string{value}
	}
	return nil
}

// updateKeys reads the columns an Updates call writes: the keys of a map
// literal, or the fields set in a struct literal.
func updateKeys(file *sourceFile, expr ast.Expr) ([]string, typeRef) {
	expr = ast.Unparen(expr)
	if unary, ok := expr.(*ast.UnaryExpr); ok {
		expr = unary.X
	}
	literal, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil, valueType(file, expr)
	}
	if _, isMap := literal.Type.(*ast.MapType); isMap {
		var keys []string
		for _, element := range literal.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				if key, static := stringPrefix(file, pair.Key, nil, nil); static {
					keys = append(keys, key)
				}
			}
		}
		return keys, typeRef{}
	}
	entity := typeOf(file, literal.Type)
	var keys []string
	for _, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok {
			if name, ok := pair.Key.(*ast.Ident); ok {
				keys = append(keys, name.Name)
			}
		}
	}
	return keys, entity
}

// placeholders rewrites GORM ? placeholders as PostgreSQL $n parameters,
// leaving quoted text alone.
func placeholders(sql string) string {
	var out strings.Builder
	n := 0
	var quote byte
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '?':
			n++
			out.WriteString("$" + strconv.Itoa(n))
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func leadingStatement(sql string) analysis.Statement {
	fields := strings.Fields(strings.ToLower(sql))
	if len(fields) == 0 {
		return analysis.Select
	}
	switch fields[0] {
	case "insert":
		return analysis.Insert
	case "update":
		return analysis.Update
	case "delete":
		return analysis.Delete
	}
	return analysis.Select
}

// tableName follows GORM: a TableName method returning a constant, or the
// snake_case plural of the type name.
func tableName(entity typeRef) string {
	if _, ok := entity.decl(); !ok {
		return ""
	}
	if method := entity.method("TableName"); method.body != nil {
		for _, stmt := range method.body.List {
			if ret, ok := stmt.(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
				if value, static := stringPrefix(method.file, ret.Results[0], nil, nil); static {
					return value
				}
			}
		}
		return ""
	}
	return plural(snakeCase(entity.name))
}

type entityField struct {
	field, column string
	readOnly      bool // Tagged -> or <-:false, so GORM never writes it.
}

// entityFields lists the columns a struct maps, skipping relations, ignored
// fields and the ones in omit (by field or column name).
func entityFields(entity typeRef, depth int) []entityField {
	decl, ok := entity.decl()
	if !ok || depth > 4 {
		return nil
	}
	structType, ok := decl.node.(*ast.StructType)
	if !ok {
		return nil
	}
	var out []entityField
	for _, field := range structType.Fields.List {
		tag := gormTag(field)
		if _, ignored := tag["-"]; ignored {
			continue
		}
		if relation(decl.file, field, tag) {
			continue
		}
		if len(field.Names) == 0 {
			embedded := typeOf(decl.file, field.Type)
			if embedded.is(gormPath, "Model") {
				for _, column := range []string{"id", "created_at", "updated_at", "deleted_at"} {
					out = append(out, entityField{field: column, column: column})
				}
				continue
			}
			out = append(out, entityFields(embedded, depth+1)...)
			continue
		}
		for _, name := range field.Names {
			if !name.IsExported() {
				continue
			}
			column := tag["column"]
			if column == "" {
				column = snakeCase(name.Name)
			}
			_, readOnly := tag["->"]
			if value, ok := tag["<-"]; ok && value == "false" {
				readOnly = true
			}
			out = append(out, entityField{field: name.Name, column: column, readOnly: readOnly})
		}
	}
	return out
}

func entityColumns(entity typeRef, omit map[string]bool, write bool) []string {
	var out []string
	for _, field := range entityFields(entity, 0) {
		if omit[field.field] || omit[field.column] || write && field.readOnly {
			continue
		}
		out = append(out, field.column)
	}
	return out
}

// fieldColumn maps a struct field name used in Updates to its column.
func fieldColumn(entity typeRef, name string) string {
	for _, field := range entityFields(entity, 0) {
		if field.field == name {
			return field.column
		}
	}
	return name
}

func gormTag(field *ast.Field) map[string]string {
	out := map[string]string{}
	if field.Tag == nil {
		return out
	}
	raw, err := strconv.Unquote(field.Tag.Value)
	if err != nil {
		return out
	}
	for _, part := range strings.Split(reflect.StructTag(raw).Get("gorm"), ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, _ := strings.Cut(part, ":")
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "-" {
			out["-"] = ""
			continue
		}
		out[key] = strings.TrimSpace(value)
	}
	return out
}

// relation reports fields GORM treats as associations instead of columns.
func relation(file *sourceFile, field *ast.Field, tag map[string]string) bool {
	for _, key := range []string{"foreignkey", "references", "many2many", "polymorphic", "joinforeignkey"} {
		if _, ok := tag[key]; ok {
			return true
		}
	}
	if _, embedded := tag["embedded"]; embedded {
		return false
	}
	switch expr := field.Type.(type) {
	case *ast.ArrayType:
		if name, ok := expr.Elt.(*ast.Ident); ok && name.Name == "byte" {
			return false
		}
		return len(field.Names) > 0
	case *ast.MapType:
		return true
	}
	if len(field.Names) == 0 {
		return false
	}
	decl, ok := typeOf(file, field.Type).decl()
	if !ok {
		return false
	}
	_, isStruct := decl.node.(*ast.StructType)
	return isStruct
}

// snakeCase follows GORM's naming, keeping initialisms together: PolicyID
// becomes policy_id and HTTPServer becomes http_server.
func snakeCase(name string) string {
	runes := []rune(name)
	var out strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) && i > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				out.WriteByte('_')
			}
		}
		out.WriteRune(unicode.ToLower(r))
	}
	return out.String()
}

func plural(name string) string {
	switch {
	case strings.HasSuffix(name, "y") && len(name) > 1 && !strings.ContainsRune("aeiou", rune(name[len(name)-2])):
		return name[:len(name)-1] + "ies"
	case strings.HasSuffix(name, "s"), strings.HasSuffix(name, "x"), strings.HasSuffix(name, "z"),
		strings.HasSuffix(name, "ch"), strings.HasSuffix(name, "sh"):
		return name + "es"
	}
	return name + "s"
}
