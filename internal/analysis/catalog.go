package analysis

// Catalog describes declarative PostgreSQL structure independently of code uses.
type Catalog struct {
	Schemas     []Schema     `json:"schemas"`
	ForeignKeys []ForeignKey `json:"foreign_keys"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

type Schema struct {
	Name   string  `json:"name"`
	Tables []Table `json:"tables"`
}

type TableRef struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
}

type Table struct {
	PartitionOf *TableRef `json:"partition_of,omitempty"`
	Name        string    `json:"name"`
	Source      Source    `json:"source"`
	Columns     []Column  `json:"columns"`
	Keys        []Key     `json:"keys,omitempty"`
}

type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Default  string `json:"default,omitempty"`
	Source   Source `json:"source"`
}

type Key struct {
	Name    string   `json:"name,omitempty"`
	Kind    string   `json:"kind"`
	Columns []string `json:"columns"`
	Source  Source   `json:"source"`
}

type ForeignKey struct {
	Name       string   `json:"name,omitempty"`
	From       TableRef `json:"from"`
	To         TableRef `json:"to"`
	FromFields []string `json:"from_fields"`
	ToFields   []string `json:"to_fields,omitempty"`
	Resolved   bool     `json:"resolved"`
	Source     Source   `json:"source"`
}

func (snapshot Snapshot) DatabaseList() []Database {
	if snapshot.Version != SnapshotVersion {
		return snapshot.Databases
	}
	status := PendingDDL
	if snapshot.DDLSHA256 != "" {
		status = Ready
	}
	return []Database{{Status: status, DDLSHA256: snapshot.DDLSHA256, Catalog: snapshot.Catalog}}
}

func (catalog *Catalog) FindTable(ref TableRef) *Table {
	for _, schema := range catalog.Schemas {
		if schema.Name != ref.Schema {
			continue
		}
		for i := range schema.Tables {
			if schema.Tables[i].Name == ref.Table {
				return &schema.Tables[i]
			}
		}
		return nil
	}
	return nil
}
