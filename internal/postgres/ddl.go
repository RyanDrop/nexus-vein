// Package postgres links a bounded subset of PostgreSQL SQL to a DDL snapshot.
package postgres

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type tableName struct {
	schema string
	name   string
}

func (t tableName) String() string { return t.schema + "." + t.name }

func (t tableName) ref() analysis.TableRef {
	return analysis.TableRef{Schema: t.schema, Table: t.name}
}

type table struct {
	parent  *tableName
	columns []string
	has     map[string]bool
	meta    analysis.Table
}

type ParsedCatalog struct {
	Metadata *analysis.Catalog
	SHA256   string
	tables   map[tableName]*table
}

type ddlParser struct {
	tableNames  []tableName
	tables      map[tableName]*table
	schemas     map[string]bool
	constraints []constraint
	metadata    *analysis.Catalog
	input       string
	segments    []segment
	lineBreaks  []int
}

// segment marks where one DDL file starts inside the joined parser input.
type segment struct {
	start     int
	firstLine int
	file      string
}

// DDLFile is one file of a database schema, read in the order given.
type DDLFile struct {
	Name string
	Raw  []byte
}

func (c *cursor) tableName() (tableName, error) {
	first, err := c.name()
	if err != nil {
		return tableName{}, err
	}
	if c.take(".") {
		second, err := c.name()
		return tableName{first, second}, err
	}
	return tableName{"public", first}, nil
}

func ParseCatalog(raw []byte, filename string) (*ParsedCatalog, error) {
	return ParseCatalogFiles([]DDLFile{{Name: filename, Raw: raw}})
}

// ParseCatalogFiles reads several DDL files as one schema. A statement never
// spans two files, and every source keeps the line of its own file.
func ParseCatalogFiles(files []DDLFile) (*ParsedCatalog, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("read PostgreSQL DDL: no DDL file")
	}
	var joined strings.Builder
	var segments []segment
	digest := sha256.New()
	for i, file := range files {
		if i > 0 {
			joined.WriteString("\n;\n")
		}
		segments = append(segments, segment{start: joined.Len(), file: filepath.Base(file.Name)})
		joined.Write(file.Raw)
		if len(files) > 1 {
			fmt.Fprintf(digest, "%s\x00%d\x00", filepath.Base(file.Name), len(file.Raw))
		}
		digest.Write(file.Raw)
	}
	input := joined.String()
	tokens, err := lex(input)
	if err != nil {
		return nil, fmt.Errorf("read PostgreSQL DDL: %w", err)
	}
	p := ddlParser{
		tables: make(map[tableName]*table), schemas: make(map[string]bool),
		metadata: &analysis.Catalog{Schemas: []analysis.Schema{}, ForeignKeys: []analysis.ForeignKey{}},
		input:    input, segments: segments,
	}
	for i, r := range input {
		if r == '\n' {
			p.lineBreaks = append(p.lineBreaks, i)
		}
	}
	for i := range p.segments {
		p.segments[i].firstLine = sort.SearchInts(p.lineBreaks, p.segments[i].start) + 1
	}
	for begin := 0; begin < len(tokens); {
		end := begin
		for end < len(tokens) && !(tokens[end].kind == symbol && tokens[end].text == ";") {
			end++
		}
		if end != begin {
			if err := p.statement(tokens[begin:end]); err != nil {
				return nil, fmt.Errorf("read PostgreSQL DDL: %w", err)
			}
		}
		begin = end + 1
	}
	if len(p.tables) == 0 && len(p.schemas) == 0 {
		return nil, fmt.Errorf("read PostgreSQL DDL: DDL contains no supported CREATE TABLE or CREATE SCHEMA statements")
	}
	p.finish()
	return &ParsedCatalog{Metadata: p.metadata, SHA256: fmt.Sprintf("%x", digest.Sum(nil)), tables: p.tables}, nil
}

func (p *ddlParser) evidence(offset int) analysis.Source {
	seg := p.segments[0]
	for _, candidate := range p.segments[1:] {
		if candidate.start > offset {
			break
		}
		seg = candidate
	}
	line := sort.SearchInts(p.lineBreaks, offset) + 1
	return analysis.Source{File: seg.file, Line: line - seg.firstLine + 1}
}

// Stats summarizes a parsed catalog for the workspace editor.
func (catalog *ParsedCatalog) Stats() (tables, schemas, gaps int) {
	for _, schema := range catalog.Metadata.Schemas {
		tables += len(schema.Tables)
	}
	return tables, len(catalog.Metadata.Schemas), len(catalog.Metadata.Diagnostics)
}

func (p *ddlParser) gap(source analysis.Source, message string) {
	p.metadata.Diagnostics = append(p.metadata.Diagnostics, analysis.Diagnostic{Source: source, Message: message})
}

