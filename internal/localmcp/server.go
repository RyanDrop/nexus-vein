// Package localmcp exposes read-only queries over a saved NexusVein analysis.
package localmcp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Filter struct {
	Analysis   string `json:"analysis,omitempty" jsonschema:"Nome ou id da análise salva; substitui o padrão apenas nesta chamada"`
	Method     string `json:"method,omitempty" jsonschema:"Método HTTP opcional para consultar uma rota por path"`
	Path       string `json:"path,omitempty" jsonschema:"Caminho exato da rota, por exemplo /orders"`
	Repository string `json:"repository,omitempty" jsonschema:"Id do repositório na análise em lote"`
	Database   string `json:"database,omitempty" jsonschema:"Id do banco; obrigatório quando a tabela existe em vários bancos"`
	Schema     string `json:"schema,omitempty" jsonschema:"Schema PostgreSQL; padrão public"`
	Table      string `json:"table,omitempty" jsonschema:"Nome exato da tabela"`
	Column     string `json:"column,omitempty" jsonschema:"Nome exato da coluna na tabela"`
}

type Result struct {
	AnalysisVersion      int                   `json:"analysis_version"`
	Commit               string                `json:"commit,omitempty"`
	DDLSHA256            string                `json:"ddl_sha256,omitempty"`
	WorkingTreeDirty     bool                  `json:"working_tree_dirty,omitempty"`
	Routes               []analysis.Route      `json:"routes"`
	UncertainRoutes      []analysis.Route      `json:"uncertain_routes"`
	Repositories         []analysis.Repository `json:"repositories,omitempty"`
	Databases            []analysis.Database   `json:"databases,omitempty"`
	Diagnostics          []analysis.Diagnostic `json:"diagnostics,omitempty"`
	RouteIndex           []RouteIndex          `json:"route_index"`
	DiagnosticCount      int                   `json:"diagnostic_count"`
	DiagnosticsTruncated int                   `json:"diagnostics_truncated"`
}

type RouteIndex struct {
	Method          string            `json:"method"`
	Path            string            `json:"path"`
	Repository      string            `json:"repository"`
	Coverage        analysis.Coverage `json:"coverage"`
	Tables          []string          `json:"tables"`
	AccessCount     int               `json:"access_count"`
	DiagnosticCount int               `json:"diagnostic_count"`
}

func Run(ctx context.Context, snapshot string, selected ...string) error {
	return server(snapshot, selected...).Run(ctx, &mcp.StdioTransport{})
}

func server(snapshot string, selected ...string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "nexusvein", Version: "0.1.0"}, nil)
	source := analysisSource{snapshot: snapshot}
	if len(selected) > 0 {
		source.preferred = selected[0]
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_analyses",
		Description: "Lista análises salvas e o snapshot avulso, com disponibilidade, atualização, contagens e padrão. Use o nome ou id em analysis nas consultas.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, AnalysesResult, error) {
		result, err := source.list()
		return nil, result, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "lookup_lineage",
		Description: "Sem path ou table, retorna um índice enxuto de rotas e contagem de diagnósticos. " +
			"Com path e method opcional, ou table e column opcional, retorna evidências completas e até 50 diagnósticos globais dos repositórios retornados. Use repository e database para delimitar; analysis seleciona outra análise nesta chamada.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, filter Filter) (*mcp.CallToolResult, Result, error) {
		saved, err := source.read(filter.Analysis)
		if err != nil {
			return nil, Result{}, err
		}
		result, err := lookup(saved, filter)
		return nil, result, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "inspect_catalog",
		Description: "Sem table, lista um índice enxuto de tabelas por banco, com filtros database e schema opcionais e contagem de avisos. " +
			"Com table, retorna colunas, chaves e FKs completas e somente avisos que citam o nome da tabela como palavra na mensagem. analysis seleciona outra análise nesta chamada.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, filter CatalogFilter) (*mcp.CallToolResult, CatalogResult, error) {
		saved, err := source.read(filter.Analysis)
		if err != nil {
			return nil, CatalogResult{}, err
		}
		result, err := inspectCatalog(saved, filter)
		return nil, result, err
	})
	addQueryTools(s, source)
	return s
}

