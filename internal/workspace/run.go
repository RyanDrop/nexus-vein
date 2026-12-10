package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
	"github.com/RyanDrop/nexus-vein/internal/postgres"
)

func Analyze(root, ddlPath string) (analysis.Snapshot, error) {
	commit, dirty, err := repositoryVersion(root)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	var ddl []byte
	if ddlPath != "" {
		ddl, err = os.ReadFile(ddlPath)
		if err != nil {
			return analysis.Snapshot{}, fmt.Errorf("ler DDL: %w", err)
		}
	}
	discovery, err := goscan.Discover(root)
	if err != nil {
		return analysis.Snapshot{}, err
	}
	var catalog *postgres.ParsedCatalog
	if ddl != nil {
		catalog, err = postgres.ParseCatalog(ddl, ddlPath)
		if err != nil {
			return analysis.Snapshot{}, err
		}
	}
	snapshot := catalog.Correlate(discovery, commit)
	snapshot.WorkingTreeDirty = dirty
	return snapshot, err
}

func repositoryVersion(root string) (string, bool, error) {
	git := func(args ...string) (string, error) {
		command := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-C", root}, args...)...)
		output, err := command.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("Git no checkout: %w: %s", err, strings.TrimSpace(string(output)))
		}
		return strings.TrimSpace(string(output)), nil
	}
	top, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return "", false, err
	}
	inputInfo, err := os.Stat(root)
	if err != nil {
		return "", false, err
	}
	rootInfo, err := os.Stat(top)
	if err != nil {
		return "", false, err
	}
	if !os.SameFile(inputInfo, rootInfo) {
		return "", false, fmt.Errorf("--repo deve apontar para a raiz do checkout Git")
	}
	commit, err := git("rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", false, err
	}
	status, err := git("status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=all")
	return commit, status != "", err
}

// repositoryBranch names the checked out branch, or "" for a detached HEAD.
func repositoryBranch(root string) string {
	output, err := exec.Command("git", "-c", "core.fsmonitor=false", "-C", root, "symbolic-ref", "--quiet", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func SaveSnapshot(path string, snapshot analysis.Snapshot) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("o destino do snapshot não é um arquivo regular: %s", path)
		}
		if _, err := analysis.ReadSnapshot(path); err != nil {
			return fmt.Errorf("o destino contém um arquivo que não é um snapshot NexusVein v%d: %s", analysis.SnapshotVersion, path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(parent, ".nexusvein-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(snapshot)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("gravar snapshot: %w", err)
	}
	return os.Rename(file.Name(), path)
}
