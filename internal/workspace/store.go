package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

// DraftDatabase and DraftRepository are the editor's form of an analysis. Keys
// are stable while identifiers are still being typed, so bindings survive a
// rename and a draft with gaps can still be saved.
type DraftDatabase struct {
	Key   string   `json:"key"`
	ID    string   `json:"id"`
	Files []string `json:"files"`
}

type DraftRepository struct {
	Key       string   `json:"key"`
	ID        string   `json:"id"`
	Path      string   `json:"path"`
	Databases []string `json:"databases"`
}

// Draft is everything a person edits in an analysis.
type Draft struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Databases    []DraftDatabase   `json:"databases"`
	Repositories []DraftRepository `json:"repositories"`
}

// Summary counts the outcome of the last run for the analysis list.
type Summary struct {
	Routes     int `json:"routes"`
	Resolved   int `json:"resolved"`
	Partial    int `json:"partial"`
	Unresolved int `json:"unresolved"`
	Tables     int `json:"tables"`
	Warnings   int `json:"warnings"`
	Failed     int `json:"failed"`
}

type LastRun struct {
	FinishedAt time.Time `json:"finished_at"`
	InputHash  string    `json:"input_hash"`
	Summary    Summary   `json:"summary"`
}

// SavedAnalysis is one analysis kept in the workspace folder.
type SavedAnalysis struct {
	ID string `json:"id"`
	Draft
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	LastRun   *LastRun  `json:"last_run,omitempty"`
}

// Stale reports whether the inputs changed after the last run.
func (saved SavedAnalysis) Stale() bool {
	return saved.LastRun != nil && saved.LastRun.InputHash != saved.Draft.Hash()
}

var (
	keyPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	analysisIDPattern = regexp.MustCompile(`^a[0-9a-f]{16}$`)
	// ErrNotFound is returned for an unknown analysis or one without a result.
	ErrNotFound = errors.New("análise não encontrada")
)

const maxDraftItems = 200

func (draft Draft) check() error {
	if strings.TrimSpace(draft.Name) == "" {
		return fmt.Errorf("dê um nome à análise")
	}
	if len([]rune(draft.Name)) > 120 || len([]rune(draft.Description)) > 400 {
		return fmt.Errorf("nome ou descrição longos demais")
	}
	if len(draft.Databases) > maxDraftItems || len(draft.Repositories) > maxDraftItems {
		return fmt.Errorf("a análise aceita até %d bancos e %d repositórios", maxDraftItems, maxDraftItems)
	}
	keys := make(map[string]bool)
	for _, db := range draft.Databases {
		if !keyPattern.MatchString(db.Key) || keys[db.Key] || len(db.Files) > maxDraftItems {
			return fmt.Errorf("banco inválido na análise")
		}
		keys[db.Key] = true
	}
	for _, repo := range draft.Repositories {
		if !keyPattern.MatchString(repo.Key) || keys[repo.Key] {
			return fmt.Errorf("repositório inválido na análise")
		}
		keys[repo.Key] = true
	}
	return nil
}

// Input converts a draft into the input of a run, resolving bindings by key.
func (draft Draft) Input() BatchInput {
	ids := make(map[string]string)
	input := BatchInput{Databases: []DatabaseInput{}, Repositories: []Checkout{}}
	for _, db := range draft.Databases {
		ids[db.Key] = strings.TrimSpace(db.ID)
		var files []string
		for _, file := range db.Files {
			if strings.TrimSpace(file) != "" {
				files = append(files, strings.TrimSpace(file))
			}
		}
		input.Databases = append(input.Databases, DatabaseInput{ID: ids[db.Key], Files: files})
	}
	for _, repo := range draft.Repositories {
		checkout := Checkout{ID: strings.TrimSpace(repo.ID), Path: strings.TrimSpace(repo.Path)}
		for _, key := range repo.Databases {
			if id, ok := ids[key]; ok && !contains(checkout.Databases, id) {
				checkout.Databases = append(checkout.Databases, id)
			}
		}
		input.Repositories = append(input.Repositories, checkout)
	}
	return input
}

// Hash identifies the inputs of a draft, ignoring its name and description.
func (draft Draft) Hash() string {
	raw, _ := json.Marshal(draft.Input())
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// SummarizeSnapshot counts routes, tables and gaps for the analysis list.
func SummarizeSnapshot(snapshot analysis.Snapshot, failed int) Summary {
	summary := Summary{Routes: len(snapshot.Routes), Failed: failed, Warnings: len(snapshot.Diagnostics)}
	for _, route := range snapshot.Routes {
		switch route.Coverage {
		case analysis.Resolved:
			summary.Resolved++
		case analysis.Partial:
			summary.Partial++
		default:
			summary.Unresolved++
		}
		summary.Warnings += len(route.Diagnostics)
	}
	for _, db := range snapshot.DatabaseList() {
		if db.Catalog == nil {
			continue
		}
		summary.Warnings += len(db.Catalog.Diagnostics)
		for _, schema := range db.Catalog.Schemas {
			summary.Tables += len(schema.Tables)
		}
	}
	return summary
}

// Store keeps analyses as JSON files in one folder: <id>.json holds the
// draft and <id>.snapshot.json the result of its last run.
type Store struct {
	dir string
	mu  sync.Mutex
}

func OpenStore(dir string) *Store { return &Store{dir: dir} }

func (store *Store) path(id, suffix string) (string, error) {
	if !analysisIDPattern.MatchString(id) {
		return "", ErrNotFound
	}
	return filepath.Join(store.dir, id+suffix), nil
}

func (store *Store) List() ([]SavedAnalysis, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	entries, err := os.ReadDir(store.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []SavedAnalysis{}, nil
	}
	if err != nil {
		return nil, err
	}
	list := []SavedAnalysis{}
	for _, entry := range entries {
		name := entry.Name()
		id := strings.TrimSuffix(name, ".json")
		if entry.IsDir() || id == name || !analysisIDPattern.MatchString(id) {
			continue
		}
		saved, err := store.read(id)
		if err != nil {
			continue
		}
		list = append(list, saved)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.After(list[j].CreatedAt) })
	return list, nil
}

