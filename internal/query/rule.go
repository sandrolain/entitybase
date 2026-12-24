package query

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sandrolain/entitybase/internal/document"
)

const (
	RuleRelated = "related"
	RuleField   = "field"
	RuleOld     = "old"
	RuleAuth    = "auth"
	RuleString  = "string"
	RuleNumber  = "number"
	RuleBool    = "bool"
	RuleNull    = "null"
)

// Operand is one side of a rule condition. Value is set for literal operands.
type Operand struct {
	Kind     string
	Name     string
	Relation string // Source field for RuleRelated.
	Value    any
	Position int // Byte offset of the operand.
}

// Rule is either a condition or a logical group.
type Rule struct {
	And   []*Rule
	Or    []*Rule
	Left  Operand
	Op    string
	Right Operand
}

// Walk calls visit for each field or auth reference in the rule.
func (r *Rule) Walk(visit func(Operand)) {
	if r == nil || visit == nil {
		return
	}
	if len(r.And) != 0 {
		for _, child := range r.And {
			child.Walk(visit)
		}
		return
	}
	if len(r.Or) != 0 {
		for _, child := range r.Or {
			child.Walk(visit)
		}
		return
	}
	if isReference(r.Left) || r.Left.Kind == RuleAuth {
		visit(r.Left)
	}
	if isReference(r.Right) || r.Right.Kind == RuleAuth {
		visit(r.Right)
	}
}

// ParseRule parses an access rule expression into a neutral AST.
func ParseRule(input string) (*Rule, error) {
	if len(input) > 2048 {
		return nil, ruleError(2048, "input exceeds 2048 bytes")
	}
	p := ruleParser{input: input}
	if err := p.next(); err != nil {
		return nil, err
	}
	r, err := p.parseOr(0)
	if err != nil {
		return nil, err
	}
	if p.current.kind != tokenEOF {
		return nil, ruleError(p.current.pos, "unexpected token")
	}
	return r, nil
}

type ruleTokenKind uint8

const (
	tokenEOF ruleTokenKind = iota
	tokenWord
	tokenLiteral
	tokenAnd
	tokenOr
	tokenLParen
	tokenRParen
	tokenOperator
)

type ruleToken struct {
	kind ruleTokenKind
	text string
	pos  int
	val  any
}

type ruleParser struct {
	input   string
	offset  int
	current ruleToken
	conds   int
}

func (p *ruleParser) next() error {
	for p.offset < len(p.input) && (p.input[p.offset] == ' ' || p.input[p.offset] == '\t' || p.input[p.offset] == '\n' || p.input[p.offset] == '\r') {
		p.offset++
	}
	start := p.offset
	if start == len(p.input) {
		p.current = ruleToken{kind: tokenEOF, pos: start}
		return nil
	}
	switch p.input[start] {
	case '(':
		p.offset++
		p.current = ruleToken{kind: tokenLParen, text: "(", pos: start}
		return nil
	case ')':
		p.offset++
		p.current = ruleToken{kind: tokenRParen, text: ")", pos: start}
		return nil
	case '&':
		if strings.HasPrefix(p.input[start:], "&&") {
			p.offset += 2
			p.current = ruleToken{kind: tokenAnd, text: "&&", pos: start}
			return nil
		}
	case '|':
		if strings.HasPrefix(p.input[start:], "||") {
			p.offset += 2
			p.current = ruleToken{kind: tokenOr, text: "||", pos: start}
			return nil
		}
	case '=', '!', '<', '>':
		p.offset++
		if p.offset < len(p.input) && p.input[p.offset] == '=' {
			p.offset++
		}
		text := p.input[start:p.offset]
		if text == "!" {
			break
		}
		p.current = ruleToken{kind: tokenOperator, text: text, pos: start}
		return nil
	case '"':
		p.offset++
		escaped := false
		for p.offset < len(p.input) {
			c := p.input[p.offset]
			p.offset++
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				var value string
				if err := json.Unmarshal([]byte(p.input[start:p.offset]), &value); err != nil {
					return ruleError(start, "invalid JSON string")
				}
				p.current = ruleToken{kind: tokenLiteral, text: p.input[start:p.offset], pos: start, val: value}
				return nil
			}
		}
		return ruleError(start, "unterminated string")
	}
	if c := p.input[start]; c >= '0' && c <= '9' || c == '-' {
		p.offset++
		for p.offset < len(p.input) && (p.input[p.offset] >= '0' && p.input[p.offset] <= '9' || p.input[p.offset] == '.' || p.input[p.offset] == 'e' || p.input[p.offset] == 'E' || p.input[p.offset] == '+' || p.input[p.offset] == '-') {
			p.offset++
		}
		text := p.input[start:p.offset]
		if !validJSONNumber(text) {
			return ruleError(start, "invalid JSON number")
		}
		if !document.NumberInRange(json.Number(text)) {
			return ruleError(start, "number must have absolute value less than 2^63")
		}
		p.current = ruleToken{kind: tokenLiteral, text: text, pos: start, val: json.Number(text)}
		return nil
	}
	if isWordByte(p.input[start]) {
		p.offset++
		for p.offset < len(p.input) && isWordByte(p.input[p.offset]) {
			p.offset++
		}
		text := p.input[start:p.offset]
		if text == "true" || text == "false" {
			p.current = ruleToken{kind: tokenLiteral, text: text, pos: start, val: text == "true"}
			return nil
		}
		if text == "null" {
			p.current = ruleToken{kind: tokenLiteral, text: text, pos: start, val: nil}
			return nil
		}
		if text == "contains" {
			p.current = ruleToken{kind: tokenOperator, text: text, pos: start}
			return nil
		}
		p.current = ruleToken{kind: tokenWord, text: text, pos: start}
		return nil
	}
	return ruleError(start, "invalid character")
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$' || c == '.' || c == '-'
}

