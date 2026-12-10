// Package markdown exports a portable, browsable view of a NexusVein snapshot.
package markdown

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type routeKey struct{ method, path, repository string }
type tableKey struct{ schema, table, database string }

type tableUse struct {
	route  routeKey
	access analysis.Access
	state  analysis.Coverage
}

type tableDocument struct {
	definition *analysis.Table
	relations  []analysis.ForeignKey
	uses       []tableUse
}

func render(snapshot analysis.Snapshot) map[string][]byte {
	pages := make(map[string][]byte)
	routes := make(map[routeKey][]analysis.Route)
	tables := make(map[tableKey]*tableDocument)
	ensureTable := func(key tableKey) *tableDocument {
		if tables[key] == nil {
			tables[key] = &tableDocument{}
		}
		return tables[key]
	}
	for _, db := range snapshot.DatabaseList() {
		if db.Catalog == nil {
			continue
		}
		for _, schema := range db.Catalog.Schemas {
			for i := range schema.Tables {
				table := &schema.Tables[i]
				ensureTable(tableKey{schema.Name, table.Name, db.ID}).definition = table
			}
		}
		for _, relation := range db.Catalog.ForeignKeys {
			from := relationTable(db.ID, relation.From)
			to := relationTable(db.ID, relation.To)
			if tables[from] != nil {
				tables[from].relations = append(tables[from].relations, relation)
			}
			if from != to && tables[to] != nil {
				tables[to].relations = append(tables[to].relations, relation)
			}
		}
	}
	for _, route := range snapshot.Routes {
		key := routeKey{route.Method, route.Path, route.Repository}
		routes[key] = append(routes[key], route)
		for _, access := range route.Accesses {
			table := ensureTable(tableKey{access.Schema, access.Table, route.AccessDatabase(access)})
			table.uses = append(table.uses, tableUse{key, access, route.Coverage})
		}
	}
	routeKeys := make([]routeKey, 0, len(routes))
	for key := range routes {
		routeKeys = append(routeKeys, key)
	}
	sort.Slice(routeKeys, func(i, j int) bool {
		a, b := routeKeys[i], routeKeys[j]
		if a.repository != b.repository {
			return a.repository < b.repository
		}
		if a.path != b.path {
			return a.path < b.path
		}
		return a.method < b.method
	})
	tableKeys := make([]tableKey, 0, len(tables))
	for key := range tables {
		tableKeys = append(tableKeys, key)
	}
	sort.Slice(tableKeys, func(i, j int) bool {
		a, b := tableKeys[i], tableKeys[j]
		if a.database != b.database {
			return a.database < b.database
		}
		if a.schema != b.schema {
			return a.schema < b.schema
		}
		return a.table < b.table
	})

	var index strings.Builder
	index.WriteString("# NexusVein\n\n")
	writeVersion(&index, snapshot)
	writeInputs(&index, snapshot)
	index.WriteString("\n## Rotas\n\n")
	if len(routeKeys) == 0 {
		index.WriteString("Nenhuma rota encontrada no recorte analisado.\n")
	}
	for _, key := range routeKeys {
		filename := routePage(key)
		fmt.Fprintf(&index, "- [%s](%s)\n", routeLabel(key), filename)
		pages[filename] = []byte(renderRoute(snapshot, key, routes[key]))
	}
	index.WriteString("\n## Catálogo de tabelas\n\n")
	if len(tableKeys) == 0 {
		index.WriteString("Nenhuma tabela catalogada.\n")
	}
	for _, key := range tableKeys {
		filename := tablePage(key)
		fmt.Fprintf(&index, "- [%s](%s)\n", tableLabel(key), filename)
		pages[filename] = []byte(renderTable(snapshot, key, tables[key], tables))
	}
	writeDiagnostics(&index, snapshot.Diagnostics, "##")
	pages["index.md"] = []byte(index.String())
	return pages
}

func renderRoute(snapshot analysis.Snapshot, key routeKey, routes []analysis.Route) string {
	var page strings.Builder
	fmt.Fprintf(&page, "# %s\n\n[Índice](../index.md)\n\n", routeLabel(key))
	writeVersion(&page, snapshot)
	for _, repo := range snapshot.Repositories {
		if repo.ID == key.repository {
			fmt.Fprintf(&page, "- Repositório %s\n- Commit %s\n", inline(repo.ID), inline(repo.Commit))
			if repo.WorkingTreeDirty {
				page.WriteString("- A análise inclui alterações locais no checkout.\n")
			}
			ids := repo.DatabaseIDs()
			if len(ids) == 0 {
				ids = []string{""}
			}
			for _, id := range ids {
				writeDatabaseVersion(&page, snapshot, id)
			}
			break
		}
	}
	for _, route := range routes {
		fmt.Fprintf(&page, "\n## Registro %s\n\n- Cobertura %s\n", source(route.Source), inline(string(route.Coverage)))
		if route.Summary != "" {
			fmt.Fprintf(&page, "- Descrição %s\n", inline(route.Summary))
		}
		if route.Handler != nil {
			fmt.Fprintf(&page, "- Handler %s\n", source(*route.Handler))
		}
		if len(route.Steps) > 0 {
			page.WriteString("\n### Funções no caminho da rota\n\n")
			for _, step := range route.Steps {
				fmt.Fprintf(&page, "- %s · %s\n", inline(step.Symbol), source(step.Source))
			}
		}
		page.WriteString("\n### Acessos\n\n")
		if len(route.Accesses) == 0 {
			if route.Coverage == analysis.Resolved {
				page.WriteString("Nenhum acesso ao banco identificado no caminho resolvido.\n")
			} else {
				page.WriteString("Acesso ao banco indeterminado no recorte analisado.\n")
			}
		}
		for _, access := range route.Accesses {
			table := tableKey{access.Schema, access.Table, route.AccessDatabase(access)}
			fmt.Fprintf(&page, "- %s em [%s](../%s), %s\n", inline(string(access.Statement)),
				tableLabel(table), tablePage(table), source(access.Source))
			writeColumns(&page, access.Columns)
		}
		writeDiagnostics(&page, route.Diagnostics, "###")
	}
	return page.String()
}

