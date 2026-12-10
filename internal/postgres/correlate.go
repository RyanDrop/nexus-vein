package postgres

import (
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
)

// Correlate preserves the catalog when no DDL is supplied. A supplied but
// invalid DDL returns an error so no result is mistaken for a validated map.
func Correlate(discovery goscan.Result, commit string, ddl []byte) (analysis.Snapshot, error) {
	var catalog *ParsedCatalog
	if ddl != nil {
		var err error
		catalog, err = ParseCatalog(ddl, "schema.sql")
		if err != nil {
			return analysis.Snapshot{}, err
		}
	}
	return catalog.Correlate(discovery, commit), nil
}

// Correlate reuses a parsed DDL for every checkout associated with a database.
func (catalog *ParsedCatalog) Correlate(discovery goscan.Result, commit string) analysis.Snapshot {
	var named []NamedCatalog
	if catalog != nil {
		named = []NamedCatalog{{Catalog: catalog}}
	}
	snapshot := CorrelateMany(named, discovery, commit)
	if catalog != nil {
		snapshot.DDLSHA256 = catalog.SHA256
		snapshot.Catalog = catalog.Metadata
	}
	return snapshot
}

// NamedCatalog is a parsed DDL tagged with the database it describes.
type NamedCatalog struct {
	ID      string
	Catalog *ParsedCatalog
}

// CorrelateMany resolves every query against the tables of all linked
// databases. Each access records the database that owns its table; a table
// defined in more than one linked database resolves to the first one listed
// and leaves a diagnostic so the route is not reported as fully resolved.
func CorrelateMany(catalogs []NamedCatalog, discovery goscan.Result, commit string) analysis.Snapshot {
	snapshot := analysis.Snapshot{
		Version:     analysis.SnapshotVersion,
		Commit:      commit,
		Routes:      make([]analysis.Route, 0, len(discovery.Routes)),
		Diagnostics: append([]analysis.Diagnostic(nil), discovery.Diagnostics...),
	}
	var tables map[tableName]*table
	owners := make(map[tableName][]string)
	if len(catalogs) == 0 {
		snapshot.Diagnostics = append(snapshot.Diagnostics, analysis.Diagnostic{
			Message: "No PostgreSQL DDL was supplied. Provide a schema file to resolve table and column access.",
		})
	} else {
		tables = make(map[tableName]*table)
		for _, named := range catalogs {
			for name, definition := range named.Catalog.tables {
				if _, seen := tables[name]; !seen {
					tables[name] = definition
				}
				owners[name] = append(owners[name], named.ID)
			}
		}
	}
	for _, discovered := range discovery.Routes {
		route := analysis.Route{
			Method: discovered.Method, Path: discovered.Path, Source: discovered.Source,
			Accesses:    []analysis.Access{},
			Diagnostics: append([]analysis.Diagnostic(nil), discovered.Diagnostics...),
		}
		for _, query := range discovered.Queries {
			kind := "sql"
			statement := leadingStatement(query.Text)
			if query.ORM != nil {
				kind = "gorm"
				if query.ORM.Statement != "" {
					statement = query.ORM.Statement
				}
			}
			route.Queries = append(route.Queries, analysis.QueryEvidence{
				Source: query.Source, Function: query.Function, Kind: kind,
				Statement: statement, Text: queryText(query.Text), Static: query.Static,
			})
			evidence := &route.Queries[len(route.Queries)-1]
			if tables == nil {
				if plan, err := readQuery(query.Text, query.Static); err == nil {
					evidence.Statement = plan.statement
				}
				addDiagnostic(&route, query.Source, "Database access cannot be resolved without PostgreSQL DDL.")
				continue
			}
			if query.ORM != nil && (query.Text == "" || query.ORM.Lenient) {
				plan, err := lenientPlan(query.ORM)
				if plan.statement != "" {
					evidence.Statement = plan.statement
				}
				if err != nil {
					addDiagnostic(&route, query.Source, "Could not read a GORM clause: "+err.Error())
				}
				resolveQuery(&route, query.Source, plan, tables, owners)
				continue
			}
			plan, err := readQuery(query.Text, query.Static)
			if err != nil {
				if query.Static && query.ORM != nil {
					// ORM raw SQL often uses syntax beyond the strict subset;
					// its tables and columns are still read, approximately.
					addDiagnostic(&route, query.Source, "SQL outside the supported PostgreSQL subset; tables and columns were read approximately: "+err.Error())
					if plan, lenientErr := lenientPlan(query.ORM); lenientErr == nil {
						evidence.Statement = plan.statement
						resolveQuery(&route, query.Source, plan, tables, owners)
					}
					continue
				}
				if query.Static {
					addDiagnostic(&route, query.Source, "SQL outside the supported PostgreSQL subset: "+err.Error())
				}
				continue
			}
			evidence.Statement = plan.statement
			resolveQuery(&route, query.Source, plan, tables, owners)
		}
		route.Coverage = analysis.Resolved
		if len(route.Diagnostics) > 0 {
			route.Coverage = analysis.Unresolved
			if len(route.Accesses) > 0 {
				route.Coverage = analysis.Partial
			}
		}
		snapshot.Routes = append(snapshot.Routes, route)
	}
	return snapshot
}

// queryText bounds evidence by Unicode characters, including the final ellipsis.
func queryText(text string) string {
	runes := []rune(text)
	if len(runes) > 4000 {
		return string(runes[:3999]) + "…"
	}
	return text
}

