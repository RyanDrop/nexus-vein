// Package analysis defines the versioned result shared by NexusVein's consumers.
package analysis

const (
	SnapshotVersion      = 1
	BatchSnapshotVersion = 2
	// MultiSnapshotVersion lets a repository use several databases. Each access
	// records the database that owns its table.
	MultiSnapshotVersion = 3
)

type InputStatus string

const (
	Ready      InputStatus = "ready"
	PendingDDL InputStatus = "pending_ddl"
	Failed     InputStatus = "failed"
)

type Repository struct {
	ID               string      `json:"id"`
	Database         string      `json:"database,omitempty"`
	Databases        []string    `json:"databases,omitempty"`
	Branch           string      `json:"branch,omitempty"`
	Commit           string      `json:"commit,omitempty"`
	WorkingTreeDirty bool        `json:"working_tree_dirty,omitempty"`
	Status           InputStatus `json:"status"`
	Problem          string      `json:"problem,omitempty"`
	// Unsupported names the HTTP router found when no route could be read.
	Unsupported string `json:"unsupported,omitempty"`
}

type Database struct {
	Catalog   *Catalog    `json:"catalog,omitempty"`
	ID        string      `json:"id"`
	DDLSHA256 string      `json:"ddl_sha256,omitempty"`
	Files     []string    `json:"files,omitempty"`
	Status    InputStatus `json:"status"`
	Problem   string      `json:"problem,omitempty"`
}

// Snapshot stores legacy single-source analyses and version 2 batch analyses.
type Snapshot struct {
	Catalog          *Catalog     `json:"catalog,omitempty"`
	Repositories     []Repository `json:"repositories,omitempty"`
	Databases        []Database   `json:"databases,omitempty"`
	Version          int          `json:"version"`
	Commit           string       `json:"commit,omitempty"`
	WorkingTreeDirty bool         `json:"working_tree_dirty,omitempty"`
	DDLSHA256        string       `json:"ddl_sha256,omitempty"`
	Routes           []Route      `json:"routes"`
	Diagnostics      []Diagnostic `json:"diagnostics,omitempty"`
}

type Route struct {
	Origin      string          `json:"origin,omitempty"`
	Handler     *Source         `json:"handler,omitempty"`
	Steps       []CodeStep      `json:"steps,omitempty"`
	Repository  string          `json:"repository,omitempty"`
	Database    string          `json:"database,omitempty"`
	Method      string          `json:"method"`
	Path        string          `json:"path"`
	Summary     string          `json:"summary,omitempty"`
	Source      Source          `json:"source"`
	Coverage    Coverage        `json:"coverage"`
	Accesses    []Access        `json:"accesses"`
	Queries     []QueryEvidence `json:"queries,omitempty"`
	Diagnostics []Diagnostic    `json:"diagnostics,omitempty"`
}

// QueryEvidence is the text of a query the analyzer read, so readers can see how a table is used.
type QueryEvidence struct {
	Source    Source    `json:"source"`
	Function  string    `json:"function,omitempty"` // Function that runs the query, such as "repositories.(*OrderRepository).List".
	Kind      string    `json:"kind"`               // "sql" or "gorm".
	Statement Statement `json:"statement,omitempty"`
	Text      string    `json:"text"`
	Static    bool      `json:"static"` // False when only a prefix or the static pieces are known.
}

// CodeStep names a function inspected while tracing an HTTP route.
type CodeStep struct {
	Symbol string `json:"symbol"`
	Source Source `json:"source"`
}

type Coverage string

const (
	Resolved   Coverage = "resolved"
	Partial    Coverage = "partial"
	Unresolved Coverage = "unresolved"
)

// Source points to a line in a file relative to the input repository.
type Source struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

type Access struct {
	Database  string      `json:"database,omitempty"`
	Statement Statement   `json:"statement"`
	Schema    string      `json:"schema"`
	Table     string      `json:"table"`
	Source    Source      `json:"source"`
	Columns   []ColumnUse `json:"columns"`
}

type Statement string

const (
	Select Statement = "select"
	Insert Statement = "insert"
	Update Statement = "update"
	Delete Statement = "delete"
)

type ColumnUse struct {
	Name string     `json:"name"`
	Role ColumnRole `json:"role"`
}

type ColumnRole string

const (
	Projection ColumnRole = "projection"
	Filter     ColumnRole = "filter"
	Join       ColumnRole = "join"
	Write      ColumnRole = "write"
	Sort       ColumnRole = "sort"
)

type Diagnostic struct {
	Repository string `json:"repository,omitempty"`
	Message    string `json:"message"`
	Source     Source `json:"source"`
}

// DatabaseIDs lists the databases a repository reads, for every snapshot version.
func (repo Repository) DatabaseIDs() []string {
	if len(repo.Databases) > 0 {
		return repo.Databases
	}
	if repo.Database != "" {
		return []string{repo.Database}
	}
	return nil
}

// Uses reports whether the repository is linked to the database.
func (repo Repository) Uses(database string) bool {
	for _, id := range repo.DatabaseIDs() {
		if id == database {
			return true
		}
	}
	return false
}

// AccessDatabase returns the database that owns the table of an access.
func (route Route) AccessDatabase(access Access) string {
	if access.Database != "" {
		return access.Database
	}
	return route.Database
}

// Uses reports whether the route belongs to the database or touches one of its tables.
func (route Route) Uses(database string) bool {
	if route.Database == database {
		return true
	}
	for _, access := range route.Accesses {
		if access.Database == database {
			return true
		}
	}
	return false
}
