package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
	"github.com/RyanDrop/nexus-vein/internal/postgres"
)

type BatchInput struct {
	Repositories []Checkout      `json:"repositories"`
	Databases    []DatabaseInput `json:"databases"`
}

// Checkout is one Git checkout. Database is the single-database form kept for
// older configuration files; Databases lists every database the code reads.
type Checkout struct {
	ID        string   `json:"id"`
	Path      string   `json:"path"`
	Database  string   `json:"database,omitempty"`
	Databases []string `json:"databases,omitempty"`
}

// DatabaseInput is one PostgreSQL schema. DDL is the single-file form kept for
// older configuration files; Files lists every DDL file in reading order.
type DatabaseInput struct {
	ID    string   `json:"id"`
	DDL   string   `json:"ddl,omitempty"`
	Files []string `json:"files,omitempty"`
}

func (repo Checkout) databaseIDs() []string {
	ids := append([]string(nil), repo.Databases...)
	if repo.Database != "" && !contains(ids, repo.Database) {
		ids = append([]string{repo.Database}, ids...)
	}
	return ids
}

func (db DatabaseInput) files() []string {
	var files []string
	if strings.TrimSpace(db.DDL) != "" {
		files = append(files, db.DDL)
	}
	for _, file := range db.Files {
		if strings.TrimSpace(file) != "" && !contains(files, file) {
			files = append(files, file)
		}
	}
	return files
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

var inputIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// ReadBatchInput resolves relative paths from the configuration file's folder.
func ReadBatchInput(path string) (BatchInput, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return BatchInput{}, err
	}
	var input BatchInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return BatchInput{}, fmt.Errorf("configuração da análise: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return BatchInput{}, fmt.Errorf("dados extras na configuração da análise")
	}
	root, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return BatchInput{}, err
	}
	for i := range input.Repositories {
		input.Repositories[i].Path = resolveRelative(root, input.Repositories[i].Path)
	}
	for i := range input.Databases {
		input.Databases[i].DDL = resolveRelative(root, input.Databases[i].DDL)
		for j := range input.Databases[i].Files {
			input.Databases[i].Files[j] = resolveRelative(root, input.Databases[i].Files[j])
		}
	}
	return input, nil
}