func leadingStatement(text string) analysis.Statement {
	fields := strings.Fields(strings.ToLower(text))
	if len(fields) > 0 {
		switch fields[0] {
		case "insert":
			return analysis.Insert
		case "update":
			return analysis.Update
		case "delete":
			return analysis.Delete
		}
	}
	return analysis.Select
}

func addDiagnostic(route *analysis.Route, source analysis.Source, message string) {
	route.Diagnostics = append(route.Diagnostics, analysis.Diagnostic{Source: source, Message: message})
}

func resolveQuery(route *analysis.Route, source analysis.Source, plan queryPlan, tables map[tableName]*table, owners map[tableName][]string) {
	accesses := make([]*analysis.Access, len(plan.relations))
	for i, relation := range plan.relations {
		if relation.derived {
			continue
		}
		if _, ok := tables[relation.tableName]; !ok {
			addDiagnostic(route, source, "Table "+relation.tableName.String()+" is absent from the DDL.")
			continue
		}
		owner := owners[relation.tableName]
		if len(owner) > 1 {
			addDiagnostic(route, source, "Table "+relation.tableName.String()+" exists in more than one linked database ("+
				strings.Join(owner, ", ")+"); resolved against "+owner[0]+".")
		}
		database := ""
		if len(owner) > 0 {
			database = owner[0]
		}
		accesses[i] = &analysis.Access{
			Database: database, Statement: plan.statement, Schema: relation.schema, Table: relation.name,
			Source: source, Columns: []analysis.ColumnUse{},
		}
	}
	for _, ref := range plan.refs {
		if ref.scopes != nil {
			resolveScoped(route, source, plan, ref, accesses, tables)
			continue
		}
		column := ref.names[len(ref.names)-1]
		qualifiers := ref.names[:len(ref.names)-1]
		var matches []int
		for i, relation := range plan.relations {
			if !matchesRelation(qualifiers, relation) {
				continue
			}
			if accesses[i] == nil {
				// An unavailable relation might own an unqualified name.
				if len(qualifiers) == 0 && !ref.wildcard {
					matches = append(matches, i)
				}
				continue
			}
			if ref.wildcard || tables[relation.tableName].has[column] {
				matches = append(matches, i)
			}
		}
		if len(matches) == 0 || (!ref.wildcard && len(matches) != 1) {
			reason := " is absent from the query scope or DDL."
			if len(matches) > 1 {
				reason = " is ambiguous in the query scope."
			}
			addDiagnostic(route, source, "Column "+strings.Join(ref.names, ".")+reason)
			continue
		}
		for _, i := range matches {
			access := accesses[i]
			if access == nil {
				continue
			}
			if ref.wildcard {
				for _, name := range tables[plan.relations[i].tableName].columns {
					addColumn(access, name, ref.role)
				}
			} else {
				addColumn(access, column, ref.role)
			}
		}
	}
	for _, access := range accesses {
		if access != nil {
			route.Accesses = append(route.Accesses, *access)
		}
	}
}

// resolveScoped resolves a reference of a lenient plan, looking at the
// innermost scope first. Names that may belong to a derived table or to a
// table absent from the DDL are left unresolved without a diagnostic, since
// the absent table was already reported and a derived table has no DDL.
func resolveScoped(route *analysis.Route, source analysis.Source, plan queryPlan, ref reference, accesses []*analysis.Access, tables map[tableName]*table) {
	column := ref.names[len(ref.names)-1]
	qualifiers := ref.names[:len(ref.names)-1]
	opaque, named := false, false
	for _, scope := range ref.scopes {
		var matches []int
		for _, i := range scope {
			relation := plan.relations[i]
			if !matchesRelation(qualifiers, relation) {
				continue
			}
			named = true
			if relation.derived || accesses[i] == nil {
				opaque = true
				continue
			}
			if tables[relation.tableName].has[column] {
				matches = append(matches, i)
			}
		}
		switch {
		case len(matches) == 1:
			addColumn(accesses[matches[0]], column, ref.role)
			return
		case len(matches) > 1:
			addDiagnostic(route, source, "Column "+strings.Join(ref.names, ".")+" is ambiguous in the query scope.")
			return
		case len(qualifiers) > 0 && named:
			// The qualifier names a relation of this scope; outer scopes
			// cannot own the column.
			if !opaque && !ref.optional {
				addDiagnostic(route, source, "Column "+strings.Join(ref.names, ".")+" is absent from the query scope or DDL.")
			}
			return
		}
	}
	if !opaque && !ref.optional {
		addDiagnostic(route, source, "Column "+strings.Join(ref.names, ".")+" is absent from the query scope or DDL.")
	}
}

func matchesRelation(qualifiers []string, relation relation) bool {
	switch len(qualifiers) {
	case 0:
		return true
	case 1:
		if relation.alias != "" {
			return qualifiers[0] == relation.alias
		}
		return qualifiers[0] == relation.name
	case 2:
		return relation.alias == "" && qualifiers[0] == relation.schema && qualifiers[1] == relation.name
	default:
		return false
	}
}

func addColumn(access *analysis.Access, name string, role analysis.ColumnRole) {
	use := analysis.ColumnUse{Name: name, Role: role}
	for _, existing := range access.Columns {
		if existing == use {
			return
		}
	}
	access.Columns = append(access.Columns, use)
}
