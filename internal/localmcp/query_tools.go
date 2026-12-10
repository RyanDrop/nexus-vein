package localmcp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/postgres"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type TableContextInput struct {
	Analysis string `json:"analysis,omitempty" jsonschema:"Nome ou id da análise salva"`
	Database string `json:"database,omitempty" jsonschema:"Id do banco para resolver ambiguidades"`
	Schema   string `json:"schema,omitempty" jsonschema:"Schema da tabela; padrão public"`
	Table    string `json:"table" jsonschema:"Nome exato da tabela"`
	JoinTo   string `json:"join_to,omitempty" jsonschema:"Tabela de destino, opcionalmente schema.tabela; caminho por FKs ou ligações inferidas de até quatro saltos"`
}

type FKContext struct {
	ForeignKey analysis.ForeignKey `json:"foreign_key"`
	SQL        string              `json:"sql"`
	Inferred   bool                `json:"inferred,omitempty"`
	Reason     string              `json:"reason,omitempty"`
}

type JoinStep struct {
	From     analysis.TableRef `json:"from"`
	To       analysis.TableRef `json:"to"`
	SQL      string            `json:"sql"`
	Inferred bool              `json:"inferred,omitempty"`
}

type TableContextResult struct {
	Database         string                   `json:"database"`
	Schema           string                   `json:"schema"`
	Table            analysis.Table           `json:"table"`
	Outgoing         []FKContext              `json:"outgoing"`
	InferredOutgoing []FKContext              `json:"inferred_outgoing"`
	InferredIncoming []FKContext              `json:"inferred_incoming"`
	Incoming         []FKContext              `json:"incoming"`
	Routes           []ContextRoute           `json:"routes"`
	Queries          []analysis.QueryEvidence `json:"queries"`
	JoinPath         []JoinStep               `json:"join_path"`
	Warnings         []string                 `json:"warnings"`
}

type RouteUse struct {
	Statement analysis.Statement `json:"statement"`
	Columns   []string           `json:"columns"`
}

type ContextRoute struct {
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Repository string            `json:"repository"`
	Coverage   analysis.Coverage `json:"coverage"`
	Uses       []RouteUse        `json:"uses"`
}

type ImpactRoute struct {
	Method     string   `json:"method"`
	Path       string   `json:"path"`
	Repository string   `json:"repository"`
	Columns    []string `json:"columns"`
}

const inferredWarning = "Caminho usa ligação inferida pelo nome da coluna; não há FK declarada. Confirme com quem conhece o banco."

// Only include roles observed in the route for columns used by the checked SQL.
func impactRoutes(routes []analysis.Route, columns map[string]bool) ([]ImpactRoute, []ImpactRoute) {
	confirmed, uncertain := []ImpactRoute{}, []ImpactRoute{}
	type routeKey struct{ method, path, repository string }
	indices := make(map[routeKey]int)
	grouped := []ImpactRoute{}
	unresolved := []bool{}
	for _, route := range routes {
		key := routeKey{route.Method, route.Path, route.Repository}
		i, ok := indices[key]
		if !ok {
			i = len(grouped)
			indices[key] = i
			grouped = append(grouped, ImpactRoute{Method: route.Method, Path: route.Path, Repository: route.Repository, Columns: []string{}})
			unresolved = append(unresolved, false)
		}
		unresolved[i] = unresolved[i] || route.Coverage != analysis.Resolved
		seen := make(map[string]bool)
		for _, value := range grouped[i].Columns {
			seen[value] = true
		}
		for _, access := range route.Accesses {
			for _, use := range access.Columns {
				value := use.Name + ":" + string(use.Role)
				if columns[use.Name] && !seen[value] {
					grouped[i].Columns = append(grouped[i].Columns, value)
					seen[value] = true
				}
			}
		}
	}
	for i, route := range grouped {
		sort.Strings(route.Columns)
		if len(route.Columns) > 0 {
			confirmed = append(confirmed, route)
		} else if unresolved[i] {
			uncertain = append(uncertain, route)
		}
	}
	return confirmed, uncertain
}

