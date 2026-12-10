package workspace

import (
	"path/filepath"
	"testing"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func TestAgentRouteEvidenceAndDDL(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "route.go"), "package fixture\n// handler\n")
	checker := evidenceChecker{root: root, lines: map[string]int{}}
	entry := agentRoute{Method: "GET", Path: "/group/item", Source: analysis.Source{File: "route.go", Line: 2}}
	entry.Steps = []analysis.CodeStep{{Symbol: "Repository.Lookup", Source: entry.Source}}
	repository := analysis.Repository{ID: "api", Database: "shop"}
	route, err := qualifyRoute(entry, repository, nil, &checker)
	if err != nil || route.Coverage != analysis.Unresolved || route.Origin != agentOrigin || route.Repository != "api" {
		t.Fatalf("unexpected agent route: %+v %v", route, err)
	}
	if len(route.Steps) != 1 || route.Steps[0] != entry.Steps[0] {
		t.Fatalf("route lost its code step: %+v", route.Steps)
	}
	entry.Steps[0].Source.Line = 3
	if _, err := qualifyRoute(entry, repository, nil, &checker); err == nil {
		t.Fatal("accepted an out-of-range code step")
	}
	entry.Steps[0].Source.Line = 2
	entry.Source.Line = 3
	if _, err := qualifyRoute(entry, repository, nil, &checker); err == nil {
		t.Fatal("accepted an out-of-range source line")
	}
	entry.Source.Line = 2
	entry.Accesses = []analysis.Access{{Statement: analysis.Select, Schema: "public", Table: "orders", Source: entry.Source}}
	if _, err := qualifyRoute(entry, repository, nil, &checker); err == nil {
		t.Fatal("accepted an unverified database access")
	}
}
