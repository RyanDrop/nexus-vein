package localmcp

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type CatalogFilter struct {
	Analysis string `json:"analysis,omitempty" jsonschema:"Nome ou id da análise salva; substitui o padrão apenas nesta chamada"`
	Database string `json:"database,omitempty" jsonschema:"Id do banco; omita para listar origens ou selecionar uma tabela sem ambiguidade"`
	Schema   string `json:"schema,omitempty" jsonschema:"Nome do schema; padrão public ao consultar uma tabela"`
	Table    string `json:"table,omitempty" jsonschema:"Nome exato da tabela; omita para obter um índice enxuto"`
}

type CatalogResult struct {
	AnalysisVersion int               `json:"analysis_version"`
	Hint            string            `json:"hint,omitempty"`
	Databases       []CatalogDatabase `json:"databases"`
	Database        *CatalogDatabase  `json:"database,omitempty"`
}

type CatalogDatabase struct {
	analysis.Database
	Schemas         []SchemaIndex `json:"schemas,omitempty"`
	DiagnosticCount int           `json:"diagnostic_count"`
}

type SchemaIndex struct {
	Name              string         `json:"name"`
	Tables            []string       `json:"tables"`
	WithoutPrimaryKey []string       `json:"without_primary_key"`
	Partitions        map[string]int `json:"partitions,omitempty"`
}

func inspectCatalog(saved analysis.Snapshot, filter CatalogFilter) (CatalogResult, error) {
	list := saved.DatabaseList()
	result := CatalogResult{AnalysisVersion: saved.Version, Databases: []CatalogDatabase{}}
	if filter.Table == "" {
		result.Hint = "Para ver uma partição, chame inspect_catalog com table."
		if filter.Database != "" {
			db, err := selectDatabase(saved, filter.Database)
			if err != nil {
				return CatalogResult{}, err
			}
			list = []analysis.Database{db}
		}
		for _, db := range list {
			if filter.Schema != "" && !containsSchema(db.Catalog, filter.Schema) {
				continue
			}
			entry := CatalogDatabase{Database: db}
			if entry.ID == "" {
				entry.ID = "postgresql"
			}
			if db.Catalog != nil {
				entry.DiagnosticCount = len(db.Catalog.Diagnostics)
				for _, schema := range db.Catalog.Schemas {
					if filter.Schema != "" && schema.Name != filter.Schema {
						continue
					}
					index := SchemaIndex{Name: schema.Name, Tables: []string{}, WithoutPrimaryKey: []string{}, Partitions: map[string]int{}}
					for _, table := range schema.Tables {
						if table.PartitionOf != nil {
							index.Partitions[table.PartitionOf.Schema+"."+table.PartitionOf.Table]++
							continue
						}
						index.Tables = append(index.Tables, fmt.Sprintf("%s (%d colunas)", table.Name, len(table.Columns)))
						primary := false
						for _, key := range table.Keys {
							primary = primary || key.Kind == "primary"
						}
						if !primary {
							index.WithoutPrimaryKey = append(index.WithoutPrimaryKey, table.Name)
						}
					}
					entry.Schemas = append(entry.Schemas, index)
				}
			} else if entry.Problem == "" {
				entry.Problem = "Catálogo de DDL indisponível neste snapshot. Execute uma nova análise com DDL."
			}
			entry.Catalog = nil
			result.Databases = append(result.Databases, entry)
		}
		if filter.Schema != "" && len(result.Databases) == 0 {
			return CatalogResult{}, fmt.Errorf("schema %q não encontrado no catálogo", filter.Schema)
		}
		return result, nil
	}
	for _, database := range list {
		database.Catalog = nil
		if database.ID == "" {
			database.ID = "postgresql"
		}
		result.Databases = append(result.Databases, CatalogDatabase{Database: database})
	}
	if filter.Schema == "" {
		filter.Schema = "public"
	}
	var chosen analysis.Database
	if filter.Database == "" && len(list) > 1 {
		var candidates []string
		for _, db := range list {
			if containsTable(db.Catalog, analysis.TableRef{Schema: filter.Schema, Table: filter.Table}) {
				chosen = db
				candidates = append(candidates, db.ID)
			}
		}
		if len(candidates) != 1 {
			return CatalogResult{}, fmt.Errorf("informe database para selecionar o catálogo (correspondências: %s)", strings.Join(candidates, ", "))
		}
	} else {
		database, err := selectDatabase(saved, filter.Database)
		if err != nil {
			return CatalogResult{}, err
		}
		chosen = database
	}
	if chosen.ID == "" {
		chosen.ID = "postgresql"
	}
	if chosen.Catalog == nil {
		if chosen.Problem == "" {
			chosen.Problem = "Catálogo de DDL indisponível neste snapshot. Execute uma nova análise com DDL."
		}
		result.Database = &CatalogDatabase{Database: chosen}
		return result, nil
	}
	ref := analysis.TableRef{Schema: filter.Schema, Table: filter.Table}
	found := chosen.Catalog.FindTable(ref)
	if found == nil {
		return CatalogResult{}, fmt.Errorf("objeto %s %s não encontrado no catálogo de %s", filter.Schema, filter.Table, chosen.ID)
	}
	filtered := analysis.Catalog{
		Schemas:     []analysis.Schema{{Name: filter.Schema, Tables: []analysis.Table{*found}}},
		ForeignKeys: []analysis.ForeignKey{},
	}
	for _, key := range chosen.Catalog.ForeignKeys {
		if matchesRef(key.From, filter) || matchesRef(key.To, filter) {
			filtered.ForeignKeys = append(filtered.ForeignKeys, key)
		}
	}
	for _, diagnostic := range chosen.Catalog.Diagnostics {
		if mentionsTable(diagnostic.Message, filter.Table) {
			filtered.Diagnostics = append(filtered.Diagnostics, diagnostic)
		}
	}
	chosen.Catalog = &filtered
	result.Database = &CatalogDatabase{Database: chosen, DiagnosticCount: len(chosen.Catalog.Diagnostics)}
	return result, nil
}

// Match a complete SQL identifier token, case-insensitively. Underscores,
// Unicode letters/digits and dollar signs belong to identifiers, so orders
// does not match old_orders, orders_archive or orders$archive. Quoting and
// schema qualification delimit tokens. No DDL files are read by the MCP.
func mentionsTable(message, table string) bool {
	for _, token := range strings.FieldsFunc(message, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$'
	}) {
		if strings.EqualFold(token, table) {
			return true
		}
	}
	return false
}

func selectDatabase(saved analysis.Snapshot, id string) (analysis.Database, error) {
	list := saved.DatabaseList()
	if id == "" && len(list) == 1 {
		return list[0], nil
	}
	for _, candidate := range list {
		if candidate.ID == id || candidate.ID == "" && id == "postgresql" {
			return candidate, nil
		}
	}
	return analysis.Database{}, fmt.Errorf("banco %q não encontrado ou não selecionado. Consulte inspect_catalog para listar as origens", id)
}

func matchesRef(ref analysis.TableRef, filter CatalogFilter) bool {
	return ref.Schema == filter.Schema && (filter.Table == "" || ref.Table == filter.Table)
}

func containsTable(catalog *analysis.Catalog, ref analysis.TableRef) bool {
	return catalog != nil && catalog.FindTable(ref) != nil
}

func containsSchema(catalog *analysis.Catalog, name string) bool {
	if catalog != nil {
		for _, schema := range catalog.Schemas {
			if schema.Name == name {
				return true
			}
		}
	}
	return false
}