type CheckQueryInput struct {
	Analysis string `json:"analysis,omitempty" jsonschema:"Nome ou id da análise salva"`
	Database string `json:"database,omitempty" jsonschema:"Id do banco; obrigatório se as tabelas citadas não selecionarem um único banco"`
	SQL      string `json:"sql" jsonschema:"Uma consulta SQL PostgreSQL para verificar sem executar"`
}

type TableImpact struct {
	Schema          string        `json:"schema"`
	Table           string        `json:"table"`
	Routes          []ImpactRoute `json:"routes"`
	UncertainRoutes []ImpactRoute `json:"uncertain_routes"`
}

type CheckQueryResult struct {
	Database string         `json:"database"`
	Check    postgres.Check `json:"check"`
	Impact   []TableImpact  `json:"impact"`
}

type DraftQueryInput struct {
	Analysis string   `json:"analysis,omitempty" jsonschema:"Nome ou id da análise salva"`
	Database string   `json:"database,omitempty" jsonschema:"Id do banco para resolver ambiguidades"`
	Schema   string   `json:"schema,omitempty" jsonschema:"Schema da tabela; padrão public"`
	Table    string   `json:"table" jsonschema:"Nome exato da tabela principal"`
	Kind     string   `json:"kind" jsonschema:"Comando: select, update ou insert"`
	Columns  []string `json:"columns,omitempty" jsonschema:"Nomes de colunas da tabela principal; INSERT também inclui as obrigatórias sem default"`
	Filters  []string `json:"filters,omitempty" jsonschema:"Nomes de colunas para filtros de igualdade unidos por AND, com valores em placeholders"`
	JoinTo   string   `json:"join_to,omitempty" jsonschema:"Somente SELECT: destino schema.tabela para JOINs por FKs ou ligações inferidas em até quatro saltos"`
}

type DraftQueryResult struct {
	Database string         `json:"database"`
	SQL      string         `json:"sql"`
	Check    postgres.Check `json:"check"`
	Warnings []string       `json:"warnings"`
}

// maxContextQueries keeps table_context within the response budget with useful texts.
const maxContextQueries = 12

func addQueryTools(s *mcp.Server, source analysisSource) {
	mcp.AddTool(s, &mcp.Tool{Name: "table_context", Description: "Após list_analyses, consulte table_context para escrever SQL: colunas, PK/unique, FKs com JOINs, uso nas rotas e até 12 consultas reais, escritas primeiro. join_to prioriza FKs declaradas e usa ligações inferidas pelo nome da PK se necessário, em até quatro saltos. Depois use draft_query."},
		func(_ context.Context, _ *mcp.CallToolRequest, input TableContextInput) (*mcp.CallToolResult, TableContextResult, error) {
			saved, err := source.read(input.Analysis)
			if err != nil {
				return nil, TableContextResult{}, err
			}
			result, err := tableContext(saved, input)
			return nil, result, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "check_query", Description: "Após table_context e draft_query, verifique o SQL final e o impacto nas rotas agrupado por tabela, com evidências confirmadas e incertas. Não executa SQL nem conecta ao banco. Omita database somente quando as tabelas identificarem um único banco."},
		func(_ context.Context, _ *mcp.CallToolRequest, input CheckQueryInput) (*mcp.CallToolResult, CheckQueryResult, error) {
			saved, err := source.read(input.Analysis)
			if err != nil {
				return nil, CheckQueryResult{}, err
			}
			result, err := checkQuery(saved, input)
			return nil, result, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "draft_query", Description: "Após table_context, monta um rascunho PostgreSQL SELECT, UPDATE ou INSERT com $1, $2 etc. e verificação estática. filters contém nomes de colunas para igualdade; UPDATE sem filtros usa a PK e avisa. INSERT inclui colunas obrigatórias sem default. Use check_query após editar o rascunho. Não executa SQL."},
		func(_ context.Context, _ *mcp.CallToolRequest, input DraftQueryInput) (*mcp.CallToolResult, DraftQueryResult, error) {
			saved, err := source.read(input.Analysis)
			if err != nil {
				return nil, DraftQueryResult{}, err
			}
			result, err := draftQuery(saved, input)
			return nil, result, err
		})
}

func databaseLabel(db analysis.Database) string {
	if db.ID == "" {
		return "postgresql"
	}
	return db.ID
}

