package postgres

import (
	"slices"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

func (p *ddlParser) partition(c *cursor, name tableName, source analysis.Source) (*table, error) {
	if err := c.need("of"); err != nil {
		return nil, err
	}
	parent, err := c.tableName()
	if err != nil {
		return nil, err
	}
	if c.take("(") {
		for {
			item := itemCursor(c)
			if item.end() {
				return nil, c.problem("expected partition column or constraint")
			}
			if !c.take(",") {
				break
			}
		}
		if err := c.need(")"); err != nil {
			return nil, err
		}
		p.gap(source, "Alterações locais de colunas ou restrições da partição ficaram fora do catálogo.")
	}
	if !(c.take("default") || c.take("for") && c.take("values") && !c.end()) {
		return nil, c.problem("expected DEFAULT or FOR VALUES partition bounds")
	}
	// Bound expressions and options do not change inherited column names.
	c.pos = len(c.tokens)
	ref := parent.ref()
	return &table{has: make(map[string]bool), parent: &parent, meta: analysis.Table{
		Name: name.name, Source: source, PartitionOf: &ref, Columns: []analysis.Column{},
	}}, nil
}

func (p *ddlParser) resolvePartitions() {
	type resolution uint8
	const (
		resolving resolution = iota + 1
		resolved
		missing
	)
	state := make(map[tableName]resolution)
	primary := make(map[tableName][]constraint)
	for _, key := range p.constraints {
		if key.kind == "primary" {
			primary[key.table] = append(primary[key.table], key)
		}
	}
	var visit func(tableName) bool
	visit = func(name tableName) bool {
		entry := p.tables[name]
		if entry == nil {
			return false
		}
		switch state[name] {
		case resolved:
			return true
		case resolving, missing:
			return false
		}
		state[name] = resolving
		if entry.parent != nil {
			parent := *entry.parent
			if !visit(parent) {
				p.gap(entry.meta.Source, "Colunas da partição indisponíveis. Tabela pai não resolvida: "+parent.String()+".")
				state[name] = missing
				return false
			}
			base := p.tables[parent]
			entry.columns = slices.Clone(base.columns)
			entry.meta.Columns = slices.Clone(base.meta.Columns)
			for _, column := range entry.columns {
				entry.has[column] = true
			}
		}
		for _, key := range primary[name] {
			if hasFields(entry, key.fields) {
				for i, column := range entry.meta.Columns {
					if slices.Contains(key.fields, column.Name) {
						entry.meta.Columns[i].Nullable = false
					}
				}
			}
		}
		state[name] = resolved
		return true
	}
	for _, name := range p.tableNames {
		visit(name)
	}
}
