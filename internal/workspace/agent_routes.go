package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type routeManifest struct {
	Commit string       `json:"commit"`
	Routes []agentRoute `json:"routes"`
}

type agentRoute struct {
	Method   string              `json:"method"`
	Path     string              `json:"path"`
	Summary  string              `json:"summary,omitempty"`
	Source   analysis.Source     `json:"source"`
	Handler  *analysis.Source    `json:"handler,omitempty"`
	Accesses []analysis.Access   `json:"accesses,omitempty"`
	Steps    []analysis.CodeStep `json:"steps,omitempty"`
}

const agentOrigin = "agent"

// ImportRoutes validates agent evidence against the checkout and its assigned DDL.
// The caller publishes the snapshot only after all entries pass validation.
func ImportRoutes(saved analysis.Snapshot, repository, checkout, manifestPath string) (analysis.Snapshot, error) {
	input, err := readRouteManifest(manifestPath)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	target, catalog, err := importTarget(saved, repository)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	head, dirty, err := repositoryVersion(checkout)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	if input.Commit == "" || head != input.Commit || head != target.Commit || dirty != target.WorkingTreeDirty {
		return analysis.Snapshot{}, fmt.Errorf("o checkout, o snapshot e o manifesto precisam corresponder ao mesmo commit e estado de trabalho")
	}
	root, err := filepath.Abs(checkout)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	evidence := evidenceChecker{root: root, lines: make(map[string]int)}
	var routes []analysis.Route
	seen := make(map[routeRegistration]bool)
	for _, candidate := range saved.Routes {
		if candidate.Repository == target.ID && candidate.Origin == agentOrigin {
			continue
		}
		routes = append(routes, candidate)
		if candidate.Repository == target.ID {
			seen[registration(candidate)] = true
		}
	}
	imported := make(map[routeRegistration]bool)
	for i, item := range input.Routes {
		route, err := qualifyRoute(item, target, catalog, &evidence)
		if err != nil {
			return analysis.Snapshot{}, fmt.Errorf("rota %d (%s %s): %w", i+1, item.Method, item.Path, err)
		}
		key := registration(route)
		if imported[key] {
			return analysis.Snapshot{}, fmt.Errorf("registro duplicado no manifesto: %s %s", item.Method, item.Path)
		}
		imported[key] = true
		if !seen[key] {
			routes = append(routes, route)
		}
	}
	saved.Routes = routes
	return saved, nil
}

func readRouteManifest(path string) (routeManifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return routeManifest{}, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var result routeManifest
	if err := decoder.Decode(&result); err != nil {
		return result, fmt.Errorf("ler manifesto de rotas: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return result, fmt.Errorf("dados extras no manifesto de rotas")
	}
	if len(result.Routes) == 0 {
		return result, fmt.Errorf("o manifesto precisa conter ao menos uma rota")
	}
	return result, nil
}

func importTarget(saved analysis.Snapshot, id string) (analysis.Repository, *analysis.Catalog, error) {
	if saved.Version == analysis.SnapshotVersion && id == "" {
		return analysis.Repository{Commit: saved.Commit, WorkingTreeDirty: saved.WorkingTreeDirty}, saved.Catalog, nil
	}
	if id == "" && len(saved.Repositories) == 1 {
		id = saved.Repositories[0].ID
	}
	for _, repo := range saved.Repositories {
		if repo.ID != id {
			continue
		}
		ids := repo.DatabaseIDs()
		if len(ids) > 1 {
			return analysis.Repository{}, nil, fmt.Errorf("o repositório %q está ligado a mais de um banco; a importação de rotas aceita um banco por repositório", id)
		}
		for _, db := range saved.Databases {
			if len(ids) == 1 && db.ID == ids[0] {
				repo.Database = ids[0]
				return repo, db.Catalog, nil
			}
		}
		return repo, nil, nil
	}
	return analysis.Repository{}, nil, fmt.Errorf("repositório %q não encontrado; selecione o ID do repositório do snapshot", id)
}

func qualifyRoute(item agentRoute, repo analysis.Repository, catalog *analysis.Catalog, evidence *evidenceChecker) (analysis.Route, error) {
	switch item.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE", "*":
	default:
		return analysis.Route{}, fmt.Errorf("método HTTP inválido")
	}
	if !strings.HasPrefix(item.Path, "/") || strings.ContainsAny(item.Path, "\t\r\n ") {
		return analysis.Route{}, fmt.Errorf("informe o caminho HTTP completo, incluindo o prefixo dos grupos")
	}
	if err := evidence.check(item.Source); err != nil {
		return analysis.Route{}, err
	}
	if item.Handler != nil {
		if err := evidence.check(*item.Handler); err != nil {
			return analysis.Route{}, err
		}
	}
	for _, step := range item.Steps {
		if strings.TrimSpace(step.Symbol) == "" {
			return analysis.Route{}, fmt.Errorf("informe o símbolo da etapa de código")
		}
		if err := evidence.check(step.Source); err != nil {
			return analysis.Route{}, err
		}
	}
	route := analysis.Route{
		Repository: repo.ID, Database: repo.Database, Method: item.Method, Path: item.Path,
		Source: item.Source, Handler: item.Handler, Steps: item.Steps, Summary: item.Summary, Origin: agentOrigin,
		Coverage: analysis.Unresolved, Accesses: []analysis.Access{},
		Diagnostics: []analysis.Diagnostic{{Message: "Rota localizada pelo agente. Os acessos ao banco ainda precisam de evidência.", Source: item.Source}},
	}
	for _, access := range item.Accesses {
		if err := validateAgentAccess(access, catalog, evidence); err != nil {
			return analysis.Route{}, err
		}
		route.Accesses = append(route.Accesses, access)
	}
	if len(route.Accesses) > 0 {
		route.Coverage = analysis.Partial
		route.Diagnostics[0].Message = "Acessos identificados pelo agente. A cobertura do caminho ainda é parcial."
	}
	return route, nil
}