func queryDatabase(saved analysis.Snapshot, id string, refs []analysis.TableRef) (analysis.Database, error) {
	if id != "" || len(saved.DatabaseList()) == 1 {
		db, err := selectDatabase(saved, id)
		if err != nil {
			return db, err
		}
		if db.Catalog == nil {
			return db, fmt.Errorf("catálogo de DDL indisponível. Execute uma nova análise com DDL")
		}
		return db, nil
	}
	var candidates []analysis.Database
	for _, db := range saved.DatabaseList() {
		matches := db.Catalog != nil && len(refs) > 0
		for _, ref := range refs {
			matches = matches && containsTable(db.Catalog, ref)
		}
		if matches {
			candidates = append(candidates, db)
		}
	}
	if len(candidates) != 1 {
		return analysis.Database{}, fmt.Errorf("informe database: as tabelas citadas não selecionam um único banco (%d correspondências)", len(candidates))
	}
	return candidates[0], nil
}

func inputRef(schema, table string) (analysis.TableRef, error) {
	if table == "" {
		return analysis.TableRef{}, fmt.Errorf("informe table")
	}
	if schema == "" {
		schema = "public"
	}
	return analysis.TableRef{Schema: schema, Table: table}, nil
}

func destination(text, schema string) analysis.TableRef {
	if parts := strings.SplitN(text, ".", 2); len(parts) == 2 {
		return analysis.TableRef{Schema: parts[0], Table: parts[1]}
	}
	return analysis.TableRef{Schema: schema, Table: text}
}

