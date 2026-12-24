package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func jsonPath(field string) (string, bool) {
	parts := strings.Split(field, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return "", false
	}
	for _, part := range parts {
		if !validName.MatchString(part) {
			return "", false
		}
	}
	return "$." + strings.Join(parts, "."), true
}
func jsonExpr(field string) string {
	path, _ := jsonPath(field)
	return "json_extract(data,'" + path + "')"
}

type fieldSQL struct{ value, kind, guard string }

func (f fieldSQL) canonical() string {
	if f.guard == "1" {
		return f.value
	}
	return "CASE WHEN " + f.guard + " THEN " + f.value + " END"
}

func resolve(s store.EntitySchema, name string) (fieldSQL, error) {
	switch name {
	case "id", "created_at", "updated_at", "tenant_id":
		return fieldSQL{quote(name), "string", "1"}, nil
	case "revision", "schema_version", "invalid_since":
		return fieldSQL{quote(name), "integer", "1"}, nil
	}
	for _, f := range s.Fields {
		if f.Name != name {
			continue
		}
		path, valid := jsonPath(name)
		if !valid {
			return fieldSQL{}, fmt.Errorf("invalid field path %q", name)
		}
		typ := "json_type(data,'" + path + "')"
		guard := ""
		switch f.Kind {
		case "string":
			guard = typ + "='text'"
		case "integer":
			guard = "(" + typ + "='integer' OR (" + typ + "='real' AND " + jsonExpr(name) + " = round(" + jsonExpr(name) + ",0)))"
		case "number":
			guard = typ + " IN ('integer','real')"
		case "array":
			guard = typ + "='array'"
		case "boolean":
			guard = typ + " IN ('true','false')"
		}
		return fieldSQL{jsonExpr(name), f.Kind, guard}, nil
	}
	return fieldSQL{}, fmt.Errorf("unknown field %q", name)
}
func bindValue(f fieldSQL, name string, v any) (any, error) {
	switch f.kind {
	case "string":
		if s, ok := v.(string); ok {
			if name == "created_at" || name == "updated_at" {
				t, err := time.Parse(time.RFC3339Nano, s)
				if err != nil {
					return nil, err
				}
				return stamp(t), nil
			}
			return s, nil
		}
	case "boolean":
		if b, ok := v.(bool); ok {
			if b {
				return int64(1), nil
			}
			return int64(0), nil
		}
	case "integer", "number":
		switch n := v.(type) {
		case json.Number:
			if i, ok := exactInt64(n); ok {
				return i, nil
			}
			return n.Float64()
		case int:
			return int64(n), nil
		case int64:
			return n, nil
		case float64:
			return n, nil
		}
	}
	return nil, fmt.Errorf("invalid value for %q", name)
}

// The schema and the SELECT must be read from the same SQLite snapshot:
// publication can remove an index while a caller still holds an older entity.
type compiler struct {
	ctx    context.Context
	db     querier
	tenant string
}