func (p *ddlParser) statement(tokens []token) error {
	c := cursor{tokens: tokens}
	source := p.evidence(tokens[0].at)
	switch {
	case c.take("create"):
		switch {
		case c.take("schema"):
			if err := c.ifNotExists(); err != nil {
				return err
			}
			name, err := c.name()
			if err != nil {
				return err
			}
			p.schemas[name] = true
			if !c.end() && !c.peek("authorization") {
				p.gap(source, "Declaração de schema contém cláusulas fora do recorte.")
			}
		case c.take("table"):
			if err := c.ifNotExists(); err != nil {
				return err
			}
			name, err := c.tableName()
			if err != nil {
				return err
			}
			if _, exists := p.tables[name]; exists {
				return fmt.Errorf("duplicate table %s", name)
			}
			var definition *table
			if c.take("partition") {
				definition, err = p.partition(&c, name, source)
			} else {
				definition, err = p.tableDefinition(&c, name, source)
			}
			if err != nil {
				return fmt.Errorf("table %s: %w", name, err)
			}
			p.tables[name], p.schemas[name.schema] = definition, true
			p.tableNames = append(p.tableNames, name)
			if !c.end() {
				p.gap(source, "Cláusulas adicionais da tabela ficaram fora do catálogo.")
			}
		default:
			c.take("or")
			c.take("replace")
			c.take("unique")
			switch {
			case c.peek("materialized"), c.peek("view"):
				p.gap(source, "View fora do catálogo: consultas que a usam ficam sem colunas conhecidas.")
			case c.peek("index"), c.peek("sequence"), c.peek("function"), c.peek("procedure"), c.peek("trigger"),
				c.peek("extension"), c.peek("aggregate"), c.peek("operator"), c.peek("collation"), c.peek("publication"),
				c.peek("policy"), c.peek("rule"), c.peek("statistics"), c.peek("event"), c.peek("cast"):
				// These objects never change which tables and columns exist.
			default:
				p.gap(source, "Comando CREATE fora do recorte do catálogo.")
			}
		}
	case c.take("alter") && c.take("table"):
		if c.take("if") {
			if err := c.need("exists"); err != nil {
				return err
			}
		}
		c.take("only")
		name, err := c.tableName()
		if err != nil {
			return err
		}
		if c.take("owner") {
			return nil
		}
		if c.take("add") && isTableConstraint(&c) {
			return p.readTableConstraint(&c, name, source)
		}
		p.gap(source, "Alteração de tabela fora do recorte do catálogo.")
	case c.peek("grant"), c.peek("revoke"):
		// Permissions do not alter the catalog structure.
	case c.peek("set"), c.peek("comment"):
		// Standalone dump settings and comments do not alter the catalog structure.
		if c.peek("set") && len(tokens) > 1 && tokens[1].text == "search_path" {
			p.gap(source, "SET search_path não foi aplicado. Use nomes qualificados no DDL.")
		}
	default:
		p.gap(source, "Comando DDL fora do recorte do catálogo.")
	}
	return nil
}

func (c *cursor) ifNotExists() error {
	if !c.take("if") {
		return nil
	}
	if err := c.need("not"); err != nil {
		return err
	}
	return c.need("exists")
}

func (p *ddlParser) tableDefinition(c *cursor, name tableName, source analysis.Source) (*table, error) {
	if err := c.need("("); err != nil {
		return nil, err
	}
	result := &table{has: make(map[string]bool), meta: analysis.Table{
		Name: name.name, Source: source, Columns: []analysis.Column{},
	}}
	for !c.take(")") {
		item := itemCursor(c)
		if item.end() {
			return nil, c.problem("expected column definition")
		}
		origin := p.evidence(item.tokens[0].at)
		if isTableConstraint(&item) {
			if err := p.readTableConstraint(&item, name, origin); err != nil {
				return nil, err
			}
		} else if item.peek("like") {
			p.gap(origin, "Colunas herdadas com LIKE não estão no catálogo.")
		} else {
			column, err := p.column(&item, name, origin)
			if err != nil {
				return nil, err
			}
			if result.has[column.Name] {
				return nil, fmt.Errorf("duplicate column %s", column.Name)
			}
			result.columns = append(result.columns, column.Name)
			result.has[column.Name] = true
			result.meta.Columns = append(result.meta.Columns, column)
		}
		if !c.take(",") {
			if err := c.need(")"); err != nil {
				return nil, err
			}
			break
		}
		if c.peek(")") {
			return nil, c.problem("expected definition after comma")
		}
	}
	return result, nil
}

func itemCursor(c *cursor) cursor {
	start, depth := c.pos, 0
	for !c.end() && !(depth == 0 && (c.peek(",") || c.peek(")"))) {
		switch {
		case c.peek("("):
			depth++
		case c.peek(")"):
			depth--
		}
		c.pos++
	}
	return cursor{tokens: c.tokens[start:c.pos]}
}

func (p *ddlParser) rawText(tokens []token) string {
	if len(tokens) == 0 {
		return ""
	}
	last := tokens[len(tokens)-1]
	end := last.at + len(last.text)
	if last.kind == literal || last.kind == quotedName {
		_, end, _ = quoted(p.input, last.at, p.input[last.at])
	} else if last.kind == word {
		end = last.at
		for end < len(p.input) {
			r, width := utf8.DecodeRuneInString(p.input[end:])
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' {
				break
			}
			end += width
		}
	}
	return strings.TrimSpace(p.input[tokens[0].at:end])
}