func tableContext(saved analysis.Snapshot, input TableContextInput) (TableContextResult, error) {
	ref, err := inputRef(input.Schema, input.Table)
	if err != nil {
		return TableContextResult{}, err
	}
	db, err := queryDatabase(saved, input.Database, []analysis.TableRef{ref})
	if err != nil {
		return TableContextResult{}, err
	}
	table := db.Catalog.FindTable(ref)
	if table == nil {
		return TableContextResult{}, fmt.Errorf("tabela %s.%s inexistente no catálogo", ref.Schema, ref.Table)
	}
	result := TableContextResult{Database: databaseLabel(db), Schema: ref.Schema, Table: *table, Outgoing: []FKContext{}, Incoming: []FKContext{}, Queries: []analysis.QueryEvidence{}, JoinPath: []JoinStep{}, Warnings: []string{}}
	inferred := postgres.InferredLinks(db.Catalog)
	result.Routes = []ContextRoute{}
	result.InferredOutgoing = []FKContext{}
	result.InferredIncoming = []FKContext{}
	for _, fk := range inferred {
		item := FKContext{ForeignKey: fk, SQL: fkSQL(fk, ref, "t", "o"), Inferred: true, Reason: "coluna com o mesmo nome da PK de " + fk.To.Schema + "." + fk.To.Table}
		if fk.From == ref {
			result.InferredOutgoing = append(result.InferredOutgoing, item)
		}
		if fk.To == ref {
			result.InferredIncoming = append(result.InferredIncoming, item)
		}
	}
	for _, fk := range db.Catalog.ForeignKeys {
		if fk.From == ref {
			result.Outgoing = append(result.Outgoing, FKContext{ForeignKey: fk, SQL: fkSQL(fk, ref, "t", "o")})
		}
		if fk.To == ref {
			result.Incoming = append(result.Incoming, FKContext{ForeignKey: fk, SQL: fkSQL(fk, ref, "t", "o")})
		}
		if (fk.From == ref || fk.To == ref) && !usableFK(fk) {
			result.Warnings = append(result.Warnings, "FK sem resolução completa: não foi possível gerar o JOIN de "+fk.Name+".")
		}
	}
	usage, err := lookup(saved, Filter{Database: databaseLabel(db), Schema: ref.Schema, Table: ref.Table})
	if err != nil {
		return TableContextResult{}, err
	}
	missing, truncated := false, false
	seen := make(map[string]bool)
	for _, route := range usage.Routes {
		summary := ContextRoute{Method: route.Method, Path: route.Path, Repository: route.Repository, Coverage: route.Coverage, Uses: []RouteUse{}}
		uses := make(map[analysis.Statement]int)
		sources := make(map[analysis.Source]bool)
		for _, access := range route.Accesses {
			if access.Schema != ref.Schema || access.Table != ref.Table {
				continue
			}
			sources[access.Source] = true
			index, ok := uses[access.Statement]
			if !ok {
				index = len(summary.Uses)
				uses[access.Statement] = index
				summary.Uses = append(summary.Uses, RouteUse{Statement: access.Statement, Columns: []string{}})
			}
			unique := make(map[string]bool)
			for _, value := range summary.Uses[index].Columns {
				unique[value] = true
			}
			for _, column := range access.Columns {
				value := column.Name + ":" + string(column.Role)
				if !unique[value] {
					summary.Uses[index].Columns = append(summary.Uses[index].Columns, value)
					unique[value] = true
				}
			}
			sort.Strings(summary.Uses[index].Columns)
		}
		result.Routes = append(result.Routes, summary)
		if len(route.Queries) == 0 {
			missing = true
		}
		for _, query := range route.Queries {
			key := query.Text
			if !sources[query.Source] || seen[key] {
				continue
			}
			seen[key] = true
			result.Queries = append(result.Queries, query)
		}
	}
	// Writes come first: they are what a new UPDATE or INSERT must agree with.
	sort.SliceStable(result.Queries, func(i, j int) bool {
		return result.Queries[i].Statement != analysis.Select && result.Queries[j].Statement == analysis.Select
	})
	if len(result.Queries) > maxContextQueries {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Consultas reais limitadas a %d de %d, com as escritas primeiro. Use lookup_lineage com table e column para ver as demais rotas.", maxContextQueries, len(result.Queries)))
		result.Queries = result.Queries[:maxContextQueries]
	}
	for i := range result.Queries {
		if text := []rune(result.Queries[i].Text); len(text) > 800 {
			result.Queries[i].Text = string(text[:799]) + "…"
			truncated = true
		}
	}
	// Bound aggregate text bytes as well as characters, including UTF-8 evidence.
	textBudget := 6_000
	for i := range result.Queries {
		limit := textBudget / (len(result.Queries) - i)
		text := result.Queries[i].Text
		if len(text) > limit {
			end := 0
			for index := range text {
				if index > limit-len("…") {
					break
				}
				end = index
			}
			result.Queries[i].Text = text[:end] + "…"
			truncated = true
		}
		textBudget -= len(result.Queries[i].Text)
	}
	if truncated {
		result.Warnings = append(result.Warnings, "Textos de consultas cortados com …: máximo de 800 caracteres por consulta e 6 KB de textos no total.")
	}

	if missing || !snapshotHasQueries(saved) {
		result.Warnings = append(result.Warnings, "Snapshot sem queries em uma ou mais rotas: consultas reais indisponíveis. Execute uma nova análise para obter os textos.")
	}
	if input.JoinTo != "" {
		result.JoinPath = shortestJoinsWithInferred(db.Catalog, inferred, ref, destination(input.JoinTo, ref.Schema))
		for _, step := range result.JoinPath {
			if step.Inferred {
				result.Warnings = append(result.Warnings, inferredWarning)
				break
			}
		}
		if result.JoinPath == nil {
			result.JoinPath = []JoinStep{}
			result.Warnings = append(result.Warnings, "Nenhum caminho por FKs ou ligações inferidas encontrado para join_to em até 4 saltos.")
		}
	}
	return result, nil
}

func snapshotHasQueries(saved analysis.Snapshot) bool {
	for _, route := range saved.Routes {
		if len(route.Queries) > 0 {
			return true
		}
	}
	return false
}