func resolveRelative(root, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

// Validate reports the first problem that prevents the analysis from running.
func (input BatchInput) Validate() error {
	if len(input.Repositories) == 0 {
		return fmt.Errorf("informe ao menos um repositório")
	}
	databases := make(map[string]bool)
	for _, db := range input.Databases {
		if !inputIDPattern.MatchString(db.ID) || databases[db.ID] {
			return fmt.Errorf("identificador de banco inválido ou duplicado: %q", db.ID)
		}
		if len(db.files()) == 0 {
			return fmt.Errorf("informe o DDL do banco %q", db.ID)
		}
		databases[db.ID] = true
	}
	repositories := make(map[string]bool)
	var folders []os.FileInfo
	for _, repo := range input.Repositories {
		if !inputIDPattern.MatchString(repo.ID) || repositories[repo.ID] {
			return fmt.Errorf("identificador de repositório inválido ou duplicado: %q", repo.ID)
		}
		if strings.TrimSpace(repo.Path) == "" {
			return fmt.Errorf("informe a pasta do repositório %q", repo.ID)
		}
		for _, id := range repo.databaseIDs() {
			if !databases[id] {
				return fmt.Errorf("banco %q do repositório %q não está cadastrado", id, repo.ID)
			}
		}
		if info, err := os.Stat(repo.Path); err == nil {
			for _, previous := range folders {
				if os.SameFile(previous, info) {
					return fmt.Errorf("o checkout de %q já está na análise", repo.ID)
				}
			}
			folders = append(folders, info)
		}
		repositories[repo.ID] = true
	}
	return nil
}

// Job states reported while a batch runs.
const (
	JobWaiting = "wait"
	JobRunning = "run"
	JobDone    = "ok"
	JobFailed  = "err"
)

// Event describes a change in one job. Jobs are numbered with databases first,
// then repositories, in input order.
type Event struct {
	Job     int
	State   string
	Phase   int
	Result  string
	Problem string
}

// Phases names the steps of each job kind, in order.
var Phases = map[string][]string{
	"db":   {"Lendo arquivos DDL", "Interpretando o DDL"},
	"repo": {"Lendo checkout Git", "Descobrindo rotas e consultas", "Validando colunas no DDL"},
}

// ErrCancelled is returned when the context is cancelled between two steps.
var ErrCancelled = errors.New("análise cancelada")

type loadedDatabase struct {
	catalog *postgres.ParsedCatalog
	record  analysis.Database
}

// AnalyzeBatch performs each checkout independently. Errors in an input are
// recorded in its source entry so healthy repositories remain available.
func AnalyzeBatch(input BatchInput) (analysis.Snapshot, error) {
	return AnalyzeBatchContext(context.Background(), input, nil)
}

// AnalyzeBatchContext is AnalyzeBatch with cancellation between steps and an
// optional report of each job's progress.
func AnalyzeBatchContext(ctx context.Context, input BatchInput, report func(Event)) (analysis.Snapshot, error) {
	if err := input.Validate(); err != nil {
		return analysis.Snapshot{}, err
	}
	if report == nil {
		report = func(Event) {}
	}
	step := func(job, phase int) error {
		if ctx.Err() != nil {
			return ErrCancelled
		}
		report(Event{Job: job, State: JobRunning, Phase: phase})
		return nil
	}
	snapshot := analysis.Snapshot{
		Version: analysis.MultiSnapshotVersion, Routes: []analysis.Route{},
		Repositories: []analysis.Repository{}, Databases: []analysis.Database{},
	}
	databases := make(map[string]loadedDatabase)
	for i, entry := range input.Databases {
		if err := step(i, 0); err != nil {
			return analysis.Snapshot{}, err
		}
		db := loadDatabase(entry, func() error { return step(i, 1) })
		if ctx.Err() != nil {
			return analysis.Snapshot{}, ErrCancelled
		}
		databases[entry.ID] = db
		snapshot.Databases = append(snapshot.Databases, db.record)
		if db.record.Status == analysis.Failed {
			report(Event{Job: i, State: JobFailed, Problem: db.record.Problem})
			continue
		}
		tables, schemas, _ := db.catalog.Stats()
		report(Event{Job: i, State: JobDone, Result: fmt.Sprintf("%d tabelas · %d schemas", tables, schemas)})
	}
	for i, entry := range input.Repositories {
		job := len(input.Databases) + i
		if err := step(job, 0); err != nil {
			return analysis.Snapshot{}, err
		}
		var linked []loadedDatabase
		for _, id := range entry.databaseIDs() {
			linked = append(linked, databases[id])
		}
		record, routes, diagnostics, err := scanCheckout(entry, linked, func(phase int) error { return step(job, phase) })
		if err != nil {
			return analysis.Snapshot{}, err
		}
		snapshot.Repositories = append(snapshot.Repositories, record)
		snapshot.Routes = append(snapshot.Routes, routes...)
		snapshot.Diagnostics = append(snapshot.Diagnostics, diagnostics...)
		if record.Status == analysis.Failed && len(routes) == 0 {
			report(Event{Job: job, State: JobFailed, Problem: record.Problem})
			continue
		}
		result := fmt.Sprintf("%d rotas · %s", len(routes), shortCommit(record.Commit))
		if record.Status != analysis.Ready {
			result += " · " + record.Problem
		}
		if len(routes) == 0 && record.Unsupported != "" {
			result += " · " + record.Unsupported + " ainda não é suportado"
		}
		report(Event{Job: job, State: JobDone, Result: result})
	}
	return snapshot, nil
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func readDDLFiles(paths []string) ([]postgres.DDLFile, error) {
	files := make([]postgres.DDLFile, 0, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("não foi possível ler o arquivo DDL %s", filepath.Base(path))
		}
		files = append(files, postgres.DDLFile{Name: path, Raw: raw})
	}
	return files, nil
}

func loadDatabase(input DatabaseInput, parsing func() error) loadedDatabase {
	paths := input.files()
	record := analysis.Database{ID: input.ID, Status: analysis.Ready}
	for _, path := range paths {
		record.Files = append(record.Files, filepath.Base(path))
	}
	files, err := readDDLFiles(paths)
	if err != nil {
		record.Status = analysis.Failed
		record.Problem = err.Error() + "."
		return loadedDatabase{record: record}
	}
	if parsing() != nil {
		return loadedDatabase{record: record}
	}
	verified, err := postgres.ParseCatalogFiles(files)
	if err != nil {
		record.Status = analysis.Failed
		record.Problem = err.Error()
		return loadedDatabase{record: record}
	}
	record.DDLSHA256 = verified.SHA256
	record.Catalog = verified.Metadata
	return loadedDatabase{catalog: verified, record: record}
}

func scanCheckout(input Checkout, dbs []loadedDatabase, phase func(int) error) (analysis.Repository, []analysis.Route, []analysis.Diagnostic, error) {
	ids := input.databaseIDs()
	record := analysis.Repository{ID: input.ID, Databases: ids, Status: analysis.Ready}
	if len(ids) == 1 {
		record.Database, record.Databases = ids[0], nil
	}
	commit, dirty, err := repositoryVersion(input.Path)
	if err != nil {
		record.Status = analysis.Failed
		record.Problem = "Não foi possível ler um checkout Git com commit. Confira a pasta e a instalação do Git."
		return record, nil, nil, nil
	}
	record.Commit, record.WorkingTreeDirty = commit, dirty
	record.Branch = repositoryBranch(input.Path)
	if err := phase(1); err != nil {
		return record, nil, nil, err
	}
	discovery, err := goscan.Discover(input.Path)
	if err != nil {
		record.Status = analysis.Failed
		record.Problem = "Não foi possível percorrer os arquivos Go do checkout."
		return record, nil, nil, nil
	}
	record.Unsupported = discovery.Unsupported
	if err := phase(2); err != nil {
		return record, nil, nil, err
	}
	var catalogs []postgres.NamedCatalog
	var failed []string
	for i, db := range dbs {
		if db.catalog == nil {
			failed = append(failed, ids[i])
			continue
		}
		catalogs = append(catalogs, postgres.NamedCatalog{ID: ids[i], Catalog: db.catalog})
	}
	correlated := postgres.CorrelateMany(catalogs, discovery, commit)
	switch {
	case len(ids) == 0:
		record.Status = analysis.PendingDDL
		record.Problem = "Associe um DDL PostgreSQL a este repositório."
	case len(failed) > 0:
		record.Status = analysis.Failed
		record.Problem = "DDL indisponível ou inválido em " + strings.Join(failed, ", ") + ". Catálogo de rotas preservado."
	}
	for i := range correlated.Routes {
		correlated.Routes[i].Repository = input.ID
		correlated.Routes[i].Database = record.Database
	}
	for i := range correlated.Diagnostics {
		correlated.Diagnostics[i].Repository = input.ID
	}
	return record, correlated.Routes, correlated.Diagnostics, nil
}

// DDLStats summarizes a set of DDL files without saving anything.
type DDLStats struct {
	Tables  int `json:"tables"`
	Schemas int `json:"schemas"`
	Gaps    int `json:"warnings"`
}

// InspectDDL parses the files the way an analysis would.
func InspectDDL(paths []string) (DDLStats, error) {
	var clean []string
	for _, path := range paths {
		if strings.TrimSpace(path) != "" {
			clean = append(clean, path)
		}
	}
	if len(clean) == 0 {
		return DDLStats{}, fmt.Errorf("adicione ao menos um arquivo DDL")
	}
	files, err := readDDLFiles(clean)
	if err != nil {
		return DDLStats{}, err
	}
	catalog, err := postgres.ParseCatalogFiles(files)
	if err != nil {
		return DDLStats{}, err
	}
	tables, schemas, gaps := catalog.Stats()
	return DDLStats{Tables: tables, Schemas: schemas, Gaps: gaps}, nil
}

// CheckoutInfo identifies the version a checkout is on.
type CheckoutInfo struct {
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit"`
	Dirty  bool   `json:"dirty,omitempty"`
}

// InspectCheckout confirms the folder is the root of a Git checkout with a commit.
func InspectCheckout(path string) (CheckoutInfo, error) {
	if strings.TrimSpace(path) == "" {
		return CheckoutInfo{}, fmt.Errorf("informe a pasta do checkout Git")
	}
	commit, dirty, err := repositoryVersion(path)
	if err != nil {
		return CheckoutInfo{}, fmt.Errorf("a pasta não é a raiz de um checkout Git com commit")
	}
	return CheckoutInfo{Branch: repositoryBranch(path), Commit: shortCommit(commit), Dirty: dirty}, nil
}
