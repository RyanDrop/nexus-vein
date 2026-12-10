package markdown

import (
	"fmt"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func writeInputs(page *strings.Builder, snapshot analysis.Snapshot) {
	if len(snapshot.Repositories) != 0 {
		page.WriteString("\n## Repositórios\n\n")
	}
	for _, repo := range snapshot.Repositories {
		fmt.Fprintf(page, "- %s", inline(repo.ID))
		for _, id := range repo.DatabaseIDs() {
			fmt.Fprintf(page, " · banco %s", inline(id))
		}
		if repo.Commit != "" {
			fmt.Fprintf(page, " · commit %s", inline(repo.Commit))
		}
		writeInputStatus(page, repo.Status, repo.Problem)
	}
	for _, db := range snapshot.DatabaseList() {
		if db.ID == "" && db.Catalog == nil {
			continue
		}
		name := db.ID
		if name == "" {
			name = "PostgreSQL"
		}
		fmt.Fprintf(page, "\n### Banco %s\n\n", inline(name))
		page.WriteString("- ")
		if db.DDLSHA256 != "" {
			fmt.Fprintf(page, "DDL SHA-256 %s", inline(db.DDLSHA256))
		} else {
			page.WriteString("DDL indisponível")
		}
		writeInputStatus(page, db.Status, db.Problem)
		if db.Catalog == nil {
			continue
		}
		for _, schema := range db.Catalog.Schemas {
			fmt.Fprintf(page, "- Schema %s · %d tabela(s)\n", inline(schema.Name), len(schema.Tables))
		}
		writeDiagnostics(page, db.Catalog.Diagnostics, "####")
	}
}

func writeInputStatus(page *strings.Builder, status analysis.InputStatus, problem string) {
	fmt.Fprintf(page, " · %s", inline(string(status)))
	if problem != "" {
		fmt.Fprintf(page, " · %s", inline(problem))
	}
	page.WriteByte('\n')
}

func writeDatabaseVersion(page *strings.Builder, snapshot analysis.Snapshot, name string) {
	if name == "" {
		page.WriteString("- Banco sem DDL associado\n")
		return
	}
	for _, db := range snapshot.Databases {
		if db.ID != name {
			continue
		}
		fmt.Fprintf(page, "- Banco %s\n", inline(db.ID))
		if db.DDLSHA256 != "" {
			fmt.Fprintf(page, "- DDL SHA-256 %s\n", inline(db.DDLSHA256))
		}
		break
	}
}

func writeDefinition(page *strings.Builder, definition analysis.Table, key tableKey, relations []analysis.ForeignKey, tables map[tableKey]*tableDocument) {
	fmt.Fprintf(page, "- Origem no DDL %s\n\n## Colunas do DDL\n\n", source(definition.Source))
	if len(definition.Columns) == 0 {
		page.WriteString("Nenhuma coluna explícita extraída.\n")
	}
	for _, column := range definition.Columns {
		nullable := "aceita NULL"
		if !column.Nullable {
			nullable = "NOT NULL"
		}
		fmt.Fprintf(page, "- %s · %s · %s · %s\n", inline(column.Name), inline(column.Type), nullable, source(column.Source))
		if column.Default != "" {
			fmt.Fprintf(page, "  - Default %s\n", inline(column.Default))
		}
	}
	if len(definition.Keys) == 0 && len(relations) == 0 {
		return
	}
	page.WriteString("\n## Chaves e relações\n\n")
	for _, key := range definition.Keys {
		kind := "UNIQUE"
		if key.Kind == "primary" {
			kind = "PK"
		}
		fmt.Fprintf(page, "- %s %s · %s\n", kind, inline(strings.Join(key.Columns, ", ")), source(key.Source))
	}
	for _, fk := range relations {
		from, to := relationTable(key.database, fk.From), relationTable(key.database, fk.To)
		fmt.Fprintf(page, "- FK %s %s → %s %s · %s", linkTable(from, key, tables), inline(strings.Join(fk.FromFields, ", ")),
			linkTable(to, key, tables), inline(strings.Join(fk.ToFields, ", ")), source(fk.Source))
		if !fk.Resolved {
			page.WriteString(" · relação não resolvida")
		}
		page.WriteByte('\n')
	}
}

func relationTable(database string, ref analysis.TableRef) tableKey {
	return tableKey{ref.Schema, ref.Table, database}
}

func linkTable(peer, current tableKey, tables map[tableKey]*tableDocument) string {
	name := inline(peer.schema + "." + peer.table)
	if peer != current && tables[peer] != nil {
		return "[" + name + "](../" + tablePage(peer) + ")"
	}
	return name
}
