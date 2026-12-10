package workspaceweb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RyanDrop/nexus-vein/internal/workspace"
)

// Run states.
const (
	runRunning   = "running"
	runDone      = "done"
	runCancelled = "cancelled"
	runFailed    = "failed"
)

type runJob struct {
	Kind    string   `json:"kind"`
	Key     string   `json:"key"`
	ID      string   `json:"id"`
	Detail  string   `json:"detail"`
	State   string   `json:"state"`
	Phase   int      `json:"phase"`
	Phases  []string `json:"phases"`
	Result  string   `json:"result,omitempty"`
	Problem string   `json:"problem,omitempty"`
}

type runState struct {
	Analysis   string     `json:"analysis"`
	Name       string     `json:"name"`
	State      string     `json:"state"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Jobs       []runJob   `json:"jobs"`
}

// runner executes one analysis at a time in the background and keeps the
// state of the latest run so the interface can follow it from any screen.
type runner struct {
	mu       sync.Mutex
	current  *runState
	cancel   context.CancelFunc
	store    *workspace.Store
	snapshot string
}

var errBusy = errors.New("já há uma análise em andamento")

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (r *runner) start(saved workspace.SavedAnalysis) (runState, error) {
	input := saved.Draft.Input()
	if err := input.Validate(); err != nil {
		return runState{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil && r.current.State == runRunning {
		return runState{}, errBusy
	}
	state := &runState{Analysis: saved.ID, Name: saved.Name, State: runRunning, StartedAt: time.Now().UTC(), Jobs: []runJob{}}
	for i, db := range input.Databases {
		state.Jobs = append(state.Jobs, runJob{Kind: "db", Key: saved.Databases[i].Key, ID: db.ID,
			Detail: plural(len(db.Files), "arquivo DDL", "arquivos DDL"), State: workspace.JobWaiting, Phases: workspace.Phases["db"]})
	}
	for i, repo := range input.Repositories {
		detail := "sem banco ligado"
		if len(repo.Databases) > 0 {
			detail = "valida contra " + strings.Join(repo.Databases, ", ")
		}
		state.Jobs = append(state.Jobs, runJob{Kind: "repo", Key: saved.Repositories[i].Key, ID: repo.ID,
			Detail: detail, State: workspace.JobWaiting, Phases: workspace.Phases["repo"]})
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.current, r.cancel = state, cancel
	hash := saved.Draft.Hash()
	go r.execute(ctx, state, input, hash)
	return r.copyLocked(), nil
}

func (r *runner) execute(ctx context.Context, state *runState, input workspace.BatchInput, hash string) {
	snapshot, err := workspace.AnalyzeBatchContext(ctx, input, func(e workspace.Event) {
		r.mu.Lock()
		defer r.mu.Unlock()
		job := &state.Jobs[e.Job]
		job.State, job.Phase = e.State, e.Phase
		job.Result, job.Problem = e.Result, e.Problem
	})
	failed := 0
	r.mu.Lock()
	for _, job := range state.Jobs {
		if job.State == workspace.JobFailed {
			failed++
		}
	}
	r.mu.Unlock()
	if err == nil {
		if _, saveErr := r.store.SaveResult(state.Analysis, hash, snapshot, failed); saveErr != nil {
			err = fmt.Errorf("não foi possível gravar o resultado: %w", saveErr)
		} else if r.snapshot != "" {
			// The MCP server and the Markdown export read the latest result here.
			_ = workspace.SaveSnapshot(r.snapshot, snapshot)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	state.FinishedAt = &now
	switch {
	case errors.Is(err, workspace.ErrCancelled):
		state.State = runCancelled
	case err != nil:
		state.State, state.Error = runFailed, err.Error()
	default:
		state.State = runDone
	}
	r.cancel = nil
}

func (r *runner) copyLocked() runState {
	state := *r.current
	state.Jobs = append([]runJob(nil), r.current.Jobs...)
	return state
}

// latest returns the running or last run, and false when none happened yet.
func (r *runner) latest() (runState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		return runState{}, false
	}
	return r.copyLocked(), true
}

// busy reports whether the analysis is being run right now.
func (r *runner) busy(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current != nil && r.current.State == runRunning && r.current.Analysis == id
}

func (r *runner) stop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel == nil {
		return false
	}
	r.cancel()
	return true
}
