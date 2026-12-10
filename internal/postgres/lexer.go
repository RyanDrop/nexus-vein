package postgres

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind uint8

const (
	symbol tokenKind = iota
	word
	quotedName
	literal
	number
	parameter
	dollarLiteral
)

type token struct {
	kind tokenKind
	text string
	at   int
}

func lex(input string) ([]token, error) {
	var tokens []token
	for at := 0; at < len(input); {
		start := at
		r, width := utf8.DecodeRuneInString(input[at:])
		switch {
		case unicode.IsSpace(r) || start == 0 && r == '\ufeff':
			at += width
		case strings.HasPrefix(input[at:], "--"):
			end := strings.IndexByte(input[at:], '\n')
			if end < 0 {
				return tokens, nil
			}
			at += end + 1
		case strings.HasPrefix(input[at:], "/*"):
			var err error
			at, err = blockComment(input, at)
			if err != nil {
				return nil, err
			}
		case r == '\'' || r == '"':
			text, end, err := quoted(input, at, byte(r))
			if err != nil {
				return nil, err
			}
			kind := literal
			if r == '"' {
				kind = quotedName
			}
			tokens = append(tokens, token{kind, text, start})
			at = end
		case unicode.IsLetter(r) || r == '_':
			at += width
			for at < len(input) {
				next, width := utf8.DecodeRuneInString(input[at:])
				if !unicode.IsLetter(next) && !unicode.IsDigit(next) && next != '_' && next != '$' {
					break
				}
				at += width
			}
			tokens = append(tokens, token{word, strings.ToLower(input[start:at]), start})
		case asciiDigit(input[at]) || r == '$':
			kind := number
			if r == '$' {
				tag := dollarTag(input[start:])
				if tag != "" {
					body := start + len(tag)
					close := strings.Index(input[body:], tag)
					if close < 0 {
						return nil, fmt.Errorf("unterminated dollar-quoted string at byte %d", start+1)
					}
					at = body + close + len(tag)
					tokens = append(tokens, token{dollarLiteral, input[start:at], start})
					continue
				}
				kind = parameter
				at++
				if at == len(input) || !asciiDigit(input[at]) {
					return nil, fmt.Errorf("unsupported dollar syntax at byte %d", start+1)
				}
			}
			for at < len(input) && asciiDigit(input[at]) {
				at++
			}
			if kind == number && at+1 < len(input) && input[at] == '.' && asciiDigit(input[at+1]) {
				at++
				for at < len(input) && asciiDigit(input[at]) {
					at++
				}
			}
			tokens = append(tokens, token{kind, input[start:at], start})
		case strings.ContainsRune("().,;*+=<>!:-/[]%", r):
			at += width
			if at < len(input) && strings.ContainsRune("<>!:", r) &&
				(input[at] == '=' || r == '<' && input[at] == '>' || r == ':' && input[at] == ':') {
				at++
			}
			tokens = append(tokens, token{symbol, input[start:at], start})
		default:
			return nil, fmt.Errorf("unsupported character at byte %d", start+1)
		}
	}
	return tokens, nil
}

func asciiDigit(b byte) bool { return b >= '0' && b <= '9' }

func quoted(input string, start int, delimiter byte) (string, int, error) {
	var value strings.Builder
	for at := start + 1; at < len(input); at++ {
		if input[at] != delimiter {
			value.WriteByte(input[at])
			continue
		}
		if at+1 < len(input) && input[at+1] == delimiter {
			value.WriteByte(delimiter)
			at++
			continue
		}
		return value.String(), at + 1, nil
	}
	return "", 0, fmt.Errorf("unterminated quoted token at byte %d", start+1)
}

func blockComment(input string, start int) (int, error) {
	depth := 1
	for at := start + 2; at+1 < len(input); {
		switch input[at : at+2] {
		case "/*":
			depth++
			at += 2
		case "*/":
			depth--
			at += 2
			if depth == 0 {
				return at, nil
			}
		default:
			at++
		}
	}
	return 0, fmt.Errorf("unterminated comment at byte %d", start+1)
}

type cursor struct {
	tokens []token
	pos    int
}

func (c *cursor) peek(text string) bool {
	if c.end() {
		return false
	}
	tok := c.tokens[c.pos]
	return (tok.kind == word || tok.kind == symbol) && tok.text == text
}

func (c *cursor) take(text string) bool {
	if !c.peek(text) {
		return false
	}
	c.pos++
	return true
}

func (c *cursor) need(text string) error {
	if c.take(text) {
		return nil
	}
	return c.problem("expected " + text)
}

func (c *cursor) name() (string, error) {
	if !c.end() {
		tok := c.tokens[c.pos]
		if (tok.kind == word || tok.kind == quotedName) && tok.text != "" {
			c.pos++
			return tok.text, nil
		}
	}
	return "", c.problem("expected identifier")
}

func (c *cursor) end() bool { return c.pos >= len(c.tokens) }

func (c *cursor) problem(message string) error {
	if c.end() {
		return fmt.Errorf("%s at end of input", message)
	}
	return fmt.Errorf("%s at byte %d", message, c.tokens[c.pos].at+1)
}

func dollarTag(input string) string {
	for at := 1; at < len(input); {
		r, width := utf8.DecodeRuneInString(input[at:])
		if r == '$' {
			return input[:at+1]
		}
		if !unicode.IsLetter(r) && r != '_' && !(at > 1 && unicode.IsDigit(r)) {
			break
		}
		at += width
	}
	return ""
}
