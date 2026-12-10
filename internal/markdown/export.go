package markdown

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

const manifestName = ".nexusvein-export.json"

type manifest struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

// Export stages a complete Markdown tree before publishing it. An existing
// export is replaced only when its generated files are unchanged.
func Export(snapshot analysis.Snapshot, output string) error {
	dest, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	parent := filepath.Dir(dest)
	if parent == dest {
		return fmt.Errorf("o destino da exportação deve ser uma pasta de documentação")
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	lock, err := os.OpenFile(dest+".nexusvein-lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("reservar pasta de exportação: %w", err)
	}
	defer os.Remove(lock.Name())
	if err := lock.Close(); err != nil {
		return err
	}

	exists, err := validateDestination(dest)
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, ".nexusvein-export-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := stagePages(staging, render(snapshot)); err != nil {
		return err
	}
	if !exists {
		return os.Rename(staging, dest)
	}

	backup, err := os.MkdirTemp(parent, ".nexusvein-previous-")
	if err != nil {
		return err
	}
	previous := filepath.Join(backup, "previous")
	if err := os.Rename(dest, previous); err != nil {
		_ = os.Remove(backup)
		return err
	}
	if err := os.Rename(staging, dest); err != nil {
		if restoreErr := os.Rename(previous, dest); restoreErr != nil {
			return fmt.Errorf("publicar exportação: %w; versão anterior preservada em %s: %v", err, previous, restoreErr)
		}
		_ = os.Remove(backup)
		return err
	}
	return os.RemoveAll(backup)
}

func stagePages(staging string, pages map[string][]byte) error {
	result := manifest{Version: 1, Files: make(map[string]string, len(pages))}
	for name, data := range pages {
		target := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			return err
		}
		result.Files[name] = digest(data)
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(staging, manifestName), append(raw, '\n'), 0644)
}

func validateDestination(dest string) (bool, error) {
	info, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("o destino da exportação deve ser um diretório: %s", dest)
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 {
		return true, nil
	}
	manifestPath := filepath.Join(dest, manifestName)
	marker, err := os.Lstat(manifestPath)
	if err != nil || !marker.Mode().IsRegular() {
		return false, fmt.Errorf("o destino contém arquivos de outra origem: %s", dest)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return false, err
	}
	var previous manifest
	if err := json.Unmarshal(raw, &previous); err != nil || previous.Version != 1 || previous.Files["index.md"] == "" {
		return false, fmt.Errorf("manifesto de exportação inválido: %s", manifestPath)
	}
	seen := 0
	err = fs.WalkDir(os.DirFS(dest), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." || name == manifestName {
			return nil
		}
		if entry.IsDir() && (name == "routes" || name == "tables") {
			return nil
		}
		expected, known := previous.Files[name]
		if !known || !entry.Type().IsRegular() || !isOutputPage(name) {
			return fmt.Errorf("o destino contém arquivo ou pasta não gerado: %s", name)
		}
		data, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if digest(data) != expected {
			return fmt.Errorf("o destino contém uma página alterada: %s", name)
		}
		seen++
		return nil
	})
	if err != nil {
		return false, err
	}
	if seen != len(previous.Files) {
		return false, fmt.Errorf("o destino contém uma exportação incompleta: %s", dest)
	}
	return true, nil
}

func isOutputPage(name string) bool {
	if name == "index.md" {
		return true
	}
	dir, base, ok := strings.Cut(name, "/")
	return ok && (dir == "routes" || dir == "tables") && !strings.Contains(base, "/") && strings.HasSuffix(base, ".md")
}

func digest(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))))
}
