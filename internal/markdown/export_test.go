package markdown

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func TestExportPortableLinksAndCoverage(t *testing.T) {
	source := analysis.Source{File: "api/handlers.go", Line: 10}
	snapshot := analysis.Snapshot{
		Version: 1, Commit: "fixture", DDLSHA256: "example-ddl",
		Routes: []analysis.Route{
			{Method: "GET", Path: "/orders", Source: source, Coverage: analysis.Resolved,
				Accesses: []analysis.Access{
					{Statement: analysis.Select, Schema: "public", Table: "orders", Source: source,
						Columns: []analysis.ColumnUse{{Name: "status", Role: analysis.Filter}}},
				}},
			{Method: "GET", Path: "/search", Source: source, Coverage: analysis.Unresolved,
				Diagnostics: []analysis.Diagnostic{{Source: source, Message: "SQL dinâmico"}}},
		},
	}
	root := t.TempDir()
	output := filepath.Join(root, "doc")
	if err := Export(snapshot, output); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(root, "moved")
	if err := os.Rename(output, moved); err != nil {
		t.Fatal(err)
	}

	pages := []string{"index.md", routePage(routeKey{method: "GET", path: "/orders"}),
		routePage(routeKey{method: "GET", path: "/search"}), tablePage(tableKey{schema: "public", table: "orders"})}
	linkPattern := regexp.MustCompile(`\]\(([^)]+\.md)\)`)
	for _, page := range pages {
		fullPath := filepath.Join(moved, filepath.FromSlash(page))
		data, err := os.ReadFile(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "fixture") || !strings.Contains(string(data), "example-ddl") {
			t.Errorf("%s omitted version metadata", page)
		}
		for _, link := range linkPattern.FindAllStringSubmatch(string(data), -1) {
			if filepath.IsAbs(link[1]) {
				t.Errorf("%s absolute link: %q", page, link[1])
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(fullPath), filepath.FromSlash(link[1]))); err != nil {
				t.Errorf("%s broken link %q: %v", page, link[1], err)
			}
		}
	}

	table, err := os.ReadFile(filepath.Join(moved, filepath.FromSlash(pages[3])))
	if err != nil || !strings.Contains(string(table), "`status` (`filter`)") ||
		!strings.Contains(string(table), "api/handlers.go:10") {
		t.Fatalf("table page omitted evidence: %s, %v", table, err)
	}
	unresolved, err := os.ReadFile(filepath.Join(moved, filepath.FromSlash(pages[2])))
	if err != nil || !strings.Contains(string(unresolved), "unresolved") ||
		!strings.Contains(string(unresolved), "SQL dinâmico") {
		t.Fatalf("route page omitted coverage: %s, %v", unresolved, err)
	}

	indexPath := filepath.Join(moved, "index.md")
	index, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexPath, []byte(strings.ReplaceAll(string(index), "\n", "\r\n")), 0644); err != nil {
		t.Fatal(err)
	}
	snapshot.Routes = snapshot.Routes[:1]
	if err := Export(snapshot, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(moved, filepath.FromSlash(pages[2]))); !os.IsNotExist(err) {
		t.Fatalf("stale generated route was not removed: %v", err)
	}
}

func TestExportPreservesEditedPage(t *testing.T) {
	output := filepath.Join(t.TempDir(), "doc")
	snapshot := analysis.Snapshot{Version: 1, Commit: "fixture"}
	if err := Export(snapshot, output); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(output, "index.md")
	if err := os.WriteFile(index, []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Export(snapshot, output); err == nil {
		t.Fatal("expected an error when replacing edited documentation")
	}
	data, err := os.ReadFile(index)
	if err != nil || string(data) != "edited" {
		t.Fatalf("edited page changed: %s, %v", data, err)
	}
}

func TestBatchExportSeparatesOriginsAndIncludesUnreferencedDDL(t *testing.T) {
	ddl := func(column string) *analysis.Catalog {
		return &analysis.Catalog{Schemas: []analysis.Schema{
			{Name: "public", Tables: []analysis.Table{{Name: "orders", Columns: []analysis.Column{{Name: column, Type: "text"}}}}},
			{Name: "audit", Tables: []analysis.Table{{Name: "events", Columns: []analysis.Column{{Name: "id", Type: "bigint"}}}}},
		}, ForeignKeys: []analysis.ForeignKey{
			{From: analysis.TableRef{Schema: "audit", Table: "events"}, To: analysis.TableRef{Schema: "public", Table: "orders"},
				FromFields: []string{"id"}, ToFields: []string{column}, Resolved: true},
		}}
	}
	saved := analysis.Snapshot{Version: analysis.BatchSnapshotVersion, Databases: []analysis.Database{
		{ID: "loja", Catalog: ddl("status")}, {ID: "financeiro", Catalog: ddl("finance_code")},
	}, Routes: []analysis.Route{
		{Method: "GET", Path: "/orders", Database: "loja", Repository: "pedidos"},
		{Method: "GET", Path: "/orders", Database: "financeiro", Repository: "faturamento"},
	}}
	pages := render(saved)
	if len(pages) != 7 {
		t.Fatalf("expected index, two separate routes and four tables: %+v", len(pages))
	}
	orders := string(pages[tablePage(tableKey{"public", "orders", "loja"})])
	if !strings.Contains(orders, "`status`") || strings.Contains(orders, "finance_code") {
		t.Fatalf("catalog mixed bank definitions: %s", orders)
	}
	events := string(pages[tablePage(tableKey{"audit", "events", "loja"})])
	if !strings.Contains(events, "Nenhuma rota vinculada") || !strings.Contains(events, "../"+tablePage(tableKey{"public", "orders", "loja"})) {
		t.Fatalf("foreign key or unreferenced table missing: %s", events)
	}
}
