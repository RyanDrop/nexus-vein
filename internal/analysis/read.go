package analysis

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

func ReadSnapshot(path string) (Snapshot, error) {
	file, err := os.Open(path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("abrir snapshot: %w", err)
	}
	defer file.Close()

	var snapshot Snapshot
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&snapshot); err != nil {
		return Snapshot{}, fmt.Errorf("ler snapshot: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return Snapshot{}, fmt.Errorf("o snapshot contém dados após o JSON")
	}
	if err := validateSnapshot(snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func validateSnapshot(snapshot Snapshot) error {
	if snapshot.Routes == nil {
		return fmt.Errorf("snapshot sem lista de rotas")
	}
	switch snapshot.Version {
	case SnapshotVersion:
		if snapshot.Commit != "" {
			return nil
		}
		return fmt.Errorf("snapshot v1 sem commit")
	case BatchSnapshotVersion, MultiSnapshotVersion:
		if len(snapshot.Repositories) == 0 {
			return fmt.Errorf("snapshot v%d sem repositórios", snapshot.Version)
		}
		databases := make(map[string]bool)
		for _, db := range snapshot.Databases {
			if db.ID == "" || databases[db.ID] {
				return fmt.Errorf("identificador de banco inválido ou duplicado no snapshot")
			}
			databases[db.ID] = true
		}
		repositories := make(map[string]Repository)
		for _, repo := range snapshot.Repositories {
			_, duplicate := repositories[repo.ID]
			if repo.ID == "" || duplicate {
				return fmt.Errorf("repositório inválido ou duplicado no snapshot")
			}
			for _, id := range repo.DatabaseIDs() {
				if !databases[id] {
					return fmt.Errorf("repositório inválido ou duplicado no snapshot")
				}
			}
			repositories[repo.ID] = repo
		}
		for _, route := range snapshot.Routes {
			repo, found := repositories[route.Repository]
			if !found || route.Database != "" && !repo.Uses(route.Database) ||
				snapshot.Version == BatchSnapshotVersion && repo.Database != route.Database {
				return fmt.Errorf("rota com fonte incompatível no snapshot v%d", snapshot.Version)
			}
			for _, access := range route.Accesses {
				if access.Database != "" && !repo.Uses(access.Database) {
					return fmt.Errorf("acesso a banco não ligado ao repositório no snapshot")
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("versão de snapshot incompatível: %d", snapshot.Version)
	}
}
