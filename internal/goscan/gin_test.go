package goscan

import (
	"strings"
	"testing"
)

func TestDiscoverGinGorm(t *testing.T) {
	result, err := Discover("testdata/gingorm")
	if err != nil {
		t.Fatal(err)
	}
	if result.Unsupported != "" || len(result.Diagnostics) != 0 {
		t.Fatalf("unexpected global findings: %q %+v", result.Unsupported, result.Diagnostics)
	}
	var got []string
	routes := map[string]Route{}
	for _, route := range result.Routes {
		key := route.Method + " " + route.Path
		got = append(got, key)
		routes[key] = route
	}
	want := []string{
		"GET /api/v1/exports/:id",
		"GET /api/v1/orders",
		"POST /api/v1/orders",
		"GET /api/v1/orders/:id",
		"PUT /api/v1/orders/:id/status",
		"GET /api/v1/orders/paid",
		"GET /api/v1/orders/report",
		"GET /api/v1/orders/search",
		"GET /api/v1/products",
		"GET /{cfg.HealthPath}",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("routes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The service and the repository share a method set; constructors pick
	// the implementation and the mocks folder never counts.
	list := routes["GET /api/v1/orders"]
	if len(list.Diagnostics) != 0 || len(list.Queries) != 1 {
		t.Fatalf("list route: %+v", list)
	}
	orm := list.Queries[0].ORM
	if orm == nil || orm.Table != "public.orders" || len(orm.Fragments) != 2 ||
		orm.Fragments[0].Text != "status = $1" || orm.Fragments[1].Text != "created_at DESC" {
		t.Fatalf("list query: %+v", orm)
	}
	if strings.Join(orm.Optional, ",") != "id,status,total,customer,created_at,summary" {
		t.Fatalf("list optional columns: %v", orm.Optional)
	}

	create := routes["POST /api/v1/orders"]
	if len(create.Queries) != 2 || create.Queries[0].ORM.Table != "public.orders" || create.Queries[1].ORM.Table != "order_items" {
		t.Fatalf("transaction inserts: %+v", create.Queries)
	}
	for _, column := range create.Queries[0].ORM.Columns {
		if column.Name == "summary" {
			t.Fatal("read-only field written by Create")
		}
	}

	get := routes["GET /api/v1/orders/:id"]
	if len(get.Queries) != 2 || get.Queries[1].ORM.Table != "order_items i" {
		t.Fatalf("helper chain: %+v", get.Queries)
	}

	paid := routes["GET /api/v1/orders/paid"]
	if len(paid.Queries) != 1 || !paid.Queries[0].Static || !strings.HasPrefix(paid.Queries[0].Text, "SELECT o.id") {
		t.Fatalf("raw constant: %+v", paid.Queries)
	}

	report := routes["GET /api/v1/orders/report"]
	if len(report.Queries) != 1 || len(report.Diagnostics) != 1 ||
		!strings.Contains(report.Diagnostics[0].Message, "built at runtime") {
		t.Fatalf("runtime SQL: %+v", report)
	}
	fragment := report.Queries[0].ORM.Fragments[0].Text
	for _, piece := range []string{"FROM public.orders o", "o.total >= $1", "ORDER BY o.created_at"} {
		if !strings.Contains(fragment, piece) {
			t.Errorf("runtime SQL misses %q: %s", piece, fragment)
		}
	}

	// A builder returning (sql, args), Sprintf with quoted and %d arguments
	// and an ORDER BY helper with alternative returns.
	search := routes["GET /api/v1/orders/search"]
	if len(search.Queries) != 1 {
		t.Fatalf("builder SQL: %+v", search)
	}
	text := search.Queries[0].Text
	for _, piece := range []string{"SELECT * FROM (SELECT o.id", ") AS report WHERE 1=1", "report.customer = '?'", "report.total > $1", "ORDER BY report.id"} {
		if !strings.Contains(text, piece) {
			t.Errorf("builder SQL misses %q: %s", piece, text)
		}
	}
	if strings.Count(text, "ORDER BY") != 1 || strings.Count(text, "'")%2 != 0 {
		t.Errorf("builder SQL glues branches or leaves a quote open: %s", text)
	}
	for _, diagnostic := range search.Diagnostics {
		if strings.Contains(diagnostic.Message, "Could not read") {
			t.Errorf("builder SQL unreadable: %s", diagnostic.Message)
		}
	}

	products := routes["GET /api/v1/products"]
	const paidSQL = "SELECT o.id, o.total, o.customer FROM public.orders o WHERE o.status = 'paid'"
	for _, tc := range []struct {
		name     string
		query    Query
		function string
		text     string
		static   bool
	}{
		{"variable", list.Queries[0], "List", `Model(&entities.Order{}).Where("status = ?", status).Order("created_at DESC").Find(&orders)`, true},
		{"first", get.Queries[0], "Get", `Select("id", "status", "total").First(&order, "id = ?", id)`, true},
		{"helper", get.Queries[1], "Get", `Table("order_items i").Where("i.order_id = ?", orderID).Order("i.sku").Find(&order.Items)`, true},
		{"raw constant", paid.Queries[0], "Paid", paidSQL, true},
		{"raw runtime", report.Queries[0], "Report", paidSQL + "\n AND o.total >= $1\n ORDER BY o.created_at", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.query.Function != "repositories.(*orderRepository)."+tc.function ||
				tc.query.Text != tc.text || tc.query.Static != tc.static {
				t.Fatalf("query evidence: %+v, want function %s, text %q, static %v", tc.query, tc.function, tc.text, tc.static)
			}
		})
	}
	for _, query := range create.Queries {
		if query.Function != "repositories.(*orderRepository).Create" {
			t.Errorf("transaction query function: %q", query.Function)
		}
	}

	if len(products.Diagnostics) != 1 || !strings.Contains(products.Diagnostics[0].Message, "cachedProducts, example.com/shop/internal/repositories.sqlProducts") {
		t.Fatalf("ambiguous implementation: %+v", products.Diagnostics)
	}

	health := routes["GET /{cfg.HealthPath}"]
	if len(health.Diagnostics) != 1 || !strings.Contains(health.Diagnostics[0].Message, "Gin route path cfg.HealthPath") {
		t.Fatalf("unresolved path: %+v", health.Diagnostics)
	}
}
