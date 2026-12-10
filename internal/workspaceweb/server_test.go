package workspaceweb

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func call(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&reader).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, path, &reader))
	return recorder
}

func TestMCPConfiguration(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range []string{
		filepath.Join(t.TempDir(), "pasta com espaços", "snapshot.json"),
		filepath.Join("pasta com espaços", "snapshot.json"),
	} {
		t.Run(snapshot, func(t *testing.T) {
			handler := newHandler(fstest.MapFS{"index.html": {Data: []byte("ok")}}, snapshot)
			response := call(t, handler, "GET", "/api/mcp", nil)
			if response.Code != http.StatusOK {
				t.Fatalf("GET /api/mcp: %d: %s", response.Code, response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Type") != "application/json; charset=utf-8" {
				t.Fatalf("unexpected headers: %v", response.Header())
			}
			var config map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &config); err != nil {
				t.Fatal(err)
			}
			absolute, err := filepath.Abs(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if len(config) != 3 || config["executable"] != executable || config["snapshot"] != absolute || config["analysesDir"] != filepath.Join(filepath.Dir(absolute), ".nexusvein", "analyses") {
				t.Fatalf("unexpected configuration: %v", config)
			}
			for _, method := range []string{"POST", "PUT", "DELETE"} {
				if response := call(t, handler, method, "/api/mcp", nil); response.Code != http.StatusMethodNotAllowed {
					t.Fatalf("%s /api/mcp: %d", method, response.Code)
				}
			}
		})
	}
}

func TestSavedAnalysisRunsInBackground(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required for checkout integration")
	}
	root := t.TempDir()
	ddl := filepath.Join(root, "schema.sql")
	if err := os.WriteFile(ddl, []byte("CREATE TABLE public.orders (status text);"), 0600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "api")
	if err := os.Mkdir(repo, 0755); err != nil {
		t.Fatal(err)
	}
	source := "package api\nimport \"database/sql\"\nimport \"net/http\"\nfunc Register(db *sql.DB) {\n" +
		"\thttp.HandleFunc(\"GET /orders\", func(w http.ResponseWriter, r *http.Request) {\n" +
		"\t\t_, _ = db.QueryContext(r.Context(), \"SELECT status FROM public.orders\")\n\t})\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{
		{"init", "-q"}, {"add", "main.go"},
		{"-c", "user.name=NexusVein", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"},
	} {
		cmd := exec.Command("git", command...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", command, err, out)
		}
	}
	snapshot := filepath.Join(root, "nexusvein.json")
	handler := newHandler(fstest.MapFS{"index.html": {Data: []byte("ok")}}, snapshot)

	draft := map[string]any{"name": "Loja", "description": "", "databases": []map[string]any{{"key": "d1", "id": "loja", "files": []string{ddl}}},
		"repositories": []map[string]any{{"key": "r1", "id": "api", "path": "", "databases": []string{"d1"}}}}
	created := call(t, handler, "POST", "/api/analyses", draft)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	var saved struct{ ID string }
	_ = json.Unmarshal(created.Body.Bytes(), &saved)
	if blocked := call(t, handler, "POST", "/api/analyses/"+saved.ID+"/run", nil); blocked.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ran a draft without checkout path: %d", blocked.Code)
	}
	draft["repositories"] = []map[string]any{{"key": "r1", "id": "api", "path": repo, "databases": []string{"d1"}}}
	if updated := call(t, handler, "PUT", "/api/analyses/"+saved.ID, draft); updated.Code != http.StatusOK {
		t.Fatalf("update: %d %s", updated.Code, updated.Body)
	}
	if started := call(t, handler, "POST", "/api/analyses/"+saved.ID+"/run", nil); started.Code != http.StatusAccepted {
		t.Fatalf("run: %d %s", started.Code, started.Body)
	}
	var state runState
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		_ = json.Unmarshal(call(t, handler, "GET", "/api/run", nil).Body.Bytes(), &state)
		if state.State != runRunning {
			break
		}
	}
	if state.State != runDone || len(state.Jobs) != 2 || state.Jobs[1].State != "ok" {
		t.Fatalf("run did not finish: %+v", state)
	}
	if result := call(t, handler, "GET", "/api/analyses/"+saved.ID+"/snapshot", nil); result.Code != http.StatusOK {
		t.Fatalf("snapshot: %d", result.Code)
	}
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("latest result not written for MCP and export: %v", err)
	}
	var list []struct {
		Stale   bool
		LastRun *struct {
			Summary struct{ Routes, Resolved int }
		} `json:"last_run"`
	}
	_ = json.Unmarshal(call(t, handler, "GET", "/api/analyses", nil).Body.Bytes(), &list)
	if len(list) != 1 || list[0].Stale || list[0].LastRun == nil || list[0].LastRun.Summary.Resolved != 1 {
		t.Fatalf("summary missing: %+v", list)
	}
	draft["databases"] = []map[string]any{{"key": "d1", "id": "loja", "files": []string{ddl, ddl + ".extra"}}}
	call(t, handler, "PUT", "/api/analyses/"+saved.ID, draft)
	_ = json.Unmarshal(call(t, handler, "GET", "/api/analyses", nil).Body.Bytes(), &list)
	if !list[0].Stale {
		t.Fatal("changing inputs did not mark the result stale")
	}
	if missing := call(t, handler, "GET", "/api/analyses/../x/snapshot", nil); missing.Code == http.StatusOK {
		t.Fatal("served a path outside the store")
	}

	if deleted := call(t, handler, "DELETE", "/api/analyses/"+saved.ID, nil); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body)
	}
	if again := call(t, handler, "DELETE", "/api/analyses/"+saved.ID, nil); again.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d", again.Code)
	}
	if result := call(t, handler, "GET", "/api/analyses/"+saved.ID+"/snapshot", nil); result.Code != http.StatusNoContent {
		t.Fatalf("result survived the delete: %d", result.Code)
	}
	// The run also wrote the main snapshot; reopening must not import it back.
	reopened := newHandler(fstest.MapFS{"index.html": {Data: []byte("ok")}}, snapshot)
	if body := call(t, reopened, "GET", "/api/analyses", nil).Body.String(); strings.TrimSpace(body) != "[]" {
		t.Fatalf("deleted analyses came back: %s", body)
	}
}
