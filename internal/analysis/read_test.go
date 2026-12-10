package analysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSnapshotV3WithoutQueries(t *testing.T) {
	const legacy = `{"version":3,"repositories":[{"id":"shop","status":"ready"}],"routes":[{"repository":"shop","method":"GET","path":"/orders","source":{"file":"routes.go","line":1},"coverage":"resolved","accesses":[]}]}`
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ReadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Version != MultiSnapshotVersion || len(snapshot.Routes) != 1 || snapshot.Routes[0].Queries != nil {
		t.Fatalf("legacy snapshot: %+v", snapshot)
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"queries"`) {
		t.Fatalf("empty queries must remain optional: %s", encoded)
	}
}