func quote(name string) string               { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
func qualified(ref analysis.TableRef) string { return quote(ref.Schema) + "." + quote(ref.Table) }

func usableFK(fk analysis.ForeignKey) bool {
	return fk.Resolved && len(fk.FromFields) > 0 && len(fk.FromFields) == len(fk.ToFields)
}

func fkSQL(fk analysis.ForeignKey, from analysis.TableRef, alias, next string) string {
	if !usableFK(fk) {
		return ""
	}
	to, fields, other := fk.To, fk.FromFields, fk.ToFields
	if from != fk.From {
		to, fields, other = fk.From, fk.ToFields, fk.FromFields
	}
	conditions := make([]string, len(fields))
	for i := range fields {
		conditions[i] = next + "." + quote(other[i]) + " = " + alias + "." + quote(fields[i])
	}
	return "JOIN " + qualified(to) + " " + next + " ON " + strings.Join(conditions, " AND ")
}

// Breadth-first traversal visits each table once, in catalog FK order.
func shortestJoins(catalog *analysis.Catalog, from, to analysis.TableRef) []JoinStep {
	return shortestJoinsWithInferred(catalog, postgres.InferredLinks(catalog), from, to)
}

func shortestJoinsWithInferred(catalog *analysis.Catalog, inferred []analysis.ForeignKey, from, to analysis.TableRef) []JoinStep {
	if path := joinPath(catalog, catalog.ForeignKeys, len(catalog.ForeignKeys), from, to); path != nil {
		return path
	}
	links := append(append([]analysis.ForeignKey{}, catalog.ForeignKeys...), inferred...)
	return joinPath(catalog, links, len(catalog.ForeignKeys), from, to)
}

func joinPath(catalog *analysis.Catalog, links []analysis.ForeignKey, declared int, from, to analysis.TableRef) []JoinStep {
	type node struct {
		ref  analysis.TableRef
		path []JoinStep
	}
	queue := []node{{from, []JoinStep{}}}
	seen := map[analysis.TableRef]bool{from: true}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if current.ref == to {
			return current.path
		}
		if len(current.path) == 4 {
			continue
		}
		for index, fk := range links {
			if !usableFK(fk) || (fk.From != current.ref && fk.To != current.ref) {
				continue
			}
			next := fk.To
			if current.ref != fk.From {
				next = fk.From
			}
			if seen[next] || catalog.FindTable(next) == nil {
				continue
			}
			seen[next] = true
			alias := "t"
			if len(current.path) > 0 {
				alias = fmt.Sprintf("j%d", len(current.path))
			}
			step := JoinStep{Inferred: index >= declared, From: current.ref, To: next, SQL: fkSQL(fk, current.ref, alias, fmt.Sprintf("j%d", len(current.path)+1))}
			path := append(append([]JoinStep{}, current.path...), step)
			queue = append(queue, node{next, path})
		}
	}
	return nil
}

func checkQuery(saved analysis.Snapshot, input CheckQueryInput) (CheckQueryResult, error) {
	if strings.TrimSpace(input.SQL) == "" {
		return CheckQueryResult{}, fmt.Errorf("informe sql")
	}
	refs := postgres.CheckSQL(input.SQL, nil).Tables
	db, err := queryDatabase(saved, input.Database, refs)
	if err != nil {
		return CheckQueryResult{}, err
	}
	result := CheckQueryResult{Database: databaseLabel(db), Check: postgres.CheckSQL(input.SQL, db.Catalog), Impact: []TableImpact{}}
	columns := make(map[analysis.TableRef]map[string]bool)
	refs = nil
	for _, access := range result.Check.Accesses {
		ref := analysis.TableRef{Schema: access.Schema, Table: access.Table}
		for _, column := range access.Columns {
			if columns[ref] == nil {
				refs = append(refs, ref)
				columns[ref] = make(map[string]bool)
			}
			columns[ref][column.Name] = true
		}
	}
	for _, ref := range refs {
		usage, err := lookup(saved, Filter{Database: databaseLabel(db), Schema: ref.Schema, Table: ref.Table})
		if err != nil {
			return CheckQueryResult{}, err
		}
		routes, uncertain := impactRoutes(usage.Routes, columns[ref])
		result.Impact = append(result.Impact, TableImpact{Schema: ref.Schema, Table: ref.Table, Routes: routes, UncertainRoutes: uncertain})
	}
	return result, nil
}

