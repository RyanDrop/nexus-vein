package postgres

import (
	"fmt"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
)

// Check describes static SQL evidence, never a database execution result.
type Check struct {
	Statement   analysis.Statement  `json:"statement"`
	Tables      []analysis.TableRef `json:"tables"`
	Accesses    []analysis.Access   `json:"accesses"`
	Problems    []string            `json:"problems"`
	Warnings    []string            `json:"warnings"`
	Approximate bool                `json:"approximate"`
}

// CheckSQL reuses the analysis resolver against a saved, public catalog.
func CheckSQL(sql string, catalog *analysis.Catalog) Check {
	return CheckSQLWithInferred(sql, catalog, InferredLinks(catalog))
}

// CheckSQLWithInferred reuses naming links computed for the current tool call.
func CheckSQLWithInferred(sql string, catalog *analysis.Catalog, links []analysis.ForeignKey) Check {
	result := Check{Tables: []analysis.TableRef{}, Accesses: []analysis.Access{}, Problems: []string{}, Warnings: []string{}}
	tables := make(map[tableName]*table)
	if catalog != nil {
		for _, schema := range catalog.Schemas {
			for _, definition := range schema.Tables {
				t := &table{has: make(map[string]bool), meta: definition}
				for _, column := range definition.Columns {
					t.columns = append(t.columns, column.Name)
					t.has[column.Name] = true
				}
				tables[tableName{schema.Name, definition.Name}] = t
			}
		}
	} else {
		result.Problems = append(result.Problems, "Catálogo de DDL indisponível. Execute uma nova análise com DDL.")
	}
	plan, err := checkPlan(sql)
	if err != nil {
		result.Problems = append(result.Problems, "SQL fora do subconjunto PostgreSQL suportado.")
		result.Approximate = true
		result.Warnings = append(result.Warnings, "Leitura aproximada: tabelas, colunas e papéis podem estar incompletos.")
		statement := checkStatement(sql)
		text := sql
		if statement == analysis.Delete {
			// The fragment reader recognizes FROM relations in a query scope.
			text = "SELECT " + sql
		}
		plan, _ = lenientPlan(&goscan.ORMQuery{Statement: statement, Fragments: []goscan.Fragment{{Text: text, Role: analysis.Projection}}})
		plan.statement = statement
	}
	result.Statement = plan.statement
	seen := make(map[analysis.TableRef]bool)
	for _, rel := range plan.relations {
		if !rel.derived && !seen[rel.ref()] {
			result.Tables = append(result.Tables, rel.ref())
			seen[rel.ref()] = true
		}
	}
	route := analysis.Route{}
	resolveQuery(&route, analysis.Source{}, plan, tables, nil)
	result.Accesses = append(result.Accesses, route.Accesses...)
	for _, diagnostic := range route.Diagnostics {
		message := diagnostic.Message
		switch {
		case strings.HasPrefix(message, "Table "):
			message = "Tabela " + strings.TrimSuffix(strings.TrimPrefix(message, "Table "), " is absent from the DDL.") + " inexistente no catálogo."
		case strings.HasPrefix(message, "Column "):
			message = strings.TrimPrefix(message, "Column ")
			message = strings.ReplaceAll(message, " is absent from the query scope or DDL.", " inexistente no escopo da consulta ou no catálogo.")
			message = strings.ReplaceAll(message, " is ambiguous in the query scope.", " ambígua no escopo da consulta.")
			message = "Coluna " + message
		}
		result.Problems = append(result.Problems, message)
	}
	tokens, _ := lex(sql)
	hasWhere, depth := false, 0
	for _, tok := range tokens {
		if tok.kind == symbol && tok.text == "(" {
			depth++
		}
		if tok.kind == symbol && tok.text == ")" {
			depth--
		}
		if depth == 0 && tok.kind == word && tok.text == "where" {
			hasWhere = true
		}
	}
	if (plan.statement == analysis.Update || plan.statement == analysis.Delete) && !hasWhere {
		result.Warnings = append(result.Warnings, "UPDATE ou DELETE sem WHERE pode afetar todas as linhas.")
	}
	if plan.statement == analysis.Insert && len(plan.relations) > 0 {
		if target := tables[plan.relations[0].tableName]; target != nil {
			written := make(map[string]bool)
			for _, access := range route.Accesses {
				if access.Schema == plan.relations[0].schema && access.Table == plan.relations[0].name {
					for _, column := range access.Columns {
						if column.Role == analysis.Write {
							written[column.Name] = true
						}
					}
				}
			}
			for _, column := range target.meta.Columns {
				if !column.Nullable && column.Default == "" && !written[column.Name] {
					result.Warnings = append(result.Warnings, "INSERT omite a coluna obrigatória NOT NULL sem default: "+column.Name+".")
				}
			}
		}
	}
	inferred := &analysis.Catalog{ForeignKeys: links}
	for _, join := range plan.joins {
		if !joinHasFK(plan, join, tables, catalog) {
			if joinHasFK(plan, join, tables, inferred) {
				result.Warnings = append(result.Warnings, "JOIN com "+plan.relations[join.relation].tableName.String()+" segue ligação inferida pelo nome da coluna, sem FK declarada.")
			} else {
				result.Warnings = append(result.Warnings, "JOIN com "+plan.relations[join.relation].tableName.String()+" sem FK declarada ligando as colunas usadas.")
			}
		}
	}
	return result
}

