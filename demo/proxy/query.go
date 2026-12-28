package main

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// The fake server ignores what it does not understand in a query, so a mistake would only be seen
// on a tenant. strict answers 422 to a query which does not follow the API documentation:
//
//	[$filter=]<condition> [$orderby=<field> [asc|desc], ...]
func strict(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"query", "q"} {
			if query := r.URL.Query().Get(name); query != "" {
				if err := checkQuery(query); err != nil {
					fail(w, http.StatusUnprocessableEntity, fmt.Sprintf("Invalid query %s: %s", query, err))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

var (
	token   = regexp.MustCompile(`^(?:'(?:[^']|'')*'|[()]|[^\s()',]+|,)`)
	field   = regexp.MustCompile(`^[A-Za-z_][\w.\-]*$`)
	orderBy = regexp.MustCompile(`^[A-Za-z_][\w.\-]*( asc| desc)?(, ?[A-Za-z_][\w.\-]*( asc| desc)?)*$`)
	literal = regexp.MustCompile(`^('.*'|-?\d+(\.\d+[fd])?|[-\d.]+[fd]|null|true|false)$`)
)

type parser struct{ tokens []string }

func checkQuery(query string) error {
	filter, order, sorted := strings.Cut(query, "$orderby=")
	if sorted && !orderBy.MatchString(strings.TrimSpace(order)) {
		return fmt.Errorf("invalid order %q", order)
	}
	filter = strings.TrimSpace(filter)
	if (filter == "" || filter == "$filter=") && sorted { // c8y devices list sends the second one
		return nil
	}
	p := &parser{}
	for rest := strings.TrimSpace(strings.TrimPrefix(filter, "$filter=")); rest != ""; rest = strings.TrimSpace(rest) {
		next := token.FindString(rest)
		if next == "" {
			return fmt.Errorf("a quote is not closed at %q", rest)
		}
		p.tokens = append(p.tokens, next)
		rest = rest[len(next):]
	}
	if err := p.condition(); err != nil {
		return err
	}
	if len(p.tokens) > 0 {
		return fmt.Errorf("unexpected %q", p.tokens[0])
	}
	return nil
}

func (p *parser) peek() string {
	if len(p.tokens) == 0 {
		return ""
	}
	return p.tokens[0]
}

func (p *parser) next() string {
	first := p.peek()
	if first != "" {
		p.tokens = p.tokens[1:]
	}
	return first
}

func (p *parser) condition() error {
	for {
		if err := p.part(); err != nil {
			return err
		}
		if p.peek() != "and" && p.peek() != "or" {
			return nil
		}
		p.next()
	}
}

func (p *parser) part() error {
	name := p.next()
	switch {
	case name == "not":
		return p.part()
	case name == "(":
		if err := p.condition(); err != nil {
			return err
		}
		if p.next() != ")" {
			return fmt.Errorf("a bracket is not closed")
		}
		return nil
	case !field.MatchString(name):
		return fmt.Errorf("unexpected %q", name)
	case p.peek() == "(":
		switch name {
		case "has", "hasany", "bygroupid", "isinhierarchyof":
		default:
			return fmt.Errorf("unknown function %q", name)
		}
		for p.next(); p.peek() != ")"; p.next() {
			if p.peek() == "" || p.peek() == "(" {
				return fmt.Errorf("a bracket is not closed")
			}
		}
		p.next()
		return nil
	}
	switch op := p.next(); op {
	case "eq", "ne", "gt", "ge", "lt", "le":
	default:
		return fmt.Errorf("unknown operator %q", op)
	}
	if value := p.next(); !literal.MatchString(value) {
		return fmt.Errorf("invalid value %q", value)
	}
	return nil
}