func draftQuery(saved analysis.Snapshot, input DraftQueryInput) (DraftQueryResult, error) {
	ref, err := inputRef(input.Schema, input.Table)
	if err != nil {
		return DraftQueryResult{}, err
	}
	db, err := queryDatabase(saved, input.Database, []analysis.TableRef{ref})
	if err != nil {
		return DraftQueryResult{}, err
	}
	table := db.Catalog.FindTable(ref)
	if table == nil {
		return DraftQueryResult{}, fmt.Errorf("tabela %s.%s inexistente no catálogo", ref.Schema, ref.Table)
	}
	result := DraftQueryResult{Database: databaseLabel(db), Warnings: []string{}}
	inferred := postgres.InferredLinks(db.Catalog)
	columns, filters := append([]string{}, input.Columns...), append([]string{}, input.Filters...)
	if input.Kind != "select" && input.JoinTo != "" {
		return result, fmt.Errorf("join_to está disponível somente para select")
	}
	if input.Kind == "insert" && len(filters) > 0 {
		return result, fmt.Errorf("insert não aceita filters")
	}
	validate := func(names []string) error {
		seen := make(map[string]bool)
		for _, name := range names {
			found := false
			for _, col := range table.Columns {
				if col.Name == name {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("coluna %q inexistente na tabela", name)
			}
			if seen[name] {
				return fmt.Errorf("coluna %q repetida", name)
			}
			seen[name] = true
		}
		return nil
	}
	if err := validate(columns); err != nil {
		return result, err
	}
	if err := validate(filters); err != nil {
		return result, err
	}
	parameter := 0
	next := func() string { parameter++; return fmt.Sprintf("$%d", parameter) }
	where := func() string {
		var terms []string
		for _, name := range filters {
			terms = append(terms, "t."+quote(name)+" = "+next())
		}
		if len(terms) == 0 {
			return ""
		}
		return " WHERE " + strings.Join(terms, " AND ")
	}
	switch input.Kind {
	case "select":
		if len(columns) == 0 {
			for _, col := range table.Columns {
				columns = append(columns, col.Name)
			}
		}
		var selected []string
		for _, name := range columns {
			selected = append(selected, "t."+quote(name))
		}
		if len(selected) == 0 {
			selected = append(selected, "t.*")
		}
		result.SQL = "SELECT " + strings.Join(selected, ", ") + " FROM " + qualified(ref) + " t"
		if input.JoinTo != "" {
			path := shortestJoinsWithInferred(db.Catalog, inferred, ref, destination(input.JoinTo, ref.Schema))
			if path == nil {
				return result, fmt.Errorf("nenhum caminho por FKs ou ligações inferidas encontrado para join_to em até 4 saltos")
			}
			for _, step := range path {
				result.SQL += " " + step.SQL
				if step.Inferred && len(result.Warnings) == 0 {
					result.Warnings = append(result.Warnings, inferredWarning)
				}
			}
		}
		result.SQL += where()
	case "update":
		if len(columns) == 0 {
			return result, fmt.Errorf("informe columns para o SET do update")
		}
		if len(filters) == 0 {
			for _, key := range table.Keys {
				if key.Kind == "primary" {
					filters = append(filters, key.Columns...)
					break
				}
			}
			if len(filters) == 0 {
				return result, fmt.Errorf("update sem filters exige uma PK declarada")
			}
			result.Warnings = append(result.Warnings, "Filtros omitidos: a chave primária foi usada no WHERE.")
		}
		var sets []string
		for _, name := range columns {
			sets = append(sets, quote(name)+" = "+next())
		}
		result.SQL = "UPDATE " + qualified(ref) + " t SET " + strings.Join(sets, ", ") + where()
	case "insert":
		for _, col := range table.Columns {
			if col.Nullable || col.Default != "" {
				continue
			}
			found := false
			for _, name := range columns {
				if name == col.Name {
					found = true
				}
			}
			if !found {
				columns = append(columns, col.Name)
			}
		}
		var names, values []string
		for _, name := range columns {
			names = append(names, quote(name))
			values = append(values, next())
		}
		result.SQL = "INSERT INTO " + qualified(ref)
		if len(names) == 0 {
			result.SQL += " DEFAULT VALUES"
		} else {
			result.SQL += " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
		}
	default:
		return result, fmt.Errorf("kind deve ser select, update ou insert")
	}
	result.SQL += ";"
	result.Check = postgres.CheckSQLWithInferred(result.SQL, db.Catalog, inferred)
	if len(result.Check.Problems) > 0 {
		return result, fmt.Errorf("rascunho falhou na verificação interna: %s", strings.Join(result.Check.Problems, "; "))
	}
	return result, nil
}
