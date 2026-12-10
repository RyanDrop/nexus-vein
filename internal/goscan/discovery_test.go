package goscan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverPilot(t *testing.T) {
	result, err := Discover("../../examples/pilot")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Diagnostics) != 0 || len(result.Routes) != 4 {
		t.Fatalf("unexpected discovery: %+v", result)
	}
	expected := map[string]struct {
		prefix string
		static bool
	}{
		"GET /healthz":       {},
		"GET /orders":        {"SELECT id, total_cents FROM public.orders WHERE status", true},
		"POST /orders":       {"INSERT INTO public.orders (status, total_cents)", true},
		"GET /orders/search": {"SELECT id FROM public.orders WHERE ", false},
	}
	for _, route := range result.Routes {
		key := route.Method + " " + route.Path
		want, ok := expected[key]
		if !ok || route.Source.File != "main.go" || route.Source.Line < 1 {
			t.Fatalf("unexpected route: %+v", route)
		}
		delete(expected, key)
		if want.prefix == "" {
			if len(route.Queries) != 0 || len(route.Diagnostics) != 0 {
				t.Fatalf("%s should resolve without database access: %+v", key, route)
			}
			continue
		}
		if len(route.Queries) != 1 || route.Queries[0].Static != want.static ||
			!strings.HasPrefix(route.Queries[0].Text, want.prefix) || route.Queries[0].Source.Line < 1 {
			t.Fatalf("%s unexpected queries: %+v", key, route)
		}
		if (len(route.Diagnostics) == 0) != want.static {
			t.Fatalf("%s unexpected diagnostics: %+v", key, route.Diagnostics)
		}
		if key == "GET /orders" && (route.Queries[0].Function != "pilot.(ordersAPI).findByStatus" ||
			route.Queries[0].Text != "SELECT id, total_cents FROM public.orders WHERE status = $1 ORDER BY id") {
			t.Fatalf("database/sql evidence: %+v", route.Queries[0])
		}
	}
	if len(expected) != 0 {
		t.Fatalf("routes omitted: %+v", expected)
	}
}

func TestDiscoverUnresolvedRegistrations(t *testing.T) {
	root := t.TempDir()
	source := `package demo
import web "net/http"

func Register(mux *web.ServeMux, path string, handler web.HandlerFunc) {
	mux.HandleFunc("GET /unknown", handler)
	mux.HandleFunc(path, handler)
}
`
	if err := os.WriteFile(filepath.Join(root, "demo.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Routes) != 1 || result.Routes[0].Path != "/unknown" ||
		len(result.Routes[0].Diagnostics) != 1 || len(result.Diagnostics) != 1 {
		t.Fatalf("both unknown handler and dynamic pattern should be reported: %+v", result)
	}
}

func TestDiscoverNamesUnsupportedRouter(t *testing.T) {
	root := t.TempDir()
	source := "package api\n\nimport (\n\t\"fmt\"\n\t\"github.com/labstack/echo/v4\"\n)\n\nfunc Register(r *echo.Group) { fmt.Println(r) }\n"
	if err := os.MkdirAll(filepath.Join(root, "routes"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "routes", "api.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if result.Unsupported != "Echo" || len(result.Diagnostics) != 1 ||
		result.Diagnostics[0].Source.File != "routes/api.go" || result.Diagnostics[0].Source.Line != 5 ||
		!strings.Contains(result.Diagnostics[0].Message, "does not support yet") {
		t.Fatalf("unsupported router not reported: %+v", result)
	}
	pilot, err := Discover("../../examples/pilot")
	if err != nil || pilot.Unsupported != "" {
		t.Fatalf("net/http checkout flagged: %+v %v", pilot.Unsupported, err)
	}
}
