package postgres

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
)

func TestCorrelatePilot(t *testing.T) {
	discovery, err := goscan.Discover("../../examples/pilot")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile("../../examples/pilot/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Correlate(discovery, "fixture-commit", ddl)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.DDLSHA256) != 64 || snapshot.Commit != "fixture-commit" ||
		snapshot.Version != analysis.SnapshotVersion || len(snapshot.Routes) != 4 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	type expected struct {
		coverage analysis.Coverage
		columns  []analysis.ColumnUse
	}
	expectedRoutes := map[string]expected{
		"GET /healthz": {analysis.Resolved, nil},
		"GET /orders": {analysis.Resolved, []analysis.ColumnUse{
			{Name: "id", Role: analysis.Projection}, {Name: "total_cents", Role: analysis.Projection},
			{Name: "status", Role: analysis.Filter}, {Name: "id", Role: analysis.Sort},
		}},
		"POST /orders": {analysis.Resolved, []analysis.ColumnUse{
			{Name: "status", Role: analysis.Write}, {Name: "total_cents", Role: analysis.Write},
			{Name: "id", Role: analysis.Projection},
		}},
		"GET /orders/search": {analysis.Partial, []analysis.ColumnUse{}},
	}
	for _, route := range snapshot.Routes {
		want, ok := expectedRoutes[route.Method+" "+route.Path]
		if !ok || route.Coverage != want.coverage {
			t.Fatalf("unexpected coverage: %+v", route)
		}
		if want.columns == nil {
			if len(route.Accesses) != 0 {
				t.Fatalf("health route accesses: %+v", route)
			}
			continue
		}
		if len(route.Accesses) != 1 || route.Accesses[0].Schema != "public" ||
			route.Accesses[0].Table != "orders" || !reflect.DeepEqual(route.Accesses[0].Columns, want.columns) {
			t.Fatalf("unexpected accesses: %+v", route)
		}
	}
}

func TestCorrelateAliasesAndUpdate(t *testing.T) {
	const ddl = "CREATE TABLE public.orders (id bigint, status text, customer_id bigint); CREATE TABLE public.customers (id bigint, name text);"
	discovery := goscan.Result{Routes: []goscan.Route{{Queries: []goscan.Query{
		{Static: true, Text: "SELECT c.name FROM orders AS o JOIN customers c ON o.customer_id = c.id WHERE o.status = $1"},
		{Static: true, Text: "UPDATE orders o SET status = $1 WHERE o.id = $2 RETURNING id"},
	}}}}
	snapshot, err := Correlate(discovery, "fixture", []byte(ddl))
	if err != nil {
		t.Fatal(err)
	}
	route := snapshot.Routes[0]
	if route.Coverage != analysis.Resolved || len(route.Accesses) != 3 {
		t.Fatalf("unexpected route: %+v", route)
	}
	want := [][]analysis.ColumnUse{
		{{Name: "customer_id", Role: analysis.Join}, {Name: "status", Role: analysis.Filter}},
		{{Name: "name", Role: analysis.Projection}, {Name: "id", Role: analysis.Join}},
		{{Name: "status", Role: analysis.Write}, {Name: "id", Role: analysis.Filter}, {Name: "id", Role: analysis.Projection}},
	}
	for i, access := range route.Accesses {
		if !reflect.DeepEqual(access.Columns, want[i]) {
			t.Errorf("access %d: %+v, want %+v", i, access.Columns, want[i])
		}
	}
}

func TestCorrelateReportsMissingAndAmbiguousEvidence(t *testing.T) {
	const ddl = "CREATE TABLE a (id bigint); CREATE TABLE b (id bigint);"
	discovery := goscan.Result{Routes: []goscan.Route{{Queries: []goscan.Query{
		{Static: true, Text: "SELECT id FROM a JOIN b ON a.id = b.id WHERE a.status = $1"},
	}}}}
	snapshot, err := Correlate(discovery, "fixture", []byte(ddl))
	if err != nil {
		t.Fatal(err)
	}
	route := snapshot.Routes[0]
	if route.Coverage != analysis.Partial || len(route.Diagnostics) != 2 ||
		!strings.Contains(route.Diagnostics[0].Message, "ambiguous") ||
		!strings.Contains(route.Diagnostics[1].Message, "a.status") {
		t.Fatalf("unexpected diagnostics: %+v", route)
	}
	snapshot, err = Correlate(discovery, "fixture", nil)
	if err != nil || len(snapshot.Diagnostics) != 1 || snapshot.Routes[0].Coverage != analysis.Unresolved {
		t.Fatalf("missing DDL: %+v, %v", snapshot, err)
	}
	_, err = Correlate(discovery, "fixture", []byte("CREATE TABLE a (id"))
	if err == nil || !strings.Contains(err.Error(), "read PostgreSQL DDL") {
		t.Fatalf("invalid DDL: %v", err)
	}
}

func TestCorrelateGinGorm(t *testing.T) {
	const ddl = `CREATE TABLE public.orders (id bigint, status text, total numeric, customer text, created_at timestamp, summary text);
CREATE TABLE public.order_items (id bigint, order_id bigint, sku text, qty int);`
	discovery, err := goscan.Discover("../goscan/testdata/gingorm")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Correlate(discovery, "fixture", []byte(ddl))
	if err != nil {
		t.Fatal(err)
	}
	describe := func(route analysis.Route) string {
		var parts []string
		for _, access := range route.Accesses {
			var columns []string
			for _, column := range access.Columns {
				columns = append(columns, column.Name+":"+string(column.Role))
			}
			parts = append(parts, string(access.Statement)+" "+access.Table+" "+strings.Join(columns, ","))
		}
		return string(route.Coverage) + " | " + strings.Join(parts, " | ")
	}
	want := map[string]string{
		"GET /api/v1/orders": "resolved | select orders status:filter,created_at:sort,id:projection,status:projection,total:projection,customer:projection,created_at:projection,summary:projection",
		"POST /api/v1/orders": "resolved | insert orders id:write,status:write,total:write,customer:write,created_at:write" +
			" | insert order_items id:write,order_id:write,sku:write,qty:write",
		"GET /api/v1/orders/:id": "resolved | select orders id:filter,id:projection,status:projection,total:projection" +
			" | select order_items order_id:filter,sku:sort,id:projection,order_id:projection,sku:projection,qty:projection",
		"PUT /api/v1/orders/:id/status": "resolved | update orders id:filter,status:write",
		"GET /api/v1/orders/paid":       "resolved | select orders id:projection,total:projection,customer:projection,status:filter",
		"GET /api/v1/orders/report": "partial | select orders id:projection,total:projection,customer:projection,status:filter," +
			"total:filter,created_at:sort",
		// Filters on the derived table's alias are not traced back yet.
		"GET /api/v1/orders/search": "partial | select orders id:projection,total:projection,customer:projection,status:filter",
		"GET /api/v1/exports/:id":   "resolved | ",
		"GET /api/v1/products":      "unresolved | ",
		"GET /{cfg.HealthPath}":     "unresolved | ",
	}
	if len(snapshot.Routes) != len(want) {
		t.Fatalf("routes: %d, want %d", len(snapshot.Routes), len(want))
	}
	for _, route := range snapshot.Routes {
		key := route.Method + " " + route.Path
		for _, query := range route.Queries {
			if query.Kind != "gorm" || query.Statement == "" ||
				!strings.HasPrefix(query.Function, "repositories.(*orderRepository).") || query.Text == "" {
				t.Errorf("%s query evidence: %+v", key, query)
			}
		}
		if key == "GET /api/v1/orders" && (len(route.Queries) != 1 ||
			route.Queries[0].Statement != analysis.Select || route.Queries[0].Function != "repositories.(*orderRepository).List") {
			t.Errorf("list evidence: %+v", route.Queries)
		}
		if got := describe(route); got != want[key] {
			t.Errorf("%s:\n got %s\nwant %s", key, got, want[key])
		}
	}
}

func TestCorrelateQueryEvidence(t *testing.T) {
	const ddl = "CREATE TABLE orders (id bigint);"
	source := analysis.Source{File: "repository.go", Line: 12}
	longSQL := "SELECT id FROM orders -- " + strings.Repeat("á", 4000)
	discovery := goscan.Result{Routes: []goscan.Route{{Method: "GET", Path: "/orders", Queries: []goscan.Query{
		{Source: source, Function: "repository.List", Text: "SELECT id FROM orders", Static: true},
		{Source: source, Function: "repository.Broken", Text: "DELETE broken", Static: true},
		{Source: source, Function: "repository.Long", Text: longSQL, Static: true},
		{Source: source, Function: "repository.Update", Text: "chain evidence", ORM: &goscan.ORMQuery{
			Lenient: true, Statement: analysis.Update, Table: "orders",
		}},
	}}}}
	for _, schema := range [][]byte{[]byte(ddl), nil} {
		snapshot, err := Correlate(discovery, "fixture", schema)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		var decoded analysis.Snapshot
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		queries := decoded.Routes[0].Queries
		want := []analysis.QueryEvidence{
			{Source: source, Function: "repository.List", Kind: "sql", Statement: analysis.Select, Text: "SELECT id FROM orders", Static: true},
			{Source: source, Function: "repository.Broken", Kind: "sql", Statement: analysis.Delete, Text: "DELETE broken", Static: true},
			{Source: source, Function: "repository.Long", Kind: "sql", Statement: analysis.Select, Text: string([]rune(longSQL)[:3999]) + "…", Static: true},
			{Source: source, Function: "repository.Update", Kind: "gorm", Statement: analysis.Update, Text: "chain evidence", Static: false},
		}
		if !reflect.DeepEqual(queries, want) {
			t.Fatalf("query evidence with DDL=%v: %+v, want %+v", schema != nil, queries, want)
		}
		if utf8.RuneCountInString(queries[2].Text) != 4000 || !utf8.ValidString(queries[2].Text) {
			t.Fatal("query evidence truncation must preserve Unicode and include the ellipsis in the limit")
		}
	}
}
