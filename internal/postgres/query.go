package postgres

import (
	"fmt"
	"strings"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
)

type relation struct {
	tableName
	alias string
	// derived marks a subquery or CTE used as a table: its columns are
	// unknown, so references to it are neither resolved nor reported.
	derived bool
}

type reference struct {
	names    []string
	role     analysis.ColumnRole
	wildcard bool
	// scopes lists the relations visible to the reference, innermost scope
	// first. Nil means every relation of the plan is in one scope.
	scopes [][]int
	// optional references are dropped silently when they do not resolve.
	optional bool
}

type queryPlan struct {
	statement analysis.Statement
	relations []relation
	refs      []reference
	joins     []queryJoin
}

type queryJoin struct {
	relation int
	tokens   []token
}

type queryParser struct {
	cursor
	queryPlan
}

func readQuery(input string, static bool) (queryPlan, error) {
	tokens, err := lex(input)
	if err != nil {
		return queryPlan{}, err
	}
	p := queryParser{cursor: cursor{tokens: tokens}}
	switch {
	case p.take("select"):
		p.statement = analysis.Select
		err = p.selectQuery(static, input)
	case p.take("insert"):
		p.statement = analysis.Insert
		err = p.insertQuery(static)
	case p.take("update"):
		p.statement = analysis.Update
		err = p.updateQuery(static, input)
	default:
		err = p.problem("expected SELECT, INSERT or UPDATE")
	}
	if err != nil {
		return queryPlan{}, err
	}
	if !static {
		p.refs = nil
		return p.queryPlan, nil
	}
	p.take(";")
	if !p.end() {
		return queryPlan{}, p.problem("unsupported SQL clause or extra statement")
	}
	return p.queryPlan, nil
}

func (p *queryParser) addRelation() error {
	name, err := p.tableName()
	if err != nil {
		return err
	}
	rel := relation{tableName: name}
	switch {
	case p.take("as"):
		rel.alias, err = p.name()
	case !p.end() && p.tokens[p.pos].kind == quotedName:
		rel.alias, err = p.name()
	case !p.end() && p.tokens[p.pos].kind == word && !clauseWord(p.tokens[p.pos].text):
		rel.alias, err = p.name()
	}
	if err != nil {
		return err
	}
	p.relations = append(p.relations, rel)
	return nil
}

func clauseWord(text string) bool {
	switch text {
	case "where", "join", "inner", "left", "right", "full", "cross", "on", "order", "limit",
		"group", "having", "union", "offset", "fetch", "for", "window", "returning", "set",
		"values", "using", "natural", "tablesample", "from", "except", "intersect":
		return true
	}
	return false
}

func (p *queryParser) selectQuery(static bool, input string) error {
	p.take("distinct")
	if err := p.projections(); err != nil {
		return err
	}
	if !p.take("from") {
		if static && (p.end() || p.peek(";")) && len(p.refs) == 0 {
			return nil
		}
		return p.problem("expected from")
	}
	if err := p.addRelation(); err != nil {
		return err
	}
	if !static {
		if p.completePrefixKeyword(input, "where") || p.completePrefixKeyword(input, "order") || p.completePrefixKeyword(input, "limit") {
			return nil
		}
		return p.problem("dynamic SQL prefix does not establish the table")
	}
	for p.peek("join") || p.peek("inner") || p.peek("left") || p.peek("right") || p.peek("full") || p.peek("cross") {
		cross := p.take("cross")
		if !cross {
			if p.take("left") || p.take("right") || p.take("full") {
				p.take("outer")
			} else {
				p.take("inner")
			}
		}
		if err := p.need("join"); err != nil {
			return err
		}
		if err := p.addRelation(); err != nil {
			return err
		}
		if !cross {
			if err := p.need("on"); err != nil {
				return err
			}
			start := p.pos
			if err := p.predicate(analysis.Join, 0); err != nil {
				return err
			}
			p.joins = append(p.joins, queryJoin{relation: len(p.relations) - 1, tokens: p.tokens[start:p.pos]})
		} else {
			p.joins = append(p.joins, queryJoin{relation: len(p.relations) - 1})
		}
	}
	if p.take("where") {
		if err := p.predicate(analysis.Filter, 0); err != nil {
			return err
		}
	}
	if p.take("order") {
		if err := p.need("by"); err != nil {
			return err
		}
		for {
			if err := p.operand(analysis.Sort, false); err != nil {
				return err
			}
			if !p.take("asc") {
				p.take("desc")
			}
			if !p.take(",") {
				break
			}
		}
	}
	if p.take("limit") && !p.take("all") {
		return p.value()
	}
	return nil
}

