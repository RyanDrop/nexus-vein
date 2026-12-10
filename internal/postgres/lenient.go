package postgres

import (
	"regexp"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/goscan"
)

// lenientPlan reads an ORM query without requiring a complete statement.
// Fragments may hold any PostgreSQL expression: the reader collects the tables
// named after FROM and JOIN and every column reference, skipping functions,
// keywords, literals and aliases. Each subquery is a scope of its own, so a
// reference resolves against the innermost relations first. Derived tables
// and CTEs are opaque relations. A fragment that cannot be tokenized is
// returned as an error after the others are read.
func lenientPlan(query *goscan.ORMQuery) (queryPlan, error) {
	r := &fragmentReader{plan: queryPlan{statement: query.Statement}, ctes: map[string]bool{}}
	if r.plan.statement == "" {
		r.plan.statement = analysis.Select
	}
	r.root = &scopeNode{query: true}
	main := -1
	if query.Table != "" {
		if tokens, err := lex(sanitize(query.Table)); err == nil {
			c := cursor{tokens: tokens}
			if name, err := c.tableName(); err == nil {
				rel := relation{tableName: name}
				c.take("as")
				if !c.end() && (c.tokens[c.pos].kind == word || c.tokens[c.pos].kind == quotedName) {
					rel.alias = c.tokens[c.pos].text
				}
				main = r.addRelation(r.root, rel)
			}
		}
	}
	var problem error
	for _, fragment := range query.Fragments {
		if err := r.read(fragment.Text, fragment.Role); err != nil && problem == nil {
			problem = err
		}
	}
	if main >= 0 {
		rel := r.plan.relations[main]
		qualifier := rel.alias
		if qualifier == "" {
			qualifier = rel.name
		}
		for _, column := range query.Columns {
			r.addRef(r.root, reference{names: []string{qualifier, column.Name}, role: column.Role})
		}
		for _, column := range query.Optional {
			r.addRef(r.root, reference{names: []string{qualifier, column}, role: analysis.Projection, optional: true})
		}
	}
	r.finish()
	return r.plan, problem
}

// sqlKeywords are words that never name a column in an ORM fragment.
var sqlKeywords = map[string]bool{}

func init() {
	for _, word := range strings.Fields(`select from where and or not in is null like ilike between case when then
		else end as on join left right inner outer full cross group by order asc desc having limit offset distinct
		exists any all some true false union intersect except interval with lateral using natural nulls first last
		over partition filter within escape similar to array current_date current_time current_timestamp localtime
		localtimestamp default values set into update insert delete returning fetch next rows only row unknown
		collate at time zone both leading trailing for share nowait skip locked do nothing conflict excluded
		isnull notnull recursive materialized window range preceding following unbounded current ties`) {
		sqlKeywords[word] = true
	}
}

// scopeNode is one parenthesis level. Query levels own the relations of a
// SELECT; other levels, such as function arguments, use the nearest query.
type scopeNode struct {
	parent    *scopeNode
	query     bool
	derived   bool // The level is a subquery used as a table.
	relations []int
}

func (node *scopeNode) queryScope() *scopeNode {
	for node.parent != nil && !node.query {
		node = node.parent
	}
	return node
}

type pendingRef struct {
	ref  reference
	node *scopeNode
}

type fragmentReader struct {
	plan queryPlan
	root *scopeNode
	refs []pendingRef
	ctes map[string]bool
}

func (r *fragmentReader) addRelation(node *scopeNode, rel relation) int {
	if rel.schema == "public" && r.ctes[rel.name] {
		rel.derived = true
	}
	node = node.queryScope()
	r.plan.relations = append(r.plan.relations, rel)
	index := len(r.plan.relations) - 1
	node.relations = append(node.relations, index)
	return index
}

func (r *fragmentReader) addRef(node *scopeNode, ref reference) {
	r.refs = append(r.refs, pendingRef{ref: ref, node: node.queryScope()})
}

// finish gives every reference the relations visible from its scope,
// innermost first, now that each scope declared all of its tables.
func (r *fragmentReader) finish() {
	for _, pending := range r.refs {
		ref := pending.ref
		for node := pending.node; node != nil; node = node.parent {
			if node.query && len(node.relations) > 0 {
				ref.scopes = append(ref.scopes, node.relations)
			}
		}
		if ref.scopes == nil {
			ref.scopes = [][]int{}
		}
		r.plan.refs = append(r.plan.refs, ref)
	}
}

