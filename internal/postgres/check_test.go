package postgres

import (
	"os"
	"strings"
	"testing"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func TestCheckSQLPilot(t *testing.T) {
	ddl, err := os.ReadFile("../../examples/pilot/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := ParseCatalog(ddl, "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ sql, problem, warning string }{
		{sql: "SELECT id, total_cents FROM public.orders WHERE status = $1 ORDER BY id"},
		{sql: "INSERT INTO public.orders (status, total_cents) VALUES ($1, $2) RETURNING id"},
		{sql: "UPDATE orders SET status = $1 WHERE id = $2"},
		{sql: "DELETE FROM orders WHERE id = $1"},
		{sql: "SELECT * FROM missing", problem: "Tabela public.missing inexistente"},
		{sql: "SELECT missing FROM orders", problem: "Coluna missing inexistente"},
		{sql: "UPDATE orders SET status = $1", warning: "sem WHERE"},
		{sql: "DELETE FROM orders", warning: "sem WHERE"},
		{sql: "SELECT a.id FROM orders a JOIN orders b ON a.id = b.id", warning: "sem FK"},
		{sql: "INSERT INTO orders (status) VALUES ($1)", warning: "total_cents"},
		{sql: "SELECT id FROM orders GROUP BY id", problem: "fora do subconjunto", warning: "aproximada"},
		{sql: "SELECT id FROM orders a JOIN orders b ON a.id = b.id", problem: "ambígua", warning: "sem FK"},
	}
	for _, test := range tests {
		t.Run(test.sql, func(t *testing.T) {
			check := CheckSQL(test.sql, catalog.Metadata)
			if test.problem == "" && len(check.Problems) > 0 {
				t.Fatalf("problems: %+v", check)
			}
			if test.problem != "" && !strings.Contains(strings.Join(check.Problems, " "), test.problem) {
				t.Fatalf("missing problem %q: %+v", test.problem, check)
			}
			if test.warning != "" && !strings.Contains(strings.Join(check.Warnings, " "), test.warning) {
				t.Fatalf("missing warning %q: %+v", test.warning, check)
			}
			if len(check.Tables) == 0 {
				t.Fatalf("missing table evidence: %+v", check)
			}
		})
	}
}

func TestCheckSQLCompositeFK(t *testing.T) {
	catalog, err := ParseCatalog([]byte(`CREATE TABLE parents (a int, b int, PRIMARY KEY(a,b));
CREATE TABLE children (x int, y int, FOREIGN KEY (x,y) REFERENCES parents(a,b));`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		on      string
		warning bool
	}{
		{"c.x = p.a AND c.y = p.b", false},
		{"p.a = c.x AND p.b = c.y", false},
		{"(c.x = p.a) AND (c.y = p.b)", false},
		{"c.x = p.a", true},
		{"c.x > p.a AND c.y = p.b", true},
		{"c.x = p.a OR c.y = p.b", true},
		{"NOT (c.x = p.a AND c.y = p.b)", true},
		{"c.x = p.b AND c.y = p.a", true},
	} {
		check := CheckSQL("SELECT c.x FROM children c JOIN parents p ON "+test.on, catalog.Metadata)
		if len(check.Problems) > 0 || (len(check.Warnings) > 0) != test.warning {
			t.Fatalf("%s: %+v", test.on, check)
		}
	}
	check := CheckSQL("SELECT c.x FROM children c JOIN parents p ON c.x = p.a AND c.y = p.b", catalog.Metadata)
	if len(check.Accesses) != 2 || check.Accesses[0].Columns[0] != (analysis.ColumnUse{Name: "x", Role: analysis.Projection}) {
		t.Fatalf("roles: %+v", check)
	}
}

func TestCheckSQLSelfJoinFK(t *testing.T) {
	catalog, err := ParseCatalog([]byte(`CREATE TABLE nodes (id int PRIMARY KEY, parent_id int REFERENCES nodes(id));`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		on      string
		warning bool
	}{{"a.id = b.parent_id", false}, {"a.id = a.parent_id", true}} {
		check := CheckSQL("SELECT a.id FROM nodes a JOIN nodes b ON "+test.on, catalog.Metadata)
		if len(check.Problems) > 0 || (len(check.Warnings) > 0) != test.warning {
			t.Fatalf("%s: %+v", test.on, check)
		}
	}
}

func TestCheckSQLApproximateStatement(t *testing.T) {
	catalog, err := ParseCatalog([]byte(`CREATE TABLE orders (id int);`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		sql     string
		command analysis.Statement
	}{
		{"/* comment */ UPDATE orders SET id = id + 1", analysis.Update},
		{"DELETE FROM orders USING orders o WHERE o.id = orders.id", analysis.Delete},
		{"WITH ids AS (SELECT id FROM orders) UPDATE orders SET id = $1", analysis.Update},
	} {
		check := CheckSQL(test.sql, catalog.Metadata)
		if !check.Approximate || check.Statement != test.command || len(check.Tables) == 0 {
			t.Fatalf("%s: %+v", test.sql, check)
		}
	}
}

func TestCheckSQLDefaultValues(t *testing.T) {
	catalog, err := ParseCatalog([]byte(`CREATE TABLE defaults (id int NOT NULL DEFAULT 1);`), "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	check := CheckSQL("INSERT INTO defaults DEFAULT VALUES;", catalog.Metadata)
	if len(check.Problems) > 0 || len(check.Warnings) > 0 || check.Statement != analysis.Insert {
		t.Fatalf("%+v", check)
	}
}
