package postgres

import (
	"reflect"
	"strings"
	"testing"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func TestCatalogSchemasColumnsAndRelations(t *testing.T) {
	ddl := `CREATE SCHEMA empty;
CREATE TABLE crm.customers (tenant bigint, id bigint, name text, PRIMARY KEY (tenant,id));
CREATE TABLE sales.orders (
  id bigint GENERATED ALWAYS AS IDENTITY,
  tenant bigint NOT NULL,
  customer_id bigint,
  total numeric(10, 2) DEFAULT 0,
  status text DEFAULT 'new' NOT NULL,
  UNIQUE (tenant,id)
);
CREATE TABLE audit.orders (key text PRIMARY KEY, flag boolean DEFAULT true);
CREATE TABLE audit.events (order_id bigint REFERENCES sales.orders(id));
ALTER TABLE ONLY sales.orders ADD CONSTRAINT orders_customer FOREIGN KEY (tenant, customer_id) REFERENCES crm.customers ON DELETE CASCADE;
ALTER TABLE audit.events ADD CONSTRAINT missing_fk FOREIGN KEY (order_id) REFERENCES missing.target(id);`
	catalog, err := ParseCatalog([]byte(ddl), "nested/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	meta := catalog.Metadata
	if len(meta.Schemas) != 4 || meta.Schemas[0].Name != "audit" || len(meta.Schemas[0].Tables) != 2 ||
		meta.Schemas[2].Name != "empty" || len(meta.Schemas[2].Tables) != 0 {
		t.Fatalf("schemas: %+v", meta.Schemas)
	}
	table := meta.Schemas[3].Tables[0]
	if table.Name != "orders" || len(table.Columns) != 5 || table.Columns[0].Nullable || table.Columns[1].Nullable ||
		table.Columns[3].Type != "numeric(10, 2)" || table.Columns[3].Default != "0" ||
		table.Columns[4].Default != "'new'" || table.Columns[4].Nullable ||
		len(table.Keys) != 1 || table.Keys[0].Kind != "unique" {
		t.Fatalf("columns or keys are missing: %+v", table)
	}
	if len(meta.ForeignKeys) != 3 || !meta.ForeignKeys[0].Resolved || !meta.ForeignKeys[1].Resolved ||
		!reflect.DeepEqual(meta.ForeignKeys[1].FromFields, []string{"tenant", "customer_id"}) ||
		!reflect.DeepEqual(meta.ForeignKeys[1].ToFields, []string{"tenant", "id"}) ||
		meta.ForeignKeys[1].To.Schema != "crm" || meta.ForeignKeys[1].Source.File != "schema.sql" ||
		meta.ForeignKeys[1].Source.Line != 13 || meta.ForeignKeys[2].Resolved {
		t.Fatalf("foreign keys: %+v", meta.ForeignKeys)
	}
	if len(meta.Diagnostics) != 1 || !strings.Contains(meta.Diagnostics[0].Message, "missing.target") {
		t.Fatalf("diagnostics: %+v", meta.Diagnostics)
	}
}

func TestTextDDLWithDollarBodiesAndPartitions(t *testing.T) {
	ddl := "\ufeffCREATE FUNCTION ignored() RETURNS void LANGUAGE plpgsql AS $body$ BEGIN PERFORM ';'; END; $body$;\n" +
		"CREATE TABLE public.child PARTITION OF public.parent FOR VALUES FROM (1) TO (2);\n" +
		"CREATE TABLE public.parent (id bigint, payload text DEFAULT $$value; text$$, PRIMARY KEY (id)) PARTITION BY RANGE (id);\n" +
		"CREATE TABLE public.leaf PARTITION OF public.child DEFAULT;\n" +
		"CREATE TABLE public.orphan PARTITION OF absent DEFAULT;"
	result, err := ParseCatalog([]byte(ddl), "db.txt")
	if err != nil {
		t.Fatal(err)
	}
	child := result.Metadata.FindTable(analysis.TableRef{Schema: "public", Table: "child"})
	leaf := result.Metadata.FindTable(analysis.TableRef{Schema: "public", Table: "leaf"})
	if child == nil || child.PartitionOf == nil || child.PartitionOf.Table != "parent" || child.Source.Line != 2 ||
		len(child.Columns) != 2 || child.Columns[0].Nullable || child.Columns[1].Default != "$$value; text$$" ||
		child.Columns[0].Source.Line != 3 || leaf == nil || len(leaf.Columns) != 2 {
		t.Fatalf("partition columns not inherited from the parent: child=%+v leaf=%+v", child, leaf)
	}
	if len(result.Metadata.Diagnostics) == 0 ||
		!strings.Contains(result.Metadata.Diagnostics[len(result.Metadata.Diagnostics)-1].Message, "não resolvida") {
		t.Fatalf("missing parent diagnostic: %+v", result.Metadata.Diagnostics)
	}
	if _, err := ParseCatalog([]byte("CREATE FUNCTION x() AS $tag$ broken;"), "db.txt"); err == nil {
		t.Fatal("unterminated dollar body accepted")
	}
}

func TestCatalogNeutralStatementsAreNotGaps(t *testing.T) {
	ddl := "CREATE TABLE public.orders (id bigint);\n" +
		"CREATE INDEX orders_id ON public.orders USING btree (id);\n" +
		"CREATE UNIQUE INDEX orders_uid ON public.orders (id);\n" +
		"CREATE SEQUENCE public.orders_seq INCREMENT BY 1 START 1;\n" +
		"CREATE OR REPLACE FUNCTION public.f() RETURNS void LANGUAGE sql AS $$ SELECT 1 $$;\n" +
		"CREATE OR REPLACE PROCEDURE public.p() LANGUAGE sql AS $$ SELECT 1 $$;\n" +
		"GRANT SELECT ON public.orders TO reader;\n" +
		"CREATE OR REPLACE VIEW public.open_orders AS SELECT id FROM public.orders;\n" +
		"CREATE MATERIALIZED VIEW public.totals AS SELECT count(*) FROM public.orders;"
	result, err := ParseCatalog([]byte(ddl), "db.txt")
	if err != nil {
		t.Fatal(err)
	}
	diagnostics := result.Metadata.Diagnostics
	if len(diagnostics) != 2 || diagnostics[0].Source.Line != 8 || diagnostics[1].Source.Line != 9 ||
		!strings.Contains(diagnostics[0].Message, "View") {
		t.Fatalf("only the views should be gaps: %+v", diagnostics)
	}
}