func (c compiler) contains(entity, field, source, rhs string, args []any) (string, []any, error) {
	if c.db == nil {
		return "", nil, nil
	}
	name := membershipName(entity, "table_"+field)
	var exists bool
	err := c.db.QueryRowContext(c.ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", name).Scan(&exists)
	if err != nil || !exists {
		return "", nil, mapError(err)
	}
	where := "item.kind=" + membershipKind("json_type(rhs)") + " AND item.value=json_extract(rhs,'$')"
	if c.tenant != "" {
		where += " AND item.tenant_id=?"
		args = append(args, c.tenant)
	}
	// IDs are globally unique within an entity. For a constant RHS this is
	// an independent range lookup, which can drive primary-key seeks.
	return source + ".id IN (SELECT item.record_id FROM (SELECT " + rhs + " AS rhs) CROSS JOIN " +
		quote(name) + " AS item WHERE " + where + ")", args, nil
}

func (c compiler) compileFilter(s store.EntitySchema, f *query.Filter) (string, []any, error) {
	if f == nil {
		return "1", nil, nil
	}
	if len(f.And) > 0 || len(f.Or) > 0 {
		group, join := f.And, " AND "
		if len(f.Or) > 0 {
			group, join = f.Or, " OR "
		}
		parts := make([]string, 0, len(group))
		var args []any
		for _, child := range group {
			part, values, err := c.compileFilter(s, child)
			if err != nil {
				return "", nil, err
			}
			parts = append(parts, part)
			args = append(args, values...)
		}
		where, args := joinRules(parts, args, join)
		return where, args, nil
	}
	field, err := resolve(s, f.Field)
	if err != nil {
		return "", nil, err
	}
	expr := field.canonical()
	if f.Value == nil {
		switch f.Op {
		case "eq":
			return "(" + expr + " IS NULL AND " + field.value + " IS NULL)", nil, nil
		case "ne":
			return "(" + expr + " IS NOT NULL OR (" + expr + " IS NULL AND " + field.value + " IS NOT NULL))", nil, nil
		default:
			return "", nil, fmt.Errorf("invalid null operator")
		}
	}
	if f.Op == "contains" {
		if field.kind != "array" {
			return "", nil, fmt.Errorf("contains requires an array field")
		}
		encoded, err := json.Marshal(f.Value)
		if err != nil {
			return "", nil, err
		}
		tbl, err := table(s.Name)
		if err != nil {
			return "", nil, err
		}
		if indexed, args, err := c.contains(s.Name, f.Field, tbl, "json(?)", []any{string(encoded)}); indexed != "" || err != nil {
			return indexed, args, err
		}
		predicate, err := ruleComparison("contains")
		if err != nil {
			return "", nil, err
		}
		return "(SELECT " + predicate + " FROM (SELECT " + expr + " AS lhs, json(?) AS rhs))", []any{string(encoded)}, nil
	}
	if f.Op == "in" {
		values, ok := f.Value.([]any)
		if !ok || len(values) == 0 {
			return "", nil, fmt.Errorf("invalid in values")
		}
		args := make([]any, 0, len(values))
		marks := make([]string, 0, len(values))
		for _, v := range values {
			arg, e := bindValue(field, f.Field, v)
			if e != nil {
				return "", nil, e
			}
			args = append(args, arg)
			marks = append(marks, "?")
		}
		return expr + " IN (" + strings.Join(marks, ",") + ")", args, nil
	}
	if f.Op == "ieq" || f.Op == "prefix" || f.Op == "iprefix" {
		return compileString(field, f)
	}
	ops := map[string]string{"eq": "=", "ne": "<>", "lt": "<", "lte": "<=", "gt": ">", "gte": ">="}
	op, ok := ops[f.Op]
	if !ok {
		return "", nil, fmt.Errorf("unknown operator %q", f.Op)
	}
	arg, err := bindValue(field, f.Field, f.Value)
	if err != nil {
		return "", nil, err
	}
	predicate := expr + " " + op + " ?"
	if f.Op == "ne" {
		predicate = "(" + field.value + " IS NULL OR " + predicate + ")"
	}
	return predicate, []any{arg}, nil
}

type orderKey struct {
	expr string
	desc bool
}

func orderKeys(s store.EntitySchema, sort []query.SortKey) ([]query.SortKey, []orderKey, error) {
	if len(sort) == 0 {
		sort = []query.SortKey{{Field: "created_at", Desc: true}}
	}
	sort = append([]query.SortKey(nil), sort...)
	if sort[len(sort)-1].Field != "id" {
		sort = append(sort, query.SortKey{Field: "id"})
	}
	keys := make([]orderKey, 0, len(sort))
	for _, k := range sort {
		f, err := resolve(s, k.Field)
		if err != nil {
			return nil, nil, err
		}
		keys = append(keys, orderKey{f.canonical(), k.Desc})
	}
	return sort, keys, nil
}

// exactInt64 handles integral decimal and exponent spellings without rounding.
func exactInt64(n json.Number) (int64, bool) {
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	if len(n) > 4096 {
		return 0, false
	}
	_, exponent, found := strings.Cut(strings.ToLower(string(n)), "e")
	if found {
		power, err := strconv.Atoi(exponent)
		if err != nil || power < -4096 || power > 4096 {
			return 0, false
		}
	}
	rational, ok := new(big.Rat).SetString(string(n))
	if !ok || !rational.IsInt() || !rational.Num().IsInt64() {
		return 0, false
	}
	return rational.Num().Int64(), true
}

func (c compiler) compileAccess(s store.EntitySchema, access *store.Access, old []byte) (string, []any, error) {
	return c.compileScopedAccess(s, access, old, false, false)
}

func (c compiler) compileScopedAccess(s store.EntitySchema, access *store.Access, old []byte, trash, proposed bool) (string, []any, error) {
	if access == nil {
		return "1", nil, nil
	}
	if access.Deny {
		return "0", nil, nil
	}
	c.tenant = access.Tenant
	where, args, err := c.compileRule(s, access, access.Rule, old, trash, proposed)
	if err != nil {
		return "", nil, err
	}
	if access.Tenant != "" && (!trash || s.TenantScoped) {
		where = "(" + where + ") AND tenant_id = ?"
		args = append(args, access.Tenant)
	}
	return where, args, nil
}

// joinRules folds constant parts ("1" and "0", which bind no arguments) so that
// a role check cannot hide an otherwise indexable condition from the planner.
func joinRules(parts []string, args []any, join string) (string, []any) {
	neutral, absorbing := "1", "0"
	if join == " OR " {
		neutral, absorbing = "0", "1"
	}
	if slices.Contains(parts, absorbing) {
		return absorbing, nil
	}
	parts = slices.DeleteFunc(parts, func(p string) bool { return p == neutral })
	switch len(parts) {
	case 0:
		return neutral, nil
	case 1:
		return parts[0], args
	}
	return "(" + strings.Join(parts, join) + ")", args
}

func (c compiler) compileRule(s store.EntitySchema, access *store.Access, rule *query.Rule, old []byte, trash, proposed bool) (string, []any, error) {
	if rule == nil {
		return "1", nil, nil
	}
	if len(rule.And) > 0 || len(rule.Or) > 0 {
		group, join := rule.And, " AND "
		if len(rule.Or) > 0 {
			group, join = rule.Or, " OR "
		}
		parts := make([]string, 0, len(group))
		var args []any
		for _, child := range group {
			if child == nil {
				return "", nil, fmt.Errorf("nil rule condition")
			}
			part, values, err := c.compileRule(s, access, child, old, trash, proposed)
			if err != nil {
				return "", nil, err
			}
			parts = append(parts, part)
			args = append(args, values...)
		}
		where, args := joinRules(parts, args, join)
		return where, args, nil
	}
	// The caller's roles are known here: no need to ask the database.
	if rule.Op == "contains" && rule.Left.Kind == query.RuleAuth && rule.Left.Name == "roles" {
		wanted, ok := rule.Right.Value.(string)
		if rule.Right.Kind == query.RuleAuth {
			wanted = access.Subject
			if rule.Right.Name == "tenant" {
				wanted = access.Tenant
			}
			ok = wanted != ""
		}
		if ok && slices.Contains(access.Roles, wanted) {
			return "1", nil, nil
		}
		return "0", nil, nil
	}
	var outer string
	if rule.Left.Kind == query.RuleRelated || rule.Right.Kind == query.RuleRelated {
		var err error
		outer, err = table(s.Name)
		if err != nil {
			return "", nil, err
		}
	}
	left, leftRelation, err := scopedRuleOperand(s, access, rule.Left, old, outer, "related_left", trash)
	if err != nil {
		return "", nil, err
	}
	right, rightRelation, err := scopedRuleOperand(s, access, rule.Right, old, outer, "related_right", trash)
	if err != nil {
		return "", nil, err
	}
	predicate, err := ruleComparison(rule.Op)
	if err != nil {
		return "", nil, err
	}
	if left.absent || right.absent {
		return "0", nil, nil
	}
	// Keep both operands as JSON until comparison so SQLite cannot confuse
	// booleans with numbers, or strings with their numeric representations.
	legacy := "(SELECT " + predicate + " FROM (SELECT " + left.expr + " AS lhs, " + right.expr + " AS rhs))"
	args := append(left.args, right.args...)
	if rule.Op == "contains" && !trash {
		entity, source := s.Name, ""
		switch {
		case rule.Left.Kind == query.RuleRelated:
			entity, source = s.Relations[rule.Left.Relation].Entity, "related_left"
		case !proposed && (rule.Left.Kind == query.RuleField || rule.Left.Kind == query.RuleOld && old == nil):
			source, err = table(entity)
			if err != nil {
				return "", nil, err
			}
		}
		if source != "" {
			indexed, params, err := c.contains(entity, rule.Left.Name, source, right.expr, right.args)
			if err != nil {
				return "", nil, err
			}
			if indexed != "" {
				legacy, args = indexed, params
			}
		}
	}
	for _, relation := range []ruleRelation{rightRelation, leftRelation} {
		if relation.from != "" {
			legacy = "EXISTS (SELECT 1 FROM " + relation.from + " WHERE " + relation.link + " AND " + legacy + ")"
			args = append([]any{relation.path, relation.path}, args...)
		}
	}
	if leftRelation.from != "" || rightRelation.from != "" {
		return legacy, args, nil
	}
	return indexedRule(s, rule, left, right, legacy, args)
}

// indexedRule retains the JSON comparison for values outside the schema type.
// In particular, legacy records may contain a different type that matches the
// literal, and fractional numbers remain comparable in integer fields.
func indexedRule(s store.EntitySchema, rule *query.Rule, left, right ruleValue, legacy string, args []any) (string, []any, error) {
	field, constant, value, op := rule.Left, rule.Right, right, rule.Op
	if field.Kind != query.RuleField {
		field, constant, value = rule.Right, rule.Left, left
		switch op {
		case "<":
			op = ">"
		case "<=":
			op = ">="
		case ">":
			op = "<"
		case ">=":
			op = "<="
		}
	}
	if field.Kind != query.RuleField || op == "!=" || op == "contains" || value.expr != "?" {
		return legacy, args, nil
	}
	f, err := resolve(s, field.Name)
	if err != nil {
		return "", nil, err
	}
	if f.guard == "1" || f.kind == "array" {
		return legacy, args, nil
	}
	expr := f.canonical()
	kind := constant.Kind
	if kind == query.RuleAuth && constant.Name != "roles" {
		kind = query.RuleString
	}
	if kind == query.RuleNull {
		if op == "=" {
			return "(" + expr + " IS NULL AND " + f.value + " IS NULL)", nil, nil
		}
		return "0", nil, nil
	}
	compatible := (f.kind == "string" && kind == query.RuleString) ||
		(f.kind == "boolean" && kind == query.RuleBool) ||
		((f.kind == "integer" || f.kind == "number") && kind == query.RuleNumber)
	fallback := "(" + expr + " IS NULL AND " + legacy + ")"
	if !compatible {
		return fallback, args, nil
	}
	if kind == query.RuleBool && op != "=" {
		return "0", nil, nil
	}
	direct := expr + " " + op + " json_extract(?,'$')"
	if f.kind != "integer" {
		return direct, value.args, nil
	}
	// An integral equality can never match a non-integral JSON number.
	if op == "=" {
		if n, ok := constant.Value.(json.Number); ok {
			if _, exact := exactInt64(n); exact {
				return direct, value.args, nil
			}
		}
	}
	return "(" + direct + " OR " + fallback + ")", append(append([]any(nil), value.args...), args...), nil
}

type ruleValue struct {
	expr   string
	args   []any
	absent bool
}

type ruleRelation struct {
	from string
	link string
	path string
}

func scopedRuleOperand(s store.EntitySchema, access *store.Access, operand query.Operand, old []byte, outer, alias string, trash bool) (ruleValue, ruleRelation, error) {
	if operand.Kind != query.RuleRelated {
		value, err := ruleOperand(s, access, operand, old)
		if err == nil && outer != "" && (operand.Kind == query.RuleField || operand.Kind == query.RuleOld && old == nil) {
			value.expr = "(" + outer + ".data -> ?)"
		}
		return value, ruleRelation{}, err
	}
	relation := s.Relations[operand.Relation]
	if relation.Kind != "one" {
		return ruleValue{}, ruleRelation{}, fmt.Errorf("unknown to-one relation %q", operand.Relation)
	}
	target, err := table(relation.Entity)
	if err != nil {
		return ruleValue{}, ruleRelation{}, err
	}
	if trash {
		// In a cascade the target can be in the same deleted group.
		target = "(SELECT id,tenant_id,data FROM " + target +
			" UNION ALL SELECT record_id,tenant_id,data FROM trash_records" +
			" JOIN tombstones ON tombstones.seq=trash_records.seq" +
			" WHERE trash_records.group_id=" + outer + ".group_id AND entity='" + relation.Entity + "')"
	}
	// The target field uses the same JSON comparison as a local field. Its
	// declared type is checked on publication, never pinned to a schema version.
	value := ruleValue{expr: "(" + alias + ".data -> ?)", args: []any{"$." + operand.Name}}
	join := ruleRelation{
		from: target + " AS " + alias,
		link: "json_type(" + outer + ".data, ?) = 'text' AND " +
			alias + ".id = json_extract(" + outer + ".data, ?) AND " +
			alias + ".tenant_id IS " + outer + ".tenant_id",
		path: "$." + operand.Relation,
	}
	return value, join, nil
}

func ruleOperand(s store.EntitySchema, access *store.Access, operand query.Operand, old []byte) (ruleValue, error) {
	switch operand.Kind {
	case query.RuleField, query.RuleOld:
		for _, field := range s.Fields {
			if field.Name == operand.Name {
				path, valid := jsonPath(field.Name)
				if !valid {
					return ruleValue{}, fmt.Errorf("invalid field path %q", field.Name)
				}
				if operand.Kind == query.RuleOld && old != nil {
					return ruleValue{expr: "(? -> ?)", args: []any{string(old), path}}, nil
				}
				return ruleValue{expr: "(data -> ?)", args: []any{path}}, nil
			}
		}
		return ruleValue{}, fmt.Errorf("unknown rule field %q", operand.Name)
	case query.RuleAuth:
		var value any
		switch operand.Name {
		case "sub":
			value = access.Subject
		case "tenant":
			value = access.Tenant
		case "roles":
			value = access.Roles
		default:
			return ruleValue{}, fmt.Errorf("unknown auth reference %q", operand.Name)
		}
		if value == "" {
			return ruleValue{absent: true}, nil
		}
		return ruleLiteral(value)
	case query.RuleNumber:
		if n, ok := operand.Value.(json.Number); ok {
			if i, ok := exactInt64(n); ok {
				return ruleLiteral(i)
			}
		}
		return ruleLiteral(operand.Value)
	case query.RuleString, query.RuleBool, query.RuleNull:
		return ruleLiteral(operand.Value)
	default:
		return ruleValue{}, fmt.Errorf("unknown rule operand %q", operand.Kind)
	}
}

func ruleLiteral(value any) (ruleValue, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ruleValue{}, err
	}
	return ruleValue{expr: "?", args: []any{string(encoded)}}, nil
}