func lookup(saved analysis.Snapshot, filter Filter) (Result, error) {
	if (filter.Method != "" && filter.Path == "") ||
		(filter.Table == "" && (filter.Schema != "" || filter.Column != "")) ||
		(filter.Path != "" && filter.Table != "") {
		return Result{}, fmt.Errorf("consulte por path e method opcional ou por table com schema e column opcionais")
	}
	if filter.Schema == "" {
		filter.Schema = "public"
	}
	if filter.Repository != "" {
		found := false
		for _, repo := range saved.Repositories {
			if repo.ID != filter.Repository {
				continue
			}
			if filter.Database != "" && !repo.Uses(filter.Database) {
				return Result{}, fmt.Errorf("repositório %q não está associado ao banco %q", filter.Repository, filter.Database)
			}
			found = true
			if ids := repo.DatabaseIDs(); filter.Database == "" && len(ids) == 1 {
				filter.Database = ids[0]
			}
		}
		if !found {
			return Result{}, fmt.Errorf("repositório %q não encontrado", filter.Repository)
		}
	}
	if filter.Database != "" {
		if _, err := selectDatabase(saved, filter.Database); err != nil {
			return Result{}, err
		}
	}
	if filter.Table != "" && filter.Database == "" && filter.Repository == "" {
		ref := analysis.TableRef{Schema: filter.Schema, Table: filter.Table}
		var scoped []string
		for _, database := range saved.DatabaseList() {
			if containsTable(database.Catalog, ref) || tableUsed(saved.Routes, database.ID, ref) {
				scoped = append(scoped, database.ID)
			}
		}
		if len(scoped) > 1 {
			return Result{}, fmt.Errorf("tabela %s.%s presente em mais de um banco (%s). Informe database", ref.Schema, ref.Table, strings.Join(scoped, ", "))
		}
		if len(scoped) == 1 {
			filter.Database = scoped[0]
		}
	}
	result := Result{
		AnalysisVersion: saved.Version, Commit: saved.Commit, DDLSHA256: saved.DDLSHA256,
		WorkingTreeDirty: saved.WorkingTreeDirty,
		Routes:           []analysis.Route{}, UncertainRoutes: []analysis.Route{}, RouteIndex: []RouteIndex{},
	}
	databaseID := filter.Database
	if saved.Version == analysis.SnapshotVersion {
		databaseID = ""
	}
	for _, repo := range saved.Repositories {
		if (filter.Repository == "" || repo.ID == filter.Repository) && (databaseID == "" || repo.Uses(databaseID)) {
			result.Repositories = append(result.Repositories, repo)
		}
	}
	for _, db := range saved.Databases {
		if databaseID == "" || db.ID == databaseID {
			db.Catalog = nil
			result.Databases = append(result.Databases, db)
		}
	}
	for _, route := range saved.Routes {
		if (filter.Repository != "" && route.Repository != filter.Repository) ||
			(databaseID != "" && !route.Uses(databaseID)) {
			continue
		}
		if filter.Path != "" && (route.Path != filter.Path ||
			filter.Method != "" && route.Method != "*" && !strings.EqualFold(route.Method, filter.Method)) {
			continue
		}
		if filter.Table == "" {
			result.Routes = append(result.Routes, route)
			continue
		}
		var confirmed, uncertain []analysis.Access
		for _, access := range route.Accesses {
			if access.Schema != filter.Schema || access.Table != filter.Table ||
				databaseID != "" && route.AccessDatabase(access) != databaseID {
				continue
			}
			if filter.Column == "" || hasColumn(access, filter.Column) {
				confirmed = append(confirmed, access)
			} else if route.Coverage != analysis.Resolved {
				uncertain = append(uncertain, access)
			}
		}
		switch {
		case len(confirmed) > 0:
			route.Accesses = confirmed
			result.Routes = append(result.Routes, route)
		case len(uncertain) > 0:
			route.Accesses = uncertain
			result.UncertainRoutes = append(result.UncertainRoutes, route)
		}
	}
	if filter.Path == "" && filter.Table == "" {
		result.RouteIndex = []RouteIndex{}
		for _, route := range result.Routes {
			entry := RouteIndex{Method: route.Method, Path: route.Path, Repository: route.Repository,
				Coverage: route.Coverage, Tables: []string{}, AccessCount: len(route.Accesses), DiagnosticCount: len(route.Diagnostics)}
			tables := make(map[string]bool)
			for _, access := range route.Accesses {
				tables[access.Schema+"."+access.Table] = true
			}
			for table := range tables {
				entry.Tables = append(entry.Tables, table)
			}
			sort.Strings(entry.Tables)
			result.RouteIndex = append(result.RouteIndex, entry)
		}
		result.Routes = []analysis.Route{}
		result.DiagnosticCount = len(saved.Diagnostics)
	} else {
		repositories := make(map[string]bool)
		for _, routes := range [][]analysis.Route{result.Routes, result.UncertainRoutes} {
			for _, route := range routes {
				repositories[route.Repository] = true
			}
		}
		for _, diagnostic := range saved.Diagnostics {
			if !repositories[diagnostic.Repository] {
				continue
			}
			result.DiagnosticCount++
			if len(result.Diagnostics) < 50 {
				result.Diagnostics = append(result.Diagnostics, diagnostic)
			} else {
				result.DiagnosticsTruncated++
			}
		}
	}
	return result, nil
}

func tableUsed(routes []analysis.Route, database string, ref analysis.TableRef) bool {
	for _, route := range routes {
		for _, access := range route.Accesses {
			if route.AccessDatabase(access) == database && access.Schema == ref.Schema && access.Table == ref.Table {
				return true
			}
		}
	}
	return false
}

func hasColumn(access analysis.Access, name string) bool {
	for _, use := range access.Columns {
		if use.Name == name {
			return true
		}
	}
	return false
}
