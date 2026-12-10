package postgres

import "github.com/RyanDrop/nexus-vein/internal/analysis"

// InferredLinks indexes single-column primary keys once per call. These links
// are naming evidence only and must never be persisted as declared constraints.
func InferredLinks(catalog *analysis.Catalog) []analysis.ForeignKey {
	links := []analysis.ForeignKey{}
	if catalog == nil {
		return links
	}
	primary := make(map[string][]analysis.TableRef)
	declared := make(map[analysis.TableRef]map[string]bool)
	for _, fk := range catalog.ForeignKeys {
		if declared[fk.From] == nil {
			declared[fk.From] = make(map[string]bool)
		}
		for _, field := range fk.FromFields {
			declared[fk.From][field] = true
		}
	}
	for _, schema := range catalog.Schemas {
		for _, table := range schema.Tables {
			for _, key := range table.Keys {
				if key.Kind == "primary" && len(key.Columns) == 1 {
					primary[key.Columns[0]] = append(primary[key.Columns[0]], analysis.TableRef{Schema: schema.Name, Table: table.Name})
				}
			}
		}
	}
	for _, schema := range catalog.Schemas {
		for _, table := range schema.Tables {
			from := analysis.TableRef{Schema: schema.Name, Table: table.Name}
			for _, column := range table.Columns {
				if declared[from][column.Name] {
					continue
				}
				for _, to := range primary[column.Name] {
					if to != from {
						links = append(links, analysis.ForeignKey{From: from, To: to, FromFields: []string{column.Name}, ToFields: []string{column.Name}, Resolved: true})
					}
				}
			}
		}
	}
	return links
}