func (store *Store) Get(id string) (SavedAnalysis, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.read(id)
}

func (store *Store) read(id string) (SavedAnalysis, error) {
	path, err := store.path(id, ".json")
	if err != nil {
		return SavedAnalysis{}, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return SavedAnalysis{}, ErrNotFound
	}
	if err != nil {
		return SavedAnalysis{}, err
	}
	var saved SavedAnalysis
	if err := json.Unmarshal(raw, &saved); err != nil || saved.ID != id {
		return SavedAnalysis{}, fmt.Errorf("arquivo de análise ilegível: %s", filepath.Base(path))
	}
	return saved, nil
}

func (store *Store) write(saved SavedAnalysis) error {
	path, err := store.path(saved.ID, ".json")
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(raw, '\n'))
}

func writeAtomic(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".nexusvein-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func newAnalysisID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "a" + hex.EncodeToString(raw[:]), nil
}

func (store *Store) Create(draft Draft) (SavedAnalysis, error) {
	if err := draft.check(); err != nil {
		return SavedAnalysis{}, err
	}
	id, err := newAnalysisID()
	if err != nil {
		return SavedAnalysis{}, err
	}
	now := time.Now().UTC()
	saved := SavedAnalysis{ID: id, Draft: draft, CreatedAt: now, UpdatedAt: now}
	store.mu.Lock()
	defer store.mu.Unlock()
	return saved, store.write(saved)
}

func (store *Store) Update(id string, draft Draft) (SavedAnalysis, error) {
	if err := draft.check(); err != nil {
		return SavedAnalysis{}, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	saved, err := store.read(id)
	if err != nil {
		return SavedAnalysis{}, err
	}
	saved.Draft, saved.UpdatedAt = draft, time.Now().UTC()
	return saved, store.write(saved)
}

// SaveResult stores the snapshot of a finished run. The hash is the one of
// the inputs the run used, so edits made during the run mark it stale.
func (store *Store) SaveResult(id, inputHash string, snapshot analysis.Snapshot, failed int) (SavedAnalysis, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	saved, err := store.read(id)
	if err != nil {
		return SavedAnalysis{}, err
	}
	path, _ := store.path(id, ".snapshot.json")
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return SavedAnalysis{}, err
	}
	if err := writeAtomic(path, append(raw, '\n')); err != nil {
		return SavedAnalysis{}, err
	}
	saved.LastRun = &LastRun{FinishedAt: time.Now().UTC(), InputHash: inputHash, Summary: SummarizeSnapshot(snapshot, failed)}
	return saved, store.write(saved)
}

// Delete removes an analysis and the result of its last run.
func (store *Store) Delete(id string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, err := store.read(id); err != nil {
		return err
	}
	draftPath, _ := store.path(id, ".json")
	resultPath, _ := store.path(id, ".snapshot.json")
	if err := os.Remove(resultPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(draftPath)
}

func (store *Store) Snapshot(id string) (analysis.Snapshot, error) {
	path, err := store.path(id, ".snapshot.json")
	if err != nil {
		return analysis.Snapshot{}, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return analysis.Snapshot{}, ErrNotFound
	}
	return analysis.ReadSnapshot(path)
}

// ImportLegacy turns the single snapshot used before saved analyses existed
// into the first analysis, so its result stays visible. Paths were never
// stored in a snapshot, so the draft asks for them before the next run.
// It runs only while the analyses folder does not exist, so deleting every
// analysis does not bring the imported one back.
func (store *Store) ImportLegacy(snapshotPath string) error {
	if _, err := os.Stat(store.dir); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	snapshot, err := analysis.ReadSnapshot(snapshotPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	draft := Draft{Name: "Análise anterior", Description: "Importada do snapshot " + filepath.Base(snapshotPath) + ".",
		Databases: []DraftDatabase{}, Repositories: []DraftRepository{}}
	keys := make(map[string]string)
	for i, db := range snapshot.Databases {
		key := fmt.Sprintf("d%d", i+1)
		keys[db.ID] = key
		draft.Databases = append(draft.Databases, DraftDatabase{Key: key, ID: db.ID, Files: []string{}})
	}
	for i, repo := range snapshot.Repositories {
		item := DraftRepository{Key: fmt.Sprintf("r%d", i+1), ID: repo.ID, Databases: []string{}}
		for _, id := range repo.DatabaseIDs() {
			if key, ok := keys[id]; ok {
				item.Databases = append(item.Databases, key)
			}
		}
		draft.Repositories = append(draft.Repositories, item)
	}
	if len(draft.Repositories) == 0 {
		draft.Repositories = append(draft.Repositories, DraftRepository{Key: "r1", Databases: []string{}})
	}
	saved, err := store.Create(draft)
	if err != nil {
		return err
	}
	_, err = store.SaveResult(saved.ID, draft.Hash(), snapshot, 0)
	return err
}