// JSON integers and reals share a numeric type, as do true and false.
func sameJSONType(left, right string) string {
	return "(" + left + " = " + right + " OR (" + left + " IN ('integer','real') AND " + right + " IN ('integer','real')) OR (" + left + " IN ('true','false') AND " + right + " IN ('true','false')))"
}

func ruleComparison(op string) (string, error) {
	const left = "json_extract(lhs,'$')"
	const right = "json_extract(rhs,'$')"
	sameType := sameJSONType("json_type(lhs)", "json_type(rhs)")
	switch op {
	case "contains":
		return "json_type(lhs) = 'array' AND EXISTS (SELECT 1 FROM json_each(lhs) AS item WHERE " + sameJSONType("item.type", "json_type(rhs)") + " AND item.value = " + right + ")", nil
	case "=":
		return "((" + left + " IS NULL AND " + right + " IS NULL) OR (" + sameType + " AND " + left + " = " + right + "))", nil
	case "!=":
		return "((" + left + " IS NULL AND " + right + " IS NOT NULL) OR (" + left + " IS NOT NULL AND " + right + " IS NULL) OR (" + sameType + " AND " + left + " <> " + right + "))", nil
	case "<", "<=", ">", ">=":
		return "(" + sameType + " AND json_type(lhs) IN ('integer','real','text') AND " + left + " " + op + " " + right + ")", nil
	default:
		return "", fmt.Errorf("unknown rule operator %q", op)
	}
}
