package postgres

import (
	"fmt"
	"sort"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type constraint struct {
	table  tableName
	target tableName
	fields []string
	remote []string
	kind   string
	name   string
	source analysis.Source
}

func isTableConstraint(c *cursor) bool {
	return c.peek("constraint") || c.peek("primary") || c.peek("unique") ||
		c.peek("foreign") || c.peek("check") || c.peek("exclude")
}

func columnModifier(c *cursor) bool {
	return isTableConstraint(c) || c.peek("not") || c.peek("null") ||
		c.peek("default") || c.peek("references") || c.peek("generated") || c.peek("collate")
}

func (p *ddlParser) column(c *cursor, table tableName, source analysis.Source) (analysis.Column, error) {
	name, err := c.name()
	if err != nil {
		return analysis.Column{}, err
	}
	if c.end() || columnModifier(c) || c.tokens[c.pos].kind != word && c.tokens[c.pos].kind != quotedName {
		return analysis.Column{}, c.problem("column " + name + " requires a type")
	}
	column := analysis.Column{Name: name, Type: p.rawText(modifierValue(c, false)), Nullable: true, Source: source}
	var constraintName string
	for !c.end() {
		keySource := p.evidence(c.tokens[c.pos].at)
		key := constraint{table: table, fields: []string{name}, name: constraintName, source: keySource}
		switch {
		case c.take("constraint"):
			constraintName, err = c.name()
			if err != nil {
				return analysis.Column{}, err
			}
			continue
		case c.take("not"):
			if err := c.need("null"); err != nil {
				return analysis.Column{}, err
			}
			column.Nullable = false
		case c.take("null"):
			column.Nullable = true
		case c.take("default"):
			value := modifierValue(c, true)
			if len(value) == 0 {
				return analysis.Column{}, c.problem("expected DEFAULT value")
			}
			column.Default = p.rawText(value)
		case c.take("primary"):
			if err := c.need("key"); err != nil {
				return analysis.Column{}, err
			}
			key.kind = "primary"
			p.constraints = append(p.constraints, key)
			skipKeyOptions(c)
		case c.take("unique"):
			key.kind = "unique"
			p.constraints = append(p.constraints, key)
			skipKeyOptions(c)
		case c.take("references"):
			if err := key.reference(c); err != nil {
				return analysis.Column{}, err
			}
			p.constraints = append(p.constraints, key)
			skipKeyOptions(c)
		case c.take("generated"):
			for _, part := range modifierValue(c, false) {
				if part.kind == word && part.text == "identity" {
					column.Nullable = false
				}
			}
		case c.take("check"):
			modifierValue(c, false)
			p.gap(keySource, "Restrição CHECK não exibida no catálogo.")
		case c.take("collate"):
			if _, err := c.tableName(); err != nil {
				return analysis.Column{}, err
			}
		default:
			p.gap(keySource, "Modificador de coluna fora do recorte do catálogo.")
			c.pos++
		}
		constraintName = ""
	}
	return column, nil
}

func modifierValue(c *cursor, allowNull bool) []token {
	start, depth, cases := c.pos, 0, 0
	for !c.end() {
		if depth == 0 && cases == 0 && columnModifier(c) &&
			!(allowNull && c.pos == start && c.peek("null")) {
			break
		}
		switch {
		case c.peek("("):
			depth++
		case c.peek(")"):
			depth--
		case c.peek("case"):
			cases++
		case c.peek("end") && cases > 0:
			cases--
		}
		c.pos++
	}
	return c.tokens[start:c.pos]
}

func (p *ddlParser) readTableConstraint(c *cursor, table tableName, source analysis.Source) error {
	key := constraint{table: table, source: source}
	if c.take("constraint") {
		name, err := c.name()
		if err != nil {
			return err
		}
		key.name = name
	}
	var err error
	switch {
	case c.take("primary"):
		key.kind = "primary"
		err = c.need("key")
	case c.take("unique"):
		key.kind = "unique"
		if c.take("nulls") {
			c.take("not")
			err = c.need("distinct")
		}
	case c.take("foreign"):
		key.kind = "foreign"
		err = c.need("key")
	default:
		p.gap(source, "Restrição de tabela fora do recorte do catálogo.")
		return nil
	}
	if err != nil {
		return err
	}
	key.fields, err = nameList(c)
	if err != nil {
		return err
	}
	if key.kind == "foreign" {
		if err := c.need("references"); err != nil {
			return err
		}
		if err := key.reference(c); err != nil {
			return err
		}
	}
	p.constraints = append(p.constraints, key)
	skipKeyOptions(c)
	if !c.end() {
		p.gap(source, "Cláusulas adicionais da restrição não foram catalogadas.")
	}
	return nil
}

func (key *constraint) reference(c *cursor) error {
	key.kind = "foreign"
	var err error
	key.target, err = c.tableName()
	if err != nil {
		return err
	}
	if c.peek("(") {
		key.remote, err = nameList(c)
	}
	return err
}

func nameList(c *cursor) ([]string, error) {
	if err := c.need("("); err != nil {
		return nil, err
	}
	var fields []string
	for {
		name, err := c.name()
		if err != nil {
			return nil, err
		}
		fields = append(fields, name)
		if !c.take(",") {
			break
		}
	}
	return fields, c.need(")")
}

func skipKeyOptions(c *cursor) {
	for !c.end() {
		switch {
		case c.take("match"):
			if !c.end() {
				c.pos++
			}
		case c.take("on"):
			if !c.take("delete") && !c.take("update") {
				return
			}
			switch {
			case c.take("no"):
				c.take("action")
			case c.take("set"):
				if !c.take("null") {
					c.take("default")
				}
				if c.peek("(") {
					_, _ = nameList(c)
				}
			default:
				if !c.take("cascade") {
					c.take("restrict")
				}
			}
		case c.take("deferrable"):
		case c.peek("not") && c.pos+1 < len(c.tokens) && c.tokens[c.pos+1].kind == word &&
			(c.tokens[c.pos+1].text == "deferrable" || c.tokens[c.pos+1].text == "valid"):
			c.pos += 2
		case c.take("initially"):
			if !c.take("immediate") {
				c.take("deferred")
			}
		default:
			return
		}
	}
}

func (p *ddlParser) finish() {
	p.resolvePartitions()
	for _, key := range p.constraints {
		if key.kind == "foreign" {
			continue
		}
		t := p.tables[key.table]
		if !hasFields(t, key.fields) {
			p.gap(key.source, "Colunas da restrição não foram encontradas em "+key.table.String()+".")
			continue
		}
		t.meta.Keys = append(t.meta.Keys, analysis.Key{Name: key.name, Kind: key.kind, Columns: key.fields, Source: key.source})
		if key.kind == "primary" {
			for i, col := range t.meta.Columns {
				for _, field := range key.fields {
					if col.Name == field {
						t.meta.Columns[i].Nullable = false
					}
				}
			}
		}
	}
	for _, key := range p.constraints {
		if key.kind == "foreign" {
			p.finishForeignKey(key)
		}
	}
	bySchema := make(map[string][]analysis.Table)
	var names []string
	for name := range p.schemas {
		names = append(names, name)
		bySchema[name] = []analysis.Table{}
	}
	for name, table := range p.tables {
		bySchema[name.schema] = append(bySchema[name.schema], table.meta)
	}
	sort.Strings(names)
	for _, name := range names {
		tables := bySchema[name]
		sort.Slice(tables, func(i, j int) bool { return tables[i].Name < tables[j].Name })
		p.metadata.Schemas = append(p.metadata.Schemas, analysis.Schema{Name: name, Tables: tables})
	}
}

func (p *ddlParser) finishForeignKey(key constraint) {
	target := p.tables[key.target]
	if len(key.remote) == 0 && target != nil {
		for _, referenced := range target.meta.Keys {
			if referenced.Kind == "primary" {
				key.remote = referenced.Columns
				break
			}
		}
	}
	resolved := len(key.fields) == len(key.remote) && hasFields(p.tables[key.table], key.fields) && hasFields(target, key.remote)
	p.metadata.ForeignKeys = append(p.metadata.ForeignKeys, analysis.ForeignKey{
		Name: key.name, From: key.table.ref(), To: key.target.ref(),
		FromFields: key.fields, ToFields: key.remote, Resolved: resolved, Source: key.source,
	})
	if !resolved {
		p.gap(key.source, fmt.Sprintf("Chave estrangeira de %s para %s com tabela ou colunas não resolvidas.", key.table, key.target))
	}
}

func hasFields(table *table, fields []string) bool {
	if table == nil || len(fields) == 0 {
		return false
	}
	for _, field := range fields {
		if !table.has[field] {
			return false
		}
	}
	return true
}