func (r *fragmentReader) read(text string, role analysis.ColumnRole) error {
	tokens, err := lex(sanitize(text))
	if err != nil {
		return err
	}
	node := r.root
	expectRelation, skipName, skipType, derivedAlias, fromList := false, false, false, false, false
	isSymbol := func(i int, text string) bool {
		return i < len(tokens) && tokens[i].kind == symbol && tokens[i].text == text
	}
	isWord := func(i int, text string) bool {
		return i < len(tokens) && tokens[i].kind == word && tokens[i].text == text
	}
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch tok.kind {
		case symbol:
			switch tok.text {
			case "(":
				child := &scopeNode{parent: node, derived: expectRelation}
				expectRelation = false
				node = child
			case ")":
				fromList = false
				if node.parent != nil {
					derivedAlias = node.derived
					node = node.parent
				}
			case "::":
				skipType = true
			case ",":
				// FROM a, b declares b as well.
				expectRelation = fromList
			}
			continue
		case literal, number, parameter, dollarLiteral:
			continue
		}
		if derivedAlias {
			derivedAlias = false
			if isWord(i, "as") {
				i++
				if i >= len(tokens) {
					break
				}
				tok = tokens[i]
			}
			if tok.kind == quotedName || tok.kind == word && !sqlKeywords[tok.text] {
				r.addRelation(node, relation{alias: tok.text, derived: true})
				continue
			}
		}
		if tok.kind == word {
			if skipType {
				skipType = false
				continue
			}
			if sqlKeywords[tok.text] && tok.text != "lateral" && tok.text != "only" && tok.text != "as" {
				fromList = false
			}
			switch tok.text {
			case "select":
				node.query = true
				role = analysis.Projection
				continue
			case "from":
				fromList = false
				if node.query && !(i > 0 && tokens[i-1].kind == word && tokens[i-1].text == "distinct") {
					expectRelation = true
				}
				continue
			case "join", "into", "update":
				expectRelation = true
				if tok.text == "into" {
					role = analysis.Write
				}
				continue
			case "on":
				role = analysis.Join
				continue
			case "where", "having":
				role = analysis.Filter
				continue
			case "order":
				role = analysis.Sort
				continue
			case "group":
				role = analysis.Projection
				continue
			case "set":
				role = analysis.Write
				continue
			case "as":
				skipName = true
				continue
			}
			if sqlKeywords[tok.text] {
				continue
			}
		}
		if skipName {
			skipName = false
			continue
		}
		if isWord(i+1, "as") && isSymbol(i+2, "(") {
			r.ctes[tok.text] = true // WITH name AS (...)
			i++
			continue
		}
		if isSymbol(i+1, "(") && !expectRelation {
			continue // Function call.
		}
		names := []string{tok.text}
		wildcard := false
		for isSymbol(i+1, ".") && i+2 < len(tokens) {
			next := tokens[i+2]
			if next.kind == symbol && next.text == "*" {
				wildcard = true
				i += 2
				break
			}
			if next.kind != word && next.kind != quotedName {
				break
			}
			names = append(names, next.text)
			i += 2
		}
		if expectRelation {
			expectRelation = false
			if wildcard || len(names) > 2 {
				continue
			}
			rel := relation{tableName: tableName{"public", names[0]}}
			if len(names) == 2 {
				rel.tableName = tableName{names[0], names[1]}
			}
			if isWord(i+1, "as") && i+2 < len(tokens) {
				rel.alias = tokens[i+2].text
				i += 2
			} else if i+1 < len(tokens) && (tokens[i+1].kind == word && !sqlKeywords[tokens[i+1].text] || tokens[i+1].kind == quotedName) {
				rel.alias = tokens[i+1].text
				i++
			}
			r.addRelation(node, rel)
			fromList = i > 0 && !inJoin(tokens, i)
			continue
		}
		if wildcard || len(names) > 3 {
			continue
		}
		r.addRef(node, reference{names: names, role: role})
	}
	return nil
}

// inJoin reports whether the relation ending at i was introduced by JOIN,
// whose list never continues after a comma.
func inJoin(tokens []token, i int) bool {
	for j := i; j >= 0; j-- {
		if tokens[j].kind == word {
			switch tokens[j].text {
			case "join":
				return true
			case "from":
				return false
			}
		}
	}
	return false
}

var namedParameter = regexp.MustCompile(`@[A-Za-z_][A-Za-z0-9_]*`)

// sanitize turns named parameters into positional ones and blanks characters
// the lexer rejects, such as the || and ~ operators, since fragments only
// need their names read.
func sanitize(text string) string {
	text = namedParameter.ReplaceAllString(text, "$$1")
	return strings.Map(func(r rune) rune {
		switch r {
		case '|', '&', '~', '^', '@', '#', '?', '{', '}', '\\', '`':
			return ' '
		}
		return r
	}, text)
}
