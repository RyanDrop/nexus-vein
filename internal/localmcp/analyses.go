package localmcp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/workspace"
)

// The standalone snapshot uses a stable selector independent of its filename.
const snapshotID = "snapshot"

type analysisSource struct {
	snapshot  string
	preferred string
}

type AnalysisEntry struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Description   string     `json:"description"`
	RepositoryIDs []string   `json:"repository_ids"`
	DatabaseIDs   []string   `json:"database_ids"`
	LastRun       *time.Time `json:"last_run"`
	HasResult     bool       `json:"has_result"`
	Stale         bool       `json:"stale"`
	RouteCount    int        `json:"route_count"`
	Default       bool       `json:"default"`
}

type AnalysesResult struct {
	Analyses        []AnalysisEntry `json:"analyses"`
	DefaultAnalysis string          `json:"default_analysis,omitempty"`
}

func (source analysisSource) store() *workspace.Store {
	return workspace.OpenStore(filepath.Join(filepath.Dir(source.snapshot), ".nexusvein", "analyses"))
}

func (source analysisSource) snapshotExists() (bool, error) {
	_, err := os.Stat(source.snapshot)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("não foi possível consultar o snapshot: %w", err)
	}
	return true, nil
}

func (source analysisSource) choose(selector string, entries []workspace.SavedAnalysis) (string, error) {
	if selector == "" {
		selector = source.preferred
	}
	if selector != "" {
		for _, entry := range entries {
			if entry.ID == selector {
				return entry.ID, nil
			}
		}
		if selector == snapshotID {
			return snapshotID, nil
		}
		var candidates []string
		for _, entry := range entries {
			if strings.EqualFold(entry.Name, selector) {
				candidates = append(candidates, entry.ID)
			}
		}
		sort.Strings(candidates)
		if len(candidates) > 1 {
			return "", fmt.Errorf("nome de análise %q ambíguo. Informe um dos ids: %s", selector, strings.Join(candidates, ", "))
		}
		if len(candidates) == 1 {
			return candidates[0], nil
		}
		return "", fmt.Errorf("análise %q não encontrada. Chame list_analyses e informe analysis", selector)
	}
	exists, err := source.snapshotExists()
	if err != nil {
		return "", err
	}
	if exists {
		return snapshotID, nil
	}
	var candidates []string
	for _, entry := range entries {
		_, err := source.store().Snapshot(entry.ID)
		if err == nil {
			candidates = append(candidates, entry.ID)
		} else if !errors.Is(err, workspace.ErrNotFound) {
			return "", fmt.Errorf("resultado da análise %q indisponível: %w", entry.ID, err)
		}
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	return "", fmt.Errorf("nenhuma análise padrão disponível. Chame list_analyses e informe analysis")
}

func (source analysisSource) read(selector string) (analysis.Snapshot, error) {
	entries, err := source.store().List()
	if err != nil {
		return analysis.Snapshot{}, fmt.Errorf("não foi possível listar as análises: %w", err)
	}
	id, err := source.choose(selector, entries)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	if id == snapshotID {
		saved, err := analysis.ReadSnapshot(source.snapshot)
		if err != nil {
			return analysis.Snapshot{}, fmt.Errorf("snapshot indisponível, confira --snapshot: %w", err)
		}
		return saved, nil
	}
	saved, err := source.store().Snapshot(id)
	if errors.Is(err, workspace.ErrNotFound) {
		return analysis.Snapshot{}, fmt.Errorf("análise %q sem resultado. Rode a análise na interface", id)
	}
	if err != nil {
		return analysis.Snapshot{}, fmt.Errorf("resultado da análise %q indisponível: %w", id, err)
	}
	return saved, nil
}

func (source analysisSource) list() (AnalysesResult, error) {
	entries, err := source.store().List()
	if err != nil {
		return AnalysesResult{}, fmt.Errorf("não foi possível listar as análises: %w", err)
	}
	result := AnalysesResult{Analyses: []AnalysisEntry{}}
	for _, saved := range entries {
		entry := AnalysisEntry{ID: saved.ID, Name: saved.Name, Description: saved.Description,
			RepositoryIDs: []string{}, DatabaseIDs: []string{}, Stale: saved.Stale()}
		for _, repo := range saved.Repositories {
			entry.RepositoryIDs = append(entry.RepositoryIDs, repo.ID)
		}
		for _, db := range saved.Databases {
			entry.DatabaseIDs = append(entry.DatabaseIDs, db.ID)
		}
		if saved.LastRun != nil {
			entry.LastRun = &saved.LastRun.FinishedAt
		}
		snapshot, err := source.store().Snapshot(saved.ID)
		if err == nil {
			entry.HasResult, entry.RouteCount = true, len(snapshot.Routes)
		} else if !errors.Is(err, workspace.ErrNotFound) {
			return AnalysesResult{}, fmt.Errorf("resultado da análise %q indisponível: %w", saved.ID, err)
		}
		result.Analyses = append(result.Analyses, entry)
	}
	exists, err := source.snapshotExists()
	if err != nil {
		return AnalysesResult{}, err
	}
	if exists {
		snapshot, err := source.read(snapshotID)
		if err != nil {
			return AnalysesResult{}, err
		}
		entry := AnalysisEntry{ID: snapshotID, Name: filepath.Base(source.snapshot),
			Description: "Snapshot avulso de --snapshot", HasResult: true, RouteCount: len(snapshot.Routes),
			RepositoryIDs: []string{}, DatabaseIDs: []string{}}
		for _, repo := range snapshot.Repositories {
			entry.RepositoryIDs = append(entry.RepositoryIDs, repo.ID)
		}
		for _, db := range snapshot.DatabaseList() {
			id := db.ID
			if id == "" {
				id = "postgresql"
			}
			entry.DatabaseIDs = append(entry.DatabaseIDs, id)
		}
		result.Analyses = append(result.Analyses, entry)
	}
	// Listing must remain available even when the default cannot be resolved.
	id, err := source.choose("", entries)
	if err == nil {
		for i := range result.Analyses {
			entry := &result.Analyses[i]
			if entry.ID == id && entry.HasResult {
				entry.Default, result.DefaultAnalysis = true, id
			}
		}
	}
	return result, nil
}