func renderTable(snapshot analysis.Snapshot, key tableKey, doc *tableDocument, tables map[tableKey]*tableDocument) string {
	var page strings.Builder
	fmt.Fprintf(&page, "# %s\n\n[Índice](../index.md)\n\n", tableLabel(key))
	writeVersion(&page, snapshot)
	if snapshot.Version >= analysis.BatchSnapshotVersion {
		writeDatabaseVersion(&page, snapshot, key.database)
	}
	if doc.definition != nil {
		writeDefinition(&page, *doc.definition, key, doc.relations, tables)
	}
	page.WriteString("\n## Uso no código\n\n")
	if len(doc.uses) == 0 {
		page.WriteString("Nenhuma rota vinculada no recorte analisado.\n")
	}
	for _, use := range doc.uses {
		fmt.Fprintf(&page, "- [%s](../%s) · %s · %s · %s\n", routeLabel(use.route),
			routePage(use.route), inline(string(use.access.Statement)), inline(string(use.state)), source(use.access.Source))
		writeColumns(&page, use.access.Columns)
	}
	return page.String()
}

func routeLabel(key routeKey) string {
	label := inline(key.method + " " + key.path)
	if key.repository != "" {
		label = inline(key.repository) + " · " + label
	}
	return label
}

func tableLabel(key tableKey) string {
	label := inline(key.schema + "." + key.table)
	if key.database != "" {
		label = inline(key.database) + " · " + label
	}
	return label
}

func routePage(key routeKey) string {
	return pageName("routes", key.method, key.path, key.repository)
}

func tablePage(key tableKey) string {
	return pageName("tables", key.schema, key.table, key.database)
}

func pageName(dir, first, second, scope string) string {
	name := first + "\x00" + second
	if scope != "" {
		name += "\x00" + scope
	}
	sum := sha256.Sum256([]byte(name))
	return path.Join(dir, fmt.Sprintf("%x.md", sum[:16]))
}

func writeVersion(page *strings.Builder, snapshot analysis.Snapshot) {
	fmt.Fprintf(page, "- Snapshot v%d\n", snapshot.Version)
	if snapshot.Version != analysis.SnapshotVersion {
		return
	}
	fmt.Fprintf(page, "- Commit %s\n", inline(snapshot.Commit))
	if snapshot.WorkingTreeDirty {
		page.WriteString("- A análise inclui alterações locais no checkout.\n")
	}
	if snapshot.DDLSHA256 == "" {
		page.WriteString("- DDL não informado\n")
	} else {
		fmt.Fprintf(page, "- DDL SHA-256 %s\n", inline(snapshot.DDLSHA256))
	}
}

func writeColumns(page *strings.Builder, columns []analysis.ColumnUse) {
	if len(columns) == 0 {
		page.WriteString("  - Nenhuma coluna determinada.\n")
	}
	for _, column := range columns {
		fmt.Fprintf(page, "  - %s (%s)\n", inline(column.Name), inline(string(column.Role)))
	}
}

func writeDiagnostics(page *strings.Builder, diagnostics []analysis.Diagnostic, level string) {
	if len(diagnostics) == 0 {
		return
	}
	fmt.Fprintf(page, "\n%s Lacunas de análise\n\n", level)
	for _, item := range diagnostics {
		page.WriteString("- ")
		if item.Repository != "" {
			fmt.Fprintf(page, "%s · ", inline(item.Repository))
		}
		fmt.Fprint(page, inline(item.Message))
		if item.Source.File != "" {
			fmt.Fprintf(page, " · %s", source(item.Source))
		}
		page.WriteString("\n")
	}
}

func source(value analysis.Source) string {
	if value.Line < 1 || !fs.ValidPath(value.File) || value.File == "." || strings.ContainsAny(value.File, ":\\") {
		return "sem referência de origem"
	}
	return inline(fmt.Sprintf("%s:%d", value.File, value.Line))
}

func inline(value string) string {
	value = strings.NewReplacer("\r", " ", "\n", " ").Replace(value)
	fence := "`"
	for strings.Contains(value, fence) {
		fence += "`"
	}
	if strings.HasPrefix(value, "`") || strings.HasSuffix(value, "`") ||
		strings.HasPrefix(value, " ") || strings.HasSuffix(value, " ") {
		value = " " + value + " "
	}
	return fence + value + fence
}
