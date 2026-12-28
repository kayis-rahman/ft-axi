package ci

import (
	"encoding/json"
	"regexp"
	"strings"
)

// This reads GitHub's expression language far enough to tell whether an if can
// hold and which labels a runs-on picks. A value it cannot know is unknown, and
// unknown always counts as possibly true: a check is never taken to be off a
// stage on a guess.

type unknown struct{}

// expression is a parsed ${{ }} expression or bare if.
type expression interface {
	eval(env map[string]any) any
}

type literal struct{ v any }
type ref struct{ name string }
type not struct{ x expression }
type binary struct {
	op   string
	a, b expression
}
type call struct {
	name string
	args []expression
}

func (l literal) eval(map[string]any) any { return l.v }

func (r ref) eval(env map[string]any) any {
	if v, ok := env[r.name]; ok {
		return v
	}
	return unknown{}
}

func truthy(v any) (is, known bool) {
	switch x := v.(type) {
	case unknown:
		return false, false
	case nil:
		return false, true
	case bool:
		return x, true
	case string:
		return x != "", true
	}
	return true, true
}

func (n not) eval(env map[string]any) any {
	is, known := truthy(n.x.eval(env))
	if !known {
		return unknown{}
	}
	return !is
}

func (b binary) eval(env map[string]any) any {
	a := b.a.eval(env)
	switch b.op {
	case "&&", "||":
		// && and || give one of their operands, which is how runs-on picks labels.
		stop := b.op == "||"
		is, known := truthy(a)
		if known {
			if is == stop {
				return a
			}
			return b.b.eval(env)
		}
		second := b.b.eval(env)
		if is, known := truthy(second); known && is == stop {
			return second
		}
		return unknown{}
	}
	c := b.b.eval(env)
	x, ok := comparable(a)
	y, ok2 := comparable(c)
	if !ok || !ok2 || (b.op != "==" && b.op != "!=") {
		return unknown{}
	}
	// GitHub compares strings without regard to case.
	return strings.EqualFold(x, y) == (b.op == "==")
}

func comparable(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", true
	case string:
		return x, true
	case bool:
		if x {
			return "true", true
		}
		return "false", true
	}
	return "", false
}

func (c call) eval(env map[string]any) any {
	args := make([]any, len(c.args))
	for i, a := range c.args {
		args[i] = a.eval(env)
	}
	two := func() (string, string, bool) {
		if len(args) != 2 {
			return "", "", false
		}
		a, ok := comparable(args[0])
		b, ok2 := comparable(args[1])
		return strings.ToLower(a), strings.ToLower(b), ok && ok2
	}
	switch strings.ToLower(c.name) {
	case "always", "success":
		return true
	case "cancelled":
		return false
	case "startswith":
		if a, b, ok := two(); ok {
			return strings.HasPrefix(a, b)
		}
	case "endswith":
		if a, b, ok := two(); ok {
			return strings.HasSuffix(a, b)
		}
	case "contains":
		if a, b, ok := two(); ok {
			return strings.Contains(a, b)
		}
	case "fromjson":
		if len(args) == 1 {
			if s, ok := args[0].(string); ok {
				var v any
				if json.Unmarshal([]byte(s), &v) == nil {
					return v
				}
			}
		}
	}
	return unknown{}
}

var token = regexp.MustCompile(`\s*(?:('(?:[^']|'')*')|(&&|\|\||==|!=|<=|>=|[!()<>,])|([A-Za-z0-9_.*\[\]-]+))`)

// parseExpression reads an expression, with or without ${{ }}. One it cannot
// read is unknown.
func parseExpression(text string) expression {
	text = strings.TrimSpace(text)
	if s, ok := strings.CutPrefix(text, "${{"); ok {
		s, ok = strings.CutSuffix(s, "}}")
		if !ok || strings.Contains(s, "${{") {
			return literal{unknown{}}
		}
		text = strings.TrimSpace(s)
	}
	var p parser
	for text != "" {
		m := token.FindStringSubmatch(text)
		if m == nil || !strings.HasPrefix(text, m[0]) {
			return literal{unknown{}}
		}
		p.tokens = append(p.tokens, strings.TrimSpace(m[0]))
		text = strings.TrimSpace(text[len(m[0]):])
	}
	e := p.or()
	if p.bad || p.at != len(p.tokens) {
		return literal{unknown{}}
	}
	return e
}

type parser struct {
	tokens []string
	at     int
	bad    bool
}

func (p *parser) peek() string {
	if p.at < len(p.tokens) {
		return p.tokens[p.at]
	}
	return ""
}

func (p *parser) take() string {
	t := p.peek()
	p.at++
	return t
}

func (p *parser) or() expression {
	e := p.and()
	for p.peek() == "||" {
		p.take()
		e = binary{"||", e, p.and()}
	}
	return e
}

func (p *parser) and() expression {
	e := p.compare()
	for p.peek() == "&&" {
		p.take()
		e = binary{"&&", e, p.compare()}
	}
	return e
}

func (p *parser) compare() expression {
	e := p.unary()
	switch p.peek() {
	case "==", "!=", "<", ">", "<=", ">=":
		op := p.take()
		return binary{op, e, p.unary()}
	}
	return e
}

func (p *parser) unary() expression {
	switch t := p.take(); {
	case t == "!":
		return not{p.unary()}
	case t == "(":
		e := p.or()
		if p.take() != ")" {
			p.bad = true
		}
		return e
	case strings.HasPrefix(t, "'"):
		return literal{strings.ReplaceAll(t[1:len(t)-1], "''", "'")}
	case t == "true" || t == "false":
		return literal{t == "true"}
	case t == "null":
		return literal{nil}
	case t == "" || strings.ContainsAny(t[:1], "&|=<>),"):
		p.bad = true
		return literal{unknown{}}
	case p.peek() == "(":
		p.take()
		c := call{name: t}
		for p.peek() != ")" && !p.bad {
			c.args = append(c.args, p.or())
			if p.peek() == "," {
				p.take()
			} else if p.peek() != ")" {
				p.bad = true
			}
		}
		p.take()
		return c
	default:
		return ref{t}
	}
}

// walk calls see for every node of an expression.
func walk(e expression, see func(expression)) {
	see(e)
	switch x := e.(type) {
	case not:
		walk(x.x, see)
	case binary:
		walk(x.a, see)
		walk(x.b, see)
	case call:
		for _, a := range x.args {
			walk(a, see)
		}
	}
}
