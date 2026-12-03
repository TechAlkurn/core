package paginate

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Filters use the morkid/paginate JSON array syntax:
//
//	["name", "john"]                               name = 'john'
//	["name", "like", "jo"]                         LOWER(name) LIKE '%jo%'
//	["deleted_at", null]                           deleted_at IS NULL
//	["id", "in", [1, 2, 3]]                        id IN (1,2,3)
//	["price", "between", [10, 20]]                 (price BETWEEN 10 AND 20)
//	["first_name,last_name", "like", "jo"]         (first_name LIKE … OR last_name LIKE …)
//	[["status", 1], ["and"], ["name", "like", "jo"]]  grouped, with an explicit operator
//	[["status", 1], ["type", 2]]                   joined by Config.Operator (OR)
//
// Allowed operators: = != <> > >= < <= LIKE NOT LIKE ILIKE NOT ILIKE IN NOT IN
// IS IS NOT BETWEEN NOT BETWEEN; joiners: AND OR NOT AND NOT OR NOT.

var comparisons = map[string]bool{
	"=": true, "!=": true, "<>": true, ">": true, ">=": true, "<": true, "<=": true,
	"LIKE": true, "NOT LIKE": true, "ILIKE": true, "NOT ILIKE": true,
	"IN": true, "NOT IN": true, "IS": true, "IS NOT": true,
	"BETWEEN": true, "NOT BETWEEN": true,
}

var joiners = map[string]bool{"AND": true, "OR": true, "NOT": true, "AND NOT": true, "OR NOT": true}

var spaces = regexp.MustCompile(`\s+`)

func normalizeOp(op string) string {
	return strings.ToUpper(spaces.ReplaceAllString(strings.TrimSpace(op), " "))
}

// buildFilters turns the request's filters (a JSON string or decoded []any)
// into a WHERE clause and its arguments. No filters gives an empty clause.
func buildFilters(raw any, r *ResponseContext) (string, []any, error) {
	if s, ok := raw.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return "", nil, nil
		}
		if err := json.Unmarshal([]byte(s), &raw); err != nil {
			return "", nil, fmt.Errorf("%w: %v", errFilter, err)
		}
	}
	if raw == nil {
		return "", nil, nil
	}
	node, ok := raw.([]any)
	if !ok {
		return "", nil, fmt.Errorf("%w: expected an array", errFilter)
	}
	if len(node) == 0 {
		return "", nil, nil
	}
	b := filterBuilder{r: r}
	sql, err := b.node(node, 0)
	if err != nil {
		return "", nil, err
	}
	return sql, b.args, nil
}

type filterBuilder struct {
	r    *ResponseContext
	args []any
}

const maxDepth = 16

func (b *filterBuilder) node(node []any, depth int) (string, error) {
	if depth > maxDepth {
		return "", fmt.Errorf("%w: nested too deeply", errFilter)
	}
	if len(node) == 0 {
		return "", fmt.Errorf("%w: empty condition", errFilter)
	}
	if _, isGroup := node[0].([]any); isGroup {
		return b.group(node, depth)
	}
	switch len(node) {
	case 2:
		return b.condition(node[0], "=", node[1])
	case 3:
		op, ok := node[1].(string)
		if !ok {
			return "", fmt.Errorf("%w: operator must be a string", errFilter)
		}
		return b.condition(node[0], op, node[2])
	}
	return "", fmt.Errorf("%w: condition needs 2 or 3 elements, got %d", errFilter, len(node))
}

// group joins its conditions, inserting Config.Operator between two
// conditions that have no explicit joiner. A trailing joiner is dropped.
func (b *filterBuilder) group(node []any, depth int) (string, error) {
	var parts []string
	lastWasCondition := false
	for _, item := range node {
		sub, ok := item.([]any)
		if !ok {
			return "", fmt.Errorf("%w: mixed group", errFilter)
		}
		if len(sub) == 1 {
			op, ok := sub[0].(string)
			if !ok || !joiners[normalizeOp(op)] {
				return "", fmt.Errorf("%w: unknown joiner %v", errFilter, sub[0])
			}
			parts = append(parts, normalizeOp(op))
			lastWasCondition = false
			continue
		}
		sql, err := b.node(sub, depth+1)
		if err != nil {
			return "", err
		}
		if lastWasCondition {
			parts = append(parts, b.r.config.Operator)
		}
		parts = append(parts, sql)
		lastWasCondition = true
	}
	for len(parts) > 0 && joiners[parts[len(parts)-1]] {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("%w: empty group", errFilter)
	}
	return "(" + strings.Join(parts, " ") + ")", nil
}