func (p *queryParser) insertQuery(static bool) error {
	if err := p.need("into"); err != nil {
		return err
	}
	if err := p.addRelation(); err != nil {
		return err
	}
	if err := p.need("("); err != nil {
		return err
	}
	if !static {
		return nil
	}
	columns := 0
	for {
		column, err := p.name()
		if err != nil {
			return err
		}
		p.refs = append(p.refs, reference{names: []string{column}, role: analysis.Write})
		columns++
		if !p.take(",") {
			break
		}
	}
	if err := p.need(")"); err != nil {
		return err
	}
	if err := p.need("values"); err != nil {
		return err
	}
	for {
		if err := p.need("("); err != nil {
			return err
		}
		for i := 0; i < columns; i++ {
			if i > 0 {
				if err := p.need(","); err != nil {
					return err
				}
			}
			if err := p.value(); err != nil {
				return err
			}
		}
		if err := p.need(")"); err != nil {
			return err
		}
		if !p.take(",") {
			break
		}
	}
	if p.take("returning") {
		return p.projections()
	}
	return nil
}

func (p *queryParser) updateQuery(static bool, input string) error {
	if err := p.addRelation(); err != nil {
		return err
	}
	if !static && !p.completePrefixKeyword(input, "set") {
		return p.problem("dynamic SQL prefix does not establish the table")
	}
	if err := p.need("set"); err != nil {
		return err
	}
	if !static {
		return nil
	}
	for {
		column, err := p.name()
		if err != nil {
			return err
		}
		p.refs = append(p.refs, reference{names: []string{column}, role: analysis.Write})
		if err := p.need("="); err != nil {
			return err
		}
		if err := p.operand(analysis.Projection, false); err != nil {
			return err
		}
		if !p.take(",") {
			break
		}
	}
	if p.take("where") {
		if err := p.predicate(analysis.Filter, 0); err != nil {
			return err
		}
	}
	if p.take("returning") {
		return p.projections()
	}
	return nil
}

func (p *queryParser) projections() error {
	for {
		if err := p.operand(analysis.Projection, true); err != nil {
			return err
		}
		if p.take("as") {
			if _, err := p.name(); err != nil {
				return err
			}
		}
		if !p.take(",") {
			return nil
		}
	}
}

func (p *queryParser) predicate(role analysis.ColumnRole, depth int) error {
	if depth > 64 {
		return p.problem("predicate nesting limit exceeded")
	}
	for {
		p.take("not")
		if p.take("(") {
			if err := p.predicate(role, depth+1); err != nil {
				return err
			}
			if err := p.need(")"); err != nil {
				return err
			}
		} else {
			if err := p.operand(role, false); err != nil {
				return err
			}
			switch {
			case p.take("is"):
				p.take("not")
				if err := p.need("null"); err != nil {
					return err
				}
			case p.take("=") || p.take("<>") || p.take("!=") || p.take("<") ||
				p.take(">") || p.take("<=") || p.take(">="):
				if err := p.operand(role, false); err != nil {
					return err
				}
			}
		}
		if !p.take("and") && !p.take("or") {
			return nil
		}
	}
}

func (p *queryParser) operand(role analysis.ColumnRole, star bool) error {
	if p.takeValue() {
		return nil
	}
	var names []string
	wildcard := false
	for {
		if star && p.take("*") {
			names = append(names, "*")
			wildcard = true
			break
		}
		if p.end() || p.tokens[p.pos].kind == word && clauseWord(p.tokens[p.pos].text) {
			return p.problem("expected column or value")
		}
		name, err := p.name()
		if err != nil {
			return err
		}
		names = append(names, name)
		if !p.take(".") {
			break
		}
		if len(names) == 3 {
			return p.problem("expected at most three identifier parts")
		}
	}
	p.refs = append(p.refs, reference{names: names, role: role, wildcard: wildcard})
	return nil
}

func (p *queryParser) takeValue() bool {
	if p.take("null") || p.take("true") || p.take("false") || p.take("default") {
		return true
	}
	if !p.end() {
		switch p.tokens[p.pos].kind {
		case literal, number, parameter:
			p.pos++
			return true
		}
	}
	return false
}

func (p *queryParser) value() error {
	if p.takeValue() {
		return nil
	}
	return fmt.Errorf("%w; expected a literal or parameter", p.problem("unsupported value"))
}

func (p *queryParser) completePrefixKeyword(input, keyword string) bool {
	if !p.peek(keyword) {
		return false
	}
	end := p.tokens[p.pos].at + len(keyword)
	return end < len(input) && strings.ContainsAny(input[end:end+1], " \t\r\n(")
}