func validateAgentAccess(access analysis.Access, catalog *analysis.Catalog, evidence *evidenceChecker) error {
	if err := evidence.check(access.Source); err != nil {
		return err
	}
	switch access.Statement {
	case analysis.Select, analysis.Insert, analysis.Update, analysis.Delete:
	default:
		return fmt.Errorf("operação SQL inválida")
	}
	if catalog == nil {
		return fmt.Errorf("analise o DDL antes de importar vínculos com tabelas")
	}
	table := catalog.FindTable(analysis.TableRef{Schema: access.Schema, Table: access.Table})
	if table == nil {
		return fmt.Errorf("tabela %s.%s ausente no DDL associado", access.Schema, access.Table)
	}
	for _, use := range access.Columns {
		switch use.Role {
		case analysis.Projection, analysis.Filter, analysis.Join, analysis.Write, analysis.Sort:
		default:
			return fmt.Errorf("papel de coluna inválido")
		}
		found := false
		for _, column := range table.Columns {
			found = found || column.Name == use.Name
		}
		if !found {
			return fmt.Errorf("coluna %q ausente em %s.%s", use.Name, access.Schema, access.Table)
		}
	}
	return nil
}

type routeRegistration struct {
	method, path string
	source       analysis.Source
}

func registration(route analysis.Route) routeRegistration {
	return routeRegistration{route.Method, route.Path, route.Source}
}

type evidenceChecker struct {
	root  string
	lines map[string]int
}

func (e *evidenceChecker) check(source analysis.Source) error {
	if source.File == "." || !fs.ValidPath(source.File) || strings.ContainsAny(source.File, ":\\") || source.Line < 1 {
		return fmt.Errorf("evidência inválida; use arquivo relativo ao checkout e linha positiva")
	}
	count, cached := e.lines[source.File]
	if !cached {
		path, err := filepath.EvalSymlinks(filepath.Join(e.root, filepath.FromSlash(source.File)))
		if err != nil {
			return fmt.Errorf("arquivo de evidência não encontrado: %s", source.File)
		}
		relative, err := filepath.Rel(e.root, path)
		if err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("arquivo de evidência fora do checkout")
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("arquivo de evidência inválido: %s", source.File)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("não foi possível ler a evidência %s", source.File)
		}
		count = strings.Count(strings.TrimSuffix(string(content), "\n"), "\n") + 1
		if len(content) == 0 {
			count = 0
		}
		e.lines[source.File] = count
	}
	if source.Line > count {
		return fmt.Errorf("linha de evidência fora do arquivo: %s:%d", source.File, source.Line)
	}
	return nil
}
