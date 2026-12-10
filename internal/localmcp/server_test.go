package localmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
	"github.com/RyanDrop/nexus-vein/internal/postgres"
	"github.com/RyanDrop/nexus-vein/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func queryToolSnapshot(t *testing.T) analysis.Snapshot {
	t.Helper()
	discovery, err := goscan.Discover("../../examples/pilot")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile("../../examples/pilot/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := postgres.Correlate(discovery, "pilot", ddl)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func queryToolSession(t *testing.T, saved analysis.Snapshot) (context.Context, *mcp.ClientSession) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "snapshot.json")
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return testSession(t, file)
}

func TestMCPWritingQueriesPilot(t *testing.T) {
	saved := queryToolSnapshot(t)
	ctx, session := queryToolSession(t, saved)
	var table TableContextResult
	callJSON(t, ctx, session, "table_context", TableContextInput{Table: "orders"}, &table)
	if table.Database != "postgresql" || len(table.Queries) != 3 || len(table.Routes) != 3 || len(table.Table.Columns) != 4 {
		t.Fatalf("context: %+v", table)
	}
	for _, query := range table.Queries {
		if query.Function == "" || query.Source.File == "" || query.Source.Line == 0 || query.Kind != "sql" || query.Text == "" {
			t.Fatalf("evidence: %+v", query)
		}
		found := false
		for _, route := range saved.Routes {
			for _, original := range route.Queries {
				if query == original {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("invented evidence: %+v", query)
		}
	}
	for _, kind := range []string{"select", "update", "insert"} {
		var draft DraftQueryResult
		callJSON(t, ctx, session, "draft_query", DraftQueryInput{Kind: kind, Table: "orders", Columns: []string{"status"}}, &draft)
		if len(draft.Check.Problems) != 0 || draft.Check.Approximate || len(draft.Check.Warnings) > 0 {
			t.Fatalf("%s: %+v", kind, draft)
		}
		if kind == "update" && (len(draft.Warnings) != 1 || !strings.Contains(draft.SQL, `WHERE t."id" = $2`)) {
			t.Fatalf("PK fallback: %+v", draft)
		}
		var check CheckQueryResult
		callJSON(t, ctx, session, "check_query", CheckQueryInput{SQL: draft.SQL}, &check)
		if len(check.Check.Problems) > 0 {
			t.Fatalf("self-check: %+v", check)
		}
		t.Logf("%s: %s", kind, draft.SQL)
	}
	var check CheckQueryResult
	callJSON(t, ctx, session, "check_query", CheckQueryInput{SQL: "UPDATE public.orders SET status = $1 WHERE id = $2"}, &check)
	for _, impact := range check.Impact {
		if impact.Table != "orders" {
			continue
		}
		if len(impact.Routes) != 2 || len(impact.UncertainRoutes) != 1 || impact.UncertainRoutes[0].Path != "/orders/search" {
			t.Fatalf("impact: %+v", impact)
		}
		write := false
		for _, route := range impact.Routes {
			for _, column := range route.Columns {
				write = write || column == "status:write"
			}
		}
		if !write {
			t.Fatalf("missing existing write role: %+v", impact)
		}
		t.Logf("status impact: confirmed=%d uncertain=%d", len(impact.Routes), len(impact.UncertainRoutes))
		return
	}
	t.Fatal("missing status impact")
}

func TestMCPTableContextOldSnapshot(t *testing.T) {
	saved := queryToolSnapshot(t)
	for i := range saved.Routes {
		saved.Routes[i].Queries = nil
	}
	ctx, session := queryToolSession(t, saved)
	var result TableContextResult
	callJSON(t, ctx, session, "table_context", TableContextInput{Table: "orders"}, &result)
	if len(result.Queries) != 0 || !strings.Contains(strings.Join(result.Warnings, " "), "sem queries") {
		t.Fatalf("%+v", result)
	}
}

func TestMCPQueryFKPaths(t *testing.T) {
	catalog, err := postgres.ParseCatalog([]byte(`CREATE TABLE users (id bigint PRIMARY KEY);
CREATE TABLE orders (id bigint PRIMARY KEY, user_id bigint NOT NULL REFERENCES users(id));
CREATE TABLE items (id bigint PRIMARY KEY, order_id bigint NOT NULL REFERENCES orders(id));
CREATE TABLE lonely (lonely_id bigint DEFAULT 1);`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	saved := analysis.Snapshot{Version: analysis.SnapshotVersion, Commit: "fixture", Routes: []analysis.Route{}, Catalog: catalog.Metadata}
	ctx, session := queryToolSession(t, saved)
	for _, pair := range [][2]string{{"users", "items"}, {"items", "users"}} {
		var result TableContextResult
		callJSON(t, ctx, session, "table_context", TableContextInput{Table: pair[0], JoinTo: pair[1]}, &result)
		if len(result.JoinPath) != 2 || result.JoinPath[0].To.Table != "orders" || result.JoinPath[1].To.Table != pair[1] {
			t.Fatalf("path: %+v", result)
		}
		if len(result.Incoming)+len(result.Outgoing) != 1 {
			t.Fatalf("FK context: %+v", result)
		}
		var draft DraftQueryResult
		callJSON(t, ctx, session, "draft_query", DraftQueryInput{Kind: "select", Table: pair[0], JoinTo: pair[1]}, &draft)
		if !strings.Contains(draft.SQL, result.JoinPath[0].SQL+" "+result.JoinPath[1].SQL) || len(draft.Check.Problems) > 0 || len(draft.Check.Warnings) > 0 {
			t.Fatalf("JOIN draft: %+v", draft)
		}
	}
	var result TableContextResult
	callJSON(t, ctx, session, "table_context", TableContextInput{Table: "orders"}, &result)
	if len(result.Incoming) != 1 || len(result.Outgoing) != 1 || result.Outgoing[0].SQL != `JOIN "public"."users" o ON o."id" = t."user_id"` || result.Incoming[0].SQL != `JOIN "public"."items" o ON o."order_id" = t."id"` {
		t.Fatalf("direction: %+v", result)
	}
	callJSON(t, ctx, session, "table_context", TableContextInput{Table: "users", JoinTo: "lonely"}, &result)
	if len(result.JoinPath) != 0 || !strings.Contains(strings.Join(result.Warnings, " "), "Nenhum caminho") {
		t.Fatalf("missing path warning: %+v", result)
	}
	toolError(t, ctx, session, "draft_query", DraftQueryInput{Kind: "select", Table: "users", JoinTo: "lonely"}, "nenhum caminho")
	var draft DraftQueryResult
	callJSON(t, ctx, session, "draft_query", DraftQueryInput{Kind: "insert", Table: "lonely"}, &draft)
	if !strings.Contains(draft.SQL, "DEFAULT VALUES") || len(draft.Check.Problems) > 0 {
		t.Fatalf("default draft: %+v", draft)
	}
}

func TestQueryDatabaseSelection(t *testing.T) {
	a, err := postgres.ParseCatalog([]byte(`CREATE TABLE shared (id int); CREATE TABLE only_a (id int);`), "a.sql")
	if err != nil {
		t.Fatal(err)
	}
	b, err := postgres.ParseCatalog([]byte(`CREATE TABLE shared (id int); CREATE TABLE only_b (id int);`), "b.sql")
	if err != nil {
		t.Fatal(err)
	}
	saved := analysis.Snapshot{Version: analysis.MultiSnapshotVersion, Routes: []analysis.Route{}, Repositories: []analysis.Repository{{ID: "repo", Databases: []string{"a", "b"}}}, Databases: []analysis.Database{{ID: "a", Catalog: a.Metadata}, {ID: "b", Catalog: b.Metadata}}}
	ctx, session := queryToolSession(t, saved)
	toolError(t, ctx, session, "check_query", CheckQueryInput{SQL: "SELECT id FROM shared"}, "database")
	toolError(t, ctx, session, "table_context", TableContextInput{Table: "shared"}, "database")
	toolError(t, ctx, session, "draft_query", DraftQueryInput{Kind: "select", Table: "shared"}, "database")
	var check CheckQueryResult
	callJSON(t, ctx, session, "check_query", CheckQueryInput{SQL: "SELECT a.id FROM only_a a JOIN shared s ON a.id = s.id"}, &check)
	if check.Database != "a" || len(check.Check.Problems) > 0 {
		t.Fatalf("selection: %+v", check)
	}
	callJSON(t, ctx, session, "check_query", CheckQueryInput{Database: "b", SQL: "SELECT id FROM shared"}, &check)
	if check.Database != "b" {
		t.Fatalf("explicit selection: %+v", check)
	}
	toolError(t, ctx, session, "check_query", CheckQueryInput{SQL: "SELECT a.id FROM only_a a JOIN only_b b ON a.id=b.id"}, "database")
}

func TestTableContextEvidenceBoundAndSource(t *testing.T) {
	saved := queryToolSnapshot(t)
	route := analysis.Route{Method: "GET", Path: "/many", Coverage: analysis.Resolved, Accesses: []analysis.Access{}}
	for i := 0; i < 35; i++ {
		source := analysis.Source{File: "queries.go", Line: i + 1}
		route.Accesses = append(route.Accesses, analysis.Access{Schema: "public", Table: "orders", Source: source, Statement: analysis.Select})
		route.Queries = append(route.Queries, analysis.QueryEvidence{Source: source, Kind: "gorm", Function: "repo.Find", Text: fmt.Sprintf("query %d", i)})
	}
	route.Queries = append(route.Queries, analysis.QueryEvidence{Source: analysis.Source{File: "other.go", Line: 1}, Kind: "sql", Text: "unrelated"})
	saved.Routes = []analysis.Route{route}
	result, err := tableContext(saved, TableContextInput{Table: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Queries) != maxContextQueries || len(result.Routes[0].Uses) != 1 || !strings.Contains(strings.Join(result.Warnings, " "), "limitadas a 12 de 35") {
		t.Fatalf("bounded evidence: %+v", result)
	}
	for _, query := range result.Queries {
		if query.Text == "unrelated" || query.Kind != "gorm" {
			t.Fatalf("source: %+v", query)
		}
	}
	if len(saved.Routes[0].Queries) != 36 {
		t.Fatal("snapshot mutated")
	}
}

func TestShortestJoinsBoundAndShortestPath(t *testing.T) {
	ddl := `CREATE TABLE t0 (id_0 int PRIMARY KEY);`
	for i := 1; i <= 5; i++ {
		ddl += fmt.Sprintf("CREATE TABLE t%d (id_%d int PRIMARY KEY, parent int REFERENCES t%d(id_%d));", i, i, i-1, i-1)
	}
	catalog, err := postgres.ParseCatalog([]byte(ddl), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	from := analysis.TableRef{Schema: "public", Table: "t0"}
	for _, hops := range []int{0, 4, 5} {
		path := shortestJoins(catalog.Metadata, from, analysis.TableRef{Schema: "public", Table: fmt.Sprintf("t%d", hops)})
		if hops <= 4 && (path == nil || len(path) != hops) || hops > 4 && path != nil {
			t.Fatalf("hops %d: %+v", hops, path)
		}
	}
	shortcut := catalog.Metadata.ForeignKeys[0]
	shortcut.From = analysis.TableRef{Schema: "public", Table: "t5"}
	shortcut.To = from
	catalog.Metadata.ForeignKeys = append(catalog.Metadata.ForeignKeys, shortcut)
	path := shortestJoins(catalog.Metadata, from, shortcut.From)
	if len(path) != 1 {
		t.Fatalf("not shortest: %+v", path)
	}
}

func TestDraftQueryInvalidInputs(t *testing.T) {
	saved := queryToolSnapshot(t)
	for _, input := range []DraftQueryInput{
		{Kind: "delete", Table: "orders"},
		{Kind: "update", Table: "orders"},
		{Kind: "select", Table: "orders", Columns: []string{"missing"}},
		{Kind: "select", Table: "orders", Filters: []string{"missing"}},
		{Kind: "insert", Table: "orders", Columns: []string{"status", "status"}},
		{Kind: "insert", Table: "orders", Filters: []string{"id"}},
		{Kind: "update", Table: "orders", Columns: []string{"status"}, JoinTo: "orders"},
	} {
		if result, err := draftQuery(saved, input); err == nil {
			t.Fatalf("accepted %+v: %+v", input, result)
		}
	}
	catalog, err := postgres.ParseCatalog([]byte(`CREATE TABLE no_pk (id int); CREATE TABLE "odd""table" ("odd""column" int PRIMARY KEY);`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	saved.Catalog = catalog.Metadata
	if _, err := draftQuery(saved, DraftQueryInput{Kind: "update", Table: "no_pk", Columns: []string{"id"}}); err == nil {
		t.Fatal("UPDATE without filters or PK")
	}
	for _, kind := range []string{"select", "insert", "update"} {
		result, err := draftQuery(saved, DraftQueryInput{Kind: kind, Table: `odd"table`, Columns: []string{`odd"column`}})
		if err != nil || len(result.Check.Problems) > 0 {
			t.Fatalf("quoted %s: %+v %v", kind, result, err)
		}
	}
}

func TestMCPQueriesSavedAnalysis(t *testing.T) {
	discovery, err := goscan.Discover("../../examples/pilot")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile("../../examples/pilot/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := postgres.Correlate(discovery, "fixture", ddl)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "snapshot.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t1, t2 := mcp.NewInMemoryTransports()
	conn, err := server(file).Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	params := &mcp.CallToolParams{Name: "lookup_lineage", Arguments: Filter{Table: "orders", Column: "status"}}
	res, err := session.CallTool(ctx, params)
	if err != nil || !res.IsError {
		t.Fatalf("missing snapshot: %v, %v", res, err)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	res, err = session.CallTool(ctx, params)
	if err != nil || res.IsError {
		t.Fatalf("tool failed: %v, %v", res, err)
	}
	raw, err = json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var result Result
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Commit != "fixture" || len(result.Routes) != 2 || len(result.UncertainRoutes) != 1 ||
		result.UncertainRoutes[0].Path != "/orders/search" {
		t.Fatalf("unexpected lookup result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(file), ".nexusvein")); !os.IsNotExist(err) {
		t.Fatalf("read-only MCP created a workspace directory: %v", err)
	}
}

func testSession(t *testing.T, file string, preferred ...string) (context.Context, *mcp.ClientSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	t1, t2 := mcp.NewInMemoryTransports()
	conn, err := server(file, preferred...).Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return ctx, session
}

func callJSON[T any](t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args any, output *T) {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || res.IsError {
		t.Fatalf("%s: %+v, %v", name, res, err)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var zero T
	*output = zero
	if err := json.Unmarshal(raw, output); err != nil {
		t.Fatal(err)
	}
}

func toolError(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args any, fragments ...string) {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || !res.IsError {
		t.Fatalf("expected tool error: %+v, %v", res, err)
	}
	raw, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range fragments {
		if !strings.Contains(string(raw), fragment) {
			t.Fatalf("missing %q in %s", fragment, raw)
		}
	}
}

func TestMCPSavedAnalyses(t *testing.T) {
	file := filepath.Join(t.TempDir(), "snapshot.json")
	store := workspace.OpenStore(filepath.Join(filepath.Dir(file), ".nexusvein", "analyses"))
	pilotDiscovery, err := goscan.Discover("../../examples/pilot")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile("../../examples/pilot/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pilot, err := postgres.Correlate(pilotDiscovery, "pilot", ddl)
	if err != nil {
		t.Fatal(err)
	}
	ginDiscovery, err := goscan.Discover("../goscan/testdata/gingorm")
	if err != nil {
		t.Fatal(err)
	}
	const ginDDL = `CREATE TABLE public.orders (id bigint, status text, total numeric, customer text, created_at timestamp, summary text);
CREATE TABLE public.order_items (id bigint, order_id bigint, sku text, qty int);`
	gin, err := postgres.Correlate(ginDiscovery, "gingorm", []byte(ginDDL))
	if err != nil {
		t.Fatal(err)
	}
	draft := workspace.Draft{Name: "Piloto", Description: "Análise do piloto",
		Repositories: []workspace.DraftRepository{{Key: "r1", ID: "pilot", Databases: []string{"d1"}}},
		Databases:    []workspace.DraftDatabase{{Key: "d1", ID: "loja"}}}
	first, err := store.Create(draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveResult(first.ID, draft.Hash(), pilot, 0); err != nil {
		t.Fatal(err)
	}
	draft.Name = "Gin Gorm"
	second, err := store.Create(draft)
	if err != nil {
		t.Fatal(err)
	}
	ctx, session := testSession(t, file)
	var listed AnalysesResult
	callJSON(t, ctx, session, "list_analyses", struct{}{}, &listed)
	if len(listed.Analyses) != 2 || listed.DefaultAnalysis != first.ID {
		t.Fatalf("list: %+v", listed)
	}
	for _, entry := range listed.Analyses {
		if entry.ID == first.ID && (!entry.HasResult || !entry.Default || entry.LastRun == nil || entry.RouteCount != len(pilot.Routes) || entry.Description != first.Description || strings.Join(entry.RepositoryIDs, ",") != "pilot" || strings.Join(entry.DatabaseIDs, ",") != "loja") {
			t.Fatalf("saved metadata: %+v", entry)
		}
		if entry.ID == second.ID && (entry.HasResult || entry.LastRun != nil || entry.Default) {
			t.Fatalf("draft metadata: %+v", entry)
		}
	}
	toolError(t, ctx, session, "lookup_lineage", Filter{Analysis: second.ID}, "sem resultado", "interface")
	if _, err := store.SaveResult(second.ID, draft.Hash(), gin, 0); err != nil {
		t.Fatal(err)
	}
	callJSON(t, ctx, session, "list_analyses", struct{}{}, &listed)
	if listed.DefaultAnalysis != "" {
		t.Fatalf("unexpected default: %+v", listed)
	}
	toolError(t, ctx, session, "lookup_lineage", Filter{}, "list_analyses", "analysis")
	toolError(t, ctx, session, "inspect_catalog", CatalogFilter{}, "list_analyses", "analysis")
	for _, query := range []struct {
		selector, commit string
		routes           int
	}{{"pILOTO", "pilot", len(pilot.Routes)}, {second.ID, "gingorm", len(gin.Routes)}} {
		var result Result
		callJSON(t, ctx, session, "lookup_lineage", Filter{Analysis: query.selector}, &result)
		if result.Commit != query.commit || len(result.RouteIndex) != query.routes || len(result.Routes) != 0 {
			t.Fatalf("selection: %+v", result)
		}
	}
	var catalog CatalogResult
	callJSON(t, ctx, session, "inspect_catalog", CatalogFilter{Analysis: second.ID}, &catalog)
	if len(catalog.Databases) != 1 || len(catalog.Databases[0].Schemas[0].Tables) != 2 || catalog.Databases[0].Catalog != nil {
		t.Fatalf("catalog index over MCP: %+v", catalog)
	}
	callJSON(t, ctx, session, "inspect_catalog", CatalogFilter{Analysis: "GIN GORM", Table: "order_items"}, &catalog)
	if catalog.Database == nil || catalog.Database.Catalog.Schemas[0].Tables[0].Name != "order_items" {
		t.Fatalf("catalog selection: %+v", catalog)
	}
	toolError(t, ctx, session, "lookup_lineage", Filter{Analysis: "inexistente"}, "não encontrada", "list_analyses")

	// Explicit preferences precede the legacy file, and call overrides do not persist.
	if err := workspace.SaveSnapshot(file, pilot); err != nil {
		t.Fatal(err)
	}
	callJSON(t, ctx, session, "list_analyses", struct{}{}, &listed)
	if len(listed.Analyses) != 3 || listed.DefaultAnalysis != snapshotID {
		t.Fatalf("standalone: %+v", listed)
	}
	var legacy Result
	callJSON(t, ctx, session, "lookup_lineage", Filter{}, &legacy)
	if legacy.Commit != "pilot" {
		t.Fatalf("snapshot priority: %+v", legacy)
	}
	preferredCtx, preferred := testSession(t, file, "gin gorm")
	for _, query := range []struct{ selector, commit string }{{"", "gingorm"}, {first.ID, "pilot"}, {"", "gingorm"}} {
		var result Result
		callJSON(t, preferredCtx, preferred, "lookup_lineage", Filter{Analysis: query.selector}, &result)
		if result.Commit != query.commit {
			t.Fatalf("preferred selection: %+v", result)
		}
	}
	callJSON(t, preferredCtx, preferred, "list_analyses", struct{}{}, &listed)
	if listed.DefaultAnalysis != second.ID {
		t.Fatalf("preferred default: %+v", listed)
	}
	gin.Commit = "updated"
	if _, err := store.SaveResult(second.ID, draft.Hash(), gin, 0); err != nil {
		t.Fatal(err)
	}
	callJSON(t, preferredCtx, preferred, "lookup_lineage", Filter{}, &legacy)
	if legacy.Commit != "updated" {
		t.Fatal("saved snapshot was cached")
	}
	if err := workspace.SaveSnapshot(file, gin); err != nil {
		t.Fatal(err)
	}
	callJSON(t, ctx, session, "lookup_lineage", Filter{Analysis: snapshotID}, &legacy)
	if legacy.Commit != "updated" {
		t.Fatal("standalone snapshot was cached")
	}
	draft.Name = "pILOTO"
	draft.Repositories[0].Path = "changed"
	if _, err := store.Update(second.ID, draft); err != nil {
		t.Fatal(err)
	}
	toolError(t, ctx, session, "lookup_lineage", Filter{Analysis: "piloto"}, "ambíguo", first.ID, second.ID)
	callJSON(t, ctx, session, "list_analyses", struct{}{}, &listed)
	for _, entry := range listed.Analyses {
		if entry.ID == second.ID && !entry.Stale {
			t.Fatalf("stale metadata: %+v", entry)
		}
	}
	// Exact IDs still disambiguate equal names.
	callJSON(t, ctx, session, "lookup_lineage", Filter{Analysis: first.ID}, &legacy)
	if legacy.Commit != "pilot" {
		t.Fatal("id selection failed")
	}
}

func TestMCPResponseBudget(t *testing.T) {
	catalog := &analysis.Catalog{Schemas: []analysis.Schema{{Name: "public"}}}
	columns := []analysis.ColumnUse{}
	names, values := []string{}, []string{}
	for j := 0; j < 30; j++ {
		name := fmt.Sprintf("col_%02d", j)
		columns = append(columns, analysis.ColumnUse{Name: name, Role: analysis.Write})
		names = append(names, name)
		values = append(values, fmt.Sprintf("$%d", j+1))
	}
	for i := 0; i < 120; i++ {
		table := analysis.Table{Name: fmt.Sprintf("table_%03d", i), Source: analysis.Source{File: "schema.sql", Line: i*40 + 1}, Keys: []analysis.Key{{Kind: "primary", Columns: []string{"pk_" + fmt.Sprint(i)}}}}
		table.Columns = append(table.Columns, analysis.Column{Name: "pk_" + fmt.Sprint(i), Type: "bigint", Default: "1", Source: table.Source})
		for _, column := range columns {
			table.Columns = append(table.Columns, analysis.Column{Name: column.Name, Type: "text", Source: table.Source})
		}
		catalog.Schemas[0].Tables = append(catalog.Schemas[0].Tables, table)
	}
	// Exercise missing PKs on ordinary tables and partitions independently.
	catalog.Schemas[0].Tables[119].Keys = nil
	for i := 0; i < 180; i++ {
		parent := analysis.TableRef{Schema: "public", Table: fmt.Sprintf("table_%03d", i%3+1)}
		catalog.Schemas[0].Tables = append(catalog.Schemas[0].Tables, analysis.Table{
			Name: fmt.Sprintf("%s_p_%03d", parent.Table, i), PartitionOf: &parent,
		})
	}
	for i := 1; i <= 3; i++ {
		catalog.Schemas[0].Tables[0].Columns = append(catalog.Schemas[0].Tables[0].Columns,
			analysis.Column{Name: "pk_" + fmt.Sprint(i), Type: "bigint"})
	}
	saved := analysis.Snapshot{Version: analysis.SnapshotVersion, Commit: "budget", Catalog: catalog}
	for i := 0; i < 100; i++ {
		diagnostic := analysis.Diagnostic{Message: strings.Repeat("aviso de DDL ", 100), Repository: "api"}
		saved.Diagnostics = append(saved.Diagnostics, diagnostic)
		catalog.Diagnostics = append(catalog.Diagnostics, diagnostic)
	}
	for i := 0; i < 60; i++ {
		route := analysis.Route{Method: "GET", Path: fmt.Sprintf("/routes/%d", i), Repository: "api", Coverage: analysis.Resolved, Diagnostics: saved.Diagnostics}
		for j := 0; j < 5; j++ {
			route.Accesses = append(route.Accesses, analysis.Access{Statement: analysis.Select, Schema: "public", Table: fmt.Sprintf("table_%03d", (i*5+j)%119+1), Columns: columns})
		}
		if i < 15 {
			for q := 0; q < 24; q++ {
				source := analysis.Source{File: "queries.go", Line: q + 1}
				route.Accesses = append(route.Accesses, analysis.Access{Statement: analysis.Insert, Schema: "public", Table: "table_000", Columns: columns, Source: source})
				text := fmt.Sprintf("SELECT '%02d' ", q)
				text += strings.Repeat("x", 1500-len(text))
				route.Queries = append(route.Queries, analysis.QueryEvidence{Source: source, Kind: "sql", Function: fmt.Sprintf("repo.Query%d", q), Text: text, Static: true})
			}
		}
		saved.Routes = append(saved.Routes, route)
	}
	ctx, session := queryToolSession(t, saved)
	for _, test := range []struct {
		name string
		args any
	}{
		{"lookup_lineage", Filter{}},
		{"inspect_catalog", CatalogFilter{}},
		{"table_context", TableContextInput{Table: "table_000"}},
		{"check_query", CheckQueryInput{SQL: "INSERT INTO table_000 (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(values, ",") + ")"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: test.name, Arguments: test.args})
			if err != nil || result.IsError {
				t.Fatalf("%s: %+v %v", test.name, result, err)
			}
			if len(result.Content) == 0 || result.StructuredContent == nil {
				t.Fatal("missing content or structuredContent")
			}
			structured, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if test.name == "table_context" || test.name == "check_query" {
				assertFullTextContent(t, result)
			}
			switch test.name {
			case "lookup_lineage":
				var index Result
				if err := json.Unmarshal(structured, &index); err != nil {
					t.Fatal(err)
				}
				if len(index.RouteIndex) != 60 || len(index.Routes) != 0 || index.DiagnosticCount != 100 {
					t.Fatal("unexpected lineage index")
				}
			case "inspect_catalog":
				var index CatalogResult
				if err := json.Unmarshal(structured, &index); err != nil {
					t.Fatal(err)
				}
				if len(index.Databases) != 1 || len(index.Databases[0].Schemas[0].Tables) != 120 || index.Databases[0].DiagnosticCount != 100 || index.Databases[0].Catalog != nil {
					t.Fatal("unexpected catalog index")
				}
				schema := index.Databases[0].Schemas[0]
				if len(schema.Partitions) != 3 || len(schema.WithoutPrimaryKey) != 1 || schema.WithoutPrimaryKey[0] != "table_119" || index.Hint == "" {
					t.Fatal("incorrect partition or missing PK index, or missing hint")
				}
				for i := 1; i <= 3; i++ {
					if schema.Partitions[fmt.Sprintf("public.table_%03d", i)] != 60 {
						t.Fatal("incorrect partition count")
					}
				}
				if strings.Contains(string(structured), `"source"`) || strings.Contains(string(structured), "_p_") {
					t.Fatal("unexpected source or partition name")
				}
			case "table_context":
				var context TableContextResult
				if err := json.Unmarshal(structured, &context); err != nil {
					t.Fatal(err)
				}
				if len(context.Routes) != 15 || len(context.Queries) != maxContextQueries || len(context.InferredOutgoing) != 3 {
					t.Fatal("missing routes or queries")
				}
				for _, route := range context.Routes {
					if len(route.Uses) != 1 || len(route.Uses[0].Columns) != 30 {
						t.Fatal("unexpected uses")
					}
				}
				bytes := 0
				for _, query := range context.Queries {
					bytes += len(query.Text)
					if !utf8.ValidString(query.Text) || utf8.RuneCountInString(query.Text) > 800 || !strings.HasSuffix(query.Text, "…") {
						t.Fatal("invalid truncation")
					}
				}
				if bytes > 6_000 || !strings.Contains(strings.Join(context.Warnings, " "), "cortados") {
					t.Fatal("text budget exceeded or warning missing")
				}
			case "check_query":
				var checked CheckQueryResult
				if err := json.Unmarshal(structured, &checked); err != nil {
					t.Fatal(err)
				}
				if len(checked.Impact) != 1 || len(checked.Check.Problems) != 0 {
					t.Fatal("unexpected INSERT check")
				}
				for _, impact := range checked.Impact {
					if len(impact.Routes) != 15 || len(impact.UncertainRoutes) != 0 {
						t.Fatal("missing route impacts")
					}
					for _, route := range impact.Routes {
						if len(route.Columns) != 30 || route.Columns[0] != "col_00:write" || route.Columns[29] != "col_29:write" {
							t.Fatal("incorrect column roles")
						}
					}
				}
			}

			raw, err := json.Marshal(struct {
				JSONRPC string              `json:"jsonrpc"`
				ID      int                 `json:"id"`
				Result  *mcp.CallToolResult `json:"result"`
			}{"2.0", 1, result})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %d bytes (JSON-RPC completo)", test.name, len(raw))
			if len(raw) >= 50_000 {
				t.Errorf("%s exceeds 50 KB: %d bytes", test.name, len(raw))
			}
		})
	}
}

func TestCatalogTableDiagnostics(t *testing.T) {
	saved := analysis.Snapshot{Version: analysis.SnapshotVersion, Catalog: &analysis.Catalog{
		Schemas: []analysis.Schema{{Name: "public", Tables: []analysis.Table{{Name: "orders"}, {Name: "customers"}}}},
		Diagnostics: []analysis.Diagnostic{
			{Message: `aviso em public.orders`}, {Message: `aviso em "ORDERS"`},
			{Message: "aviso em customers"}, {Message: "aviso em old_orders"},
			{Message: "aviso em orders_archive"}, {Message: "aviso em orders$archive"},
			{Message: "aviso em ordersé"}, {Message: "aviso sem tabela"},
		},
	}}
	result, err := inspectCatalog(saved, CatalogFilter{Table: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Database.Catalog.Diagnostics) != 2 || result.Database.DiagnosticCount != 2 {
		t.Fatalf("unrelated diagnostics: %+v", result.Database.Catalog.Diagnostics)
	}
	if len(saved.Catalog.Diagnostics) != 8 {
		t.Fatal("input catalog was modified")
	}
}

func TestLookupScopedDiagnostics(t *testing.T) {
	saved := analysis.Snapshot{Version: analysis.SnapshotVersion, Routes: []analysis.Route{
		{Path: "/orders", Repository: "api", Coverage: analysis.Partial, Accesses: []analysis.Access{{Schema: "public", Table: "orders"}}},
		{Path: "/other", Repository: "other"},
	}}
	for i := 0; i < 75; i++ {
		saved.Diagnostics = append(saved.Diagnostics, analysis.Diagnostic{Repository: "api", Message: fmt.Sprintf("warning %d", i)})
	}
	saved.Diagnostics = append(saved.Diagnostics, analysis.Diagnostic{Repository: "other", Message: "unrelated"}, analysis.Diagnostic{Message: "unscoped"})
	for _, filter := range []Filter{{Path: "/orders"}, {Table: "orders", Column: "status"}} {
		result, err := lookup(saved, filter)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Diagnostics) != 50 || result.DiagnosticsTruncated != 25 || result.DiagnosticCount != 75 {
			t.Fatalf("scoped diagnostics: %+v", result)
		}
		if filter.Column != "" && len(result.UncertainRoutes) != 1 {
			t.Fatal("missing uncertain route")
		}
	}
	result, err := lookup(saved, Filter{Path: "/missing"})
	if err != nil || len(result.Diagnostics) != 0 || result.DiagnosticsTruncated != 0 {
		t.Fatalf("empty routes leaked diagnostics: %+v %v", result, err)
	}
	// Legacy snapshots use the empty repository ID on routes and diagnostics.
	saved.Routes[0].Repository = ""
	result, err = lookup(saved, Filter{Path: "/orders"})
	if err != nil || len(result.Diagnostics) != 1 || result.Diagnostics[0].Message != "unscoped" {
		t.Fatalf("legacy diagnostics: %+v %v", result, err)
	}
}

func TestCatalogIndexFilters(t *testing.T) {
	parent := &analysis.TableRef{Schema: "public", Table: "orders"}
	saved := analysis.Snapshot{Version: analysis.BatchSnapshotVersion, Databases: []analysis.Database{
		{ID: "sales", Catalog: &analysis.Catalog{
			Schemas: []analysis.Schema{
				{Name: "public", Tables: []analysis.Table{{Name: "orders", Columns: []analysis.Column{{Name: "id"}}, Keys: []analysis.Key{{Kind: "primary"}}}, {Name: "orders_2026", PartitionOf: parent}}},
				{Name: "audit", Tables: []analysis.Table{{Name: "events"}}},
			},
			ForeignKeys: []analysis.ForeignKey{{From: analysis.TableRef{Schema: "audit", Table: "events"}, To: *parent}},
			Diagnostics: []analysis.Diagnostic{{Message: "orders warning"}},
		}},
		{ID: "finance", Catalog: &analysis.Catalog{Schemas: []analysis.Schema{{Name: "public", Tables: []analysis.Table{{Name: "invoices"}}}}}},
	}}
	for _, test := range []struct {
		filter            CatalogFilter
		databases, tables int
	}{
		{CatalogFilter{}, 2, 3},
		{CatalogFilter{Database: "sales"}, 1, 2},
		{CatalogFilter{Schema: "public"}, 2, 2},
		{CatalogFilter{Database: "sales", Schema: "public"}, 1, 1},
		{CatalogFilter{Schema: "audit"}, 1, 1},
	} {
		result, err := inspectCatalog(saved, test.filter)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, db := range result.Databases {
			if db.Catalog != nil {
				t.Fatal("index contains full catalog")
			}
			for _, schema := range db.Schemas {
				if schema.Name == "public" && db.ID == "sales" && (len(schema.WithoutPrimaryKey) != 0 || len(schema.Partitions) != 1 || schema.Partitions["public.orders"] != 1) {
					t.Fatal("incorrect missing PK list or partition count")
				}

				count += len(schema.Tables)
				for _, table := range schema.Tables {
					if strings.HasPrefix(table, "orders_2026 (") {
						t.Fatal("partition listed as ordinary table")
					}
				}
			}
		}
		if len(result.Databases) != test.databases || count != test.tables {
			t.Fatalf("filter %+v: %+v", test.filter, result)
		}
	}
	for _, filter := range []CatalogFilter{{Database: "missing"}, {Schema: "missing"}, {Database: "finance", Schema: "audit"}, {Table: "missing"}} {
		if _, err := inspectCatalog(saved, filter); err == nil {
			t.Fatalf("accepted missing object: %+v", filter)
		}
	}
	detail, err := inspectCatalog(saved, CatalogFilter{Table: "orders"})
	if err != nil || len(detail.Database.Catalog.ForeignKeys) != 1 || len(detail.Database.Catalog.Schemas[0].Tables[0].Columns) != 1 {
		t.Fatalf("table detail lost: %+v %v", detail, err)
	}
	detail, err = inspectCatalog(saved, CatalogFilter{Table: "orders_2026"})
	if err != nil || detail.Database == nil || detail.Database.Catalog.Schemas[0].Tables[0].PartitionOf == nil || *detail.Database.Catalog.Schemas[0].Tables[0].PartitionOf != *parent {
		t.Fatalf("partition detail lost: %+v %v", detail, err)
	}
}

func TestBatchQueryRequiresAnUnambiguousDatabase(t *testing.T) {
	sales, err := postgres.ParseCatalog([]byte("CREATE TABLE orders (status text); CREATE TABLE audit.events (id bigint REFERENCES orders(status));"), "loja.sql")
	if err != nil {
		t.Fatal(err)
	}
	finance, err := postgres.ParseCatalog([]byte("CREATE TABLE orders (finance_code text);"), "financeiro.sql")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := analysis.Snapshot{
		Version:      analysis.BatchSnapshotVersion,
		Databases:    []analysis.Database{{ID: "loja", Catalog: sales.Metadata}, {ID: "financeiro", Catalog: finance.Metadata}},
		Repositories: []analysis.Repository{{ID: "pedidos", Database: "loja"}, {ID: "faturamento", Database: "financeiro"}},
		Routes: []analysis.Route{
			{Path: "/orders", Repository: "pedidos", Database: "loja", Accesses: []analysis.Access{{Schema: "public", Table: "orders"}}},
			{Path: "/orders", Repository: "faturamento", Database: "financeiro", Accesses: []analysis.Access{{Schema: "public", Table: "orders"}}},
		},
	}
	if _, err := lookup(snapshot, Filter{Table: "orders"}); err == nil {
		t.Fatal("ambiguous relation was accepted")
	}
	result, err := lookup(snapshot, Filter{Repository: "pedidos", Table: "orders"})
	if err != nil || len(result.Routes) != 1 || result.Routes[0].Repository != "pedidos" {
		t.Fatalf("wrong lineage scope: %+v %v", result, err)
	}
	detail, err := inspectCatalog(snapshot, CatalogFilter{Database: "loja", Schema: "audit", Table: "events"})
	if err != nil || len(detail.Database.Catalog.ForeignKeys) != 1 ||
		detail.Database.Catalog.Schemas[0].Tables[0].Columns[0].Type != "bigint" {
		t.Fatalf("unreferenced DDL table was lost: %+v %v", detail, err)
	}
	if _, err := inspectCatalog(snapshot, CatalogFilter{Table: "orders"}); err == nil {
		t.Fatal("ambiguous catalog was accepted")
	}
}

func TestMCPInferredJoins(t *testing.T) {
	parsed, err := postgres.ParseCatalog([]byte(`CREATE TABLE a (a_id int PRIMARY KEY, b_id int);
CREATE TABLE b (b_id int PRIMARY KEY);`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	saved := analysis.Snapshot{Version: analysis.SnapshotVersion, Commit: "inferred", Catalog: parsed.Metadata, Routes: []analysis.Route{}}
	ctx, session := queryToolSession(t, saved)
	var result TableContextResult
	callJSON(t, ctx, session, "table_context", TableContextInput{Table: "a", JoinTo: "b"}, &result)
	if len(result.Outgoing) != 0 || len(result.InferredOutgoing) != 1 || !result.InferredOutgoing[0].Inferred || result.InferredOutgoing[0].Reason != "coluna com o mesmo nome da PK de public.b" {
		t.Fatalf("inferred context: %+v", result)
	}
	if len(result.JoinPath) != 1 || !result.JoinPath[0].Inferred || !strings.Contains(strings.Join(result.Warnings, " "), "Caminho usa ligação inferida") {
		t.Fatalf("path: %+v", result)
	}
	callJSON(t, ctx, session, "table_context", TableContextInput{Table: "b", JoinTo: "a"}, &result)
	if len(result.InferredIncoming) != 1 || len(result.JoinPath) != 1 || !result.JoinPath[0].Inferred {
		t.Fatalf("reverse: %+v", result)
	}
	var draft DraftQueryResult
	callJSON(t, ctx, session, "draft_query", DraftQueryInput{Kind: "select", Table: "a", JoinTo: "b"}, &draft)
	if !strings.Contains(draft.SQL, `JOIN "public"."b" j1 ON j1."b_id" = t."b_id"`) || len(draft.Check.Problems) != 0 || draft.Check.Approximate || !strings.Contains(strings.Join(draft.Warnings, " "), "Caminho usa ligação inferida") {
		t.Fatalf("draft: %+v", draft)
	}
	var checked CheckQueryResult
	callJSON(t, ctx, session, "check_query", CheckQueryInput{SQL: draft.SQL}, &checked)
	for _, check := range []postgres.Check{draft.Check, checked.Check} {
		if len(check.Problems) != 0 || len(check.Warnings) != 1 || !strings.Contains(check.Warnings[0], "JOIN com public.b segue ligação inferida pelo nome da coluna, sem FK declarada") {
			t.Fatalf("check: %+v", check)
		}
	}
	if len(parsed.Metadata.ForeignKeys) != 0 {
		t.Fatal("catalog mutated")
	}
}

func TestInferredJoinRulesAndDeclaredPriority(t *testing.T) {
	parsed, err := postgres.ParseCatalog([]byte(`CREATE TABLE a (a_id int PRIMARY KEY, b_id int, c_id int REFERENCES c(c_id));
CREATE TABLE b (b_id int PRIMARY KEY);
CREATE TABLE c (c_id int PRIMARY KEY, b_id int REFERENCES b(b_id));
CREATE TABLE composite (b_id int, c_id int, PRIMARY KEY (b_id, c_id));`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range postgres.InferredLinks(parsed.Metadata) {
		if link.From == link.To || link.To.Table == "composite" || link.From.Table == "a" && link.FromFields[0] == "c_id" {
			t.Fatalf("invalid inference: %+v", link)
		}
	}
	path := shortestJoins(parsed.Metadata, analysis.TableRef{Schema: "public", Table: "a"}, analysis.TableRef{Schema: "public", Table: "b"})
	if len(path) != 2 || path[0].Inferred || path[1].Inferred {
		t.Fatalf("declared path must beat inferred shortcut: %+v", path)
	}
	check := postgres.CheckSQL(`SELECT a.a_id FROM a JOIN c ON a.c_id=c.c_id`, parsed.Metadata)
	if len(check.Warnings) != 0 || len(check.Problems) != 0 {
		t.Fatalf("declared FK: %+v", check)
	}
	check = postgres.CheckSQL(`SELECT a.a_id FROM a JOIN b ON a.a_id=b.b_id`, parsed.Metadata)
	if len(check.Warnings) != 1 || strings.Contains(check.Warnings[0], "inferida") {
		t.Fatalf("unrelated columns: %+v", check)
	}
}

func TestTableContextCompactEvidence(t *testing.T) {
	saved := queryToolSnapshot(t)
	source := analysis.Source{File: "query.go", Line: 1}
	access := analysis.Access{Schema: "public", Table: "orders", Statement: analysis.Select, Source: source, Columns: []analysis.ColumnUse{{Name: "status", Role: analysis.Projection}, {Name: "id", Role: analysis.Filter}}}
	reversed := access
	reversed.Columns = []analysis.ColumnUse{access.Columns[1]}
	query := analysis.QueryEvidence{Source: source, Function: "repo.Find", Kind: "sql", Text: strings.Repeat("é", 1300)}
	duplicate := query
	duplicate.Source.Line = 2
	other := query
	other.Function = "repo.Other"
	saved.Routes = []analysis.Route{{Method: "GET", Path: "/orders", Coverage: analysis.Resolved, Diagnostics: saved.Diagnostics, Accesses: []analysis.Access{access, reversed, {Schema: "public", Table: "customers", Source: source}}, Queries: []analysis.QueryEvidence{query, other}}, {Method: "GET", Path: "/copy", Accesses: []analysis.Access{{Schema: "public", Table: "orders", Source: duplicate.Source}}, Queries: []analysis.QueryEvidence{duplicate}}}
	result, err := tableContext(saved, TableContextInput{Table: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Routes) != 2 || len(result.Routes[0].Uses) != 1 || len(result.Queries) != 1 {
		t.Fatalf("compact context: %+v", result)
	}
	if strings.Join(result.Routes[0].Uses[0].Columns, ",") != "id:filter,status:projection" {
		t.Fatalf("columns: %+v", result.Routes[0])
	}
	for _, query := range result.Queries {
		if !utf8.ValidString(query.Text) || utf8.RuneCountInString(query.Text) != 800 || !strings.HasSuffix(query.Text, "…") {
			t.Fatalf("truncated text: %q", query.Text)
		}
	}
	if !strings.Contains(strings.Join(result.Warnings, " "), "cortados") || saved.Routes[0].Queries[0].Text != strings.Repeat("é", 1300) {
		t.Fatal("missing warning or mutated snapshot")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "diagnostics") || strings.Contains(string(raw), "customers") {
		t.Fatalf("unrelated route evidence: %s", raw)
	}
}

// Compare decoded JSON, since object key order is irrelevant on the wire.
func assertFullTextContent(t *testing.T, result *mcp.CallToolResult) {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatal("expected one full JSON text block")
	}
	content, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatal("missing text content")
	}
	var decoded any
	if err := json.Unmarshal([]byte(content.Text), &decoded); err != nil {
		t.Fatalf("content is not JSON: %v", err)
	}
	textJSON, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	structuredJSON, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if string(textJSON) != string(structuredJSON) {
		t.Fatal("text content differs from structuredContent")
	}
}

func TestTableContextAggregateTextBudget(t *testing.T) {
	saved := queryToolSnapshot(t)
	source := analysis.Source{File: "query.go", Line: 1}
	route := analysis.Route{Method: "GET", Path: "/orders", Coverage: analysis.Resolved,
		Accesses: []analysis.Access{{Schema: "public", Table: "orders", Source: source}}}
	for i := 0; i < 35; i++ {
		route.Queries = append(route.Queries, analysis.QueryEvidence{Source: source, Function: "repo.Query", Kind: "sql", Text: fmt.Sprintf("SELECT %d %s", i, strings.Repeat("é", 1300))})
	}
	saved.Routes = []analysis.Route{route}
	result, err := tableContext(saved, TableContextInput{Table: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, query := range result.Queries {
		total += len(query.Text)
		if !utf8.ValidString(query.Text) || !strings.HasSuffix(query.Text, "…") {
			t.Fatal("invalid truncation")
		}
	}
	if len(result.Queries) != maxContextQueries || total > 6_000 || !strings.Contains(strings.Join(result.Warnings, " "), "6 KB") || !strings.Contains(strings.Join(result.Warnings, " "), "limitadas a 12 de 35") {
		t.Fatalf("aggregate budget: count=%d bytes=%d warnings=%v", len(result.Queries), total, result.Warnings)
	}
}

func TestCheckQueryImpactGroupedByTable(t *testing.T) {
	saved := queryToolSnapshot(t)
	saved.Catalog.Schemas[0].Tables = append(saved.Catalog.Schemas[0].Tables, analysis.Table{Name: "customers", Columns: []analysis.Column{{Name: "id", Type: "bigint"}}})
	saved.Routes = []analysis.Route{
		{Method: "POST", Path: "/shared", Repository: "api", Coverage: analysis.Resolved, Accesses: []analysis.Access{
			{Schema: "public", Table: "orders", Columns: []analysis.ColumnUse{{Name: "status", Role: analysis.Write}, {Name: "total_cents", Role: analysis.Projection}}},
			{Schema: "public", Table: "customers", Columns: []analysis.ColumnUse{{Name: "id", Role: analysis.Projection}}},
		}},
		{Method: "POST", Path: "/shared", Repository: "api", Coverage: analysis.Resolved, Accesses: []analysis.Access{
			{Schema: "public", Table: "orders", Columns: []analysis.ColumnUse{{Name: "status", Role: analysis.Write}, {Name: "id", Role: analysis.Filter}}},
		}},
		{Method: "GET", Path: "/unrelated", Repository: "api", Coverage: analysis.Resolved, Accesses: []analysis.Access{
			{Schema: "public", Table: "orders", Columns: []analysis.ColumnUse{{Name: "total_cents", Role: analysis.Projection}}},
		}},
		{Method: "GET", Path: "/unknown", Repository: "api", Accesses: []analysis.Access{{Schema: "public", Table: "orders"}}},
	}
	result, err := checkQuery(saved, CheckQueryInput{SQL: "SELECT o.status, c.id FROM orders o JOIN customers c ON o.id = c.id WHERE o.status = $1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Impact) != 2 {
		t.Fatalf("expected two tables: %+v", result.Impact)
	}
	for _, impact := range result.Impact {
		if impact.Schema != "public" || len(impact.Routes) != 1 || impact.Routes[0].Path != "/shared" {
			t.Fatalf("routes: %+v", impact)
		}
		switch impact.Table {
		case "orders":
			if strings.Join(impact.Routes[0].Columns, ",") != "id:filter,status:write" || len(impact.UncertainRoutes) != 1 || impact.UncertainRoutes[0].Path != "/unknown" || len(impact.UncertainRoutes[0].Columns) != 0 {
				t.Fatalf("orders: %+v", impact)
			}
		case "customers":
			if strings.Join(impact.Routes[0].Columns, ",") != "id:projection" || len(impact.UncertainRoutes) != 0 {
				t.Fatalf("customers: %+v", impact)
			}
		default:
			t.Fatalf("unexpected table: %+v", impact)
		}
	}
	if len(saved.Routes[0].Accesses[0].Columns) != 2 {
		t.Fatal("snapshot mutated")
	}
}