func validJSONNumber(s string) bool {
	n := json.Number(s)
	var value any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return false
	}
	decoded, ok := value.(json.Number)
	return ok && decoded == n
}

func (p *ruleParser) parseOr(depth int) (*Rule, error) {
	left, err := p.parseAnd(depth)
	if err != nil {
		return nil, err
	}
	children := []*Rule{left}
	for p.current.kind == tokenOr {
		if err := p.next(); err != nil {
			return nil, err
		}
		next, err := p.parseAnd(depth)
		if err != nil {
			return nil, err
		}
		children = append(children, next)
	}
	if len(children) == 1 {
		return left, nil
	}
	return &Rule{Or: children}, nil
}

func (p *ruleParser) parseAnd(depth int) (*Rule, error) {
	left, err := p.parsePrimary(depth)
	if err != nil {
		return nil, err
	}
	children := []*Rule{left}
	for p.current.kind == tokenAnd {
		if err := p.next(); err != nil {
			return nil, err
		}
		next, err := p.parsePrimary(depth)
		if err != nil {
			return nil, err
		}
		children = append(children, next)
	}
	if len(children) == 1 {
		return left, nil
	}
	return &Rule{And: children}, nil
}

func (p *ruleParser) parsePrimary(depth int) (*Rule, error) {
	if p.current.kind == tokenLParen {
		if depth >= 10 {
			return nil, ruleError(p.current.pos, "nesting depth exceeds 10")
		}
		if err := p.next(); err != nil {
			return nil, err
		}
		r, err := p.parseOr(depth + 1)
		if err != nil {
			return nil, err
		}
		if p.current.kind != tokenRParen {
			return nil, ruleError(p.current.pos, "expected closing parenthesis")
		}
		if err := p.next(); err != nil {
			return nil, err
		}
		return r, nil
	}
	return p.parseCondition()
}