func (b *filterBuilder) condition(rawCol any, rawOp string, value any) (string, error) {
	col, ok := rawCol.(string)
	if !ok {
		return "", fmt.Errorf("%w: column must be a string", errFilter)
	}
	op := normalizeOp(rawOp)
	if !comparisons[op] {
		return "", fmt.Errorf("%w: unknown operator %q", errFilter, rawOp)
	}
	if op == "=" && value == nil {
		op = "IS"
	}

	// "a,b" applies the same condition to each column, joined by Config.Operator.
	if strings.Contains(col, ",") {
		var parts []string
		for _, c := range strings.Split(col, ",") {
			sql, err := b.single(strings.TrimSpace(c), op, value)
			if err != nil {
				return "", err
			}
			parts = append(parts, sql)
		}
		return "(" + strings.Join(parts, " "+b.r.config.Operator+" ") + ")", nil
	}
	return b.single(col, op, value)
}

func (b *filterBuilder) single(col, op string, value any) (string, error) {
	name, err := b.r.column(col)
	if err != nil {
		return "", err
	}
	switch op {
	case "IS", "IS NOT":
		if s, isStr := value.(string); value == nil || (isStr && strings.EqualFold(s, "null")) {
			return name + " " + op + " NULL", nil
		}
		if _, isBool := value.(bool); !isBool {
			return "", fmt.Errorf("%w: %s takes null, true or false", errFilter, op)
		}
		b.args = append(b.args, value)
		return name + " " + op + " ?", nil

	case "BETWEEN", "NOT BETWEEN":
		values, ok := value.([]any)
		if !ok || len(values) != 2 || !scalar(values[0]) || !scalar(values[1]) {
			return "", fmt.Errorf("%w: %s takes [from, to]", errFilter, op)
		}
		b.args = append(b.args, fix(values[0]), fix(values[1]))
		return "(" + name + " " + op + " ? AND ?)", nil

	case "IN", "NOT IN":
		values, ok := value.([]any)
		if !ok || len(values) == 0 {
			return "", fmt.Errorf("%w: %s takes a non-empty array", errFilter, op)
		}
		fixed := make([]any, len(values))
		for i, v := range values {
			if !scalar(v) || v == nil {
				return "", fmt.Errorf("%w: %s values must be scalars", errFilter, op)
			}
			fixed[i] = fix(v)
		}
		b.args = append(b.args, fixed)
		return name + " " + op + " ?", nil

	case "LIKE", "NOT LIKE", "ILIKE", "NOT ILIKE":
		return b.like(name, op, value)
	}

	if !scalar(value) || value == nil {
		return "", fmt.Errorf("%w: %s takes a single value", errFilter, op)
	}
	b.args = append(b.args, fix(value))
	return name + " " + op + " ?", nil
}

// like matches value anywhere in the column. Unless LikeAsIlikeDisabled, the
// match is case-insensitive: the column is wrapped in LOWER() and the value
// lowercased. ILIKE is rewritten to LIKE outside Postgres, which lacks it.
func (b *filterBuilder) like(name, op string, value any) (string, error) {
	if !scalar(value) || value == nil {
		return "", fmt.Errorf("%w: %s takes a single value", errFilter, op)
	}
	dialect := b.r.dialect()
	if dialect != "postgres" {
		op = strings.Replace(op, "ILIKE", "LIKE", 1)
	}

	text := fmt.Sprint(value)
	text = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
	if b.r.config.SmartSearchEnabled {
		text = spaces.ReplaceAllString(strings.TrimSpace(text), "%")
	}

	field := name
	switch {
	case b.r.config.LikeAsIlikeDisabled && dialect == "postgres":
		field = "(" + name + ")::text"
	case !b.r.config.LikeAsIlikeDisabled && dialect == "postgres":
		field = "LOWER((" + name + ")::text)"
	case !b.r.config.LikeAsIlikeDisabled:
		field = "LOWER(" + name + ")"
	}
	if !b.r.config.LikeAsIlikeDisabled {
		text = strings.ToLower(text)
	}

	escape := ""
	switch dialect {
	case "mysql":
		escape = ` ESCAPE '\\'`
	case "sqlite", "postgres", "sqlserver":
		escape = ` ESCAPE '\'`
	}
	b.args = append(b.args, "%"+text+"%")
	return field + " " + op + " ?" + escape, nil
}

func scalar(v any) bool {
	switch v.(type) {
	case nil, string, bool, float64, json.Number, int, int64, uint32, uint64:
		return true
	}
	return false
}

// fix turns whole JSON numbers into int64 so they bind as integers.
func fix(v any) any {
	if f, ok := v.(float64); ok && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return int64(f)
	}
	return v
}
