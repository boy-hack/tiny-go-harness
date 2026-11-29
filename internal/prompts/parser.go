package prompts

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tomlValue struct {
	kind  string
	text  string
	items []tomlValue
}

func (v tomlValue) string() (string, error) {
	if v.kind != "string" {
		return "", fmt.Errorf("expected string")
	}
	return v.text, nil
}

func (v tomlValue) strings() ([]string, error) {
	if v.kind != "array" {
		return nil, fmt.Errorf("expected array")
	}
	out := make([]string, len(v.items))
	for i, item := range v.items {
		text, err := item.string()
		if err != nil {
			return nil, fmt.Errorf("array item %d: %w", i, err)
		}
		out[i] = text
	}
	return out, nil
}

func parseTOML(src string) (map[string]tomlValue, error) {
	p := &tomlParser{src: src}
	fields := map[string]tomlValue{}
	for {
		p.skipSpace()
		if p.eof() {
			return fields, nil
		}
		key, err := p.key()
		if err != nil {
			return nil, err
		}
		if _, ok := fields[key]; ok {
			return nil, fmt.Errorf("duplicate field %q", key)
		}
		p.skipSpace()
		if !p.consume('=') {
			return nil, p.error("expected =")
		}
		p.skipSpace()
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		fields[key] = value
	}
}

type tomlParser struct {
	src string
	at  int
}

func (p *tomlParser) eof() bool { return p.at >= len(p.src) }

func (p *tomlParser) peek() rune {
	if p.eof() {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(p.src[p.at:])
	return r
}

func (p *tomlParser) next() rune {
	if p.eof() {
		return 0
	}
	r, size := utf8.DecodeRuneInString(p.src[p.at:])
	p.at += size
	return r
}

func (p *tomlParser) consume(want rune) bool {
	if p.peek() != want {
		return false
	}
	p.next()
	return true
}

func (p *tomlParser) skipSpace() {
	for {
		for p.peek() == ' ' || p.peek() == '\t' || p.peek() == '\r' || p.peek() == '\n' {
			p.next()
		}
		if p.peek() != '#' {
			return
		}
		for !p.eof() && p.peek() != '\n' {
			p.next()
		}
	}
}

func (p *tomlParser) key() (string, error) {
	start := p.at
	for r := p.peek(); r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsDigit(r); r = p.peek() {
		p.next()
	}
	if start == p.at {
		return "", p.error("expected field name")
	}
	return p.src[start:p.at], nil
}

func (p *tomlParser) value() (tomlValue, error) {
	switch p.peek() {
	case '\'':
		return p.literal()
	case '"':
		return p.quoted()
	case '[':
		return p.array()
	default:
		return tomlValue{}, p.error("expected value")
	}
}

func (p *tomlParser) literal() (tomlValue, error) {
	if p.starts("'''") {
		p.at += 3
		if p.consume('\n') {
		}
		end := strings.Index(p.src[p.at:], "'''")
		if end < 0 {
			return tomlValue{}, p.error("unterminated literal string")
		}
		text := p.src[p.at : p.at+end]
		p.at += end + 3
		return tomlValue{kind: "string", text: text}, nil
	}
	p.next()
	start := p.at
	for !p.eof() && p.peek() != '\'' && p.peek() != '\n' {
		p.next()
	}
	if !p.consume('\'') {
		return tomlValue{}, p.error("unterminated literal string")
	}
	return tomlValue{kind: "string", text: p.src[start : p.at-1]}, nil
}

func (p *tomlParser) quoted() (tomlValue, error) {
	if p.starts("\"\"\"") {
		return tomlValue{}, p.error("basic multiline strings are not used")
	}
	p.next()
	var b strings.Builder
	for !p.eof() && p.peek() != '"' && p.peek() != '\n' {
		r := p.next()
		if r != '\\' {
			b.WriteRune(r)
			continue
		}
		esc := p.next()
		switch esc {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '\\', '"':
			b.WriteRune(esc)
		default:
			return tomlValue{}, p.error("invalid escape")
		}
	}
	if !p.consume('"') {
		return tomlValue{}, p.error("unterminated string")
	}
	return tomlValue{kind: "string", text: b.String()}, nil
}

func (p *tomlParser) srcRune(at int) rune {
	if at <= 0 || at > len(p.src) {
		return 0
	}
	r, _ := utf8.DecodeLastRuneInString(p.src[:at])
	return r
}

func (p *tomlParser) array() (tomlValue, error) {
	p.next()
	var items []tomlValue
	for {
		p.skipSpace()
		if p.consume(']') {
			return tomlValue{kind: "array", items: items}, nil
		}
		item, err := p.value()
		if err != nil {
			return tomlValue{}, err
		}
		items = append(items, item)
		p.skipSpace()
		if p.consume(']') {
			return tomlValue{kind: "array", items: items}, nil
		}
		if !p.consume(',') {
			return tomlValue{}, p.error("expected comma")
		}
	}
}

func (p *tomlParser) starts(prefix string) bool {
	return strings.HasPrefix(p.src[p.at:], prefix)
}

func (p *tomlParser) error(msg string) error {
	line := 1 + strings.Count(p.src[:p.at], "\n")
	return fmt.Errorf("toml line %d: %s", line, msg)
}