func checkStatement(sql string) analysis.Statement {
	tokens, _ := lex(sql)
	depth := 0
	for _, tok := range tokens {
		if tok.kind == symbol && tok.text == "(" {
			depth++
		}
		if tok.kind == symbol && tok.text == ")" {
			depth--
		}
		if depth != 0 || tok.kind != word {
			continue
		}
		switch tok.text {
		case "select":
			return analysis.Select
		case "insert":
			return analysis.Insert
		case "update":
			return analysis.Update
		case "delete":
			return analysis.Delete
		}
	}
	return ""
}

// DELETE is supported by the checker without widening the analysis subset.
func checkPlan(sql string) (queryPlan, error) {
	tokens, err := lex(sql)
	if err != nil {
		return queryPlan{}, err
	}
	p := queryParser{cursor: cursor{tokens: tokens}}
	// DEFAULT VALUES is useful for tables whose columns all have defaults.
	if p.take("insert") && p.take("into") {
		name, nameErr := p.tableName()
		if nameErr == nil && p.take("default") && p.take("values") {
			p.take(";")
			if p.end() {
				return queryPlan{statement: analysis.Insert, relations: []relation{{tableName: name}}}, nil
			}
		}
	}
	p.pos = 0
	if !p.take("delete") {
		return readQuery(sql, true)
	}
	p.statement = analysis.Delete
	if err := p.need("from"); err != nil {
		return queryPlan{}, err
	}
	if err := p.addRelation(); err != nil {
		return queryPlan{}, err
	}
	if p.take("where") {
		if err := p.predicate(analysis.Filter, 0); err != nil {
			return queryPlan{}, err
		}
	}
	if p.take("returning") {
		if err := p.projections(); err != nil {
			return queryPlan{}, err
		}
	}
	p.take(";")
	if !p.end() {
		return queryPlan{}, fmt.Errorf("unsupported DELETE clause")
	}
	return p.queryPlan, nil
}

type joinColumn struct {
	table    analysis.TableRef
	name     string
	relation int
}

func joinHasFK(plan queryPlan, join queryJoin, tables map[tableName]*table, catalog *analysis.Catalog) bool {
	if catalog == nil {
		return false
	}
	// Only equalities connected by AND prove a declared FK, including composites.
	for _, tok := range join.tokens {
		if tok.kind == word && (tok.text == "or" || tok.text == "not") {
			return false
		}
	}
	var pairs [][2]joinColumn
	p := queryParser{cursor: cursor{tokens: join.tokens}}
	resolve := func(ref reference) (joinColumn, bool) {
		route := analysis.Route{}
		probe := queryPlan{statement: plan.statement, relations: plan.relations[:join.relation+1], refs: []reference{ref}}
		resolveQuery(&route, analysis.Source{}, probe, tables, nil)
		index := 0
		for _, access := range route.Accesses {
			for index < len(probe.relations) && (probe.relations[index].derived || tables[probe.relations[index].tableName] == nil) {
				index++
			}
			if len(access.Columns) == 1 {
				return joinColumn{analysis.TableRef{Schema: access.Schema, Table: access.Table}, access.Columns[0].Name, index}, true
			}
			index++
		}
		return joinColumn{}, false
	}
	for !p.end() {
		start := p.pos
		p.refs = nil
		if p.operand(analysis.Join, false) == nil && len(p.refs) == 1 && p.take("=") {
			left := p.refs[0]
			p.refs = nil
			if p.operand(analysis.Join, false) == nil && len(p.refs) == 1 {
				a, okA := resolve(left)
				b, okB := resolve(p.refs[0])
				if okA && okB {
					pairs = append(pairs, [2]joinColumn{a, b})
				}
			}
		}
		if p.pos == start {
			p.pos++
		}
	}
	target := plan.relations[join.relation].ref()
	for _, fk := range catalog.ForeignKeys {
		if !fk.Resolved || len(fk.FromFields) == 0 || len(fk.FromFields) != len(fk.ToFields) || (fk.From != target && fk.To != target) {
			continue
		}
		for peer := 0; peer < join.relation; peer++ {
			matched := true
			for i, from := range fk.FromFields {
				found := false
				for _, pair := range pairs {
					a, b := pair[0], pair[1]
					linksTarget := a.relation == peer && b.relation == join.relation || b.relation == peer && a.relation == join.relation
					forward := a.table == fk.From && a.name == from && b.table == fk.To && b.name == fk.ToFields[i]
					backward := b.table == fk.From && b.name == from && a.table == fk.To && a.name == fk.ToFields[i]
					if linksTarget && (forward || backward) {
						found = true
					}
				}
				matched = matched && found
			}
			if matched {
				return true
			}
		}
	}
	return false
}
