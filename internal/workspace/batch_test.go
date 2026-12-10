package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func TestAnalyzeBatchKeepsDatabasesAndCheckoutIdentity(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required for checkout integration")
	}
	root := t.TempDir()
	firstDDL := filepath.Join(root, "first.sql")
	secondDDL := filepath.Join(root, "second.sql")
	mustWrite(t, firstDDL, "CREATE TABLE public.orders (status text);")
	mustWrite(t, secondDDL, "CREATE TABLE public.orders (state text);")
	input := BatchInput{Databases: []DatabaseInput{{ID: "loja", DDL: firstDDL}, {ID: "financeiro", DDL: secondDDL}}}
	for _, fixture := range []struct{ id, db, column string }{
		{"api", "loja", "status"}, {"checkout", "loja", "status"},
		{"billing", "financeiro", "state"}, {"support", "", "state"},
	} {
		folder := filepath.Join(root, fixture.id)
		if err := os.Mkdir(folder, 0755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(folder, "main.go"), strings.ReplaceAll(pilotSource, "$COLUMN", fixture.column))
		for _, command := range [][]string{
			{"init", "-q"}, {"add", "main.go"},
			{"-c", "user.name=NexusVein", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"},
		} {
			cmd := exec.Command("git", command...)
			cmd.Dir = folder
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", command, err, out)
			}
		}
		input.Repositories = append(input.Repositories, Checkout{ID: fixture.id, Path: folder, Database: fixture.db})
	}
	result, err := AnalyzeBatch(input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != analysis.MultiSnapshotVersion || len(result.Routes) != 4 || len(result.Databases) != 2 {
		t.Fatalf("unexpected snapshot: %+v", result)
	}
	for i, expected := range []string{"status", "status", "state", ""} {
		route, repo := result.Routes[i], result.Repositories[i]
		if route.Path != "/orders" || route.Repository != repo.ID || route.Database != repo.Database || repo.Commit == "" {
			t.Fatalf("source lost: %+v %+v", route, repo)
		}
		if expected == "" {
			if len(route.Accesses) != 0 || repo.Status != analysis.PendingDDL {
				t.Fatalf("expected pending schema: %+v", route)
			}
		} else if len(route.Accesses) != 1 || len(route.Accesses[0].Columns) != 1 || route.Accesses[0].Columns[0].Name != expected {
			t.Fatalf("incorrectly correlated database: %+v", route)
		}
	}
	mustWrite(t, secondDDL, "CREATE TABLE invalid (id")
	partial, err := AnalyzeBatch(input)
	if err != nil || partial.Databases[1].Status != analysis.Failed ||
		partial.Repositories[2].Status != analysis.Failed || len(partial.Routes[2].Accesses) != 0 ||
		partial.Repositories[0].Status != analysis.Ready {
		t.Fatalf("invalid DDL affected healthy sources or lost the outcome: %+v %v", partial, err)
	}
	input.Repositories = append(input.Repositories, Checkout{ID: "fifth", Path: input.Repositories[0].Path})
	if _, err := AnalyzeBatch(input); err == nil {
		t.Fatal("accepted the same checkout twice")
	}
}

func TestAnalyzeBatchReadsSeveralDatabasesAndFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required for checkout integration")
	}
	root := t.TempDir()
	orders, audit, billing := filepath.Join(root, "orders.sql"), filepath.Join(root, "audit.sql"), filepath.Join(root, "billing.sql")
	mustWrite(t, orders, "CREATE TABLE public.orders (status text)")
	mustWrite(t, audit, "\n\nCREATE TABLE public.audit (action text);")
	mustWrite(t, billing, "CREATE TABLE public.invoices (state text);")
	folder := filepath.Join(root, "api")
	if err := os.Mkdir(folder, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(folder, "main.go"), strings.ReplaceAll(strings.ReplaceAll(pilotSource,
		"$COLUMN FROM public.orders", "$COLUMN FROM public.invoices"), "$COLUMN", "state"))
	for _, command := range [][]string{
		{"init", "-q"}, {"add", "main.go"},
		{"-c", "user.name=NexusVein", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"},
	} {
		cmd := exec.Command("git", command...)
		cmd.Dir = folder
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", command, err, out)
		}
	}
	input := BatchInput{
		Databases: []DatabaseInput{{ID: "loja", Files: []string{orders, audit}}, {ID: "financeiro", Files: []string{billing}}},
		Repositories: []Checkout{{ID: "api", Path: folder, Databases: []string{"loja", "financeiro"}}},
	}
	var events []Event
	result, err := AnalyzeBatchContext(context.Background(), input, func(e Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	loja := result.Databases[0]
	if len(loja.Files) != 2 || loja.Catalog.FindTable(analysis.TableRef{Schema: "public", Table: "audit"}) == nil {
		t.Fatalf("files of one database were not merged: %+v", loja)
	}
	if line := loja.Catalog.FindTable(analysis.TableRef{Schema: "public", Table: "audit"}).Source; line.File != "audit.sql" || line.Line != 3 {
		t.Fatalf("source of the second file lost its own line: %+v", line)
	}
	repo, route := result.Repositories[0], result.Routes[0]
	if len(repo.DatabaseIDs()) != 2 || route.Database != "" || len(route.Accesses) != 1 ||
		route.Accesses[0].Database != "financeiro" || route.Coverage != analysis.Resolved {
		t.Fatalf("access not attributed to its database: %+v %+v", repo, route)
	}
	last := events[len(events)-1]
	if last.Job != 2 || last.State != JobDone {
		t.Fatalf("progress did not finish the repository job: %+v", events)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := AnalyzeBatchContext(ctx, input, nil); err != ErrCancelled {
		t.Fatalf("cancelled run returned %v", err)
	}
}

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

const pilotSource = `package fixture
import "database/sql"
import "net/http"
func Register(db *sql.DB) {
	http.HandleFunc("GET /orders", func(w http.ResponseWriter, r *http.Request) {
		row := db.QueryRowContext(r.Context(), "SELECT $COLUMN FROM public.orders")
		var column string
		_ = row.Scan(&column)
	})
}
`