func (p *ruleParser) parseCondition() (*Rule, error) {
	left, err := p.parseOperand()
	if err != nil {
		return nil, err
	}
	if p.current.kind != tokenOperator {
		return nil, ruleError(p.current.pos, "expected comparison operator")
	}
	op := p.current.text
	if op != "=" && op != "!=" && op != "<" && op != "<=" && op != ">" && op != ">=" && op != "contains" {
		return nil, ruleError(p.current.pos, "unsupported operator")
	}
	if err := p.next(); err != nil {
		return nil, err
	}
	right, err := p.parseOperand()
	if err != nil {
		return nil, err
	}
	if left.Kind == RuleRelated && right.Kind == RuleOld {
		return nil, ruleError(left.Position, "related fields cannot be compared with $old")
	}
	if right.Kind == RuleRelated && left.Kind == RuleOld {
		return nil, ruleError(right.Position, "related fields cannot be compared with $old")
	}
	if op == "contains" {
		if !containsLeft(left) {
			return nil, ruleError(p.current.pos, "contains requires a field or $auth.roles on the left")
		}
		if !containsRight(right) {
			return nil, ruleError(p.current.pos, "contains requires a non-null literal or auth value on the right")
		}
	} else if !isReference(left) && !isReference(right) && !isIdentityCheck(left, op, right) {
		return nil, ruleError(p.current.pos, "comparison requires a field or old field")
	} else if left.Kind == RuleAuth && left.Name == "roles" || right.Kind == RuleAuth && right.Name == "roles" {
		return nil, ruleError(p.current.pos, "$auth.roles only supports contains on the left")
	}
	p.conds++
	if p.conds > 30 {
		return nil, ruleError(p.current.pos, "condition count exceeds 30")
	}
	return &Rule{Left: left, Op: op, Right: right}, nil
}

func isReference(o Operand) bool {
	return o.Kind == RuleField || o.Kind == RuleOld || o.Kind == RuleRelated
}

// isIdentityCheck matches rules naming a caller, such as a service account:
// $auth.sub or $auth.tenant compared for (in)equality with a string literal.
func isIdentityCheck(left Operand, op string, right Operand) bool {
	if op != "=" && op != "!=" {
		return false
	}
	if left.Kind == RuleString {
		left, right = right, left
	}
	return left.Kind == RuleAuth && (left.Name == "sub" || left.Name == "tenant") && right.Kind == RuleString
}

func containsLeft(o Operand) bool {
	return o.Kind == RuleField || o.Kind == RuleRelated || o.Kind == RuleAuth && o.Name == "roles"
}

func containsRight(o Operand) bool {
	return o.Kind == RuleString || o.Kind == RuleNumber || o.Kind == RuleBool || o.Kind == RuleAuth && (o.Name == "sub" || o.Name == "tenant")
}

func (p *ruleParser) parseOperand() (Operand, error) {
	t := p.current
	switch t.kind {
	case tokenLiteral:
		if err := p.next(); err != nil {
			return Operand{}, err
		}
		switch t.val.(type) {
		case string:
			return Operand{Kind: RuleString, Value: t.val}, nil
		case json.Number:
			return Operand{Kind: RuleNumber, Value: t.val}, nil
		case bool:
			return Operand{Kind: RuleBool, Value: t.val}, nil
		default:
			return Operand{Kind: RuleNull, Value: nil}, nil
		}
	case tokenWord:
		if err := p.next(); err != nil {
			return Operand{}, err
		}
		text := t.text
		if strings.HasPrefix(text, "$old.") {
			name := strings.TrimPrefix(text, "$old.")
			if !validFieldName(name) {
				return Operand{}, ruleError(t.pos, "invalid old field name")
			}
			return Operand{Kind: RuleOld, Name: name}, nil
		}
		if strings.HasPrefix(text, "$auth.") {
			name := strings.TrimPrefix(text, "$auth.")
			if name != "sub" && name != "tenant" && name != "roles" {
				return Operand{}, ruleError(t.pos, "unknown auth reference")
			}
			return Operand{Kind: RuleAuth, Name: name}, nil
		}
		if relation, name, dotted := strings.Cut(text, "."); dotted {
			if !validFieldName(relation) || !validFieldName(name) {
				return Operand{}, ruleError(t.pos, "expected a single relation.field path")
			}
			return Operand{Kind: RuleRelated, Relation: relation, Name: name, Position: t.pos}, nil
		}
		if !validFieldName(text) {
			return Operand{}, ruleError(t.pos, "invalid field name")
		}
		return Operand{Kind: RuleField, Name: text}, nil
	default:
		return Operand{}, ruleError(t.pos, "expected operand")
	}
}

func validFieldName(s string) bool {
	if len(s) < 1 || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func ruleError(pos int, message string) error {
	return &Error{Message: fmt.Sprintf("rule at byte %d: %s", pos, message)}
}
