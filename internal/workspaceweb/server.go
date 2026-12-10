// Package workspaceweb serves the embedded NexusVein workspace over loopback.
package workspaceweb

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/workspace"
)

//go:embed assets
var assets embed.FS

func Run(ctx context.Context, snapshot string, noOpen bool, output io.Writer) error {
	site, err := fs.Sub(assets, "assets/site")
	if err != nil {
		return err
	}
	if _, err := fs.Stat(site, "index.html"); err != nil {
		return errors.New("interface indisponível, execute o build Angular antes do build Go")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	address := listener.Addr().String()
	origin := "http://" + address
	handler := newHandler(site, snapshot)
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != address || r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != origin {
				http.Error(w, "Origem local inválida.", http.StatusForbidden)
				return
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
			handler.ServeHTTP(w, r)
		}),
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	fmt.Fprintln(output, origin)
	if !noOpen {
		if err := openBrowser(origin); err != nil {
			fmt.Fprintln(output, "Abra o endereço acima no navegador.")
		}
	}
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newHandler(site fs.FS, snapshot string) http.Handler {
	mux := http.NewServeMux()
	var lock sync.Mutex
	store := workspace.OpenStore(filepath.Join(filepath.Dir(snapshot), ".nexusvein", "analyses"))
	if err := store.ImportLegacy(snapshot); err != nil {
		fmt.Fprintln(os.Stderr, "Snapshot anterior não importado:", err)
	}
	runs := &runner{store: store, snapshot: snapshot}

	type analysisView struct {
		workspace.SavedAnalysis
		Stale bool `json:"stale"`
	}
	view := func(saved workspace.SavedAnalysis) analysisView { return analysisView{saved, saved.Stale()} }
	readDraft := func(w http.ResponseWriter, r *http.Request) (workspace.Draft, bool) {
		var draft workspace.Draft
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&draft); err != nil {
			writeError(w, http.StatusBadRequest, "Configuração da análise inválida.")
			return draft, false
		}
		return draft, true
	}
	storeError := func(w http.ResponseWriter, err error) {
		if errors.Is(err, workspace.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Análise não encontrada.")
			return
		}
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	}

	mux.HandleFunc("GET /api/mcp", func(w http.ResponseWriter, _ *http.Request) {
		executable, err := os.Executable()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Não foi possível localizar o executável.")
			return
		}
		absoluteSnapshot, err := filepath.Abs(snapshot)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Não foi possível localizar o snapshot.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"executable":  executable,
			"snapshot":    absoluteSnapshot,
			"analysesDir": filepath.Join(filepath.Dir(absoluteSnapshot), ".nexusvein", "analyses"),
		})
	})
	mux.HandleFunc("/api/mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "Use GET para ler a configuração do MCP.")
	})

	mux.HandleFunc("GET /api/analyses", func(w http.ResponseWriter, _ *http.Request) {
		list, err := store.List()
		if err != nil {
			storeError(w, err)
			return
		}
		views := make([]analysisView, 0, len(list))
		for _, saved := range list {
			views = append(views, view(saved))
		}
		writeJSON(w, http.StatusOK, views)
	})
	mux.HandleFunc("POST /api/analyses", func(w http.ResponseWriter, r *http.Request) {
		draft, ok := readDraft(w, r)
		if !ok {
			return
		}
		saved, err := store.Create(draft)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, view(saved))
	})
	mux.HandleFunc("PUT /api/analyses/{id}", func(w http.ResponseWriter, r *http.Request) {
		draft, ok := readDraft(w, r)
		if !ok {
			return
		}
		saved, err := store.Update(r.PathValue("id"), draft)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view(saved))
	})
	mux.HandleFunc("DELETE /api/analyses/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if runs.busy(id) {
			writeError(w, http.StatusConflict, "Cancele a execução antes de excluir a análise.")
			return
		}
		if err := store.Delete(id); err != nil {
			storeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/analyses/{id}/snapshot", func(w http.ResponseWriter, r *http.Request) {
		result, err := store.Snapshot(r.PathValue("id"))
		switch {
		case errors.Is(err, workspace.ErrNotFound):
			w.WriteHeader(http.StatusNoContent)
		case err != nil:
			writeError(w, http.StatusUnprocessableEntity, err.Error())
		default:
			writeJSON(w, http.StatusOK, result)
		}
	})
	mux.HandleFunc("POST /api/analyses/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		saved, err := store.Get(r.PathValue("id"))
		if err != nil {
			storeError(w, err)
			return
		}
		state, err := runs.start(saved)
		switch {
		case errors.Is(err, errBusy):
			writeError(w, http.StatusConflict, "Já há uma análise em andamento.")
		case err != nil:
			writeError(w, http.StatusUnprocessableEntity, err.Error())
		default:
			writeJSON(w, http.StatusAccepted, state)
		}
	})
	mux.HandleFunc("GET /api/run", func(w http.ResponseWriter, _ *http.Request) {
		state, ok := runs.latest()
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
	mux.HandleFunc("DELETE /api/run", func(w http.ResponseWriter, _ *http.Request) {
		if !runs.stop() {
			writeError(w, http.StatusConflict, "Nenhuma análise em andamento.")
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/inspect/ddl", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Files []string `json:"files"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "Lista de arquivos inválida.")
			return
		}
		stats, err := workspace.InspectDDL(body.Files)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, stats)
	})
	mux.HandleFunc("POST /api/inspect/repo", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "Caminho inválido.")
			return
		}
		info, err := workspace.InspectCheckout(body.Path)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, info)
	})

	// The single-snapshot endpoints remain for scripts written before saved analyses.
	mux.HandleFunc("GET /api/snapshot", func(w http.ResponseWriter, _ *http.Request) {
		result, err := analysis.ReadSnapshot(snapshot)
		switch {
		case errors.Is(err, os.ErrNotExist):
			w.WriteHeader(http.StatusNoContent)
		case err != nil:
			writeError(w, http.StatusUnprocessableEntity, err.Error())
		default:
			writeJSON(w, http.StatusOK, result)
		}
	})
	mux.HandleFunc("POST /api/analyze", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			workspace.BatchInput
			Repo string `json:"repo"`
			DDL  string `json:"ddl"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input); err != nil || input.Repo == "" && len(input.Repositories) == 0 {
			writeError(w, http.StatusBadRequest, "Informe a raiz do repositório Git.")
			return
		}
		if !lock.TryLock() {
			writeError(w, http.StatusConflict, "Já há uma análise em andamento.")
			return
		}
		defer lock.Unlock()
		var result analysis.Snapshot
		var err error
		if len(input.Repositories) > 0 {
			result, err = workspace.AnalyzeBatch(input.BatchInput)
		} else {
			result, err = workspace.Analyze(input.Repo, input.DDL)
		}
		if err == nil {
			err = workspace.SaveSnapshot(snapshot, result)
		}
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("POST /api/pick/{kind}", func(w http.ResponseWriter, r *http.Request) {
		kind := r.PathValue("kind")
		if kind != "repo" && kind != "ddl" {
			writeError(w, http.StatusBadRequest, "Tipo de entrada inválido.")
			return
		}
		path, err := pickPath(r.Context(), kind)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		paths := []string{}
		for _, line := range strings.Split(path, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				paths = append(paths, line)
			}
		}
		first := ""
		if len(paths) > 0 {
			first = paths[0]
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": first, "paths": paths})
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.Handle("/", http.FileServerFS(site))
	return mux
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
